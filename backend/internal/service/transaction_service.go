package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// Domain errors for transactions.
var (
	ErrTransactionNotFound = inputError("transaction not found")
	ErrInvalidCategory     = inputError("invalid category")
	ErrInvalidAmount       = inputError("amount must not be zero")
	ErrInvalidSource       = inputError("invalid source")
	ErrInvalidKind         = inputError("kind must be flow, adjustment or opening_balance")
	ErrTradeKindFixed      = inputError("a trade keeps its kind; delete it and record a new one")
	ErrUnknownObservation  = inputError("no balance report with that ID exists for this account and asset")
	ErrMissingDate         = inputError("transaction_date is required")
	ErrInvalidSplits       = inputError("invalid splits")
	ErrSplitAmountLocked   = inputError("transaction is split; clear its splits before changing the amount")
	ErrInvalidTotalCost    = inputError("total cost must be zero or more")
)

// validSources mirrors the transactions.source CHECK constraint (migration
// 000023). 'system' is reconciliation-only (written by ReconcilePosition, never
// via Create) so it is intentionally absent here.
var validSources = map[string]struct{}{
	"manual": {},
	"plaid":  {},
	"csv":    {},
	"pdf":    {},
	"photo":  {},
}

// CreateTransactionInput is the validated, decoded create payload.
// Source defaults to "manual" if empty. The transaction's asset is derived
// from the parent account's primary_quote_asset — cash-transaction-only in
// this PR; trade-pair entry (#238) will let callers override the asset.
type CreateTransactionInput struct {
	AccountID int64
	// Kind is flow by default. AssetID defaults to the account's own currency.
	Kind    string
	AssetID *int64
	// ObservationID links an opening or adjustment to the balance report it
	// explains.
	ObservationID   *int64
	CategoryID      *int64
	Amount          decimal.Decimal
	Description     *string
	MerchantName    *string
	TransactionDate time.Time
	PostedDate      *time.Time
	Source          string
	Notes           *string
	// TotalCost is what a single-sided inflow of units cost in total, in the
	// owner's primary currency (#1261).
	TotalCost *decimal.Decimal
	// FixedAssetAccountID is the asset a Fixed assets payment bought (#1243).
	FixedAssetAccountID *int64
}

// UpdateTransactionInput is a sparse patch. Moving a row to an account in
// another currency also moves it to that account's currency, unless AssetID
// says otherwise.
type UpdateTransactionInput struct {
	AccountID *int64
	AssetID   *int64
	Kind      *string
	// ObservationID links the row to a balance report; 0 unlinks it.
	ObservationID   *int64
	CategoryID      *int64
	ClearCategory   bool
	Amount          *decimal.Decimal
	Description     *string
	MerchantName    *string
	TransactionDate *time.Time
	PostedDate      *time.Time
	Notes           *string
	// Hidden hides (true) or unhides (false) a flow row from spending, budgets
	// and merchant reports (#465); nil leaves it alone. Ledger is unaffected.
	Hidden *bool
	// Tags replaces the row's tags (#544); nil leaves them alone, an empty
	// slice clears them. Metadata only.
	Tags *[]string
	// TotalCost sets what this single-sided inflow cost in total (#1261);
	// nil leaves it alone. ClearTotalCost removes a filled cost.
	TotalCost      *decimal.Decimal
	ClearTotalCost bool
	// FixedAssetAccountID sets the asset a payment in the Fixed assets category
	// bought; nil leaves it alone, ClearFixedAssetAccountID removes it. A
	// category outside Fixed assets clears it too (#1243).
	FixedAssetAccountID      *int64
	ClearFixedAssetAccountID bool
}

// TransactionService owns business rules for transactions.
// All read paths take the session user_id; cross-user reads are impossible.
type TransactionService struct {
	review       ImportReview
	documentHash string
	repo         repository.TransactionRepository
	accountRepo  repository.AccountRepository
	categoryRepo repository.CategoryRepository
	// jobRepo backs the AI import staging store (ADR-0019 §7). Optional — when
	// nil, statement jobs return ErrImportStagingUnavailable.
	jobRepo repository.IngestionJobRepository
	// db + assetRepo enable statement position/closing-balance reconciliation
	// (#375); see WithStatementPositions. Optional.
	db        *gorm.DB
	assetRepo repository.AssetRepository
	// reads is this request's one-read snapshot of the accounts it previews.
	// It is set only on a call's own copy of the service and cleared inside a
	// write transaction, which reads the ledger again.
	reads *importReads
	// omitImportVersion leaves out a preview's version when only its summary
	// is wanted (the waiting-files list); opening or saving keeps it.
	omitImportVersion bool
	// summaryOnly skips preview parts the waiting-files summary does not read.
	summaryOnly bool
	batched     bool // see InBatch
}

func NewTransactionService(
	repo repository.TransactionRepository,
	accountRepo repository.AccountRepository,
	categoryRepo repository.CategoryRepository,
) *TransactionService {
	return &TransactionService{repo: repo, accountRepo: accountRepo, categoryRepo: categoryRepo}
}

// WithJobRepo wires the ingestion_jobs repository, enabling AI extract/stage/
// commit (ADR-0019 §7). Returns the receiver for one-liner construction.
func (s *TransactionService) WithJobRepo(r repository.IngestionJobRepository) *TransactionService {
	s.jobRepo = r
	return s
}

