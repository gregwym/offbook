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

type ledgerPreviewChange struct {
	before *model.Transaction
	after  *model.Transaction
}

func rebasePlaidBalance(ctx context.Context, tx *gorm.DB, userID int64, key observedPositionKey, movements []balanceMovement, investment bool) error {
	observations, err := repository.NewBalanceObservationRepository(tx).ListByAccountAsset(ctx, userID, key.accountID, key.assetID)
	if err != nil || len(observations) == 0 {
		return err
	}
	var anchors []model.Transaction
	err = tx.WithContext(ctx).
		Where("user_id = ? AND account_id = ? AND asset_id = ? AND kind IN ?",
			userID, key.accountID, key.assetID, []string{model.KindOpeningBalance, model.KindAdjustment}).
		Order("transaction_date, id").Find(&anchors).Error
	if err != nil {
		return err
	}
	txRepo := repository.NewTransactionRepository(tx)
	for _, change := range planPlaidRebase(userID, key, movements, investment, observations, anchors) {
		switch {
		case change.before == nil:
			err = txRepo.Create(ctx, change.after)
		case change.after == nil:
			err = tx.WithContext(ctx).Delete(change.before).Error
		default:
			err = tx.WithContext(ctx).Model(change.before).Update("amount", change.after.Amount).Error
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// A late movement replaces part of the balance Plaid already accounted for.
// Absorb its delta at the first Plaid observation on or after the movement.
func planPlaidRebase(userID int64, key observedPositionKey, movements []balanceMovement, investment bool,
	observations []model.AccountBalanceObservation, anchors []model.Transaction,
) []ledgerPreviewChange {
	observations = slices.Clone(observations)
	slices.Reverse(observations)

	type checkpoint struct {
		date        time.Time
		observation int64
		offset      decimal.Decimal
		earliest    time.Time
	}
	var checkpoints []checkpoint
	byObservation := make(map[int64]int)
	snapshotCounts := make(map[time.Time]int)
	if investment {
		for _, observation := range observations {
			if observation.Source == "plaid" && observation.ImportJobID == nil {
				snapshotCounts[observation.AsOf.UTC()]++
			}
		}
	}
	for _, observation := range observations {
		// Older versions recorded one observation per component. None of
		// those same-snapshot rows establishes the total on its own.
		if observation.Source != "plaid" || observation.ImportJobID != nil || snapshotCounts[observation.AsOf.UTC()] > 1 {
			continue
		}
		day := observation.AsOf.UTC().Truncate(24 * time.Hour)
		byObservation[observation.ID] = len(checkpoints)
		checkpoints = append(checkpoints, checkpoint{date: day, observation: observation.ID})
	}
	if len(checkpoints) == 0 {
		return nil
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

	var plan []ledgerPreviewChange
	var opening *model.Transaction
	canCreateOpening := investment || len(anchors) == 0
	adjustments := make(map[int]model.Transaction)
	for i := range anchors {
		row := &anchors[i]
		if row.Kind == model.KindOpeningBalance {
			canCreateOpening = false
		}
		if row.Source != "system" || row.ImportJobID != nil || row.CausedByObservationID == nil {
			if !row.TransactionDate.After(checkpoints[0].date) {
				canCreateOpening = false
			}
			continue
		}
		index, ok := byObservation[*row.CausedByObservationID]
		if !ok {
			if !row.TransactionDate.After(checkpoints[0].date) {
				canCreateOpening = false
			}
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
		if canOpen && opening != nil && (investment || day.earliest.Before(day.date) || opening.TransactionDate.Equal(day.date)) {
			adjusted := *opening
			adjusted.Amount = opening.Amount.Add(day.offset)
			plan = append(plan, ledgerPreviewChange{before: opening, after: &adjusted})
			continue
		}
		if day.offset.IsZero() {
			continue
		}
		if adjustment, ok := adjustments[i]; ok {
			amount := adjustment.Amount.Add(day.offset)
			change := ledgerPreviewChange{before: &adjustment}
			if !amount.IsZero() {
				adjusted := adjustment
				adjusted.Amount = amount
				change.after = &adjusted
			}
			plan = append(plan, change)
			continue
		}

		kind, description := model.KindAdjustment, "Reconciliation adjustment"
		if canOpen && canCreateOpening {
			kind, description = model.KindOpeningBalance, "Opening balance"
		}
		plan = append(plan, ledgerPreviewChange{after: &model.Transaction{
			UserID: userID, AccountID: key.accountID, AssetID: key.assetID,
			Kind: kind, Amount: day.offset, TransactionDate: day.date, Source: "system",
			Description: &description, CausedByObservationID: &day.observation,
		}})
	}

	return plan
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
	_, err = service.ReconcilePlaidInvestmentPosition(ctx, txRepo, obsRepo, userID, key.accountID, key.assetID, decimal.Zero, asOf)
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
