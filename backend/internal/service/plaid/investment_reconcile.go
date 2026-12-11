package plaid

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

type observedPositionKey struct{ accountID, assetID int64 }

type balanceMovement struct {
	date   time.Time
	amount decimal.Decimal
}

// A late movement replaces part of the balance Plaid already accounted for.
// Absorb its delta at the first Plaid observation on or after the movement.
// The first opening can move back to the earliest imported activity, so
// balances between that activity and the first sync include the opening.
func rebasePlaidBalance(ctx context.Context, tx *gorm.DB, userID int64, key observedPositionKey, movements []balanceMovement) error {
	txRepo := repository.NewTransactionRepository(tx)
	obsRepo := repository.NewBalanceObservationRepository(tx)
	observations, err := obsRepo.ListByAccountAsset(ctx, userID, key.accountID, key.assetID)
	if err != nil {
		return err
	}
	slices.Reverse(observations)

	type checkpoint struct {
		date        time.Time
		observation int64
		offset      decimal.Decimal
		earliest    time.Time
	}
	var checkpoints []checkpoint
	byObservation := make(map[int64]int)
	for _, observation := range observations {
		if observation.Source != "plaid" || observation.ImportJobID != nil {
			continue
		}
		day := observation.AsOf.UTC().Truncate(24 * time.Hour)
		byObservation[observation.ID] = len(checkpoints)
		checkpoints = append(checkpoints, checkpoint{date: day, observation: observation.ID})
	}

	for _, movement := range movements {
		day := movement.date.UTC().Truncate(24 * time.Hour)
		// Activity is dated by day, so use the first observation on that day
		// or later. Keep later observations on the same day independent.
		index, _ := slices.BinarySearchFunc(checkpoints, day, func(o checkpoint, d time.Time) int {
			return o.date.Compare(d)
		})
		if index == len(checkpoints) {
			continue
		}
		current := &checkpoints[index]
		current.offset = current.offset.Sub(movement.amount)
		if current.earliest.IsZero() || day.Before(current.earliest) {
			current.earliest = day
		}
	}

	var anchors []model.Transaction
	if len(checkpoints) != 0 {
		err := tx.WithContext(ctx).
			Where("user_id = ? AND account_id = ? AND asset_id = ? AND source = 'system' AND kind IN ? AND import_job_id IS NULL",
				userID, key.accountID, key.assetID, []string{model.KindOpeningBalance, model.KindAdjustment}).
			Order("transaction_date, id").Find(&anchors).Error
		if err != nil {
			return err
		}
	}

	var opening *model.Transaction
	adjustments := make(map[int]model.Transaction)
	for i := range anchors {
		row := &anchors[i]
		if row.CausedByObservationID == nil {
			continue
		}
		index, ok := byObservation[*row.CausedByObservationID]
		if !ok {
			continue
		}
		if row.Kind == model.KindOpeningBalance && index == 0 {
			opening = row
		}
		if row.Kind == model.KindAdjustment && row.AcknowledgedAt == nil && row.TransactionDate.Equal(checkpoints[index].date) {
			adjustments[index] = *row
		}
	}
	for i, day := range checkpoints {
		if day.earliest.IsZero() {
			continue
		}

		// Earlier manual or imported observations are a boundary for moving
		// the Plaid opening. Their own reconciliation rows are left intact.
		canOpen := i == 0 && day.observation == observations[0].ID
		if canOpen && opening != nil && (day.earliest.Before(day.date) || opening.TransactionDate.Equal(day.date)) {
			start := opening.TransactionDate
			if day.earliest.Before(start) {
				start = day.earliest
			}
			if err := tx.WithContext(ctx).Model(opening).Updates(map[string]any{
				"amount": opening.Amount.Add(day.offset), "transaction_date": start,
			}).Error; err != nil {
				return err
			}
			continue
		}
		if day.offset.IsZero() {
			continue
		}
		if adjustment, ok := adjustments[i]; ok {
			amount := adjustment.Amount.Add(day.offset)
			if amount.IsZero() {
				if err := tx.WithContext(ctx).Delete(&adjustment).Error; err != nil {
					return err
				}
			} else if err := tx.WithContext(ctx).Model(&adjustment).Update("amount", amount).Error; err != nil {
				return err
			}
			continue
		}

		kind, description, date := model.KindAdjustment, "Reconciliation adjustment", day.date
		if canOpen && len(anchors) == 0 {
			hasAnchor, err := txRepo.HasReconcilingTxn(ctx, userID, key.accountID, key.assetID)
			if err != nil {
				return err
			}
			if !hasAnchor {
				kind, description, date = model.KindOpeningBalance, "Opening balance", day.earliest
			}
		}
		if err := txRepo.Create(ctx, &model.Transaction{
			UserID: userID, AccountID: key.accountID, AssetID: key.assetID,
			Kind: kind, Amount: day.offset, TransactionDate: date, Source: "system",
			Description: &description, CausedByObservationID: &day.observation,
		}); err != nil {
			return err
		}
	}

	return nil
}

// A complete snapshot can arrive after the sale or withdrawal was imported.
// Check the persisted position and its Plaid entries even on an empty replay.
func reconcileAbsentInvestmentPosition(ctx context.Context, tx *gorm.DB, userID int64, key observedPositionKey, asOf time.Time) error {
	var earliest model.Transaction
	err := tx.WithContext(ctx).Select("transaction_date").
		Where("user_id = ? AND account_id = ? AND asset_id = ? AND source = 'plaid' AND plaid_transaction_id IS NOT NULL",
			userID, key.accountID, key.assetID).
		Order("transaction_date").Take(&earliest).Error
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
	anchor, err := service.ReconcilePosition(ctx, txRepo, obsRepo, userID, key.accountID, key.assetID, decimal.Zero, asOf, "plaid")
	if err != nil {
		return err
	}
	if len(observations) == 0 && anchor != nil && anchor.Kind == model.KindOpeningBalance && earliest.TransactionDate.Before(anchor.TransactionDate) {
		if err := tx.WithContext(ctx).Model(anchor).Update("transaction_date", earliest.TransactionDate).Error; err != nil {
			return err
		}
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