func (s *TransactionService) Create(ctx context.Context, userID int64, in CreateTransactionInput) (*model.Transaction, error) {
	t, err := s.newTransaction(ctx, userID, in)
	if err != nil {
		return nil, err
	}
	err = s.changeLedger(ctx, userID, func(ts *TransactionService) error {
		if err := ts.repo.Create(ctx, t); err != nil {
			return fmt.Errorf("create transaction: %w", err)
		}
		if t.Kind == model.KindOpeningBalance {
			if err := ts.renote(ctx, t); err != nil {
				return err
			}
		}
		return ts.refreshPosition(ctx, userID, t.AccountID, t.AssetID)
	})
	if err != nil {
		return nil, err
	}
	NotifyClassificationWork()
	return t, nil
}

func (s *TransactionService) newTransaction(ctx context.Context, userID int64, in CreateTransactionInput) (*model.Transaction, error) {
	src := strings.TrimSpace(in.Source)
	if src == "" {
		src = "manual"
	}
	if _, ok := validSources[src]; !ok {
		return nil, ErrInvalidSource
	}
	if in.Amount.IsZero() {
		return nil, ErrInvalidAmount
	}
	if in.TotalCost != nil && in.TotalCost.IsNegative() {
		return nil, ErrInvalidTotalCost
	}
	if in.TransactionDate.IsZero() {
		return nil, ErrMissingDate
	}
	t := &model.Transaction{
		UserID:          userID,
		CategoryID:      in.CategoryID,
		Amount:          in.Amount,
		Description:     trimPtr(in.Description),
		MerchantName:    trimPtr(in.MerchantName),
		TransactionDate: in.TransactionDate,
		PostedDate:      in.PostedDate,
		Source:          src,
		Notes:           in.Notes,
		TotalCost:       in.TotalCost,
	}
	kind := cmp.Or(in.Kind, model.KindFlow)
	if err := s.place(ctx, t, UpdateTransactionInput{
		AccountID: &in.AccountID, AssetID: in.AssetID, Kind: &kind, ObservationID: in.ObservationID,
	}); err != nil {
		return nil, err
	}
	inFixed := false
	if in.CategoryID != nil {
		if err := s.assertCategoryExists(ctx, userID, *in.CategoryID); err != nil {
			return nil, err
		}
		var err error
		if inFixed, err = s.categoryIsFixedAssets(ctx, userID, *in.CategoryID); err != nil {
			return nil, err
		}
	}
	if in.FixedAssetAccountID != nil {
		if err := s.validateTransactionFixedAsset(ctx, userID, *in.FixedAssetAccountID); err != nil {
			return nil, err
		}
		if inFixed {
			asset := *in.FixedAssetAccountID
			t.FixedAssetAccountID = &asset
		}
	}
	if t.Kind == model.KindOpeningBalance {
		t.AcknowledgedAt = new(time.Now().UTC())
	}
	if in.CategoryID != nil {
		method := "manual"
		t.CategorizationMethod = &method
	} else if t.Kind == model.KindFlow {
		filer, err := s.filer(ctx, userID)
		if err != nil {
			return nil, err
		}
		filer.File(t, repository.BankCategory{})
	}
	return t, nil
}

// place sets where a row sits in the ledger: its account, asset, kind and the
// balance report it explains. Trades have two linked rows and keep their kind.
func (s *TransactionService) place(ctx context.Context, t *model.Transaction, in UpdateTransactionInput) error {
	account, asset := t.AccountID, t.AssetID
	if in.AccountID != nil && *in.AccountID != t.AccountID {
		to, err := s.shownAccount(ctx, t.UserID, *in.AccountID)
		if err != nil {
			return err
		}
		cash := true
		if account != 0 {
			from, err := s.accountWithHidden(ctx, t.UserID, account)
			if err != nil {
				return err
			}
			cash = t.AssetID == from.PrimaryQuoteAssetID
		}
		if t.AccountID = to.ID; cash {
			t.AssetID = to.PrimaryQuoteAssetID
		}
	}
	if in.AssetID != nil && *in.AssetID != t.AssetID {
		if s.assetRepo != nil {
			if _, err := s.assetRepo.GetByID(ctx, *in.AssetID); errors.Is(err, repository.ErrNotFound) {
				return ErrUnknownAsset
			} else if err != nil {
				return err
			}
		}
		t.AssetID = *in.AssetID
	}
	if in.Kind != nil && *in.Kind != t.Kind {
		switch {
		case t.Kind == model.KindTradeLeg || t.TransferPairID != nil:
			return ErrTradeKindFixed
		case *in.Kind != model.KindFlow && *in.Kind != model.KindAdjustment && *in.Kind != model.KindOpeningBalance:
			return ErrInvalidKind
		}
		t.Kind = *in.Kind
	}
	switch {
	case in.ObservationID == nil && t.AccountID == account && t.AssetID == asset:
		return nil
	case in.ObservationID == nil || *in.ObservationID == 0:
		// A balance report belongs to one account and asset.
		t.CausedByObservationID = nil
		return nil
	}
	t.CausedByObservationID = in.ObservationID
	var n int64
	if err := s.db.WithContext(ctx).Model(&model.AccountBalanceObservation{}).
		Where("id = ? AND user_id = ? AND account_id = ? AND asset_id = ?", *in.ObservationID, t.UserID, t.AccountID, t.AssetID).
		Count(&n).Error; err != nil {
		return err
	}
	if n == 0 {
		return ErrUnknownObservation
	}
	return nil
}

