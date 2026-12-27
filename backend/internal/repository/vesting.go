package repository

import (
	"context"
	"fmt"
	"slices"
	"strings"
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
	// sources lists the current reports that map to a target asset, each with
	// its own evidence.
	sources map[VestingKey][]vestingSource
	// entries are the openings and adjustments that a report wrote.
	entries map[VestingKey][]entryFromReport
}

// vestingSource is a reported quantity with the evidence that covers it.
type vestingSource struct {
	quantity decimal.Decimal
	asOf     time.Time
	records  []model.HoldingVestingEvidence
}

// VestingSplit is how the reported total quantities split for valuation. For
// ordinary holdings Tracked is false and State is empty.
type VestingSplit struct {
	CountedQuantity  decimal.Decimal
	UnvestedQuantity decimal.Decimal
	UnknownQuantity  decimal.Decimal
	State            string
	Reason           string
	Tracked          bool
	// assumed marks a split without evidence for this very total: nothing was
	// reported yet, only for another number of units, or without what is vested.
	assumed bool
	// mismatch says that the newest statement has another total.
	mismatch string
}

// Incomplete reports whether some units have unknown vesting.
func (s VestingSplit) Incomplete() bool {
	return s.Tracked && (s.State == model.VestingPartial || s.State == model.VestingUnknown || s.UnknownQuantity.IsPositive())
}

// OrdinaryVesting returns the split of a holding without vesting evidence.
func OrdinaryVesting(total decimal.Decimal) VestingSplit {
	return VestingSplit{CountedQuantity: total}
}

func latestStatementRecord(records []model.HoldingVestingEvidence, at time.Time) *model.HoldingVestingEvidence {
	var latest *model.HoldingVestingEvidence
	for i := range records {
		r := &records[i]
		if r.Source != model.VestingSourceStatement || r.AsOf.After(at) {
			continue
		}
		if latest == nil || r.AsOf.After(latest.AsOf) || (r.AsOf.Equal(latest.AsOf) && r.ID > latest.ID) {
			latest = r
		}
	}
	return latest
}

func latestCompletePlaidAfter(records []model.HoldingVestingEvidence, at time.Time, after time.Time) bool {
	for i := range records {
		r := &records[i]
		if r.Source == model.VestingSourceStatement || r.AsOf.After(at) {
			continue
		}
		if r.State == model.VestingComplete && r.AsOf.After(after) {
			return true
		}
	}
	return false
}

// latestCompletePlaid is the newest complete bank report learned at or before
// an instant. Reports that omit the fields are not newer evidence.
func latestCompletePlaid(records []model.HoldingVestingEvidence, at time.Time) *model.HoldingVestingEvidence {
	var latest *model.HoldingVestingEvidence
	for i := range records {
		r := &records[i]
		if r.Source == model.VestingSourceStatement || r.AsOf.After(at) || r.State != model.VestingComplete {
			continue
		}
		if latest == nil || r.AsOf.After(latest.AsOf) || (r.AsOf.Equal(latest.AsOf) && r.ID > latest.ID) {
			latest = r
		}
	}
	return latest
}

func completePlaidSplit(total decimal.Decimal, r *model.HoldingVestingEvidence) (VestingSplit, bool) {
	if r == nil || r.Quantity == nil || !r.Quantity.Equal(total) || r.VestedQuantity == nil {
		return VestingSplit{}, false
	}
	vested := *r.VestedQuantity
	if vested.IsNegative() || vested.GreaterThan(total) {
		return VestingSplit{}, false
	}
	unvested := total.Sub(vested)
	if r.UnvestedQuantity != nil {
		unvested = *r.UnvestedQuantity
		if unvested.IsNegative() || !vested.Add(unvested).Equal(total) {
			return VestingSplit{}, false
		}
	}
	zero := decimal.Zero
	return VestingSplit{
		CountedQuantity: vested, UnvestedQuantity: unvested, UnknownQuantity: zero,
		State: model.VestingComplete, Reason: r.Reason, Tracked: true,
	}, true
}

func withoutStatementRecords(records []model.HoldingVestingEvidence) []model.HoldingVestingEvidence {
	out := make([]model.HoldingVestingEvidence, 0, len(records))
	for _, r := range records {
		if r.Source != model.VestingSourceStatement {
			out = append(out, r)
		}
	}
	return out
}

