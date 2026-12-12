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

// A complete snapshot can arrive after the sale or withdrawal was imported.
// Check the persisted position and its Plaid entries even on an empty replay.
func reconcileAbsentInvestmentPosition(ctx context.Context, tx *gorm.DB, userID int64, key observedPositionKey, asOf time.Time) error {
	var activity model.Transaction
	err := tx.WithContext(ctx).Select("id").
		Where("user_id = ? AND account_id = ? AND asset_id = ? AND source = 'plaid' AND plaid_transaction_id IS NOT NULL",
			userID, key.accountID, key.assetID).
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
	if len(observations) != 0 && observations[0].AsOf.After(asOf) {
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