// filer files entries that come without a category.
func (s *TransactionService) filer(ctx context.Context, userID int64) (*Filer, error) {
	if s.db == nil {
		return &Filer{}, nil
	}
	if s.reads != nil {
		return s.filerSnapshot(ctx, userID)
	}
	return LoadFiler(ctx, s.db, userID, repository.ShownAccounts(userID))
}

// refreshPosition settles the (account, asset) balance after a write, so
// account balance and net worth follow manual edits (#446). No-op without db
// wiring (unit tests that don't exercise valuation).
func (s *TransactionService) refreshPosition(ctx context.Context, userID, accountID, assetID int64) error {
	if s.db == nil {
		return nil
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var acct model.Account
		if err := tx.WithContext(ctx).Unscoped().Select("account_type", "primary_quote_asset_id").
			Where("id = ?", accountID).First(&acct).Error; err != nil {
			return err
		}
		if model.IsPortfolioAccountType(acct.AccountType) && assetID != acct.PrimaryQuoteAssetID {
			_, err := RefreshCost(ctx, tx, userID, accountID, assetID)
			return err
		}
		return RefreshBalance(ctx, tx, userID, accountID, assetID)
	})
}

// renote follows an opening that the owner changed.
func (s *TransactionService) renote(ctx context.Context, opening *model.Transaction) error {
	if s.db == nil {
		return nil
	}
	return renoteBalance(ctx, s.db, opening.UserID, opening.AccountID, opening.AssetID)
}

// InBatch is for a caller that makes several changes in one transaction. The
// caller runs SettleSplits once after the last one, on the ledger they all made.
func (s *TransactionService) InBatch() *TransactionService {
	s.batched = true
	return s
}

// changeLedger is inTx for a write that changes what a person holds. Syncs take
// the same lock first, and what the write says about a split counts at once.
func (s *TransactionService) changeLedger(ctx context.Context, userID int64, fn func(ts *TransactionService) error) error {
	return s.inTx(ctx, func(ts *TransactionService) error {
		if ts.db == nil {
			return fn(ts)
		}
		if err := repository.LockLedger(ctx, ts.db, userID); err != nil {
			return err
		}
		if err := fn(ts); err != nil || ts.batched {
			return err
		}
		return SettleSplits(ctx, ts.db, userID)
	})
}

// inTx runs fn against a copy of the service whose repositories (and db) are
// bound to one DB transaction, so a multi-step write such as an import commit
// lands all-or-nothing (#651). Nested s.db.Transaction calls inside fn become
// savepoints. Without db wiring (unit tests) fn runs on s itself, unwrapped.
func (s *TransactionService) inTx(ctx context.Context, fn func(ts *TransactionService) error) error {
	if s.db == nil {
		return fn(s)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		ts := *s
		ts.db = tx
		ts.repo = repository.NewTransactionRepository(tx)
		ts.accountRepo = repository.NewAccountRepository(tx)
		ts.categoryRepo = repository.NewCategoryRepository(tx)
		if s.jobRepo != nil {
			ts.jobRepo = repository.NewIngestionJobRepository(tx)
		}
		if s.assetRepo != nil {
			ts.assetRepo = repository.NewAssetRepository(tx)
		}
		// A transaction sees the ledger on its own, including its own writes,
		// so a snapshot must never be reused inside it.
		ts.reads = nil
		return fn(&ts)
	})
}

func (s *TransactionService) List(ctx context.Context, userID int64, f repository.TransactionFilter) ([]model.Transaction, int64, error) {
	return s.ListBook(ctx, repository.PersonalBook(userID), f)
}