func applyStatementVesting(total decimal.Decimal, stmt model.HoldingVestingEvidence) (VestingSplit, bool) {
	if stmt.VestedQuantity == nil || stmt.UnvestedQuantity == nil {
		return VestingSplit{}, false
	}
	vested, unvested := *stmt.VestedQuantity, *stmt.UnvestedQuantity
	if vested.IsNegative() || unvested.IsNegative() {
		return VestingSplit{}, false
	}
	zero := decimal.Zero
	if total.Equal(vested.Add(unvested)) {
		return VestingSplit{
			CountedQuantity: vested, UnvestedQuantity: unvested, UnknownQuantity: zero,
			State: model.VestingComplete, Reason: stmt.Reason, Tracked: true,
		}, true
	}
	if total.Equal(vested) {
		// The account total already equals what the statement says is owned;
		// the statement's unvested units stay listed separately without being
		// subtracted from the total again.
		return VestingSplit{
			CountedQuantity: total, UnvestedQuantity: unvested, UnknownQuantity: zero,
			State: model.VestingComplete, Reason: stmt.Reason, Tracked: true,
		}, true
	}
	return VestingSplit{}, false
}

func statementMismatchReason(stmt model.HoldingVestingEvidence, total decimal.Decimal) string {
	vested, unvested := "unreported", "unreported"
	if stmt.VestedQuantity != nil {
		vested = stmt.VestedQuantity.String()
	}
	if stmt.UnvestedQuantity != nil {
		unvested = stmt.UnvestedQuantity.String()
	}
	return fmt.Sprintf("Statement dated %s reports %s vested and %s unvested units for %s units held",
		stmt.AsOf.UTC().Format(time.DateOnly), vested, unvested, total.String())
}

func joinVestingReasons(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	return a + "; " + b
}

// ApplyVesting splits a reported total quantity at an instant using evidence
// learned at or before that instant. It never derives vesting from prices,
// totals or row order. Units of the ledger go through VestingTimeline.Split.
func ApplyVesting(total decimal.Decimal, stockPlan bool, records []model.HoldingVestingEvidence, at time.Time) VestingSplit {
	if stmt := latestStatementRecord(records, at); stmt != nil {
		plaid := withoutStatementRecords(records)
		if !latestCompletePlaidAfter(plaid, at, stmt.AsOf) {
			if split, ok := applyStatementVesting(total, *stmt); ok {
				return split
			}
			base := applyPlaidVesting(total, stockPlan, plaid, at)
			reason := statementMismatchReason(*stmt, total)
			if base.Tracked {
				base.Reason, base.mismatch = joinVestingReasons(base.Reason, reason), reason
				return base
			}
			return VestingSplit{
				CountedQuantity: total, UnvestedQuantity: decimal.Zero, UnknownQuantity: decimal.Zero,
				State: model.VestingComplete, Reason: reason, Tracked: true, assumed: true, mismatch: reason,
			}
		}
		// A complete bank report learned after the statement is newer evidence.
		// A later bank report that omits the fields is not newer evidence, so it
		// must not turn that complete report's unvested part into unknown units.
		if split, ok := completePlaidSplit(total, latestCompletePlaid(plaid, at)); ok {
			return split
		}
		return applyPlaidVesting(total, stockPlan, plaid, at)
	}
	return applyPlaidVesting(total, stockPlan, records, at)
}

