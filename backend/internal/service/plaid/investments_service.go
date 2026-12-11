package plaid

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// HoldingsReconcileResult summarizes a /investments/holdings/get
// reconciliation. PositionsAdjusted counts (account, asset) pairs
// where Plaid's snapshot quantity disagreed with our derived position
// — we wrote the Plaid number (per ADR-0013 §3) without inserting any
// synthetic transactions.
type HoldingsReconcileResult struct {
	Holdings          int `json:"holdings"`
	PositionsAdjusted int `json:"positions_adjusted"`
	PricesObserved    int `json:"prices_observed"`
	complete          map[string]completePortfolio
	assetBySecurity   map[investmentSecurityKey]int64
	deferred          *holdingsImport
}

type completePortfolio struct {
	asOf            time.Time
	currency        string
	held            map[int64]bool
	hasCashOrMargin bool
}

// SyncHoldings pulls /investments/holdings/get and reconciles each
// (account × security) snapshot row against our derived positions:
//   - quantity differs → adjust the position row (Plaid wins).
//   - cost_basis present and ours is null → adopt Plaid's value.
//   - institution_price → write a price observation tagged source='plaid'.
//
// Per ADR-0013 §3, snapshot disagreements DO NOT spawn synthetic
// transactions. The function emits a log warning on every adjustment
// so an operator review can spot drift.
func (s *Service) SyncHoldings(ctx context.Context, userID int64, plaidItemID string) (HoldingsReconcileResult, error) {
	result, err := s.syncHoldings(ctx, userID, plaidItemID, nil, true)
	if err == nil && result.deferred != nil {
		return HoldingsReconcileResult{}, errRelinkLoading
	}
	return result, err
}

func (s *Service) syncHoldings(ctx context.Context, userID int64, plaidItemID string, portfoliosNeedingHoldings []string, recordStatus bool) (result HoldingsReconcileResult, retErr error) {
	ctx = logging.WithPrivateLogs(ctx)
	if !s.Configured() || s.acctRepo == nil || s.assetRepo == nil || s.positionRepo == nil || s.db == nil {
		return HoldingsReconcileResult{}, ErrNotConfigured
	}
	item, err := s.itemRepo.GetByPlaidItemID(ctx, userID, plaidItemID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return HoldingsReconcileResult{}, ErrItemNotFound
		}
		return HoldingsReconcileResult{}, fmt.Errorf("plaid: lookup item: %w", err)
	}
	statusCtx := context.WithoutCancel(ctx)
	if recordStatus {
		if err := s.itemRepo.UpdateSyncStatus(statusCtx, userID, item.ID, "syncing", nil); err != nil {
			return HoldingsReconcileResult{}, fmt.Errorf("plaid: mark holdings syncing: %w", err)
		}
	}
	defer func() {
		// A login requirement takes priority even if another product failed.
		if retErr != nil && (recordStatus || isReauthRequired(retErr) || item.LastSyncStatus == "ok_with_errors") {
			s.recordSyncFailure(statusCtx, item, retErr)
		}
	}()
	tokenBytes, err := s.box.Decrypt(item.AccessTokenEnc)
	if err != nil {
		return HoldingsReconcileResult{}, fmt.Errorf("plaid: decrypt access_token: %w", err)
	}
	defer zeroBytes(tokenBytes)

	snapshot, err := s.client.FetchHoldings(ctx, string(tokenBytes))
	if err != nil {
		return HoldingsReconcileResult{}, err
	}

	plan := holdingsImport{snapshot, portfoliosNeedingHoldings, time.Now().UTC(), recordStatus}
	var reconcileErr error
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockPlaidLedger(ctx, tx, userID); err != nil {
			return err
		}
		itemRepo := repository.NewPlaidItemRepository(tx)
		if _, err := itemRepo.GetByID(ctx, userID, item.ID); err != nil {
			return err
		}
		state, err := loadItemHistory(tx, userID, item.ID)
		if err != nil {
			return err
		}
		if state.awaitingHistory(true) {
			// Keep this snapshot in memory until the investment history
			// check can reconcile holdings and trades in one transaction.
			result.deferred = &plan
			if recordStatus {
				message := errRelinkLoading.Error()
				if item.LastSyncError != nil && strings.Contains(*item.LastSyncError, ErrRelinkReview.Error()) {
					message = *item.LastSyncError
				}
				return itemRepo.UpdateSyncStatus(ctx, userID, item.ID, "error", &message)
			}
			return nil
		}
		result, reconcileErr = plan.apply(ctx, tx, item, state)
		if errors.Is(reconcileErr, errInvestmentAssetConflict) {
			return nil
		}
		return reconcileErr
	})
	if err != nil {
		return HoldingsReconcileResult{}, err
	}
	return result, reconcileErr
}