// ListBook lists the transactions of the accounts the book may show, personal
// or household.
func (s *TransactionService) ListBook(ctx context.Context, book repository.Book, f repository.TransactionFilter) ([]model.Transaction, int64, error) {
	rows, total, err := s.repo.ListBook(ctx, book, f)
	if err != nil {
		return nil, 0, err
	}
	book.HideUnlistedFixedAssets(rows)
	if err := s.applyReconciliationCategory(ctx, rows); err != nil {
		return nil, 0, err
	}
	if err := s.markTotalCostFillable(ctx, book.CurrencyOf, rows); err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

// markTotalCostFillable flags income and employee-purchase inflows whose cost
// rules find no close in their window, so the edit sheet offers Total cost for
// them like any other unpriced single-sided inflow (#1261).
func (s *TransactionService) markTotalCostFillable(ctx context.Context, userID int64, rows []model.Transaction) error {
	if s.db == nil || s.categoryRepo == nil || len(rows) == 0 {
		return nil
	}
	candidates := make([]int, 0)
	for i := range rows {
		r := &rows[i]
		if r.TotalCost != nil || r.Kind == model.KindTradeLeg || r.TransferPairID != nil || !r.Amount.IsPositive() {
			continue
		}
		candidates = append(candidates, i)
	}
	if len(candidates) == 0 {
		return nil
	}
	categories, err := s.categoryRepo.List(ctx, userID)
	if err != nil {
		return fmt.Errorf("load categories: %w", err)
	}
	byID := make(map[int64]model.Category, len(categories))
	for _, c := range categories {
		byID[c.ID] = c
	}
	priced := func(categoryID *int64) bool {
		if categoryID == nil {
			return false
		}
		c, ok := byID[*categoryID]
		if !ok {
			return false
		}
		slug := c.Slug
		parent := ""
		if c.ParentID != nil {
			parent = byID[*c.ParentID].Slug
		}
		return slug == model.IncomeCategorySlug || parent == model.IncomeCategorySlug ||
			slug == model.InvestmentBuysCategorySlug || parent == model.InvestmentBuysCategorySlug
	}
	filtered := make([]int, 0, len(candidates))
	for _, i := range candidates {
		if priced(rows[i].CategoryID) {
			filtered = append(filtered, i)
		}
	}
	if len(filtered) == 0 {
		return nil
	}
	var primary int64
	if err := s.db.WithContext(ctx).Model(&model.User{}).Where("id = ?", userID).Pluck("primary_currency_asset_id", &primary).Error; err != nil {
		return fmt.Errorf("load primary currency: %w", err)
	}
	accountIDs := make([]int64, 0, len(filtered))
	seenAccount := map[int64]bool{}
	for _, i := range filtered {
		if !seenAccount[rows[i].AccountID] {
			seenAccount[rows[i].AccountID] = true
			accountIDs = append(accountIDs, rows[i].AccountID)
		}
	}
	var accounts []struct {
		ID                  int64
		PrimaryQuoteAssetID int64
	}
	if err := s.db.WithContext(ctx).Table("accounts").Select("id, primary_quote_asset_id").
		Where("id IN ?", accountIDs).Scan(&accounts).Error; err != nil {
		return fmt.Errorf("load accounts: %w", err)
	}
	cashAsset := make(map[int64]int64, len(accounts))
	for _, a := range accounts {
		cashAsset[a.ID] = a.PrimaryQuoteAssetID
	}
	prices := repository.NewPriceRepository(s.db)
	lastDay := map[int64]time.Time{}
	for _, i := range filtered {
		r := &rows[i]
		if r.AssetID == cashAsset[r.AccountID] {
			continue
		}
		asOf := r.TransactionDate.UTC().Add(24*time.Hour - time.Second)
		if asOf.After(lastDay[r.AssetID]) {
			lastDay[r.AssetID] = asOf
		}
	}
	cached := map[int64][]model.Price{}
	for _, i := range filtered {
		r := &rows[i]
		if r.AssetID == cashAsset[r.AccountID] {
			continue
		}
		series, loaded := cached[r.AssetID]
		if !loaded {
			series, err = prices.HistoryThrough(ctx, r.AssetID, primary, lastDay[r.AssetID])
			if err != nil {
				return fmt.Errorf("load cost close: %w", err)
			}
			cached[r.AssetID] = series
		}
		asOf := r.TransactionDate.UTC().Add(24*time.Hour - time.Second)
		idx := sort.Search(len(series), func(i int) bool { return series[i].AsOf.After(asOf) }) - 1
		if idx < 0 || !valuation.CloseWithinWindow(r.TransactionDate, series[idx].AsOf) {
			r.TotalCostFillable = true
		}
	}
	return nil
}

// The category on a legacy row is a read default. Apply it to the response
// after any write so editing an unrelated field doesn't store the default.
func (s *TransactionService) applyReconciliationCategory(ctx context.Context, rows []model.Transaction) error {
	var categoryID *int64
	for i := range rows {
		if !rows[i].NeedsReconciliationCategory() {
			continue
		}
		if categoryID == nil {
			id, err := s.categoryRepo.ReconciliationID(ctx)
			if err != nil {
				return fmt.Errorf("load reconciliation category: %w", err)
			}
			categoryID = &id
		}
		rows[i].CategoryID = categoryID
	}
	return nil
}

func (s *TransactionService) transactionForDisplay(ctx context.Context, t *model.Transaction) (*model.Transaction, error) {
	rows := []model.Transaction{*t}
	if err := s.applyReconciliationCategory(ctx, rows); err != nil {
		return nil, err
	}
	if s.db != nil {
		if err := repository.AttachCSVDisplayNames(ctx, s.db, rows); err != nil {
			return nil, err
		}
		if err := repository.AttachPaymentPlatforms(ctx, s.db, rows); err != nil {
			return nil, err
		}
	}
	if err := s.markTotalCostFillable(ctx, t.UserID, rows); err != nil {
		return nil, err
	}
	return &rows[0], nil
}

// SpendTotal is the converted spending figure behind a spending-lens List
// (#571, #1187).
func (s *TransactionService) SpendTotal(ctx context.Context, userID int64, f repository.TransactionFilter) (repository.SpendingTotal, error) {
	return s.SpendTotalBook(ctx, repository.PersonalBook(userID), f)
}

func (s *TransactionService) SpendTotalBook(ctx context.Context, book repository.Book, f repository.TransactionFilter) (repository.SpendingTotal, error) {
	return s.repo.SpendTotalBook(ctx, book, f)
}

func (s *TransactionService) Get(ctx context.Context, userID, id int64) (*model.Transaction, error) {
	t, err := s.repo.GetByID(ctx, userID, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrTransactionNotFound
		}
		return nil, err
	}
	return s.transactionForDisplay(ctx, t)
}