func applyPlaidVesting(total decimal.Decimal, stockPlan bool, records []model.HoldingVestingEvidence, at time.Time) VestingSplit {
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
		split := OrdinaryVesting(total)
		if stockPlan {
			split = unknownSplit(total, "No vesting report yet")
		}
		split.assumed = true
		return split
	}
	if total.IsZero() {
		return VestingSplit{Tracked: true, State: model.VestingComplete}
	}
	if latest.State == model.VestingComplete && latest.Quantity != nil && latest.Quantity.Equal(total) && latest.VestedQuantity != nil {
		vested := *latest.VestedQuantity
		if vested.IsNegative() || vested.GreaterThan(total) {
			return unknownSplit(total, "Reported vested quantity is outside the holding quantity")
		}
		return VestingSplit{
			CountedQuantity: vested, UnvestedQuantity: total.Sub(vested), State: model.VestingComplete,
			Reason: latest.Reason, Tracked: true,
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
			State: state, Reason: latest.Reason, Tracked: true, assumed: state == model.VestingUnknown,
		}
	}
	// Missing or changed in this report: keep only a previous complete report
	// for this same total as a known vested part, and mark the rest unknown.
	describes := latest.Quantity != nil && latest.Quantity.Equal(total)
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
		return VestingSplit{
			CountedQuantity: vested, UnknownQuantity: total.Sub(vested), State: state,
			Reason: reason, Tracked: true, assumed: !describes,
		}
	}
	reason := latest.Reason
	if reason == "" {
		if latest.Quantity != nil && !describes {
			reason = "Quantity changed since the last vesting report"
		} else {
			reason = "Vesting details are unknown for this report"
		}
	}
	split := unknownSplit(total, reason)
	split.assumed = true
	return split
}

func unknownSplit(total decimal.Decimal, reason string) VestingSplit {
	return VestingSplit{
		CountedQuantity: decimal.Zero, UnknownQuantity: total, State: model.VestingUnknown,
		Reason: reason, Tracked: true,
	}
}

// Tracked reports whether an asset has any vesting evidence. mapped is as in
// Split.
func (t VestingTimeline) Tracked(accountID, assetID int64, mapped bool) bool {
	key := VestingKey{AccountID: accountID, AssetID: assetID}
	if !mapped {
		return len(t.Records[key]) > 0
	}
	return len(t.Records[key]) > 0 || slices.ContainsFunc(t.sources[key], func(s vestingSource) bool { return len(s.records) > 0 })
}

// Split applies the evidence of an asset to a total quantity at an instant.
// The evidence must cover the same reports as the total. The ledger, and so
// every closed day, holds each reported asset by itself. A mapped total is the
// sum of the current reports that map to the asset, so each is split by its own
// evidence before they add up. Choosing a mapping today therefore never
// changes a closed day.
//
// The bank's total has the awards in it, the ledger often has not, and before
// the first report there is no evidence at all. Units of the ledger that no
// evidence describes are owned, except for the awards still in the ledger. A
// report that leaves out what is vested puts no other units in doubt either.
func (t VestingTimeline) Split(total decimal.Decimal, accountID, assetID int64, stockPlan bool, at time.Time, mapped bool) VestingSplit {
	key := VestingKey{AccountID: accountID, AssetID: assetID}
	if !mapped {
		split := ApplyVesting(total, stockPlan, t.Records[key], at)
		if !split.assumed {
			return split
		}
		return t.ownedInLedger(split, total, key, stockPlan, at)
	}
	var sum VestingSplit
	partial := false
	var reasons []string
	stmt := latestStatementRecord(t.Records[key], at)
	for _, source := range t.sources[key] {
		split := ApplyVesting(source.quantity, stockPlan, source.records, source.asOf)
		// On an account with a statement, a complete bank report newer than the
		// statement keeps its split even when a later report omits the fields.
		if stmt != nil && latestCompletePlaidAfter(source.records, source.asOf, stmt.AsOf) {
			if kept, ok := completePlaidSplit(source.quantity, latestCompletePlaid(source.records, source.asOf)); ok {
				split = kept
			}
		}
		sum.CountedQuantity = sum.CountedQuantity.Add(split.CountedQuantity)
		sum.UnvestedQuantity = sum.UnvestedQuantity.Add(split.UnvestedQuantity)
		sum.UnknownQuantity = sum.UnknownQuantity.Add(split.UnknownQuantity)
		sum.Tracked = sum.Tracked || split.Tracked
		partial = partial || split.Incomplete()
		reasons = append(reasons, split.Reason)
	}
	base := OrdinaryVesting(total)
	if sum.Tracked {
		base = sum
		switch {
		case !partial:
			base.State = model.VestingComplete
		case base.CountedQuantity.IsZero() && base.UnvestedQuantity.IsZero():
			base.State = model.VestingUnknown
		default:
			base.State = model.VestingPartial
		}
		base.Reason = strings.Join(uniqueStrings(reasons), "; ")
	}
	// Current holdings built from mapped reports only carry the bank's
	// evidence by default. A statement kept on this account and asset is
	// evidence for that total too, unless newer complete bank reports cover
	// every source in it.
	if stmt != nil && !mappedPlaidCompleteAfter(t.sources[key], at, stmt.AsOf) {
		if split, ok := applyStatementVesting(total, *stmt); ok {
			return split
		}
		reason := statementMismatchReason(*stmt, total)
		if base.Tracked {
			base.Reason = joinVestingReasons(base.Reason, reason)
			return base
		}
		return VestingSplit{
			CountedQuantity: total, UnvestedQuantity: decimal.Zero, UnknownQuantity: decimal.Zero,
			State: model.VestingComplete, Reason: reason, Tracked: true,
		}
	}
	return base
}

