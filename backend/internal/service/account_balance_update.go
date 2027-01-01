package service

import (
	"context"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

var (
	// ErrBalanceAsOfInFuture rejects a balance dated after today.
	ErrBalanceAsOfInFuture = inputError("as_of must not be in the future")
	// ErrBalanceNeedsHoldings: an investment account is worth its holdings at
	// today's prices, so one number has no place in its ledger.
	ErrBalanceNeedsHoldings = inputError("an investment account's balance comes from its holdings")
)

// UpdateBalanceInput is a balance the owner reports. Balance
// is signed the same way the account's balance is shown (liabilities
// negative). AsOf is a calendar date; nil or today means now.
type UpdateBalanceInput struct {
	Balance decimal.Decimal
	AsOf    *time.Time
}

// RecordedBalanceTxn is the ledger row a balance update wrote, if any.
type RecordedBalanceTxn struct {
	ID     int64           `json:"id"`
	Kind   string          `json:"kind"`
	Amount decimal.Decimal `json:"amount"`
}

// UpdateBalanceResult carries the refreshed account and what the update
// recorded. Only the first report can record an opening.
type UpdateBalanceResult struct {
	Account  *AccountResponse    `json:"account"`
	Recorded *RecordedBalanceTxn `json:"recorded"`
}

// UpdateBalance records a balance the owner reports, on a manual or a linked
// account, and refreshes the ledger position without adjusting to later
// reports. Bank sync keeps recording its own reports beside it.
func (s *AccountService) UpdateBalance(ctx context.Context, userID, accountID int64, in UpdateBalanceInput) (*UpdateBalanceResult, error) {
	a, err := s.Get(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	if model.IsPortfolioAccountType(a.AccountType) {
		return nil, ErrBalanceNeedsHoldings
	}
	// A balance "as of today" is observed now, so it reads "just now" rather
	// than as of midnight; an earlier date is pinned to that calendar day.
	now := time.Now().UTC()
	today := now.Truncate(24 * time.Hour)
	asOf := now
	if in.AsOf != nil {
		day := time.Date(in.AsOf.Year(), in.AsOf.Month(), in.AsOf.Day(), 0, 0, 0, 0, time.UTC)
		// One day of slack: the user's local "today" can be ahead of UTC.
		if day.After(today.AddDate(0, 0, 1)) {
			return nil, ErrBalanceAsOfInFuture
		}
		if day.Before(today) {
			asOf = day
		}
	}

	var recorded *RecordedBalanceTxn
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		txRepo := repository.NewTransactionRepository(tx)
		var rec *model.Transaction
		var err error
		if a.AccountType == "fixed_asset" {
			rec, err = updateFixedAssetValue(ctx, tx, txRepo, userID, a, in.Balance, asOf)
		} else {
			rec, err = ReconcilePosition(ctx, txRepo, repository.NewBalanceObservationRepository(tx),
				userID, a.ID, a.PrimaryQuoteAssetID, in.Balance, asOf, "manual")
		}
		if err != nil {
			return err
		}
		if rec != nil {
			recorded = &RecordedBalanceTxn{ID: rec.ID, Kind: rec.Kind, Amount: rec.Amount}
		}
		return RefreshBalance(ctx, tx, userID, a.ID, a.PrimaryQuoteAssetID)
	}); err != nil {
		return nil, fmt.Errorf("update balance: %w", err)
	}

	resp, err := s.GetResponse(ctx, userID, a.ID)
	if err != nil {
		return nil, err
	}
	return &UpdateBalanceResult{Account: resp, Recorded: recorded}, nil
}

// updateFixedAssetValue records a reported value and moves the account's
// value to it at once (#1243). The adjustment is dated on the report's day,
// so the net-worth curve shows the new value from that day on; non-zero
// adjustments never touch flows because opening and adjustment rows are not
// flow entries.
func updateFixedAssetValue(ctx context.Context, tx *gorm.DB, txRepo repository.TransactionRepository, userID int64, a *model.Account, reported decimal.Decimal, asOf time.Time) (*model.Transaction, error) {
	obs := &model.AccountBalanceObservation{
		UserID:           userID,
		AccountID:        a.ID,
		AssetID:          a.PrimaryQuoteAssetID,
		ObservedQuantity: reported,
		AsOf:             asOf,
		Source:           "manual",
	}
	if err := repository.NewBalanceObservationRepository(tx).Insert(ctx, obs); err != nil {
		return nil, fmt.Errorf("reconcile: record observation: %w", err)
	}
	day := func(t time.Time) time.Time {
		u := t.UTC()
		return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	}
	var rows []model.Transaction
	if err := tx.WithContext(ctx).
		Where("user_id = ? AND account_id = ? AND asset_id = ? AND deleted_at IS NULL", userID, a.ID, a.PrimaryQuoteAssetID).
		Order("transaction_date ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	type anchor struct {
		row    *model.Transaction
		oldCum decimal.Decimal
		day    time.Time
	}
	asOfDay := day(asOf)
	anchors := make([]anchor, 0, len(rows))
	before, oldAtD, cumulative := decimal.Zero, decimal.Zero, decimal.Zero
	var sameDay *model.Transaction
	for i := range rows {
		r := &rows[i]
		d := day(r.TransactionDate)
		cumulative = cumulative.Add(r.Amount)
		if d.Before(asOfDay) {
			before = cumulative
		}
		if !d.After(asOfDay) {
			oldAtD = cumulative
		}
		if d.Equal(asOfDay) {
			sameDay = r
		}
		anchors = append(anchors, anchor{row: r, oldCum: cumulative, day: d})
	}
	if reported.Equal(oldAtD) {
		return nil, nil
	}
	delta := reported.Sub(before)
	var rec *model.Transaction
	if sameDay != nil {
		if !sameDay.Amount.Equal(delta) {
			if err := tx.WithContext(ctx).Model(&model.Transaction{}).Where("id = ? AND user_id = ?", sameDay.ID, userID).
				Update("amount", delta).Error; err != nil {
				return nil, fmt.Errorf("reconcile: value update: %w", err)
			}
			sameDay.Amount = delta
		}
		rec = sameDay
	} else {
		kind, desc := model.KindAdjustment, "Value update"
		if len(rows) == 0 {
			kind, desc = model.KindOpeningBalance, "Opening balance"
		}
		rec = &model.Transaction{
			UserID:                userID,
			AccountID:             a.ID,
			AssetID:               a.PrimaryQuoteAssetID,
			Kind:                  kind,
			Amount:                delta,
			Description:           &desc,
			TransactionDate:       asOf,
			Source:                "system",
			CausedByObservationID: &obs.ID,
		}
		if err := txRepo.Create(ctx, rec); err != nil {
			return nil, fmt.Errorf("reconcile: value update: %w", err)
		}
	}
	// A value reported for a day before later reports only changes the curve
	// between the two: each later report still says what the value was on its
	// own day, so its step from the day before is recomputed.
	newCum := reported
	for _, an := range anchors {
		if !an.day.After(asOfDay) {
			continue
		}
		want := an.oldCum.Sub(newCum)
		if !an.row.Amount.Equal(want) {
			if err := tx.WithContext(ctx).Model(&model.Transaction{}).Where("id = ? AND user_id = ?", an.row.ID, userID).
				Update("amount", want).Error; err != nil {
				return nil, fmt.Errorf("reconcile: value update: %w", err)
			}
		}
		newCum = an.oldCum
	}
	return rec, nil
}