func (s *TransactionService) Update(ctx context.Context, userID, id int64, in UpdateTransactionInput) (*model.Transaction, error) {
	t, err := s.repo.GetWithHidden(ctx, userID, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrTransactionNotFound
		}
		return nil, err
	}
	previous := *t
	if err := s.place(ctx, t, in); err != nil {
		return nil, err
	}

	switch {
	case in.ClearCategory:
		t.CategoryID = nil
		t.CategorizationMethod = new("manual")
		t.CategorizationRuleID = nil
	case in.CategoryID != nil:
		if err := s.assertCategoryExists(ctx, userID, *in.CategoryID); err != nil {
			return nil, err
		}
		t.CategoryID = in.CategoryID
		method := "manual"
		t.CategorizationMethod = &method
		t.CategorizationRuleID = nil
	}
	inFixed := false
	if t.CategoryID != nil {
		var err error
		if inFixed, err = s.categoryIsFixedAssets(ctx, userID, *t.CategoryID); err != nil {
			return nil, err
		}
	}
	switch {
	case in.ClearFixedAssetAccountID:
		t.FixedAssetAccountID = nil
	case in.FixedAssetAccountID != nil:
		if err := s.validateTransactionFixedAsset(ctx, userID, *in.FixedAssetAccountID); err != nil {
			return nil, err
		}
		if inFixed {
			asset := *in.FixedAssetAccountID
			t.FixedAssetAccountID = &asset
		} else {
			t.FixedAssetAccountID = nil
		}
	case !inFixed:
		// A category outside Fixed assets has no asset to point at; an older
		// page that left the field out keeps an existing Fixed assets link.
		t.FixedAssetAccountID = nil
	}

	amountChanged := false
	if in.Amount != nil {
		if in.Amount.IsZero() {
			return nil, ErrInvalidAmount
		}
		if len(t.Splits) > 0 && !in.Amount.Equal(t.Amount) {
			return nil, ErrSplitAmountLocked
		}
		amountChanged = !in.Amount.Equal(t.Amount)
		t.Amount = *in.Amount
	}
	if in.ClearTotalCost {
		t.TotalCost = nil
	} else if in.TotalCost != nil {
		if in.TotalCost.IsNegative() {
			return nil, ErrInvalidTotalCost
		}
		cost := *in.TotalCost
		t.TotalCost = &cost
	} else if amountChanged && t.TotalCost != nil {
		// The filled cost was for the old quantity of this batch.
		t.TotalCost = nil
	}
	if in.Description != nil {
		t.Description = trimPtr(in.Description)
	}
	if in.MerchantName != nil {
		// A user-set merchant is pinned so sync and rule renames keep it
		// (#569); clearing it hands the name back to the bank/rules.
		if m := trimPtr(in.MerchantName); *m == "" {
			t.MerchantName, t.MerchantEditedAt = nil, nil
		} else if t.MerchantName == nil || *t.MerchantName != *m || t.MerchantEditedAt == nil {
			now := time.Now().UTC()
			t.MerchantName, t.MerchantEditedAt = m, &now
		}
	}
	if in.TransactionDate != nil {
		if in.TransactionDate.IsZero() {
			return nil, ErrMissingDate
		}
		t.TransactionDate = *in.TransactionDate
	}
	if in.PostedDate != nil {
		if in.PostedDate.IsZero() {
			t.PostedDate = nil
		} else {
			pd := *in.PostedDate
			t.PostedDate = &pd
		}
	}
	if in.Notes != nil {
		// A blank note clears it (JSON null means "leave alone" on PATCH).
		if t.Notes = trimPtr(in.Notes); *t.Notes == "" {
			t.Notes = nil
		}
	}
	if in.Tags != nil {
		tags, err := NormalizeTags(*in.Tags)
		if err != nil {
			return nil, err
		}
		if t.Tags, err = s.canonicalTags(ctx, userID, tags); err != nil {
			return nil, err
		}
		t.AutoTags = slices.DeleteFunc(t.AutoTags, func(tag string) bool {
			return !slices.ContainsFunc(t.Tags, func(current string) bool { return strings.EqualFold(tag, current) })
		})
	}
	if in.Hidden != nil {
		if *in.Hidden {
			if t.HiddenAt == nil {
				now := time.Now().UTC()
				t.HiddenAt = &now
			}
		} else {
			t.HiddenAt = nil
		}
	}
	if t.Kind == model.KindOpeningBalance && t.AcknowledgedAt == nil &&
		(!t.Amount.Equal(previous.Amount) || !t.TransactionDate.Equal(previous.TransactionDate)) {
		// The owner's own opening wins over later sync estimates.
		t.AcknowledgedAt = new(time.Now().UTC())
	}
	moved := t.AccountID != previous.AccountID || t.AssetID != previous.AssetID
	// A changed description or direction no longer matches its cached
	// readable name; the cache row is dropped and derived again later.
	cacheStale := t.Kind == model.KindFlow &&
		(trimValue(previous.Description) != trimValue(t.Description) || previous.Amount.IsNegative() != t.Amount.IsNegative())
	// The day an entry counts from decides which statement it belongs to.
	categoryChanged := !sameID(t.CategoryID, previous.CategoryID)
	fixedChanged := !sameID(t.FixedAssetAccountID, previous.FixedAssetAccountID)
	totalCostChanged := (t.TotalCost == nil) != (previous.TotalCost == nil) ||
		(t.TotalCost != nil && !t.TotalCost.Equal(*previous.TotalCost))
	recounted := moved || in.Amount != nil || in.Kind != nil || categoryChanged || fixedChanged || totalCostChanged || countedOn(*t) != countedOn(previous)
	restated := t.Kind == model.KindOpeningBalance && (!t.Amount.Equal(previous.Amount) || !t.TransactionDate.Equal(previous.TransactionDate))

	var result *model.Transaction
	save := func(ts *TransactionService) error {
		if err := ts.repo.Update(ctx, t); err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return ErrTransactionNotFound
			}
			return fmt.Errorf("update transaction: %w", err)
		}
		if cacheStale && ts.db != nil {
			if err := repository.DeleteCSVDisplayName(ctx, ts.db, userID, t.ID); err != nil {
				return err
			}
		}
		if moved {
			if err := ts.refreshPosition(ctx, userID, previous.AccountID, previous.AssetID); err != nil {
				return err
			}
		}
		if restated {
			if err := ts.renote(ctx, t); err != nil {
				return err
			}
		}
		if recounted {
			if err := ts.refreshPosition(ctx, userID, t.AccountID, t.AssetID); err != nil {
				return err
			}
		}
		var displayErr error
		result, displayErr = ts.transactionForDisplay(ctx, t)
		return displayErr
	}
	if recounted {
		err = s.changeLedger(ctx, userID, save)
	} else {
		err = s.inTx(ctx, save)
	}
	if err != nil {
		return nil, err
	}
	if cacheStale {
		NotifyClassificationWork()
	}
	return result, nil
}

