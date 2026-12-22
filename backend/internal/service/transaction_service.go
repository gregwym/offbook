package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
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
	// Reviewed sets (true) or clears (false) review state; nil leaves it alone.
	// Review is independent of category edits (#424): changing a category does
	// not implicitly mark a row reviewed, and vice versa.
	Reviewed *bool
	// Hidden hides (true) or unhides (false) a flow row from spending, budgets
	// and merchant reports (#465); nil leaves it alone. Ledger is unaffected.
	Hidden *bool
	// Tags replaces the row's tags (#544); nil leaves them alone, an empty
	// slice clears them. Metadata only.
	Tags *[]string
}

// TransactionService owns business rules for transactions.
// All read paths take the session user_id; cross-user reads are impossible.
type TransactionService struct {
	review       ImportReview
	documentHash string
	repo         repository.TransactionRepository
	accountRepo  repository.AccountRepository
	categoryRepo repository.CategoryRepository
	// ruleRepo lets Create apply the user's categorization rules when the
	// caller didn't supply a CategoryID. Optional — when nil, manual rows
	// land uncategorized (the M2-era behavior).
	ruleRepo repository.CategorizationRuleRepository
	// jobRepo backs the AI import staging store (ADR-0019 §7). Optional — when
	// nil, statement jobs return ErrImportStagingUnavailable.
	jobRepo repository.IngestionJobRepository
	// db + assetRepo enable statement position/closing-balance reconciliation
	// (#375); see WithStatementPositions. Optional.
	db        *gorm.DB
	assetRepo repository.AssetRepository
}

func NewTransactionService(
	repo repository.TransactionRepository,
	accountRepo repository.AccountRepository,
	categoryRepo repository.CategoryRepository,
) *TransactionService {
	return &TransactionService{repo: repo, accountRepo: accountRepo, categoryRepo: categoryRepo}
}

// WithRuleRepo wires the user-rule repository so Create applies rules to
// uncategorized inserts. Returns the receiver for one-liner construction.
func (s *TransactionService) WithRuleRepo(r repository.CategorizationRuleRepository) *TransactionService {
	s.ruleRepo = r
	return s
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
	enqueued := false
	err = s.inTx(ctx, func(ts *TransactionService) error {
		if err := ts.repo.Create(ctx, t); err != nil {
			return fmt.Errorf("create transaction: %w", err)
		}
		if ts.db != nil && shouldAutoClassifyNew(t) {
			n, qerr := repository.EnqueueClassificationTransactions(ctx, ts.db, userID, []int64{t.ID}, time.Now().UTC())
			if qerr != nil {
				return fmt.Errorf("enqueue classification: %w", qerr)
			}
			enqueued = n > 0
		}
		return ts.refreshPosition(ctx, userID, t.AccountID, t.AssetID)
	})
	if err != nil {
		return nil, err
	}
	if enqueued {
		NotifyClassificationWork()
	}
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
	}
	kind := cmp.Or(in.Kind, model.KindFlow)
	if err := s.place(ctx, t, UpdateTransactionInput{
		AccountID: &in.AccountID, AssetID: in.AssetID, Kind: &kind, ObservationID: in.ObservationID,
	}); err != nil {
		return nil, err
	}
	if in.CategoryID != nil {
		if err := s.assertCategoryExists(ctx, userID, *in.CategoryID); err != nil {
			return nil, err
		}
	}
	if src == "manual" {
		// A row the user typed in themselves has, by definition, been seen.
		now := time.Now().UTC()
		t.ReviewedAt = &now
	}
	if t.Kind == model.KindOpeningBalance {
		t.AcknowledgedAt = new(time.Now().UTC())
	}
	if in.CategoryID != nil {
		method := "manual"
		t.CategorizationMethod = &method
	} else if s.ruleRepo != nil && t.Kind == model.KindFlow {
		// No user-picked category: try the user's rules. Manual entry is a few
		// rows a day, so compiling per call is cheap and never stale.
		rules, err := s.ruleRepo.List(ctx, userID)
		if err != nil {
			return nil, fmt.Errorf("load rules: %w", err)
		}
		categorization.Apply(t, categorization.Compile(rules))
	}
	return t, nil
}