type holdingsImport struct {
	snapshot     HoldingsResult
	required     []string
	asOf         time.Time
	recordStatus bool
}

func (h holdingsImport) apply(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, state itemHistory) (HoldingsReconcileResult, error) {
	snapshot, userID, plaidItemID, asOf := h.snapshot, item.UserID, item.PlaidItemID, h.asOf
	// The holdings response is newer than account discovery. An explicitly
	// zero total can confirm an empty snapshot; an omitted account cannot.
	missing := make(map[string]bool)
	for _, id := range h.required {
		missing[id] = true
	}
	for id, balance := range snapshot.PortfolioBalances {
		if balance.confirmedEmpty() {
			delete(missing, id)
		} else {
			missing[id] = true
		}
	}

	securities := make(map[string]PlaidSecurity, len(snapshot.Securities))
	for _, sec := range snapshot.Securities {
		if SecuritySymbol(sec) != "" {
			securities[sec.PlaidSecurityID] = sec
		}
	}

	holdingSecurities := make(map[string]string)
	for _, h := range snapshot.Holdings {
		if security, known := securities[h.PlaidSecurityID]; known && !h.Quantity.IsZero() {
			delete(missing, h.PlaidAccountID)
			symbol := SecuritySymbol(security)
			if id, seen := holdingSecurities[symbol]; !seen {
				holdingSecurities[symbol] = h.PlaidSecurityID
			} else if id != h.PlaidSecurityID {
				holdingSecurities[symbol] = ""
			}
		}
	}
	result := HoldingsReconcileResult{Holdings: len(snapshot.Holdings)}
	accountIDCache := map[string]accountRef{}
	assetBySecurity := make(map[investmentSecurityKey]int64, len(snapshot.Holdings))
	var assetConflict bool

	for id := range missing {
		if !state.accounts[id].Retired {
			return result, errors.New("investment holdings missing for a reported balance; retry sync in Linked Institutions")
		}
	}
	acctRepo := repository.NewAccountRepository(tx)
	posRepo := repository.NewPositionRepository(tx)
	priceRepo := repository.NewPriceRepository(tx)
	txRepo := repository.NewTransactionRepository(tx)
	obsRepo := repository.NewBalanceObservationRepository(tx)
	assets := repository.NewAssetRepository(tx)

	for _, h := range snapshot.Holdings {
		if state.accounts[h.PlaidAccountID].Retired {
			continue
		}
		ref, err := resolveAccount(ctx, acctRepo, userID, plaidItemID, h.PlaidAccountID, accountIDCache)
		if err != nil {
			// No local account — caller should have run sync-accounts.
			return result, fmt.Errorf("plaid: holdings: %w", err)
		}
		security, ok := securities[h.PlaidSecurityID]
		if !ok {
			continue
		}
		assetID, err := resolveInvestmentAsset(ctx, tx, assets, userID, ref, security)
		if err == nil && !h.Quantity.IsZero() && SecurityKind(security.Type, security.IsCashEquivalent) == model.AssetKindCrypto {
			err = repairLegacyCryptoHolding(ctx, tx, assets, userID, ref.ID, assetID,
				holdingSecurities[SecuritySymbol(security)] == h.PlaidSecurityID)
		}
		if errors.Is(err, errInvestmentAssetConflict) {
			assetConflict = true
			assetBySecurity[investmentSecurityKey{h.PlaidAccountID, h.PlaidSecurityID}] = 0
			continue
		}
		if err != nil {
			return result, err
		}
		assetBySecurity[investmentSecurityKey{h.PlaidAccountID, h.PlaidSecurityID}] = assetID

		// Reconcile the holding quantity into the ledger (ADR-0017):
		// Plaid's snapshot is the reported truth, and ReconcilePosition
		// writes an opening_balance anchor (first encounter / no trade
		// legs) or a typed adjustment (drift from trade-derived fold) for
		// the delta — never a synthetic *trade*. After it returns the fold
		// equals h.Quantity, so the position upsert below keeps
		// positions.quantity == Σ transactions.amount for this asset.
		existing, err := findLivePosition(ctx, tx, userID, ref.ID, assetID)
		if err != nil {
			return result, err
		}
		rec, err := service.ReconcilePosition(ctx, txRepo, obsRepo,
			userID, ref.ID, assetID, h.Quantity, asOf, "plaid")
		if err != nil {
			return result, fmt.Errorf("plaid: reconcile holding (acct=%d asset=%d): %w", ref.ID, assetID, err)
		}
		if rec != nil {
			result.PositionsAdjusted++
		}
		pos := &model.Position{
			UserID:    userID,
			AccountID: ref.ID,
			AssetID:   assetID,
			Quantity:  h.Quantity,
		}
		if !h.CostBasis.IsZero() {
			cb := h.CostBasis
			pos.CostBasis = &cb
		} else if existing != nil && existing.CostBasis != nil {
			cb := *existing.CostBasis
			pos.CostBasis = &cb
		}
		if err := posRepo.Upsert(ctx, pos); err != nil {
			return result, fmt.Errorf("upsert position: %w", err)
		}

		// Persist a Plaid-fed price observation when present. Use
		// the holding's currency (security's IsoCurrencyCode) as
		// the quote asset; resolves via the account's fiat asset
		// when matching.
		if !h.InstitutionPrice.IsZero() {
			currency := security.IsoCurrencyCode
			if currency == "" {
				currency = "USD"
			}
			quoteAsset, err := assets.EnsureBySymbolKind(ctx, currency, model.AssetKindFiat, currency)
			if err != nil {
				return result, fmt.Errorf("plaid: ensure quote asset %s: %w", currency, err)
			}
			if err := priceRepo.Insert(ctx, &model.Price{
				AssetID:      assetID,
				QuoteAssetID: quoteAsset.ID,
				AsOf:         time.Now().UTC(),
				Price:        h.InstitutionPrice,
				Source:       "plaid",
			}); err != nil {
				return result, fmt.Errorf("insert price: %w", err)
			}
			result.PricesObserved++
		}
	}
	if item.InvestmentTransactionsEnabled {
		result.complete = completePortfolios(snapshot, assetBySecurity, h.asOf)
		result.assetBySecurity = assetBySecurity
	}
	if assetConflict {
		return result, errInvestmentAssetConflict
	}
	if h.recordStatus {
		return result, repository.NewPlaidItemRepository(tx).MarkHoldingsSynced(ctx, userID, item.ID, h.asOf)
	}
	return result, nil
}

