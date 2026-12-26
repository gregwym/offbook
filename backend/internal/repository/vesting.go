package repository

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

// VestingKey identifies one asset's vesting evidence in one account.
type VestingKey struct {
	AccountID int64
	AssetID   int64
}

// VestingTimeline is the append-only vesting evidence of the accounts a
// report may read, with the accounts known to be stock plans.
type VestingTimeline struct {
	Records   map[VestingKey][]model.HoldingVestingEvidence
	StockPlan map[int64]bool
}

// VestingSplit is how the reported total quantities split for valuation. For
// ordinary holdings Tracked is false and State is empty.
type VestingSplit struct {
	CountedQuantity  decimal.Decimal
	UnvestedQuantity decimal.Decimal
	UnknownQuantity  decimal.Decimal
	VestedValue      *decimal.Decimal
	State            string
	Reason           string
	Tracked          bool
	EvidenceAsOf     *time.Time
}

// Incomplete reports whether some units have unknown vesting.
func (s VestingSplit) Incomplete() bool {
	return s.Tracked && (s.State == model.VestingPartial || s.State == model.VestingUnknown || s.UnknownQuantity.IsPositive())
}

// OrdinaryVesting returns the split of a holding without vesting evidence.
func OrdinaryVesting(total decimal.Decimal) VestingSplit {
	return VestingSplit{CountedQuantity: total}
}

// ApplyVesting splits a reported total quantity at an instant using evidence
// learned at or before that instant. It never backfills a past day from later
// evidence and never derives vesting from prices, totals or row order.
func ApplyVesting(total decimal.Decimal, stockPlan bool, records []model.HoldingVestingEvidence, at time.Time) VestingSplit {
	ordinary := !stockPlan && len(records) == 0
	if ordinary {
		return OrdinaryVesting(total)
	}
	var latest *model.HoldingVestingEvidence
	for i := range records {
		r := &records[i]
		if r.AsOf.After(at) {
			continue
		}
		if latest == nil || r.AsOf.After(latest.AsOf) || (r.AsOf.Equal(latest.AsOf) && r.ID > latest.ID) {
			latest = r
		}
	}
	if latest == nil {
		if total.IsZero() {
			return VestingSplit{Tracked: true, State: model.VestingComplete}
		}
		if stockPlan {
			return unknownSplit(total, "No vesting report yet")
		}
		return OrdinaryVesting(total)
	}
	asOf := latest.AsOf
	if total.IsZero() {
		return VestingSplit{Tracked: true, State: model.VestingComplete, EvidenceAsOf: &asOf}
	}
	if latest.State == model.VestingComplete && latest.Quantity != nil && latest.Quantity.Equal(total) && latest.VestedQuantity != nil {
		vested := *latest.VestedQuantity
		if vested.IsNegative() || vested.GreaterThan(total) {
			return unknownSplit(total, "Reported vested quantity is outside the holding quantity")
		}
		return VestingSplit{
			CountedQuantity: vested, UnvestedQuantity: total.Sub(vested), State: model.VestingComplete,
			Reason: latest.Reason, Tracked: true, EvidenceAsOf: &asOf, VestedValue: latest.VestedValue,
		}
	}
	// A partial or unknown report can still contribute the part it states for
	// this exact quantity. Missing states stay unknown, never zero or full.
	if latest.Quantity != nil && latest.Quantity.Equal(total) && (latest.VestedQuantity != nil || latest.UnvestedQuantity != nil) {
		vested := decimal.Zero
		if latest.VestedQuantity != nil {
			vested = *latest.VestedQuantity
		}
		unvested := decimal.Zero
		if latest.UnvestedQuantity != nil {
			unvested = *latest.UnvestedQuantity
		}
		if vested.IsNegative() || unvested.IsNegative() || vested.Add(unvested).GreaterThan(total) {
			return unknownSplit(total, "Reported vesting quantities are outside the holding quantity")
		}
		unknown := total.Sub(vested).Sub(unvested)
		state := model.VestingPartial
		if vested.IsZero() && unvested.IsZero() {
			state = model.VestingUnknown
		} else if unknown.IsZero() && latest.State == model.VestingPartial {
			state = model.VestingPartial
		}
		return VestingSplit{
			CountedQuantity: vested, UnvestedQuantity: unvested, UnknownQuantity: unknown,
			State: state, Reason: latest.Reason, Tracked: true, EvidenceAsOf: &asOf, VestedValue: latest.VestedValue,
		}
	}
	// Missing or changed in this report: keep only a previous complete report
	// for this same total as a known vested part, and mark the rest unknown.
	for i := len(records) - 1; i >= 0; i-- {
		r := &records[i]
		if r.AsOf.After(latest.AsOf) || r.State != model.VestingComplete || r.Quantity == nil || !r.Quantity.Equal(total) || r.VestedQuantity == nil {
			continue
		}
		vested := *r.VestedQuantity
		if vested.IsNegative() || vested.GreaterThan(total) {
			continue
		}
		reason := latest.Reason
		if reason == "" {
			reason = "Vesting details are unknown for this report"
		}
		state := model.VestingPartial
		if vested.IsZero() {
			state = model.VestingUnknown
		}
		prev := r.AsOf
		return VestingSplit{
			CountedQuantity: vested, UnknownQuantity: total.Sub(vested), State: state,
			Reason: reason, Tracked: true, EvidenceAsOf: &prev,
		}
	}
	reason := latest.Reason
	if reason == "" {
		if latest.Quantity != nil && !latest.Quantity.Equal(total) {
			reason = "Quantity changed since the last vesting report"
		} else {
			reason = "Vesting details are unknown for this report"
		}
	}
	return unknownSplit(total, reason)
}