// ownedInLedger replaces an assumed split of ledger units.
func (t VestingTimeline) ownedInLedger(assumed VestingSplit, total decimal.Decimal, key VestingKey, stockPlan bool, at time.Time) VestingSplit {
	awards, unknown := t.AwardsInLedger(key.AccountID, key.AssetID, stockPlan, at)
	awards = decimal.Max(decimal.Zero, decimal.Min(awards, total))
	if awards.IsZero() && assumed.CountedQuantity.Equal(total) {
		return assumed
	}
	split := VestingSplit{CountedQuantity: total.Sub(awards), State: model.VestingComplete, Reason: assumed.mismatch, Tracked: true}
	if unknown == "" || awards.IsZero() {
		split.UnvestedQuantity = awards
		return split
	}
	split.UnknownQuantity, split.State, split.Reason = awards, model.VestingPartial, joinVestingReasons(unknown, assumed.mismatch)
	if split.CountedQuantity.IsZero() {
		split.State = model.VestingUnknown
	}
	return split
}

// AwardsInLedger is how many units that are not owned the ledger holds at an
// instant, and why it is unknown whether they are, if it is. Only an opening or
// adjustment from a report that includes awards puts them there: units that
// were released, bought or sold are owned. Awards leave as they vest, so there
// are never more of them than any report since then has shown. An opening is
// part of every day of the ledger, also of those before its report.
func (t VestingTimeline) AwardsInLedger(accountID, assetID int64, stockPlan bool, at time.Time) (held decimal.Decimal, unknown string) {
	key := VestingKey{AccountID: accountID, AssetID: assetID}
	records := t.Records[key]
	vestThrough := func(until time.Time) {
		for ; len(records) > 0 && !records[0].AsOf.After(until); records = records[1:] {
			if r := records[0]; r.State == model.VestingComplete && r.Quantity != nil && r.VestedQuantity != nil {
				held, unknown = decimal.Min(held, r.Quantity.Sub(*r.VestedQuantity)), ""
			}
		}
	}
	for _, e := range t.entries[key] {
		if e.AsOf.After(at) {
			if e.Kind != model.KindOpeningBalance {
				continue
			}
			vestThrough(at)
		} else {
			vestThrough(e.AsOf)
		}
		split := ApplyVesting(e.Observed, stockPlan, t.Records[key], e.AsOf)
		if split.assumed && e.Source != "plaid" {
			split = OrdinaryVesting(e.Observed) // A statement lists its awards apart (ADR 0057).
		}
		held = decimal.Min(e.Observed.Sub(split.CountedQuantity), held.Add(decimal.Max(e.Amount, decimal.Zero)))
		unknown = ""
		if split.Incomplete() {
			unknown = split.Reason
		}
	}
	vestThrough(at)
	return held, unknown
}

// mappedPlaidCompleteAfter reports whether bank reports newer than a statement
// cover as much as the statement does. The statement covers the whole asset, so
// every current source needs its own newer complete report.
func mappedPlaidCompleteAfter(sources []vestingSource, at time.Time, after time.Time) bool {
	return len(sources) > 0 && !slices.ContainsFunc(sources, func(s vestingSource) bool {
		return !latestCompletePlaidAfter(s.records, at, after)
	})
}

// entryFromReport is an opening or adjustment beside the report it came from.
type entryFromReport struct {
	AccountID, AssetID int64
	Kind, Source       string // of the entry, and of the report
	Amount, Observed   decimal.Decimal
	AsOf               time.Time
}