// place sets where a row sits in the ledger: its account, asset, kind and the
// balance report it explains. Trades have two linked rows and keep their kind.
func (s *TransactionService) place(ctx context.Context, t *model.Transaction, in UpdateTransactionInput) error {
	account, asset := t.AccountID, t.AssetID
	if in.AccountID != nil && *in.AccountID != t.AccountID {
		to, err := s.fetchOwnedAccount(ctx, t.UserID, *in.AccountID)
		if err != nil {
			return err
		}
		cash := true
		if account != 0 {
			from, err := s.fetchOwnedAccount(ctx, t.UserID, account)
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

func shouldAutoClassifyNew(t *model.Transaction) bool {
	if t.Kind != "" && t.Kind != model.KindFlow {
		return false
	}
	method := strings.ToLower(value(t.CategorizationMethod))
	return method == "" || method == "plaid_default"
}

// refreshPosition re-materializes the (account, asset) position from the
// ledger fold (ADR-0017: positions.quantity == Σ non-deleted transactions) so
// account balance and net worth follow manual edits instead of staying at
// 0.00 until a statement or sync lands (#446). No-op without db wiring (unit
// tests that don't exercise valuation).
func (s *TransactionService) refreshPosition(ctx context.Context, userID, accountID, assetID int64) error {
	if s.db == nil {
		return nil
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		qty, err := repository.NewTransactionRepository(tx).FoldQuantity(ctx, userID, accountID, assetID)
		if err != nil {
			return fmt.Errorf("fold position: %w", err)
		}
		if err := repository.NewPositionRepository(tx).Upsert(ctx, &model.Position{
			UserID: userID, AccountID: accountID, AssetID: assetID, Quantity: qty,
		}); err != nil {
			return fmt.Errorf("refresh position: %w", err)
		}
		return nil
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
		if s.ruleRepo != nil {
			ts.ruleRepo = repository.NewCategorizationRuleRepository(tx)
		}
		if s.jobRepo != nil {
			ts.jobRepo = repository.NewIngestionJobRepository(tx)
		}
		if s.assetRepo != nil {
			ts.assetRepo = repository.NewAssetRepository(tx)
		}
		return fn(&ts)
	})
}

func (s *TransactionService) List(ctx context.Context, userID int64, f repository.TransactionFilter) ([]model.Transaction, int64, error) {
	rows, total, err := s.repo.List(ctx, userID, f)
	if err != nil {
		return nil, 0, err
	}
	if err := s.applyReconciliationCategory(ctx, rows); err != nil {
		return nil, 0, err
	}
	return rows, total, nil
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
	return &rows[0], nil
}

// SpendTotal is the spending figure behind a spending-lens List (#571).
func (s *TransactionService) SpendTotal(ctx context.Context, userID int64, f repository.TransactionFilter) (decimal.Decimal, error) {
	return s.repo.SpendTotal(ctx, userID, f)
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
	t, err := s.repo.GetByID(ctx, userID, id)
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

	if in.Amount != nil {
		if in.Amount.IsZero() {
			return nil, ErrInvalidAmount
		}
		if len(t.Splits) > 0 && !in.Amount.Equal(t.Amount) {
			return nil, ErrSplitAmountLocked
		}
		t.Amount = *in.Amount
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
	if in.Reviewed != nil {
		if *in.Reviewed {
			if t.ReviewedAt == nil {
				now := time.Now().UTC()
				t.ReviewedAt = &now
			}
		} else {
			t.ReviewedAt = nil
		}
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

	var result *model.Transaction
	err = s.inTx(ctx, func(ts *TransactionService) error {
		if err := ts.repo.Update(ctx, t); err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return ErrTransactionNotFound
			}
			return fmt.Errorf("update transaction: %w", err)
		}
		if ts.db != nil && (in.CategoryID != nil || in.ClearCategory || in.Reviewed != nil || in.Hidden != nil) {
			if err := repository.RemoveClassificationTransactions(ctx, ts.db, userID, []int64{id}); err != nil {
				return fmt.Errorf("clear classification work: %w", err)
			}
		}
		if moved {
			if err := ts.refreshPosition(ctx, userID, previous.AccountID, previous.AssetID); err != nil {
				return err
			}
		}
		if moved || in.Amount != nil {
			if err := ts.refreshPosition(ctx, userID, t.AccountID, t.AssetID); err != nil {
				return err
			}
		}
		var displayErr error
		result, displayErr = ts.transactionForDisplay(ctx, t)
		return displayErr
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// SplitInput is one requested split line (#438).
type SplitInput struct {
	CategoryID *int64
	Amount     decimal.Decimal
	Note       *string
}

// ReplaceSplits sets the category splits of a transaction (#438). Rules: flow,
// non-transfer rows only; at least 2 lines (empty clears); every line non-zero
// with the parent's sign; lines sum EXACTLY to the parent amount (decimal).
// The parent's amount/ledger effect is never touched.
func (s *TransactionService) ReplaceSplits(ctx context.Context, userID, id int64, in []SplitInput) (*model.Transaction, error) {
	t, err := s.Get(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	var splits []model.TransactionSplit
	if len(in) > 0 {
		if t.Kind != model.KindFlow || t.IsTransfer {
			return nil, fmt.Errorf("%w: only non-transfer flow transactions can be split", ErrInvalidSplits)
		}
		if len(in) < 2 {
			return nil, fmt.Errorf("%w: need at least 2 lines", ErrInvalidSplits)
		}
		sum := decimal.Zero
		for _, l := range in {
			if l.Amount.IsZero() || l.Amount.Sign() != t.Amount.Sign() {
				return nil, fmt.Errorf("%w: each line must be non-zero with the same sign as the transaction", ErrInvalidSplits)
			}
			if l.CategoryID != nil {
				if err := s.assertCategoryExists(ctx, userID, *l.CategoryID); err != nil {
					return nil, err
				}
			}
			sum = sum.Add(l.Amount)
			splits = append(splits, model.TransactionSplit{CategoryID: l.CategoryID, Amount: l.Amount, Note: trimPtr(l.Note)})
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
	if len(splits) > 0 && s.db != nil {
		_ = repository.RemoveClassificationTransactions(ctx, s.db, userID, []int64{id})
	}
	return s.Get(ctx, userID, id)
}

// ErrInvalidReviewBatch is returned for an empty id list.
var ErrInvalidReviewBatch = inputError("choose at least one transaction")

// SetReviewed marks the given transactions reviewed (reviewed=true) or
// unreviewed (false) in one statement and returns how many rows changed.
// Idempotent; ids not owned by the user are ignored. Already-reviewed rows
// keep their original reviewed_at on re-review.
func (s *TransactionService) SetReviewed(ctx context.Context, userID int64, ids []int64, reviewed bool) (int64, error) {
	if len(ids) == 0 {
		return 0, ErrInvalidReviewBatch
	}
	var at *time.Time
	if reviewed {
		now := time.Now().UTC()
		at = &now
	}
	n, err := s.repo.SetReviewed(ctx, userID, ids, at)
	if err != nil {
		return 0, fmt.Errorf("set reviewed: %w", err)
	}
	return n, nil
}

// ErrInvalidBulkEdit: a bulk edit must name exactly one action (#567).
var ErrInvalidBulkEdit = inputError("set exactly one of category_id, clear_category or hidden")

// BulkEditInput is one bulk action over selected rows (#567).
type BulkEditInput struct {
	CategoryID    *int64
	ClearCategory bool
	Hidden        *bool
}

// BulkEditResult reports a bulk edit. Undo holds the prior state of every
// changed row; posting it back to BulkUndo reverts exactly this edit.
type BulkEditResult struct {
	Updated      int                        `json:"updated"`
	SkippedSplit int                        `json:"skipped_split"`
	Undo         []repository.BulkEditPrior `json:"undo"`
}

// BulkEdit sets or clears the category of, or hides/unhides, the selected
// flow rows in one DB transaction (#567). A category pick is a manual
// categorization, exactly like the single-row edit; split parents are
// skipped. Amounts, dates, review state and the ledger are never touched.
// Ids the user doesn't own are ignored.
func (s *TransactionService) BulkEdit(ctx context.Context, userID int64, ids []int64, in BulkEditInput) (*BulkEditResult, error) {
	if len(ids) == 0 {
		return nil, ErrInvalidReviewBatch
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
	prior, skipped, err := s.repo.BulkEdit(ctx, userID, ids, repository.BulkEdit{
		CategoryID: in.CategoryID, ClearCategory: in.ClearCategory, Hidden: in.Hidden,
	})
	if err != nil {
		return nil, fmt.Errorf("bulk edit: %w", err)
	}
	if prior == nil {
		prior = []repository.BulkEditPrior{}
	}
	return &BulkEditResult{Updated: len(prior), SkippedSplit: skipped, Undo: prior}, nil
}

// BulkUndo reverts a bulk edit from its Undo list (#567). A row changed since
// the edit (a manual edit, a sync merge, a rule run) is kept as it is.
// Returns how many rows were restored.
func (s *TransactionService) BulkUndo(ctx context.Context, userID int64, prior []repository.BulkEditPrior) (int, error) {
	if len(prior) == 0 {
		return 0, ErrInvalidReviewBatch
	}
	for _, p := range prior {
		if p.CategorizationMethod != nil && !validCategorizationMethod[*p.CategorizationMethod] {
			return 0, ErrInvalidBulkEdit
		}
		// The undo list is client-supplied: a restored category must be one
		// the user may reference (#573), so a bad id is a 400, not an FK 500.
		if p.CategoryID != nil {
			if err := s.assertCategoryExists(ctx, userID, *p.CategoryID); err != nil {
				return 0, err
			}
		}
	}
	n, err := s.repo.BulkRestore(ctx, userID, prior)
	if err != nil {
		return 0, fmt.Errorf("bulk undo: %w", err)
	}
	return n, nil
}

var validCategorizationMethod = map[string]bool{"manual": true, "rule": true, "ai": true, "history": true, "plaid_default": true}

func (s *TransactionService) SoftDelete(ctx context.Context, userID, id int64) error {
	return s.inTx(ctx, func(ts *TransactionService) error {
		t, err := ts.repo.GetByID(ctx, userID, id)
		if errors.Is(err, repository.ErrNotFound) {
			return ErrTransactionNotFound
		}
		if err != nil {
			return err
		}
		if err := ts.repo.SoftDelete(ctx, userID, id); err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return ErrTransactionNotFound
			}
			return fmt.Errorf("soft delete transaction: %w", err)
		}
		if ts.db != nil {
			if err := repository.RemoveClassificationTransactions(ctx, ts.db, userID, []int64{id}); err != nil {
				return fmt.Errorf("clear classification work: %w", err)
			}
		}
		return ts.refreshPosition(ctx, userID, t.AccountID, t.AssetID)
	})
}

func (s *TransactionService) fetchOwnedAccount(ctx context.Context, userID, accountID int64) (*model.Account, error) {
	a, err := s.accountRepo.GetByID(ctx, userID, accountID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrAccountNotFound
		}
		return nil, err
	}
	return a, nil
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

func trimPtr(s *string) *string {
	if s == nil {
		return nil
	}
	v := strings.TrimSpace(*s)
	return &v
}