func unknownSplit(total decimal.Decimal, reason string) VestingSplit {
	return VestingSplit{
		CountedQuantity: decimal.Zero, UnknownQuantity: total, State: model.VestingUnknown,
		Reason: reason, Tracked: true,
	}
}

// LoadVestingTimeline reads the vesting evidence of the accounts in the set.
func LoadVestingTimeline(ctx context.Context, db *gorm.DB, accounts AccountSet) (VestingTimeline, error) {
	out := VestingTimeline{Records: map[VestingKey][]model.HoldingVestingEvidence{}, StockPlan: map[int64]bool{}}
	if db == nil {
		return out, nil
	}
	var evidence []model.HoldingVestingEvidence
	condition, value := accounts.where("user_id", "account_id")
	if err := db.WithContext(ctx).Where(condition, value).Order("account_id, asset_id, as_of, id").Find(&evidence).Error; err != nil {
		return out, err
	}
	for _, row := range evidence {
		key := VestingKey{AccountID: row.AccountID, AssetID: row.AssetID}
		out.Records[key] = append(out.Records[key], row)
		if row.StockPlan {
			out.StockPlan[row.AccountID] = true
		}
	}
	var accountsRows []model.HoldingVestingAccount
	if err := db.WithContext(ctx).Where(condition, value).Find(&accountsRows).Error; err != nil {
		return out, err
	}
	for _, row := range accountsRows {
		if row.StockPlan {
			out.StockPlan[row.AccountID] = true
		}
	}
	return out, nil
}

// RecordHoldingVestingEvidence appends or updates the evidence learned at its
// timestamp. Repeating the same sync with the same values stores nothing new.
func RecordHoldingVestingEvidence(ctx context.Context, tx *gorm.DB, e *model.HoldingVestingEvidence) error {
	var rows []model.HoldingVestingEvidence
	if err := tx.WithContext(ctx).Where("account_id = ? AND asset_id = ? AND source = ?", e.AccountID, e.AssetID, e.Source).
		Order("as_of DESC, id DESC").Limit(1).Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) > 0 {
		latest := rows[0]
		if latest.AsOf.Equal(e.AsOf) {
			e.ID = latest.ID
		} else if sameEvidence(latest, *e) {
			return nil
		}
	}
	return tx.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "account_id"}, {Name: "asset_id"}, {Name: "source"}, {Name: "as_of"}},
		DoUpdates: clause.AssignmentColumns([]string{"quantity", "vested_quantity", "unvested_quantity", "unknown_quantity", "vested_value", "currency", "state", "reason", "stock_plan"}),
	}).Create(e).Error
}

func sameEvidence(a, b model.HoldingVestingEvidence) bool {
	return a.State == b.State && a.Reason == b.Reason && a.Currency == b.Currency && a.StockPlan == b.StockPlan &&
		equalDecimalPtr(a.Quantity, b.Quantity) && equalDecimalPtr(a.VestedQuantity, b.VestedQuantity) &&
		equalDecimalPtr(a.UnvestedQuantity, b.UnvestedQuantity) && equalDecimalPtr(a.UnknownQuantity, b.UnknownQuantity) &&
		equalDecimalPtr(a.VestedValue, b.VestedValue)
}

func equalDecimalPtr(a, b *decimal.Decimal) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

// MarkStockPlanAccount remembers an account's stock plan identity.
func MarkStockPlanAccount(ctx context.Context, tx *gorm.DB, userID, accountID int64, source string) error {
	row := model.HoldingVestingAccount{AccountID: accountID, UserID: userID, StockPlan: true, Source: source, UpdatedAt: time.Now().UTC()}
	return tx.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "account_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"user_id", "stock_plan", "source", "updated_at"}),
	}).Create(&row).Error
}