// A missing holding can establish zero only when the reported holdings
// account for the portfolio total in the same currency.
func completePortfolios(snapshot HoldingsResult, assets map[investmentSecurityKey]int64, asOf time.Time) map[string]completePortfolio {
	complete := make(map[string]completePortfolio)
	values := make(map[string]decimal.Decimal)
	for id, balance := range snapshot.PortfolioBalances {
		if balance.currency != "" && balance.Current.Valid && (!balance.Current.Decimal.IsZero() || balance.confirmedEmpty()) {
			complete[id] = completePortfolio{
				asOf: asOf, currency: balance.currency, held: make(map[int64]bool), hasCashOrMargin: balance.hasCashOrMargin,
			}
		}
	}
	for _, holding := range snapshot.Holdings {
		id := holding.PlaidAccountID
		portfolio, ok := complete[id]
		if !ok {
			continue
		}
		asset := assets[investmentSecurityKey{id, holding.PlaidSecurityID}]
		if asset == 0 || holding.IsoCurrencyCode != portfolio.currency ||
			holding.Quantity.IsZero() != holding.InstitutionValue.IsZero() {
			delete(complete, id)
			continue
		}
		portfolio.held[asset] = true
		values[id] = values[id].Add(holding.InstitutionValue)
	}
	for id := range complete {
		if !values[id].Equal(snapshot.PortfolioBalances[id].Current.Decimal) {
			delete(complete, id)
		}
	}
	return complete
}

// findLivePosition returns the position row for (user, account, asset)
// or nil when none exists. Used by reconciliation to detect first-
// encounter holdings (no existing row → no drift to log).
func findLivePosition(ctx context.Context, tx *gorm.DB, userID, accountID, assetID int64) (*model.Position, error) {
	var p model.Position
	err := tx.WithContext(ctx).
		Where("user_id = ? AND account_id = ? AND asset_id = ?", userID, accountID, assetID).
		First(&p).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &p, nil
}