// SplitInput is one requested split line (#438). FixedAssetAccountID sets the
// asset a Fixed assets line bought; an omitted field on an older page keeps a
// link already saved on the matching line, and ClearFixedAssetAccountID
// removes it (#1243).
type SplitInput struct {
	CategoryID               *int64
	Amount                   decimal.Decimal
	Note                     *string
	FixedAssetAccountID      *int64
	ClearFixedAssetAccountID bool
}

// ReplaceSplits sets the category splits of a transaction (#438). Rules: flow
// rows only; at least 2 lines (empty clears); every line non-zero
// with the parent's sign; lines sum EXACTLY to the parent amount (decimal).
// The parent's amount/ledger effect is never touched.
func (s *TransactionService) ReplaceSplits(ctx context.Context, userID, id int64, in []SplitInput) (*model.Transaction, error) {
	t, err := s.Get(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	var splits []model.TransactionSplit
	if len(in) > 0 {
		if t.Kind != model.KindFlow {
			return nil, fmt.Errorf("%w: only ordinary transactions can be split", ErrInvalidSplits)
		}
		if len(in) < 2 {
			return nil, fmt.Errorf("%w: need at least 2 lines", ErrInvalidSplits)
		}
		cats, err := s.categoryRepo.List(ctx, userID)
		if err != nil {
			return nil, err
		}
		validCategories := make(map[int64]bool, len(cats))
		for i := range cats {
			validCategories[cats[i].ID] = true
		}
		fixedCategories := fixedAssetsCategoryIDs(cats)
		fixedAssetIDs, err := s.accountRepo.FixedAssetIDs(ctx, userID)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidSplits, err)
		}
		old := append([]model.TransactionSplit(nil), t.Splits...)
		usedOld := make([]bool, len(old))
		sum := decimal.Zero
		for i, l := range in {
			if l.Amount.IsZero() || l.Amount.Sign() != t.Amount.Sign() {
				return nil, fmt.Errorf("%w: each line must be non-zero with the same sign as the transaction", ErrInvalidSplits)
			}
			if l.CategoryID != nil && !validCategories[*l.CategoryID] {
				return nil, ErrInvalidCategory
			}
			var link *int64
			if l.FixedAssetAccountID != nil && !fixedAssetIDs[*l.FixedAssetAccountID] {
				return nil, fmt.Errorf("%w: %w", ErrInvalidSplits, ErrInvalidFixedAssetLink)
			}
			categoryIsFixed := l.CategoryID != nil && fixedCategories[*l.CategoryID]
			switch {
			case l.ClearFixedAssetAccountID:
				link = nil
			case l.FixedAssetAccountID != nil:
				if categoryIsFixed {
					asset := *l.FixedAssetAccountID
					link = &asset
				}
			case categoryIsFixed:
				if j := matchOldSplit(old, usedOld, i, l); j >= 0 {
					usedOld[j] = true
					if old[j].CategoryID != nil && fixedCategories[*old[j].CategoryID] && old[j].FixedAssetAccountID != nil {
						asset := *old[j].FixedAssetAccountID
						link = &asset
					}
				}
			}
			sum = sum.Add(l.Amount)
			splits = append(splits, model.TransactionSplit{CategoryID: l.CategoryID, Amount: l.Amount, Note: trimPtr(l.Note), FixedAssetAccountID: link})
		}
		if !sum.Equal(t.Amount) {
			return nil, fmt.Errorf("%w: lines sum to %s but the transaction is %s", ErrInvalidSplits, sum.String(), t.Amount.String())
		}
	}
	if err := s.repo.ReplaceSplits(ctx, userID, id, splits); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrTransactionNotFound
		}
		return nil, fmt.Errorf("replace splits: %w", err)
	}
	return s.Get(ctx, userID, id)
}