// entriesFromReports lists the entries that a report put in the ledger of an
// investment account, oldest report first.
func entriesFromReports(ctx context.Context, db *gorm.DB, accounts AccountSet) ([]entryFromReport, error) {
	condition, value := accounts.where("t.user_id", "t.account_id")
	var out []entryFromReport
	err := db.WithContext(ctx).Raw(`SELECT t.account_id, t.asset_id, t.kind, o.source, t.amount, o.observed_quantity AS observed, o.as_of
 FROM transactions t JOIN account_balance_observations o ON o.id = t.caused_by_observation_id AND o.asset_id = t.asset_id
 JOIN accounts a ON a.id = t.account_id AND a.account_type IN ('investment','crypto')
 WHERE `+condition+` AND t.deleted_at IS NULL AND t.kind IN ('opening_balance','adjustment') ORDER BY o.as_of, t.id`, value).Scan(&out).Error
	return out, err
}

// LoadVestingTimeline reads the vesting evidence of the accounts in the set.
func LoadVestingTimeline(ctx context.Context, db *gorm.DB, accounts AccountSet) (VestingTimeline, error) {
	out := VestingTimeline{
		Records: map[VestingKey][]model.HoldingVestingEvidence{}, StockPlan: map[int64]bool{},
		sources: map[VestingKey][]vestingSource{}, entries: map[VestingKey][]entryFromReport{},
	}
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
	var links []struct {
		model.HoldingVestingEvidence
		TargetID                *int64
		ConfirmedQuantity       *decimal.Decimal
		ConfirmedVestedQuantity *decimal.Decimal
		ConfirmedAsOf           *time.Time
	}
	condition, value = accounts.where("h.user_id", "h.account_id")
	if err := db.WithContext(ctx).Raw(`SELECT h.user_id, h.account_id, h.target_id, h.as_of, h.quantity,
		h.vested_quantity, h.unvested_quantity, h.unknown_quantity, h.vesting_state AS state, h.vesting_reason AS reason,
		h.confirmed_quantity, h.confirmed_vested_quantity, h.confirmed_as_of
		FROM (`+HoldingLinksSQL+`) h WHERE `+condition+` ORDER BY h.id`, value).Scan(&links).Error; err != nil {
		return out, err
	}
	for _, link := range links {
		if link.TargetID == nil || link.Quantity == nil {
			continue
		}
		source := vestingSource{quantity: *link.Quantity, asOf: link.AsOf}
		if link.State != "" {
			source.records = SourceVesting(link.HoldingVestingEvidence, link.ConfirmedQuantity, link.ConfirmedVestedQuantity, link.ConfirmedAsOf)
		}
		target := VestingKey{AccountID: link.AccountID, AssetID: *link.TargetID}
		out.sources[target] = append(out.sources[target], source)
	}
	entries, err := entriesFromReports(ctx, db, accounts)
	if err != nil {
		return out, err
	}
	for _, e := range entries {
		key := VestingKey{AccountID: e.AccountID, AssetID: e.AssetID}
		out.entries[key] = append(out.entries[key], e)
	}
	return out, nil
}

// SourceVesting is the evidence of one reported source: its current report and
// the last complete split it confirmed, which ApplyVesting falls back to. The
// current report comes first, so it wins when both have the same time.
func SourceVesting(current model.HoldingVestingEvidence, quantity, vested *decimal.Decimal, asOf *time.Time) []model.HoldingVestingEvidence {
	records := []model.HoldingVestingEvidence{current}
	if quantity != nil && vested != nil && asOf != nil {
		unvested := quantity.Sub(*vested)
		zero := decimal.Zero
		records = append(records, model.HoldingVestingEvidence{
			AsOf: *asOf, Quantity: quantity, VestedQuantity: vested, UnvestedQuantity: &unvested,
			UnknownQuantity: &zero, State: model.VestingComplete,
		})
	}
	return records
}

// RecordHoldingVestingEvidence appends or updates the evidence learned at its
// timestamp. A repeat of the same numbers is evidence for a later day, and a
// statement dated in between can be imported at any time after it, so the bank
// keeps one row for each day it repeats them. Statements are dated by day, so a
// repeat within the same day adds nothing.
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
		} else if e.Source != model.VestingSourceStatement && sameEvidence(latest, *e) &&
			latest.AsOf.UTC().Format(time.DateOnly) == e.AsOf.UTC().Format(time.DateOnly) {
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
