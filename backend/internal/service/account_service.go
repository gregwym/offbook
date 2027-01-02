package service

import (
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
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// Domain errors. Handlers map these to HTTP status codes.
var (
	ErrAccountNotFound     = inputError("account not found")
	ErrInvalidAccount      = inputError("invalid account")
	ErrInvalidType         = inputError("invalid account_type")
	ErrInvalidCurrency     = inputError("invalid currency")
	ErrInvalidLastFour     = inputError("last_four must be exactly 4 digits")
	ErrInvalidTaxTreatment = inputError("tax_treatment must be taxable, taxed_on_withdrawal or tax_free")
	ErrEmptyName           = inputError("name must not be empty")
	ErrEmptyInstitution    = inputError("institution_slug must not be empty")
	// ErrInvalidFixedAssetLink: a loan can only point at the same owner's
	// fixed_asset account (#1243).
	ErrInvalidFixedAssetLink = inputError("fixed_asset_account_id must be one of your fixed asset accounts")
	ErrOnlyLoanFixedAsset    = inputError("only a loan can point to a fixed asset")
	ErrUnsecuredWithAsset    = inputError("a loan with no asset cannot point to a fixed asset")
)

// CreateAccountInput is the validated, decoded request payload for account
// creation. OpeningBalance, when non-zero, seeds a position in the account's
// primary quote asset.
type CreateAccountInput struct {
	Name            string
	InstitutionSlug string
	AccountType     string
	Currency        string
	OpeningBalance  decimal.Decimal
	LastFour        *string
	IsActive        *bool
	TaxTreatment    *string
	Unsecured       *bool
	// FixedAssetAccountID links a loan to the fixed asset it paid for.
	FixedAssetAccountID *int64
	// BalanceAsOf is the calendar day the opening value is dated. Nil means now.
	BalanceAsOf *time.Time
}

// UpdateAccountInput is a sparse patch. Pointer fields distinguish "not provided"
// from "set to zero value". Balance is intentionally absent — per ADR-0013
// account balance is derived from positions × prices; to change it, write a
// transaction or update the position directly.
type UpdateAccountInput struct {
	Name            *string
	InstitutionSlug *string
	AccountType     *string
	Currency        *string
	LastFour        *string
	IsActive        *bool
	TaxTreatment    *string
	Unsecured       *bool
	// FixedAssetAccountID sets the link; ClearFixedAssetAccountID clears it
	// without changing Unsecured. Omitting both leaves the link alone so an
	// older settings page saving a loan does not clear its asset (#1243).
	FixedAssetAccountID      *int64
	ClearFixedAssetAccountID bool
}

// AccountService owns business rules for accounts.
// All operations are scoped to a user_id derived from the session.
type AccountService struct {
	db             *gorm.DB
	repo           repository.AccountRepository
	assetRepo      repository.AssetRepository
	positionRepo   repository.PositionRepository
	plaidItemRepo  repository.PlaidItemRepository
	valuationSvc   *valuation.Service
	balanceObsRepo repository.BalanceObservationRepository
	reconcileSvc   *ReconciliationService
}

func NewAccountService(
	db *gorm.DB,
	repo repository.AccountRepository,
	assetRepo repository.AssetRepository,
	positionRepo repository.PositionRepository,
) *AccountService {
	return &AccountService{db: db, repo: repo, assetRepo: assetRepo, positionRepo: positionRepo}
}

// WithPlaidItemRepo lets the router inject the optional dependency without
// breaking every caller of NewAccountService. Returns the service so the
// construction stays a one-liner.
func (s *AccountService) WithPlaidItemRepo(p repository.PlaidItemRepository) *AccountService {
	s.plaidItemRepo = p
	return s
}

// WithValuation injects the valuation service that derives each account's
// balance from positions × prices (ADR-0013). Same optional-dependency
// pattern as WithPlaidItemRepo; without it, responses carry a zero balance
// marked incomplete so it can't be mistaken for a real total.
func (s *AccountService) WithValuation(v *valuation.Service) *AccountService {
	s.valuationSvc = v
	return s
}

// WithBalanceObservationRepo injects the reader for the "as of" provenance
// (#369) surfaced on AccountResponse.LastObservedAt/LastObservedSource. Same
// optional-dependency pattern as WithPlaidItemRepo/WithValuation; without it,
// both fields stay nil on every response.
func (s *AccountService) WithBalanceObservationRepo(r repository.BalanceObservationRepository) *AccountService {
	s.balanceObsRepo = r
	return s
}

// WithReconciliation injects the #370 "needs attention" flag computation.
// Same optional-dependency pattern as the other With* methods; without it,
// every response's NeedsAttention stays false.
func (s *AccountService) WithReconciliation(r *ReconciliationService) *AccountService {
	s.reconcileSvc = r
	return s
}

func (s *AccountService) Create(ctx context.Context, userID int64, in CreateAccountInput) (*model.Account, error) {
	if in.Currency == "" {
		in.Currency = "USD"
	}
	currency := strings.ToUpper(strings.TrimSpace(in.Currency))

	a := &model.Account{
		UserID:          userID,
		Name:            strings.TrimSpace(in.Name),
		InstitutionSlug: strings.TrimSpace(in.InstitutionSlug),
		AccountType:     strings.TrimSpace(in.AccountType),
		Currency:        currency,
		LastFour:        in.LastFour,
		IsActive:        true,
	}
	if in.IsActive != nil {
		a.IsActive = *in.IsActive
	}
	if in.TaxTreatment != nil {
		t := strings.TrimSpace(*in.TaxTreatment)
		if t == "" {
			a.TaxTreatment = nil
		} else if !model.ValidTaxTreatment(t) {
			return nil, ErrInvalidTaxTreatment
		} else {
			a.TaxTreatment = &t
		}
	}
	if a.Unsecured = model.UnsecuredLoan(a.AccountType, a.Name, a.InstitutionSlug); in.Unsecured != nil {
		a.Unsecured = *in.Unsecured
	}
	if in.FixedAssetAccountID != nil {
		if in.Unsecured != nil && *in.Unsecured {
			return nil, ErrUnsecuredWithAsset
		}
		if a.AccountType != "loan" {
			return nil, ErrOnlyLoanFixedAsset
		}
		if err := s.validateFixedAssetLink(ctx, userID, *in.FixedAssetAccountID); err != nil {
			return nil, err
		}
		id := *in.FixedAssetAccountID
		a.FixedAssetAccountID = &id
		a.Unsecured = false
	}
	if a.Unsecured {
		a.FixedAssetAccountID = nil
	}
	if err := validate(a); err != nil {
		return nil, err
	}

	// Resolve the fiat asset for the account's currency; create on first
	// encounter so users with exotic currencies aren't blocked.
	asset, err := s.assetRepo.EnsureBySymbolKind(ctx, currency, model.AssetKindFiat, currency)
	if err != nil {
		return nil, fmt.Errorf("resolve currency asset: %w", err)
	}
	a.PrimaryQuoteAssetID = asset.ID

	openingAt := time.Now().UTC()
	if in.BalanceAsOf != nil {
		now := time.Now().UTC()
		today := now.Truncate(24 * time.Hour)
		day := time.Date(in.BalanceAsOf.Year(), in.BalanceAsOf.Month(), in.BalanceAsOf.Day(), 0, 0, 0, 0, time.UTC)
		if day.After(today.AddDate(0, 0, 1)) {
			return nil, ErrBalanceAsOfInFuture
		}
		openingAt = day
	}

	// Create the account row and (when there's an opening balance) seed an
	// initial cash-position in the same DB transaction so a mid-flight
	// failure rolls back both writes.
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		acctRepo := repository.NewAccountRepository(tx)
		if err := acctRepo.Create(ctx, a); err != nil {
			return fmt.Errorf("create account: %w", err)
		}
		if !in.OpeningBalance.IsZero() {
			// The starting balance the user typed is a reported balance
			// (#704): record it as a manual observation and let
			// ReconcilePosition write the opening_balance anchor linked to it
			// (ADR-0017, #370), exactly as a first "Update balance" would. So
			// Reconciliation lists it as the first checkpoint and later
			// updates are explained against it. kind=opening_balance keeps it
			// out of spending/cash-flow/budget analytics while still counting
			// toward net worth.
			txRepo := repository.NewTransactionRepository(tx)
			if _, err := ReconcilePosition(ctx, txRepo, repository.NewBalanceObservationRepository(tx),
				userID, a.ID, asset.ID, in.OpeningBalance, openingAt, "manual"); err != nil {
				return fmt.Errorf("seed opening balance: %w", err)
			}
			posRepo := repository.NewPositionRepository(tx)
			pos := &model.Position{
				UserID:    userID,
				AccountID: a.ID,
				AssetID:   asset.ID,
				Quantity:  in.OpeningBalance,
			}
			if err := posRepo.Upsert(ctx, pos); err != nil {
				return fmt.Errorf("seed opening position: %w", err)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return a, nil
}

func (s *AccountService) Get(ctx context.Context, userID, id int64) (*model.Account, error) {
	a, err := s.repo.GetByID(ctx, userID, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrAccountNotFound
		}
		return nil, err
	}
	if err := s.hydrateCurrency(ctx, a); err != nil {
		return nil, err
	}
	return a, nil
}

// Identity returns who an account belongs to and its full numbers.
func (s *AccountService) Identity(ctx context.Context, userID, id int64) (model.AccountIdentity, error) {
	if _, err := s.Get(ctx, userID, id); err != nil {
		return model.AccountIdentity{}, err
	}
	return repository.AccountIdentity(ctx, s.db, id)
}

// SaveIdentity saves the changed identity details and returns all of them.
func (s *AccountService) SaveIdentity(ctx context.Context, userID, id int64, changes model.AccountIdentityChanges) (model.AccountIdentity, error) {
	if _, err := s.Get(ctx, userID, id); err != nil {
		return model.AccountIdentity{}, err
	}
	if err := repository.SaveAccountIdentity(ctx, s.db, id, changes); err != nil {
		return model.AccountIdentity{}, err
	}
	return repository.AccountIdentity(ctx, s.db, id)
}

func (s *AccountService) List(ctx context.Context, userID int64, f repository.AccountFilter) ([]model.Account, int64, error) {
	accounts, total, err := s.repo.List(ctx, userID, f)
	if err != nil {
		return nil, 0, err
	}
	ptrs := make([]*model.Account, len(accounts))
	for i := range accounts {
		ptrs[i] = &accounts[i]
	}
	if err := s.hydrateCurrency(ctx, ptrs...); err != nil {
		return nil, 0, err
	}
	return accounts, total, nil
}

// hydrateCurrency fills each account's derived Currency from its primary
// quote asset's symbol (#284 — currency is no longer a stored column). One
// asset-table read serves any number of accounts, so List stays O(1) queries.
func (s *AccountService) hydrateCurrency(ctx context.Context, accts ...*model.Account) error {
	if len(accts) == 0 {
		return nil
	}
	assets, err := s.assetRepo.List(ctx)
	if err != nil {
		return fmt.Errorf("load assets for currency: %w", err)
	}
	symbolByID := make(map[int64]string, len(assets))
	for _, a := range assets {
		symbolByID[a.ID] = a.Symbol
	}
	for _, a := range accts {
		a.Currency = symbolByID[a.PrimaryQuoteAssetID]
	}
	return nil
}

func (s *AccountService) Update(ctx context.Context, userID, id int64, in UpdateAccountInput) (*model.Account, error) {
	a, err := s.repo.GetWithHidden(ctx, userID, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrAccountNotFound
		}
		return nil, err
	}
	// Populate the derived Currency from the asset so the "currency changed?"
	// check below and the response reflect the existing value (#284).
	if err := s.hydrateCurrency(ctx, a); err != nil {
		return nil, err
	}

	if in.Name != nil {
		a.Name = strings.TrimSpace(*in.Name)
	}
	if in.InstitutionSlug != nil {
		a.InstitutionSlug = strings.TrimSpace(*in.InstitutionSlug)
	}
	previousType := a.AccountType
	if in.AccountType != nil {
		a.AccountType = strings.TrimSpace(*in.AccountType)
	}
	previousCurrency := a.Currency
	if in.Currency != nil {
		a.Currency = strings.ToUpper(strings.TrimSpace(*in.Currency))
	}
	if in.LastFour != nil {
		// Pointer to empty string means "clear it"; pass null pointer to leave alone.
		if *in.LastFour == "" {
			a.LastFour = nil
		} else {
			lf := *in.LastFour
			a.LastFour = &lf
		}
	}
	shown := in.IsActive != nil && *in.IsActive && !a.IsActive
	if in.IsActive != nil {
		a.IsActive = *in.IsActive
	}
	if in.TaxTreatment != nil {
		t := strings.TrimSpace(*in.TaxTreatment)
		if t == "" {
			a.TaxTreatment = nil
		} else if !model.ValidTaxTreatment(t) {
			return nil, ErrInvalidTaxTreatment
		} else {
			a.TaxTreatment = &t
		}
	}

	explicitLink := in.FixedAssetAccountID != nil
	linkTouched := explicitLink || in.ClearFixedAssetAccountID
	if in.ClearFixedAssetAccountID {
		a.FixedAssetAccountID = nil
	}
	if in.FixedAssetAccountID != nil {
		id := *in.FixedAssetAccountID
		a.FixedAssetAccountID = &id
	}
	if explicitLink && in.Unsecured != nil && *in.Unsecured {
		return nil, ErrUnsecuredWithAsset
	}
	if in.Unsecured != nil {
		a.Unsecured = *in.Unsecured
	}
	if explicitLink {
		a.Unsecured = false
	}
	// An older settings page sends only unsecured and does not know about
	// the asset link. When the link field is left out, an existing link
	// stays and wins over a stale unsecured flag (#1243). Choosing "No
	// asset" sends fixed_asset_account_id: null, which clears the link.
	if !linkTouched && a.FixedAssetAccountID != nil {
		a.Unsecured = false
	}
	if a.Unsecured && a.FixedAssetAccountID != nil {
		return nil, ErrUnsecuredWithAsset
	}
	if a.FixedAssetAccountID != nil {
		if a.AccountType != "loan" {
			return nil, ErrOnlyLoanFixedAsset
		}
		if err := s.validateFixedAssetLink(ctx, userID, *a.FixedAssetAccountID); err != nil {
			return nil, err
		}
	}

	if err := validate(a); err != nil {
		return nil, err
	}
	if a.Currency != previousCurrency {
		asset, err := s.assetRepo.EnsureBySymbolKind(ctx, a.Currency, model.AssetKindFiat, a.Currency)
		if err != nil {
			return nil, fmt.Errorf("resolve currency asset: %w", err)
		}
		a.PrimaryQuoteAssetID = asset.ID
	}
	if previousType == "fixed_asset" && a.AccountType != "fixed_asset" {
		// An asset that is no longer a fixed asset hands its loans back to
		// "asset not added here" in the same transaction, as deletion does.
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := repository.NewAccountRepository(tx).Update(ctx, a); err != nil {
				return err
			}
			return clearFixedAssetLinks(ctx, tx, userID, a.ID)
		})
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return nil, ErrAccountNotFound
			}
			return nil, fmt.Errorf("update account: %w", err)
		}
	} else if err := s.repo.Update(ctx, a); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrAccountNotFound
		}
		return nil, fmt.Errorf("update account: %w", err)
	}
	if shown {
		NotifyClassificationWork() // for what arrived meanwhile
	}
	return a, nil
}