// matchOldSplit finds the saved split line an incoming line without an asset
// field belongs to: the same category and amount first, then the same category
// at the same place, then any unconsumed line of the same category.
func matchOldSplit(old []model.TransactionSplit, used []bool, at int, l SplitInput) int {
	for j := range old {
		if !used[j] && sameID(old[j].CategoryID, l.CategoryID) && old[j].Amount.Equal(l.Amount) {
			return j
		}
	}
	if at < len(old) && !used[at] && sameID(old[at].CategoryID, l.CategoryID) {
		return at
	}
	for j := range old {
		if !used[j] && sameID(old[j].CategoryID, l.CategoryID) {
			return j
		}
	}
	return -1
}

// ErrNoTransactions is returned for an empty id list.
var ErrNoTransactions = inputError("choose at least one transaction")

// ErrInvalidBulkEdit: a bulk edit must name exactly one action (#567).
var ErrInvalidBulkEdit = inputError("set exactly one of category_id, clear_category or hidden")

// BulkEditInput is one bulk action over selected rows (#567).
type BulkEditInput struct {
	CategoryID    *int64
	ClearCategory bool
	Hidden        *bool
}

// BulkEditResult reports a bulk edit. ReceiptID undoes it and is left out when
// nothing changed. Followed counts the other transactions of the same merchants
// that took over the category; Updated leaves them out.
type BulkEditResult struct {
	ReceiptID    int64 `json:"receipt_id,omitempty"`
	Updated      int   `json:"updated"`
	Followed     int   `json:"followed"`
	SkippedSplit int   `json:"skipped_split"`
}

// EditResult is an edited transaction. When others of the same merchant took
// over its new category, Followed counts them and ReceiptID undoes the edit
// with all of them.
type EditResult struct {
	*model.Transaction
	ReceiptID int64
	Followed  int
}

