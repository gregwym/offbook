package service

import (
	"context"
	"fmt"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// PositionCost is the cost shown for a current holding. A stored cost whose
// units are the ledger's (the bank reported it, or no recompute was needed)
// wins; otherwise the ledger's own answer is used. Every surface — Investments,
// the account page, MCP positions and the after-tax view — calls this.
func PositionCost(
	ctx context.Context,
	entries repository.TransactionRepository,
	prices repository.PriceRepository,
	userID, accountID, assetID, primaryAssetID int64,
	stored *decimal.Decimal,
	unitsDiffer bool,
) (*decimal.Decimal, error) {
	if stored != nil && !unitsDiffer {
		return stored, nil
	}
	return tradedCost(ctx, entries, prices, userID, accountID, assetID, primaryAssetID)
}

// RefreshCost recomputes the ledger's cost for one (account, asset) pair and
// saves it on the position. A bank-reported cost that covers the same units is
// kept; when the ledger cannot tell the cost, a saved ledger cost is cleared so
// stale numbers do not survive an edit such as recategorizing an inflow.
func RefreshCost(ctx context.Context, tx *gorm.DB, userID, accountID, assetID int64) (*model.Position, error) {
	user, err := repository.NewUserRepository(tx).GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("refresh cost: load user: %w", err)
	}
	result, err := valuation.Recompute(ctx, repository.NewTransactionRepository(tx), repository.NewPriceRepository(tx), userID, accountID, assetID, user.PrimaryCurrencyAssetID)
	if err != nil {
		return nil, fmt.Errorf("refresh cost: recompute: %w", err)
	}
	bank, err := repository.ReportedCost(ctx, tx, accountID, assetID, result.Quantity)
	if err != nil {
		return nil, fmt.Errorf("refresh cost: reported cost: %w", err)
	}
	position := &model.Position{UserID: userID, AccountID: accountID, AssetID: assetID, Quantity: result.Quantity}
	switch {
	case bank != nil:
		position.CostBasis = bank
	case result.HasCostBasis:
		cb := result.CostBasis
		position.CostBasis = &cb
	}
	if err := repository.NewPositionRepository(tx).Upsert(ctx, position); err != nil {
		return nil, fmt.Errorf("refresh cost: save position: %w", err)
	}
	if position.CostBasis == nil {
		if err := tx.WithContext(ctx).Model(&model.Position{}).
			Where("user_id = ? AND account_id = ? AND asset_id = ? AND deleted_at IS NULL", userID, accountID, assetID).
			Update("cost_basis", nil).Error; err != nil {
			return nil, fmt.Errorf("refresh cost: clear cost: %w", err)
		}
	}
	return position, nil
}