// GetResponse returns the enriched DTO for one account.
func (s *AccountService) GetResponse(ctx context.Context, userID, id int64) (*AccountResponse, error) {
	a, err := s.Get(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	items, err := s.loadPlaidItems(ctx, userID)
	if err != nil {
		return nil, err
	}
	resp := s.buildResponse(a, items)
	if err := s.fillDetailBalance(ctx, userID, &resp); err != nil {
		return nil, err
	}
	if err := s.fillObservations(ctx, userID, []*AccountResponse{&resp}); err != nil {
		return nil, err
	}
	if err := s.fillReconciliation(ctx, userID, []*AccountResponse{&resp}); err != nil {
		return nil, err
	}
	if err := s.fillFixedAssetSummary(ctx, userID, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// HiddenAccount is what the list of hidden accounts says about one: enough to
// tell which it is and to show it again, and no amounts.
type HiddenAccount struct {
	ID              int64   `json:"id"`
	Name            string  `json:"name"`
	InstitutionSlug string  `json:"institution_slug"`
	AccountType     string  `json:"account_type"`
	LastFour        *string `json:"last_four"`
	PlaidItemID     *string `json:"plaid_item_id"`
	IsActive        bool    `json:"is_active"`
	// Syncing: a bank connection still feeds it.
	Syncing bool `json:"syncing"`
}

// ListHidden lists the hidden accounts that match f.
func (s *AccountService) ListHidden(ctx context.Context, userID int64, f repository.AccountFilter) ([]HiddenAccount, int64, error) {
	f.IsActive = new(false)
	accounts, total, err := s.repo.List(ctx, userID, f)
	if err != nil {
		return nil, 0, err
	}
	items, err := s.loadPlaidItems(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	out := make([]HiddenAccount, 0, len(accounts))
	for _, a := range accounts {
		out = append(out, HiddenAccount{
			ID: a.ID, Name: a.Name, InstitutionSlug: a.InstitutionSlug, AccountType: a.AccountType,
			LastFour: a.LastFour, PlaidItemID: a.PlaidItemID, IsActive: a.IsActive,
			Syncing: a.PlaidItemID != nil && items[*a.PlaidItemID] != nil,
		})
	}
	return out, total, nil
}

// ListResponse mirrors List but returns enriched DTOs.
func (s *AccountService) ListResponse(ctx context.Context, userID int64, f repository.AccountFilter) ([]AccountResponse, int64, error) {
	accounts, total, err := s.List(ctx, userID, f)
	if err != nil {
		return nil, 0, err
	}
	items, err := s.loadPlaidItems(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	out := make([]AccountResponse, 0, len(accounts))
	ptrs := make([]*AccountResponse, 0, len(accounts))
	for i := range accounts {
		out = append(out, s.buildResponse(&accounts[i], items))
		ptrs = append(ptrs, &out[len(out)-1])
	}
	if err := s.fillBalances(ctx, userID, ptrs); err != nil {
		return nil, 0, err
	}
	if err := s.fillObservations(ctx, userID, ptrs); err != nil {
		return nil, 0, err
	}
	if err := s.fillReconciliation(ctx, userID, ptrs); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// fillReconciliation sets each response's NeedsAttention (and the #697
// reason fields) from pending differences, computed once
// per request across every account rather than per-account. A nil
// reconcileSvc (no wiring, or a unit test) leaves every response at the zero
// value (false / 0 / nil).
func (s *AccountService) fillReconciliation(ctx context.Context, userID int64, resps []*AccountResponse) error {
	if len(resps) == 0 || s.reconcileSvc == nil {
		return nil
	}
	summaries, err := s.reconcileSvc.AttentionSummaries(ctx, userID)
	if err != nil {
		return fmt.Errorf("list accounts needing attention: %w", err)
	}
	for _, r := range resps {
		r.StatementStatus = statementStatus(r.Account)
		sum, ok := summaries[r.ID]
		if !ok {
			continue
		}
		r.NeedsAttention = true
		r.AttentionCount = sum.Count
		// Name the amount only when it is in the account's own currency
		// (cash quote asset); a holding-quantity adjustment falls back to
		// the fixed sentence rather than a figure in the wrong unit.
		if sum.Count == 1 && r.Account != nil && sum.AssetID == r.PrimaryQuoteAssetID {
			d := sum.Delta.Abs()
			r.AttentionAmount = &d
		}
	}
	return s.fillCardBalances(ctx, userID, resps)
}

func (s *AccountService) fillCardBalances(ctx context.Context, userID int64, resps []*AccountResponse) error {
	cards := map[int64]*AccountResponse{}
	ids := []int64{}
	for _, a := range resps {
		if a.StatementStatus == "" {
			continue
		}
		ids = append(ids, a.ID)
		cards[a.ID] = a
		a.Card = &CardBalance{}
	}
	if len(ids) == 0 || s.db == nil {
		return nil
	}
	var sums []struct {
		ID           int64
		StatementDay string
		Pending      decimal.Decimal
		Known        bool
	}
	err := s.db.WithContext(ctx).Raw(`SELECT a.id,COALESCE(sum(t.amount) FILTER (WHERE t.pending),0) pending,
   COALESCE((SELECT to_char(max(b.as_of) AT TIME ZONE 'UTC','YYYY-MM-DD')
      FROM account_balance_observations b WHERE b.account_id=a.id AND b.user_id=a.user_id AND b.source='statement' AND b.report_kind IS DISTINCT FROM 'opening'),'') AS statement_day,
   (COALESCE(bool_or(t.kind IN ('opening_balance','adjustment')),false) OR EXISTS (
      SELECT FROM account_balance_observations b WHERE b.account_id=a.id AND b.asset_id=a.primary_quote_asset_id AND b.user_id=a.user_id)) AS known
   FROM accounts a LEFT JOIN transactions t ON t.account_id=a.id AND t.user_id=a.user_id
     AND t.asset_id=a.primary_quote_asset_id AND t.deleted_at IS NULL
   WHERE a.user_id=? AND a.id IN ? GROUP BY a.id`, userID, ids).Scan(&sums).Error
	if err != nil {
		return err
	}
	for _, sum := range sums {
		a := cards[sum.ID]
		a.Card.StatementDay = sum.StatementDay
		a.Card.Pending = sum.Pending
		if sum.Known {
			posted := a.Balance.Sub(sum.Pending)
			a.Card.Posted = &posted
		} else {
			a.Unconfirmed = true
			a.BalanceComplete = false
		}
	}
	open, err := repository.NewBalanceObservationRepository(s.db).OpenCardDifferences(ctx, userID, ids)
	if err != nil {
		return err
	}
	for _, d := range open {
		cards[d.AccountID].Card.OpenDifference = &d.Delta
	}
	return nil
}

// fillObservations joins each response's most recent
// account_balance_observations row (#369) — one query for every account in
// the response set, grouped in memory, mirroring fillBalances's shape. A nil
// balanceObsRepo (no Plaid wiring, or a unit test) leaves both fields nil,
// matching the existing "null means no signal" contract LastSyncStatus uses.
func (s *AccountService) fillObservations(ctx context.Context, userID int64, resps []*AccountResponse) error {
	if len(resps) == 0 || s.balanceObsRepo == nil {
		return nil
	}
	observations, err := s.balanceObsRepo.LatestPerAccount(ctx, userID)
	if err != nil {
		return fmt.Errorf("list latest balance observations: %w", err)
	}
	byAccount := make(map[int64]model.AccountBalanceObservation, len(observations))
	for _, o := range observations {
		byAccount[o.AccountID] = o
	}
	for _, r := range resps {
		if o, ok := byAccount[r.ID]; ok {
			asOf := o.AsOf
			source := o.Source
			r.LastObservedAt = &asOf
			r.LastObservedSource = &source
			if r.Account != nil && o.AssetID == r.PrimaryQuoteAssetID {
				q := o.ObservedQuantity
				r.LastObservedBalance = &q
			}
		}
	}
	return nil
}

// fillBalances derives each response's Balance from positions × prices via
// the valuation service (#291). One ListIn query feeds every account;
// each account is valued in its own primary quote asset. A missing
// price drops that position from the sum and flips BalanceComplete to
// false (#282) — never a silent $0 masquerading as the full value.
func (s *AccountService) fillBalances(ctx context.Context, userID int64, resps []*AccountResponse) error {
	if len(resps) == 0 {
		return nil
	}
	if s.valuationSvc == nil {
		// No valuation wiring (unit tests): mark the zero balance incomplete
		// so it reads as "unknown", not "empty account".
		for _, r := range resps {
			r.BalanceComplete = false
			r.UnpricedAssets = []UnpricedAsset{}
		}
		return nil
	}
	positions, err := s.positionRepo.ListIn(ctx, repository.ShownAccounts(userID))
	if err != nil {
		return fmt.Errorf("list positions for balances: %w", err)
	}
	byAccount := make(map[int64][]model.Position)
	assetIDs, quoteIDs := map[int64]bool{}, map[int64]bool{}
	for _, p := range positions {
		byAccount[p.AccountID] = append(byAccount[p.AccountID], p)
		assetIDs[p.AssetID] = true
	}
	for _, r := range resps {
		quoteIDs[r.PrimaryQuoteAssetID] = true
	}
	now := time.Now().UTC()
	valSvc, loaded, err := preloadValuation(ctx, s.db, s.valuationSvc, assetIDs, quoteIDs, now, now)
	if err != nil {
		return fmt.Errorf("value accounts: %w", err)
	}
	assets := make(map[int64]*model.Asset, len(loaded))
	for id := range loaded {
		a := loaded[id]
		assets[id] = &a
	}
	for _, r := range resps {
		val, err := valSvc.ValuePositions(ctx, byAccount[r.ID], now, r.PrimaryQuoteAssetID)
		if err != nil {
			return fmt.Errorf("value account %d: %w", r.ID, err)
		}
		if err := s.setBalance(ctx, r, len(byAccount[r.ID]), val, assets); err != nil {
			return err
		}
	}
	return nil
}

func (s *AccountService) fillDetailBalance(ctx context.Context, userID int64, r *AccountResponse) error {
	if s.valuationSvc == nil {
		r.UnpricedAssets = []UnpricedAsset{}
		return nil
	}
	positions, err := s.positionRepo.ListByAccountID(ctx, userID, r.ID)
	if err != nil {
		return fmt.Errorf("list account %d positions: %w", r.ID, err)
	}
	now := time.Now().UTC()
	assetIDs := map[int64]bool{}
	for _, p := range positions {
		assetIDs[p.AssetID] = true
	}
	valSvc, loaded, err := preloadValuation(ctx, s.db, s.valuationSvc, assetIDs, map[int64]bool{r.PrimaryQuoteAssetID: true}, now, now)
	if err != nil {
		return fmt.Errorf("value account %d: %w", r.ID, err)
	}
	assets := make(map[int64]*model.Asset, len(loaded))
	for id := range loaded {
		a := loaded[id]
		assets[id] = &a
	}
	if !model.IsPortfolioAccountType(r.AccountType) {
		val, err := valSvc.ValuePositions(ctx, positions, now, r.PrimaryQuoteAssetID)
		if err != nil {
			return fmt.Errorf("value account %d: %w", r.ID, err)
		}
		return s.setBalance(ctx, r, len(positions), val, assets)
	}

	val, values, err := valSvc.ValuePositionsWithDetails(ctx, positions, now, r.PrimaryQuoteAssetID)
	if err != nil {
		return fmt.Errorf("value account %d: %w", r.ID, err)
	}
	// Costs are kept in the owner's primary currency (ADR-0013 §4), so an
	// account in another one shows none.
	var primary int64
	if err := s.db.WithContext(ctx).Model(&model.User{}).Where("id = ?", userID).Pluck("primary_currency_asset_id", &primary).Error; err != nil {
		return fmt.Errorf("load primary currency: %w", err)
	}
	var costBatch *PositionCostBatch
	var costed []model.Position
	for _, p := range positions {
		if !p.Quantity.IsZero() {
			costed = append(costed, p)
		}
	}
	if len(costed) > 0 {
		if costBatch, err = NewPositionCostBatch(ctx, s.db, userID, costed, primary); err != nil {
			return err
		}
	}
	var total HoldingsGain
	known := false
	var vestingReasons []string
	details := make([]AccountPosition, 0, len(positions))
	for i, p := range positions {
		if p.Quantity.IsZero() {
			continue
		}
		a, ok := loaded[p.AssetID]
		if !ok {
			t, err := s.assetRepo.GetByID(ctx, p.AssetID)
			if err != nil {
				return fmt.Errorf("load asset %d: %w", p.AssetID, err)
			}
			a, loaded[p.AssetID] = *t, *t
		}
		assets[a.ID] = &a
		detail := AccountPosition{
			Unconfirmed:    p.BalanceUnconfirmed,
			AssetID:        a.ID,
			Symbol:         a.Symbol,
			Kind:           a.Kind,
			AllocationKind: model.AllocationKind(a.Kind, a.Symbol),
			DisplayName:    a.DisplayName,
			Quantity:       p.Quantity,
		}
		if p.VestingTracked {
			detail.VestingState, detail.VestingReason = p.VestingState, p.VestingReason
			if p.VestingState == model.VestingComplete {
				vested, unvested, unknown := p.VestedQuantity, p.UnvestedQuantity, p.UnknownVestingQuantity
				detail.VestedQuantity, detail.UnvestedQuantity, detail.UnknownVestingQuantity = &vested, &unvested, &unknown
			} else {
				if p.VestedQuantity.IsPositive() {
					vested := p.VestedQuantity
					detail.VestedQuantity = &vested
				}
				if p.UnvestedQuantity.IsPositive() {
					unvested := p.UnvestedQuantity
					detail.UnvestedQuantity = &unvested
				}
				if p.UnknownVestingQuantity.IsPositive() {
					unknown := p.UnknownVestingQuantity
					detail.UnknownVestingQuantity = &unknown
				}
			}
			if p.VestingReason != "" && !slices.Contains(vestingReasons, p.VestingReason) {
				vestingReasons = append(vestingReasons, p.VestingReason)
			}
		}
		if priced := values[i]; priced != nil {
			detail.Value, detail.PriceAsOf = &priced.Value, priced.AsOf
			counted := p.CountedQuantity()
			if counted.IsPositive() && priced.AsOf != nil {
				price := priced.Value.DivRound(counted, 8)
				detail.Price = &price
			} else if p.VestingTracked {
				// No unit is counted, so the value needed no price. The awards still show one.
				if market, err := valSvc.Value(ctx, model.Position{AssetID: a.ID, Quantity: decimal.NewFromInt(1)}, now, r.PrimaryQuoteAssetID); err == nil {
					detail.Price, detail.PriceAsOf = &market.Value, market.AsOf
				}
			}
			cost, err := costBatch.Cost(ctx, p)
			if err != nil {
				return err
			}
			if cost != nil && primary == r.PrimaryQuoteAssetID {
				gain := priced.Value.Sub(*cost)
				detail.Cost, detail.Gain = cost, &gain
			}
		}
		switch {
		case detail.AllocationKind == model.AssetKindFiat:
			detail.Cost, detail.Gain = nil, nil
		case ownsNone(p):
		case detail.Gain == nil:
			total.Unknown++
		default:
			total.Cost, total.Gain = total.Cost.Add(*detail.Cost), total.Gain.Add(*detail.Gain)
			known = true
		}
		details = append(details, detail)
	}
	r.Positions = &details
	if known {
		r.HoldingsGain = &total
	}
	if err := s.setBalance(ctx, r, len(positions), val, assets); err != nil {
		return err
	}
	if r.VestingPartial && len(vestingReasons) > 0 {
		r.VestingReason = strings.Join(vestingReasons, "; ")
	}
	return nil
}

func (s *AccountService) setBalance(ctx context.Context, r *AccountResponse, positionCount int, val valuation.SetValuation, assets map[int64]*model.Asset) error {
	r.Balance, r.PricesFrom = val.Value, val.OldestPrice
	r.Unconfirmed = val.HasUnconfirmedBalance
	r.VestingPartial = val.VestingIncomplete
	if !r.VestingPartial {
		r.VestingReason = ""
	}
	// The item status includes bank syncs. Only this account's positions
	// establish that its first portfolio was received, including a confirmed zero.
	r.HoldingsPending = positionCount == 0 && model.IsPortfolioAccountType(r.AccountType) && r.LastSyncStatus != nil
	r.BalanceComplete = val.Complete() && !r.HoldingsPending
	unpriced, err := s.unpricedAssets(ctx, r, val.Unpriced, assets)
	if err != nil {
		return fmt.Errorf("name unpriced assets for account %d: %w", r.ID, err)
	}
	r.UnpricedAssets = unpriced
	return nil
}

// unpricedAssets names the assets that lack a price in the account's currency
// (#530), once each, in first-seen order. cache is shared across the accounts
// of one response so each asset row loads at most once.
func (s *AccountService) unpricedAssets(ctx context.Context, r *AccountResponse, ids []int64, cache map[int64]*model.Asset) ([]UnpricedAsset, error) {
	load := func(id int64) (*model.Asset, error) {
		if a, ok := cache[id]; ok {
			return a, nil
		}
		a, err := s.assetRepo.GetByID(ctx, id)
		cache[id] = a
		return a, err
	}
	out := []UnpricedAsset{}
	for _, id := range ids {
		if slices.ContainsFunc(out, func(u UnpricedAsset) bool { return u.AssetID == id }) {
			continue
		}
		a, err := load(id)
		if err != nil {
			return nil, err
		}
		quote, err := load(r.PrimaryQuoteAssetID)
		if err != nil {
			return nil, err
		}
		out = append(out, UnpricedAsset{AssetID: a.ID, Symbol: a.Symbol, Kind: a.Kind, Quote: quote.Symbol})
	}
	return out, nil
}

// loadPlaidItems indexes the user's PlaidItem rows by plaid_item_id (the
// Plaid-issued string ID stored on accounts.plaid_item_id). Returns nil
// when this instance has no Plaid wiring — caller handles that as "no
// sync status on any account".
func (s *AccountService) loadPlaidItems(ctx context.Context, userID int64) (map[string]*model.PlaidItem, error) {
	if s.plaidItemRepo == nil {
		return nil, nil
	}
	items, err := s.plaidItemRepo.ListByUser(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("load plaid items: %w", err)
	}
	out := make(map[string]*model.PlaidItem, len(items))
	for i := range items {
		out[items[i].PlaidItemID] = &items[i]
	}
	return out, nil
}

func (s *AccountService) buildResponse(a *model.Account, items map[string]*model.PlaidItem) AccountResponse {
	resp := AccountResponse{Account: a}
	if a.PlaidItemID == nil || items == nil {
		return resp
	}
	item, ok := items[*a.PlaidItemID]
	if !ok {
		return resp
	}
	status := item.LastSyncStatus
	resp.LastSyncStatus = &status
	resp.SyncPaused = item.SyncPaused
	resp.ReauthReminderDays = item.ReauthReminderDays
	if item.LastCompleteSyncAt != nil {
		t := *item.LastCompleteSyncAt
		resp.LastCompleteSyncAt = &t
	}
	if item.ConsentExpiresAt != nil {
		t := *item.ConsentExpiresAt
		resp.ConsentExpiresAt = &t
	}
	if item.LastSyncedAt != nil {
		t := *item.LastSyncedAt
		resp.LastSyncedAt = &t
	}
	if notice, holdingsOnly := HoldingsNotice(item, a); holdingsOnly {
		resp.HoldingsNotice = notice
		if notice == "" {
			status = "ok"
		}
	} else {
		resp.LastSyncError = item.LastSyncError
	}
	return resp
}

func (s *AccountService) SoftDelete(ctx context.Context, userID, id int64) error {
	run := func(tx *gorm.DB) error {
		acctRepo := repository.NewAccountRepository(tx)
		a, err := acctRepo.GetWithHidden(ctx, userID, id)
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return ErrAccountNotFound
			}
			return err
		}
		// Deleting an asset returns its loans to "asset not added here"
		// without changing whether they count as secured. Both changes share
		// one receipt so undo restores the link (#1243).
		if a.AccountType == "fixed_asset" {
			if err := clearFixedAssetLinks(ctx, tx, userID, id); err != nil {
				return err
			}
		}
		if err := acctRepo.SoftDelete(ctx, userID, id); err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return ErrAccountNotFound
			}
			return err
		}
		return nil
	}
	if err := s.db.WithContext(ctx).Transaction(run); err != nil {
		if errors.Is(err, ErrAccountNotFound) || errors.Is(err, ErrInvalidAccount) {
			return err
		}
		return fmt.Errorf("soft delete account: %w", err)
	}
	return nil
}

func (s *AccountService) validateFixedAssetLink(ctx context.Context, userID, targetID int64) error {
	t, err := s.repo.GetWithHidden(ctx, userID, targetID)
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

// clearFixedAssetLinks hands every loan, payment and split line that points at
// a fixed asset back to "not added here" in the same transaction (#1243).
func clearFixedAssetLinks(ctx context.Context, tx *gorm.DB, userID, targetID int64) error {
	if err := tx.WithContext(ctx).Model(&model.Account{}).
		Where("user_id = ? AND fixed_asset_account_id = ? AND deleted_at IS NULL", userID, targetID).
		Update("fixed_asset_account_id", nil).Error; err != nil {
		return err
	}
	if err := tx.WithContext(ctx).Model(&model.Transaction{}).
		Where("user_id = ? AND fixed_asset_account_id = ? AND deleted_at IS NULL", userID, targetID).
		Update("fixed_asset_account_id", nil).Error; err != nil {
		return err
	}
	return tx.WithContext(ctx).Model(&model.TransactionSplit{}).
		Where("user_id = ? AND fixed_asset_account_id = ?", userID, targetID).
		Update("fixed_asset_account_id", nil).Error
}

func validate(a *model.Account) error {
	if strings.TrimSpace(a.Name) == "" {
		return ErrEmptyName
	}
	if a.AccountType != "fixed_asset" && strings.TrimSpace(a.InstitutionSlug) == "" {
		return ErrEmptyInstitution
	}
	if !slices.Contains(model.AccountTypes, a.AccountType) {
		return ErrInvalidType
	}
	if len(a.Currency) != 3 {
		return ErrInvalidCurrency
	}
	for _, r := range a.Currency {
		if r < 'A' || r > 'Z' {
			return ErrInvalidCurrency
		}
	}
	if a.LastFour != nil {
		v := *a.LastFour
		if len(v) != 4 {
			return ErrInvalidLastFour
		}
		for _, r := range v {
			if r < '0' || r > '9' {
				return ErrInvalidLastFour
			}
		}
	}
	return nil
}