// Edit is Update for a person's own edit: a category they pick also goes to
// the same merchant's other transactions.
func (s *TransactionService) Edit(ctx context.Context, userID, id int64, in UpdateTransactionInput) (*EditResult, error) {
	out := &EditResult{}
	if in.CategoryID == nil || in.ClearCategory || s.db == nil {
		var err error
		out.Transaction, err = s.Update(ctx, userID, id, in)
		return out, err
	}
	err := s.changeLedger(ctx, userID, func(ts *TransactionService) error {
		receipt := model.ChangeReceipt{UserID: userID, Origin: model.OriginBulkEdit}
		if err := repository.OpenReceipt(ctx, ts.db, &receipt); err != nil {
			return err
		}
		var err error
		if out.Transaction, err = ts.Update(ctx, userID, id, in); err != nil {
			return err
		}
		if out.Followed, err = ts.Follow(ctx, userID, []int64{id}); err != nil {
			return err
		}
		if _, err := repository.CloseReceipt(ctx, ts.db, &receipt); err != nil {
			return err
		}
		if out.Followed == 0 {
			// An edit of one transaction alone is undone by editing it again.
			return ts.db.Where("id = ?", receipt.ID).Delete(&model.ChangeReceipt{}).Error
		}
		out.ReceiptID = receipt.ID
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Follow files the rest of the merchants just filed by hand and returns how
// many transactions that were.
func (s *TransactionService) Follow(ctx context.Context, userID int64, ids []int64) (int, error) {
	rows, err := FollowChoices(ctx, s.db, userID, ids)
	if err != nil {
		return 0, err
	}
	done := map[[2]int64]bool{}
	for _, t := range rows {
		if key := [2]int64{t.AccountID, t.AssetID}; !done[key] {
			done[key] = true
			if err := s.refreshPosition(ctx, userID, t.AccountID, t.AssetID); err != nil {
				return 0, err
			}
		}
	}
	return len(rows), nil
}

// BulkEdit sets or clears the category of, or hides/unhides, the selected
// flow rows in one DB transaction (#567). A category pick is a manual
// categorization, exactly like the single-row edit; split parents are
// skipped. Amounts, dates and the ledger are never touched.
// Ids the user doesn't own are ignored.
func (s *TransactionService) BulkEdit(ctx context.Context, userID int64, ids []int64, in BulkEditInput) (*BulkEditResult, error) {
	if len(ids) == 0 {
		return nil, ErrNoTransactions
	}
	actions := 0
	if in.CategoryID != nil {
		actions++
	}
	if in.ClearCategory {
		actions++
	}
	if in.Hidden != nil {
		actions++
	}
	if actions != 1 {
		return nil, ErrInvalidBulkEdit
	}
	if in.CategoryID != nil {
		if err := s.assertCategoryExists(ctx, userID, *in.CategoryID); err != nil {
			return nil, err
		}
	}
	var out *BulkEditResult
	err := s.changeLedger(ctx, userID, func(ts *TransactionService) error {
		edit := repository.BulkEdit{CategoryID: in.CategoryID, ClearCategory: in.ClearCategory, Hidden: in.Hidden}
		followed := 0
		if in.CategoryID != nil {
			edit.Follow = func(tx *gorm.DB) (err error) {
				fs := *ts
				fs.db = tx
				followed, err = fs.Follow(ctx, userID, ids)
				return err
			}
		}
		res, err := ts.repo.BulkEdit(ctx, userID, ids, edit)
		if err != nil {
			return fmt.Errorf("bulk edit: %w", err)
		}
		if ts.db != nil && (in.CategoryID != nil || in.ClearCategory) {
			var pairs []struct {
				AccountID int64
				AssetID   int64
			}
			if err := ts.db.WithContext(ctx).Model(&model.Transaction{}).
				Select("DISTINCT account_id, asset_id").
				Where("user_id = ? AND id IN ?", userID, ids).
				Scan(&pairs).Error; err != nil {
				return fmt.Errorf("bulk edit: affected positions: %w", err)
			}
			for _, p := range pairs {
				if err := ts.refreshPosition(ctx, userID, p.AccountID, p.AssetID); err != nil {
					return err
				}
			}
		}
		out = &BulkEditResult{ReceiptID: res.ReceiptID, Updated: res.Updated - followed, Followed: followed, SkippedSplit: res.SkippedSplit}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SoftDelete removes an entry. The two sides of a trade go together.
func (s *TransactionService) SoftDelete(ctx context.Context, userID, id int64) error {
	return s.changeLedger(ctx, userID, func(ts *TransactionService) error {
		t, err := ts.repo.GetWithHidden(ctx, userID, id)
		if errors.Is(err, repository.ErrNotFound) {
			return ErrTransactionNotFound
		}
		if err != nil {
			return err
		}
		if t.Kind == model.KindTradeLeg && ts.db != nil {
			return deleteTrade(ctx, ts.db, t)
		}
		if err := ts.repo.SoftDelete(ctx, userID, id); err != nil {
			return fmt.Errorf("delete transaction: %w", err)
		}
		if t.Kind == model.KindOpeningBalance {
			if err := ts.renote(ctx, t); err != nil {
				return err
			}
		}
		return ts.refreshPosition(ctx, userID, t.AccountID, t.AssetID)
	})
}

// shownAccount is an account the owner can read or pick.
func (s *TransactionService) shownAccount(ctx context.Context, userID, accountID int64) (*model.Account, error) {
	return ownedAccount(s.accountFor(ctx, userID, accountID, false))
}

// ImportAccount returns the account of an import preview or an AI help request,
// when the owner can see it.
func (s *TransactionService) ImportAccount(ctx context.Context, userID, accountID int64) (*model.Account, error) {
	return s.shownAccount(ctx, userID, accountID)
}

// ImportCurrency is the currency of an account that takes an import.
func (s *TransactionService) ImportCurrency(ctx context.Context, userID, accountID int64) (string, error) {
	account, err := s.shownAccount(ctx, userID, accountID)
	if err != nil {
		return "", err
	}
	if account.Currency != "" || s.assetRepo == nil {
		return account.Currency, nil
	}
	quote, err := s.assetRepo.GetByID(ctx, account.PrimaryQuoteAssetID)
	if err != nil {
		return "", err
	}
	return quote.Symbol, nil
}

// accountWithHidden is for work on what an account already holds, which goes
// on while it is hidden.
func (s *TransactionService) accountWithHidden(ctx context.Context, userID, accountID int64) (*model.Account, error) {
	return ownedAccount(s.accountFor(ctx, userID, accountID, true))
}

func ownedAccount(a *model.Account, err error) (*model.Account, error) {
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrAccountNotFound
	}
	return a, err
}

// assertCategoryExists accepts a system category or one the user owns; any
// other id (unknown, or another user's) is ErrInvalidCategory (#573).
func (s *TransactionService) assertCategoryExists(ctx context.Context, userID, id int64) error {
	if _, err := s.categoryRepo.GetVisible(ctx, &userID, id); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrInvalidCategory
		}
		return err
	}
	return nil
}

// fixedAssetsCategories is the set of live category ids that are Fixed assets
// or one of its direct subcategories. One catalog read serves a whole write.
func (s *TransactionService) fixedAssetsCategories(ctx context.Context, userID int64) (map[int64]bool, error) {
	cats, err := s.categoryRepo.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	return fixedAssetsCategoryIDs(cats), nil
}

func fixedAssetsCategoryIDs(cats []model.Category) map[int64]bool {
	roots := map[int64]bool{}
	for i := range cats {
		if cats[i].Slug == model.FixedAssetsCategorySlug {
			roots[cats[i].ID] = true
		}
	}
	out := map[int64]bool{}
	for i := range cats {
		c := &cats[i]
		if roots[c.ID] || c.ParentID != nil && roots[*c.ParentID] {
			out[c.ID] = true
		}
	}
	return out
}

func (s *TransactionService) categoryIsFixedAssets(ctx context.Context, userID, categoryID int64) (bool, error) {
	ids, err := s.fixedAssetsCategories(ctx, userID)
	if err != nil {
		return false, err
	}
	return ids[categoryID], nil
}

// validateTransactionFixedAsset applies the same rule as a loan's asset link:
// the account must be the owner's and a fixed_asset account (#1243).
func (s *TransactionService) validateTransactionFixedAsset(ctx context.Context, userID, targetID int64) error {
	t, err := s.accountRepo.GetWithHidden(ctx, userID, targetID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrInvalidFixedAssetLink
		}
		return err
	}
	if t.AccountType != "fixed_asset" {
		return ErrInvalidFixedAssetLink
	}
	return nil
}

func trimPtr(s *string) *string {
	if s == nil {
		return nil
	}
	v := strings.TrimSpace(*s)
	return &v
}

func trimValue(s *string) string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(*s)
}

// sameID compares optional category IDs.
func sameID(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
