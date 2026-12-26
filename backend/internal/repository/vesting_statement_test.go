package repository

import (
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

func vestAt(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}

func statementRecord(vested, unvested string, asOf time.Time) model.HoldingVestingEvidence {
	v, u := decimal.RequireFromString(vested), decimal.RequireFromString(unvested)
	total := v.Add(u)
	return model.HoldingVestingEvidence{
		ID: 1, AccountID: 1, AssetID: 2, AsOf: asOf, Source: model.VestingSourceStatement,
		Quantity: &total, VestedQuantity: &v, UnvestedQuantity: &u, UnknownQuantity: vestAt("0"),
		State: model.VestingComplete,
	}
}

func TestApplyVestingStatementTotals(t *testing.T) {
	asOf := time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)
	stmt := statementRecord("35", "15", asOf)

	t.Run("total equals vested plus unvested counts only vested", func(t *testing.T) {
		split := ApplyVesting(decimal.RequireFromString("50"), false, []model.HoldingVestingEvidence{stmt}, asOf)
		if !split.Tracked || split.State != model.VestingComplete || split.Incomplete() {
			t.Fatalf("split = %+v", split)
		}
		if !split.CountedQuantity.Equal(decimal.RequireFromString("35")) || !split.UnvestedQuantity.Equal(decimal.RequireFromString("15")) || !split.UnknownQuantity.IsZero() {
			t.Errorf("split = counted %s unvested %s unknown %s", split.CountedQuantity, split.UnvestedQuantity, split.UnknownQuantity)
		}
	})

	t.Run("total equals vested counts it all and lists unvested separately", func(t *testing.T) {
		split := ApplyVesting(decimal.RequireFromString("35"), false, []model.HoldingVestingEvidence{stmt}, asOf)
		if !split.Tracked || split.State != model.VestingComplete || split.Incomplete() {
			t.Fatalf("split = %+v", split)
		}
		if !split.CountedQuantity.Equal(decimal.RequireFromString("35")) || !split.UnvestedQuantity.Equal(decimal.RequireFromString("15")) || !split.UnknownQuantity.IsZero() {
			t.Errorf("split = counted %s unvested %s unknown %s", split.CountedQuantity, split.UnvestedQuantity, split.UnknownQuantity)
		}
	})

	t.Run("mismatched total keeps the ordinary valuation and explains the statement", func(t *testing.T) {
		split := ApplyVesting(decimal.RequireFromString("100"), false, []model.HoldingVestingEvidence{stmt}, asOf)
		if !split.CountedQuantity.Equal(decimal.RequireFromString("100")) || !split.UnknownQuantity.IsZero() {
			t.Errorf("mismatch changed valuation: %+v", split)
		}
		for _, want := range []string{"2025-12-31", "35", "15"} {
			if !strings.Contains(split.Reason, want) {
				t.Errorf("reason %q missing %q", split.Reason, want)
			}
		}
	})

	t.Run("plaid missing fields does not override statement evidence", func(t *testing.T) {
		missing := model.HoldingVestingEvidence{
			ID: 2, AccountID: 1, AssetID: 2, AsOf: asOf.Add(24 * time.Hour), Source: "plaid",
			Quantity: vestAt("50"), UnknownQuantity: vestAt("50"), State: model.VestingUnknown,
			Reason: "Vesting details missing from this report",
		}
		split := ApplyVesting(decimal.RequireFromString("50"), true, []model.HoldingVestingEvidence{stmt, missing}, asOf.Add(48*time.Hour))
		if split.State != model.VestingComplete || split.Incomplete() || !split.CountedQuantity.Equal(decimal.RequireFromString("35")) ||
			!split.UnvestedQuantity.Equal(decimal.RequireFromString("15")) || !split.UnknownQuantity.IsZero() {
			t.Errorf("missing plaid report overrode statement: %+v", split)
		}
	})

	t.Run("newer complete plaid split wins over the statement", func(t *testing.T) {
		newer := model.HoldingVestingEvidence{
			ID: 2, AccountID: 1, AssetID: 2, AsOf: asOf.Add(24 * time.Hour), Source: "plaid",
			Quantity: vestAt("50"), VestedQuantity: vestAt("40"), UnvestedQuantity: vestAt("10"), UnknownQuantity: vestAt("0"),
			State: model.VestingComplete,
		}
		split := ApplyVesting(decimal.RequireFromString("50"), true, []model.HoldingVestingEvidence{stmt, newer}, asOf.Add(48*time.Hour))
		if !split.CountedQuantity.Equal(decimal.RequireFromString("40")) || !split.UnvestedQuantity.Equal(decimal.RequireFromString("10")) {
			t.Errorf("newer plaid split lost: %+v", split)
		}
	})

	t.Run("before the statement date the split is not known yet", func(t *testing.T) {
		split := ApplyVesting(decimal.RequireFromString("50"), false, []model.HoldingVestingEvidence{stmt}, asOf.Add(-time.Hour))
		if split.Tracked || !split.CountedQuantity.Equal(decimal.RequireFromString("50")) {
			t.Errorf("statement backfilled an earlier day: %+v", split)
		}
	})

	t.Run("a newer complete plaid split stays complete through a later missing report", func(t *testing.T) {
		complete := model.HoldingVestingEvidence{
			ID: 2, AccountID: 1, AssetID: 2, AsOf: asOf.Add(24 * time.Hour), Source: "plaid",
			Quantity: vestAt("50"), VestedQuantity: vestAt("40"), UnvestedQuantity: vestAt("10"), UnknownQuantity: vestAt("0"),
			State: model.VestingComplete,
		}
		missing := model.HoldingVestingEvidence{
			ID: 3, AccountID: 1, AssetID: 2, AsOf: asOf.Add(48 * time.Hour), Source: "plaid",
			Quantity: vestAt("50"), VestedQuantity: vestAt("40"), UnknownQuantity: vestAt("10"),
			State: model.VestingPartial, Reason: "Vesting details missing from this report",
		}
		split := ApplyVesting(decimal.RequireFromString("50"), false, []model.HoldingVestingEvidence{stmt, complete, missing}, asOf.Add(72*time.Hour))
		if !split.Tracked || split.State != model.VestingComplete || split.Incomplete() ||
			!split.CountedQuantity.Equal(decimal.RequireFromString("40")) ||
			!split.UnvestedQuantity.Equal(decimal.RequireFromString("10")) || !split.UnknownQuantity.IsZero() {
			t.Errorf("missing report degraded newer complete plaid split: %+v", split)
		}
	})
}

