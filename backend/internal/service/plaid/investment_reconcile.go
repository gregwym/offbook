package plaid

import (
	"context"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// A late movement replaces part of the balance Plaid already accounted for.
// Absorb its delta at the first Plaid observation on or after the movement.
// The first opening can move back to the earliest imported activity, so
// balances between that activity and the first sync include the opening.
func rebaseInvestmentPosition(ctx context.Context, tx *gorm.DB, userID int64, key investmentPositionKey, movements []investmentChange, absentAt time.Time) error {
	txRepo := repository.NewTransactionRepository(tx)
	obsRepo := repository.NewBalanceObservationRepository(tx)
	observations, err := obsRepo.ListByAccountAsset(ctx, userID, key.accountID, key.assetID)
	if err != nil {
		return err
	}
	if len(observations) != 0 && observations[0].AsOf.After(absentAt) {
		absentAt = time.Time{}
	}
	if len(observations) == 0 && !absentAt.IsZero() {
		zero := model.AccountBalanceObservation{
			UserID: userID, AccountID: key.accountID, AssetID: key.assetID,
			ObservedQuantity: decimal.Zero, AsOf: absentAt, Source: "plaid",
		}
		if err := obsRepo.Insert(ctx, &zero); err != nil {
			return err
		}
		observations = append(observations, zero)
		absentAt = time.Time{}
	}
	slices.Reverse(observations)

	type observedDay struct {
		date        time.Time
		observation int64
		offset      decimal.Decimal
		earliest    time.Time
	}
	var days []observedDay
	plaidDay := make(map[int64]int)
	for _, observation := range observations {
		if observation.Source != "plaid" || observation.ImportJobID != nil {
			continue
		}
		day := observation.AsOf.UTC().Truncate(24 * time.Hour)
		if len(days) == 0 || !day.Equal(days[len(days)-1].date) {
			days = append(days, observedDay{date: day, observation: observation.ID})
		}
		plaidDay[observation.ID] = len(days) - 1
	}

	for _, movement := range movements {
		day := movement.date.UTC().Truncate(24 * time.Hour)
		index, _ := slices.BinarySearchFunc(days, day, func(o observedDay, d time.Time) int {
			return o.date.Compare(d)
		})
		if index == len(days) {
			continue
		}
		current := &days[index]
		current.offset = current.offset.Sub(movement.amount)
		if current.earliest.IsZero() || day.Before(current.earliest) {
			current.earliest = day
		}
	}

	var anchors []model.Transaction
	if len(days) != 0 {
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
		index, ok := plaidDay[*row.CausedByObservationID]
		if !ok {
			continue
		}
		if row.Kind == model.KindOpeningBalance && index == 0 {
			opening = row
		}
		if row.Kind == model.KindAdjustment && row.AcknowledgedAt == nil && row.TransactionDate.Equal(days[index].date) {
			adjustments[index] = *row
		}
	}
	for i, day := range days {
		if day.earliest.IsZero() {
			continue
		}

		// Earlier manual or imported observations are a boundary for moving
		// the Plaid opening. Their own reconciliation rows are left intact.
		canOpen := i == 0 && days[0].observation == observations[0].ID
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

	if !absentAt.IsZero() {
		if _, err := service.ReconcilePosition(ctx, txRepo, obsRepo, userID, key.accountID, key.assetID, decimal.Zero, absentAt, "plaid"); err != nil {
			return err
		}
	}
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
