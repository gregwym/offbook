package plaid

import (
	"context"
	"errors"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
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
	PlaidAccountID, Currency                string
	AsOf                                    time.Time
	Closed                                  bool
}

func priorHoldings(ctx context.Context, tx *gorm.DB, item *model.PlaidItem) ([]priorHolding, error) {
	var previous []priorHolding
	err := tx.WithContext(ctx).Raw(`SELECT a.id AS account_id, a.plaid_account_id, a.primary_quote_asset_id,
		q.symbol AS currency, last.asset_id, last.as_of, last.observed_quantity = 0 AS closed
		FROM accounts a JOIN assets q ON q.id = a.primary_quote_asset_id
		JOIN LATERAL (
			SELECT DISTINCT ON (asset_id) asset_id, as_of, source, observed_quantity
			FROM account_balance_observations
			WHERE user_id = a.user_id AND account_id = a.id
			ORDER BY asset_id, as_of DESC, id DESC
		) last ON last.source = 'plaid'
		JOIN assets s ON s.id = last.asset_id AND s.kind NOT IN ('fiat', 'other')
		WHERE a.user_id = ? AND a.plaid_item_id = ? AND a.is_active AND a.deleted_at IS NULL
		  AND a.account_type IN ('investment','crypto')`, item.UserID, item.PlaidItemID).Scan(&previous).Error
	return previous, err
}

// Without a prior report, only an actual sale can support the historical
// first opening. A transfer by itself cannot establish a closed position.
func reconcileAbsentInvestmentPosition(ctx context.Context, tx *gorm.DB, userID int64, key observedPositionKey, asOf time.Time) error {
	var activity model.Transaction
	err := tx.WithContext(ctx).Select("id").
		Where("user_id = ? AND account_id = ? AND asset_id = ? AND source = 'plaid' AND plaid_transaction_id IS NOT NULL",
			userID, key.accountID, key.assetID).
		Where("kind = ? AND amount < 0 AND NOT pending", model.KindTradeLeg).
		Take(&activity).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	obsRepo := repository.NewBalanceObservationRepository(tx)
	observations, err := obsRepo.ListByAccountAsset(ctx, userID, key.accountID, key.assetID)
	if err != nil {
		return err
	}
	if len(observations) != 0 {
		return nil
	}
	txRepo := repository.NewTransactionRepository(tx)
	_, err = service.ReconcilePosition(ctx, txRepo, obsRepo, userID, key.accountID, key.assetID, decimal.Zero, asOf, "plaid")
	if err != nil {
		return err
	}
	return refreshInvestmentPosition(ctx, tx, txRepo, userID, key)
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