func TestVestingTimelineMappedUsesStatementEvidence(t *testing.T) {
	asOf := time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)
	key := VestingKey{AccountID: 1, AssetID: 2}
	stmt := statementRecord("35", "15", asOf)
	timeline := VestingTimeline{
		Records:   map[VestingKey][]model.HoldingVestingEvidence{key: {stmt}},
		StockPlan: map[int64]bool{},
		sources: map[VestingKey][]vestingSource{
			key: {{quantity: decimal.RequireFromString("50"), asOf: asOf.Add(24 * time.Hour), records: []model.HoldingVestingEvidence{{
				AsOf: asOf.Add(24 * time.Hour), Source: "plaid", Quantity: vestAt("50"), UnknownQuantity: vestAt("50"),
				State: model.VestingUnknown, Reason: "Vesting details missing from this report",
			}}}},
		},
	}
	if !timeline.Tracked(1, 2, true) {
		t.Fatal("mapped holding with statement evidence is not tracked")
	}
	split := timeline.Split(decimal.RequireFromString("50"), 1, 2, false, asOf.Add(48*time.Hour), true)
	if split.State != model.VestingComplete || split.Incomplete() || !split.CountedQuantity.Equal(decimal.RequireFromString("35")) ||
		!split.UnvestedQuantity.Equal(decimal.RequireFromString("15")) {
		t.Errorf("mapped split = %+v", split)
	}
	// A complete Plaid report newer than the statement wins on the mapped path too.
	timeline.sources[key] = []vestingSource{{
		quantity: decimal.RequireFromString("50"), asOf: asOf.Add(72 * time.Hour),
		records: []model.HoldingVestingEvidence{{
			AsOf: asOf.Add(72 * time.Hour), Source: "plaid", Quantity: vestAt("50"), VestedQuantity: vestAt("40"),
			UnvestedQuantity: vestAt("10"), UnknownQuantity: vestAt("0"), State: model.VestingComplete,
		}},
	}}
	split = timeline.Split(decimal.RequireFromString("50"), 1, 2, false, asOf.Add(96*time.Hour), true)
	if !split.CountedQuantity.Equal(decimal.RequireFromString("40")) || !split.UnvestedQuantity.Equal(decimal.RequireFromString("10")) {
		t.Errorf("newer mapped plaid split lost: %+v", split)
	}
	// The mapped path keeps the newer complete bank split too when a later
	// report for the same total omits the vesting fields.
	missing := model.HoldingVestingEvidence{
		AsOf: asOf.Add(48 * time.Hour), Source: "plaid", Quantity: vestAt("50"), VestedQuantity: vestAt("40"),
		UnknownQuantity: vestAt("10"), State: model.VestingPartial, Reason: "Vesting details missing from this report",
	}
	complete := model.HoldingVestingEvidence{
		AsOf: asOf.Add(24 * time.Hour), Source: "plaid", Quantity: vestAt("50"), VestedQuantity: vestAt("40"),
		UnvestedQuantity: vestAt("10"), UnknownQuantity: vestAt("0"), State: model.VestingComplete,
	}
	timeline.Records[key] = []model.HoldingVestingEvidence{stmt, complete, missing}
	timeline.sources[key] = []vestingSource{{
		quantity: decimal.RequireFromString("50"), asOf: asOf.Add(48 * time.Hour),
		records: []model.HoldingVestingEvidence{missing, complete},
	}}
	split = timeline.Split(decimal.RequireFromString("50"), 1, 2, false, asOf.Add(72*time.Hour), true)
	if split.State != model.VestingComplete || split.Incomplete() || !split.CountedQuantity.Equal(decimal.RequireFromString("40")) ||
		!split.UnvestedQuantity.Equal(decimal.RequireFromString("10")) || !split.UnknownQuantity.IsZero() {
		t.Errorf("mapped split after missing plaid report = %+v", split)
	}
	// Moving the current report to another asset and back does not touch the
	// statement evidence a closed day reads for the reported asset.
	before := timeline.Split(decimal.RequireFromString("50"), 1, 2, false, asOf, false)
	remapped := timeline
	remapped.sources = map[VestingKey][]vestingSource{{AccountID: 1, AssetID: 3}: timeline.sources[key]}
	after := remapped.Split(decimal.RequireFromString("50"), 1, 2, false, asOf, false)
	if !after.CountedQuantity.Equal(before.CountedQuantity) || !after.UnvestedQuantity.Equal(before.UnvestedQuantity) || !after.CountedQuantity.Equal(decimal.RequireFromString("35")) {
		t.Errorf("remapping changed a closed day: before %+v after %+v", before, after)
	}
}

