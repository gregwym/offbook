package plaid

import (
	"context"
	"encoding/json"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service"
)

type observedPositionKey struct{ accountID, assetID int64 }

type ledgerPreviewChange struct {
	before *model.Transaction
	after  *model.Transaction
}

// An absent security with a prior report needs no inferred trade or opening.
// Compare against reports, not just live positions: a sale may already have
// brought the ledger to zero. The same check runs without transaction access.
type priorHolding struct {
	AccountID, AssetID, PrimaryQuoteAssetID int64
	PlaidAccountID, Currency, Symbol        string
	AsOf                                    time.Time
	Closed, CheckAbsence                    bool
}

func priorHoldings(ctx context.Context, tx *gorm.DB, item *model.PlaidItem) ([]priorHolding, error) {
	var previous []priorHolding
	err := tx.WithContext(ctx).Raw(`SELECT a.id AS account_id, a.plaid_account_id, a.primary_quote_asset_id,
		q.symbol AS currency, s.symbol, last.asset_id, last.as_of, last.observed_quantity = 0 AS closed,
		s.kind NOT IN ('fiat', 'other') AS check_absence
		FROM accounts a JOIN assets q ON q.id = a.primary_quote_asset_id
		JOIN LATERAL (
			SELECT DISTINCT ON (asset_id) asset_id, as_of, source, observed_quantity
			FROM account_balance_observations
			WHERE user_id = a.user_id AND account_id = a.id
			ORDER BY asset_id, as_of DESC, id DESC
		) last ON last.source = 'plaid'
		JOIN assets s ON s.id = last.asset_id
		WHERE a.user_id = ? AND a.plaid_item_id = ? AND a.is_active AND a.deleted_at IS NULL
		  AND a.account_type IN ('investment','crypto')`, item.UserID, item.PlaidItemID).Scan(&previous).Error
	return previous, err
}

// A negative trade can also open a short. Only documented ordinary sales
// support inferring an opening from an omitted holding.
func reconcileAbsentInvestmentPosition(ctx context.Context, tx *gorm.DB, userID int64, key observedPositionKey, asOf time.Time) error {
	txRepo := repository.NewTransactionRepository(tx)
	quantity, err := txRepo.FoldQuantityThrough(ctx, userID, key.accountID, key.assetID, asOf)
	if err != nil || quantity.IsPositive() {
		return err
	}
	if quantity.IsZero() {
		// A stale position may outlive a fully booked purchase and sale.
		return refreshInvestmentPosition(ctx, tx, txRepo, userID, key)
	}
	var sales []struct {
		SourceID int64
		Amount   decimal.Decimal
	}
	err = tx.WithContext(ctx).Model(&model.Transaction{}).
		Select("s.id AS source_id, transactions.amount").
		Joins(`LEFT JOIN plaid_source_rows s ON s.transaction_id = transactions.id
			AND s.user_id = transactions.user_id AND s.account_id = transactions.account_id
			AND s.product = 'investment' AND s.outcome = 'booked'
			AND transactions.kind = ? AND transactions.source = 'plaid' AND transactions.plaid_transaction_id IS NOT NULL`, model.KindTradeLeg).
		Where("transactions.user_id = ? AND transactions.account_id = ? AND transactions.asset_id = ?", userID, key.accountID, key.assetID).
		Where("transactions.amount < 0 AND NOT transactions.pending AND transactions.transaction_date <= ?::date", asOf.UTC().Format(time.DateOnly)).
		Find(&sales).Error
	if err != nil || len(sales) == 0 {
		return err
	}
	sources := plaidsource.New(tx)
	for _, sale := range sales {
		if sale.SourceID == 0 {
			return nil
		}
		original, err := sources.Find(ctx, userID, key.accountID, sale.SourceID)
		if err != nil {
			return err
		}
		var trade struct {
			Type, Subtype string
			Quantity      decimal.Decimal
		}
		if json.Unmarshal([]byte(original.Payload), &trade) != nil || trade.Type != "sell" || trade.Subtype != "sell" || !trade.Quantity.Equal(sale.Amount) {
			return nil
		}
	}
	obsRepo := repository.NewBalanceObservationRepository(tx)
	_, err = service.ReconcilePosition(ctx, txRepo, obsRepo, userID, key.accountID, key.assetID, decimal.Zero, asOf, "plaid")
	if err != nil {
		return err
	}
	return refreshInvestmentPosition(ctx, tx, txRepo, userID, key)
}

// completePortfolios requires a matching zero total and no available cash
// or margin when there are no holdings. Materialize the ledger fold only
// for a new portfolio. The total is not a cash report or an opening.
func projectEmptyPortfolio(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, id, currency string) error {
	var account model.Account
	err := tx.WithContext(ctx).Raw(`
		SELECT a.id, a.primary_quote_asset_id
		FROM accounts a JOIN assets q ON q.id = a.primary_quote_asset_id
		WHERE a.user_id = ? AND a.plaid_item_id = ? AND a.plaid_account_id = ?
		  AND a.deleted_at IS NULL AND a.is_active AND a.account_type IN ('investment','crypto')
		  AND q.kind = 'fiat' AND q.symbol = ?
		  AND NOT EXISTS (SELECT 1 FROM positions p WHERE p.account_id = a.id AND p.deleted_at IS NULL)
		  AND NOT EXISTS (SELECT 1 FROM transactions t WHERE t.account_id = a.id AND t.deleted_at IS NULL)
	`, item.UserID, item.PlaidItemID, id, currency).Scan(&account).Error
	if err != nil || account.ID == 0 {
		return err
	}
	key := observedPositionKey{account.ID, account.PrimaryQuoteAssetID}
	return refreshInvestmentPosition(ctx, tx, repository.NewTransactionRepository(tx), item.UserID, key)
}

func refreshInvestmentPosition(ctx context.Context, tx *gorm.DB, txRepo repository.TransactionRepository, userID int64, key observedPositionKey) error {
	quantity, err := txRepo.FoldQuantity(ctx, userID, key.accountID, key.assetID)
	if err != nil {
		return err
	}
	existing, err := findLivePosition(ctx, tx, userID, key.accountID, key.assetID)
	if err != nil {
		return err
	}
	position := model.Position{UserID: userID, AccountID: key.accountID, AssetID: key.assetID, Quantity: quantity}
	if existing != nil && !quantity.IsZero() {
		position.CostBasis = existing.CostBasis
	}
	return repository.NewPositionRepository(tx).Upsert(ctx, &position)
}
