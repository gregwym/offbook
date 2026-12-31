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

// PositionCost is the cost shown for a current holding. For a tracked vesting
// holding the cost belongs to the units the owner holds, the vested ones:
// partial or unknown vesting cannot say how many those are, so the cost is
// unknown, and the bank's saved report or merged cost wins only when it covers
// exactly those owned units. Otherwise the ledger is walked now from the
// transactions and the prices on hand, and counts only when it holds those same
// units. A holding without vesting information keeps the reported total and the
// same cost as before. The cost cached on positions is never trusted, so a
// price that arrives later or an edit that changes the history shows up without
// a write to the position. Every surface — Investments, the account page, MCP
// positions and the after-tax view — calls this.
func PositionCost(
	ctx context.Context,
	db *gorm.DB,
	entries repository.TransactionRepository,
	prices repository.PriceRepository,
	held model.Position,
	primaryAssetID int64,
) (*decimal.Decimal, error) {
	return positionCost(ctx, held, primaryAssetID, dbCostSource{ctx: ctx, db: db, entries: entries, prices: prices})
}

// PositionCostBatch answers PositionCost for a set of positions with the
// ledger entries, closing prices and bank-reported costs read once for the
// whole request (#1297).
type PositionCostBatch struct {
	src            *batchCostSource
	primaryAssetID int64
}

// NewPositionCostBatch prepares the cost of positions held by userID in one
// primary currency.
func NewPositionCostBatch(ctx context.Context, db *gorm.DB, userID int64, positions []model.Position, primaryAssetID int64) (*PositionCostBatch, error) {
	targets := make(map[holdingKey]int64, len(positions))
	for _, p := range positions {
		targets[holdingKey{p.AccountID, p.AssetID}] = primaryAssetID
	}
	src, err := prepareBatchCostTargets(ctx, db, map[int64]bool{userID: true}, targets)
	if err != nil {
		return nil, err
	}
	return &PositionCostBatch{src: src, primaryAssetID: primaryAssetID}, nil
}

// Cost returns the cost of one holding prepared with NewPositionCostBatch.
func (b *PositionCostBatch) Cost(ctx context.Context, held model.Position) (*decimal.Decimal, error) {
	return positionCost(ctx, held, b.primaryAssetID, b.src)
}

// costSource is where PositionCost reads the ledger walk and the bank's saved
// cost from. The single-holding path reads the database; a report batch reads
// what it already loaded for every holding of the request (#1294).
type costSource interface {
	recompute(ctx context.Context, userID, accountID, assetID, primaryAssetID int64) (valuation.RecomputeResult, error)
	reportedCost(ctx context.Context, accountID, assetID int64, ledgerQty decimal.Decimal) (*decimal.Decimal, error)
}

type dbCostSource struct {
	ctx     context.Context
	db      *gorm.DB
	entries repository.TransactionRepository
	prices  repository.PriceRepository
}

func (s dbCostSource) recompute(ctx context.Context, userID, accountID, assetID, primaryAssetID int64) (valuation.RecomputeResult, error) {
	return valuation.Recompute(ctx, s.entries, s.prices, userID, accountID, assetID, primaryAssetID)
}

func (s dbCostSource) reportedCost(ctx context.Context, accountID, assetID int64, ledgerQty decimal.Decimal) (*decimal.Decimal, error) {
	return repository.ReportedCost(ctx, s.db, accountID, assetID, ledgerQty)
}

// positionCost is the one cost rule: what the bank reported when it covers
// the ledger's units, else the ledger walk, once it holds those same units.
func positionCost(ctx context.Context, held model.Position, primaryAssetID int64, src costSource) (*decimal.Decimal, error) {
	owned := held.CountedQuantity()
	if held.VestingTracked {
		if held.VestingState != model.VestingComplete || held.UnknownVestingQuantity.IsPositive() || !owned.IsPositive() {
			return nil, nil
		}
		if held.Mapped && held.CostBasis != nil && held.Quantity.Equal(owned) {
			return held.CostBasis, nil
		}
	} else if held.Mapped && held.CostBasis != nil {
		return held.CostBasis, nil
	}
	result, err := src.recompute(ctx, held.UserID, held.AccountID, held.AssetID, primaryAssetID)
	if err != nil {
		return nil, fmt.Errorf("cost of asset %d: %w", held.AssetID, err)
	}
	if held.VestingTracked {
		if !result.Quantity.Equal(owned) {
			return nil, nil
		}
	} else if held.Mapped {
		// The history of a merged holding may sit under another code.
		if !result.Quantity.Equal(held.Quantity) {
			return nil, nil
		}
	}
	if !held.Mapped {
		bank, err := src.reportedCost(ctx, held.AccountID, held.AssetID, result.Quantity)
		if err != nil {
			return nil, fmt.Errorf("cost of asset %d: reported cost: %w", held.AssetID, err)
		}
		if bank != nil {
			return bank, nil
		}
	}
	if !result.HasCostBasis {
		return nil, nil
	}
	return &result.CostBasis, nil
}

// ownsNone reports a holding known to be entirely unvested. Nothing in it is
// owned yet, so it has no cost and leaves none unknown in a total.
func ownsNone(held model.Position) bool {
	return held.VestingTracked && held.VestingState == model.VestingComplete &&
		held.UnknownVestingQuantity.IsZero() && held.CountedQuantity().IsZero()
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