// A statement covers the whole asset, so bank reports replace it only when
// every current source of that asset has a newer complete report.
func TestVestingTimelineMappedStatementNeedsEverySourceCovered(t *testing.T) {
	asOf := time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)
	synced := asOf.Add(24 * time.Hour)
	key := VestingKey{AccountID: 1, AssetID: 2}
	complete := func(quantity, vested, unvested string) vestingSource {
		return vestingSource{quantity: decimal.RequireFromString(quantity), asOf: synced, records: []model.HoldingVestingEvidence{{
			AsOf: synced, Source: "plaid", Quantity: vestAt(quantity), VestedQuantity: vestAt(vested), UnvestedQuantity: vestAt(unvested),
			UnknownQuantity: vestAt("0"), State: model.VestingComplete,
		}}}
	}
	missing := vestingSource{quantity: decimal.RequireFromString("30"), asOf: synced, records: []model.HoldingVestingEvidence{{
		AsOf: synced, Source: "plaid", Quantity: vestAt("30"), UnknownQuantity: vestAt("30"),
		State: model.VestingUnknown, Reason: "Vesting details missing from this report",
	}}}
	for _, tc := range []struct {
		name              string
		sources           []vestingSource
		counted, unvested string
	}{
		{"first source complete", []vestingSource{complete("20", "20", "0"), missing}, "35", "15"},
		{"last source complete", []vestingSource{missing, complete("20", "20", "0")}, "35", "15"},
		{"every source complete", []vestingSource{complete("20", "20", "0"), complete("30", "22", "8")}, "42", "8"},
		{"no current source", nil, "35", "15"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			timeline := VestingTimeline{
				Records: map[VestingKey][]model.HoldingVestingEvidence{key: {statementRecord("35", "15", asOf)}},
				sources: map[VestingKey][]vestingSource{key: tc.sources},
			}
			split := timeline.Split(decimal.RequireFromString("50"), 1, 2, true, synced.Add(time.Hour), true)
			if split.State != model.VestingComplete || split.Incomplete() || !split.CountedQuantity.Equal(*vestAt(tc.counted)) || !split.UnvestedQuantity.Equal(*vestAt(tc.unvested)) {
				t.Errorf("split = %+v, want %s vested and %s unvested", split, tc.counted, tc.unvested)
			}
		})
	}
}
