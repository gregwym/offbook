package plaid

import (
	"testing"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

func d(s string) *decimal.Decimal {
	v := decimal.RequireFromString(s)
	return &v
}

func vestRow(qty, value, vestedQty, vestedValue *decimal.Decimal, plan bool) PlaidHolding {
	q, v := decimal.Zero, decimal.Zero
	if qty != nil {
		q = *qty
	}
	if value != nil {
		v = *value
	}
	return PlaidHolding{
		PlaidAccountID: "acct", PlaidSecurityID: "rsu", IsoCurrencyCode: "USD",
		Quantity: q, InstitutionPrice: decimal.NewFromInt(10), InstitutionValue: v,
		VestedQuantity: vestedQty, VestedValue: vestedValue, StockPlanAccount: plan,
	}
}

func TestHoldingsVestingSource(t *testing.T) {
	key := investmentSecurityKey{"acct", "rsu"}
	check := func(t *testing.T, rows []PlaidHolding, wantQty string, wantState string, wantVested *decimal.Decimal, wantUnvested *decimal.Decimal, wantUnknown *decimal.Decimal, wantReason string) {
		t.Helper()
		for _, order := range [][]PlaidHolding{rows, reversed(rows)} {
			g := groupHoldings(order, "USD")[key]
			if g == nil || g.quantity == nil || !g.quantity.Equal(decimal.RequireFromString(wantQty)) {
				t.Fatalf("quantity = %v, want %s", g.quantity, wantQty)
			}
			if g.vestingState != wantState {
				t.Errorf("state = %q, want %q (reason %q)", g.vestingState, wantState, g.vestingReason)
			}
			equalPtr(t, "vested", g.vestedQuantity, wantVested)
			equalPtr(t, "unvested", g.unvestedQuantity, wantUnvested)
			equalPtr(t, "unknown", g.unknownQuantity, wantUnknown)
			if wantReason != "" && g.vestingReason != wantReason {
				t.Errorf("reason = %q, want %q", g.vestingReason, wantReason)
			}
		}
	}
	t.Run("two rows sum to account total never infer vesting", func(t *testing.T) {
		// Five rows of one security, two of which sum to the account's reported
		// total. Evidence is only the reported vested fields.
		rows := []PlaidHolding{
			vestRow(d("40"), d("400"), d("40"), d("400"), true),
			vestRow(d("60"), d("600"), d("30"), d("300"), true),
			vestRow(d("10"), d("100"), d("0"), d("0"), true),
			vestRow(d("10"), d("100"), d("10"), d("100"), true),
			vestRow(d("10"), d("100"), nil, nil, true),
		}
		check(t, rows, "130", model.VestingPartial, d("80"), d("40"), d("10"), "")
		// Repeating the exact first row is excluded as a semantic duplicate.
		dup := rows[0]
		dup.CostBasis = decimal.Zero
		rows = append(rows, dup)
		check(t, rows, "130", model.VestingPartial, d("80"), d("40"), d("10"), "")
		g := groupHoldings(rows, "USD")[key]
		duplicates := 0
		for _, p := range g.parts {
			if p.Reason == "duplicate" {
				duplicates++
			}
		}
		if duplicates != 1 {
			t.Fatalf("duplicates = %d, want 1", duplicates)
		}
	})
	t.Run("reported total overlaps its parts", func(t *testing.T) {
		rows := []PlaidHolding{
			vestRow(d("100"), d("1000"), d("40"), d("400"), true),
			vestRow(d("40"), d("400"), d("40"), d("400"), true),
			vestRow(d("60"), d("600"), d("0"), d("0"), true),
		}
		check(t, rows, "100", model.VestingComplete, d("40"), d("60"), d("0"), "")
		g := groupHoldings(rows, "USD")[key]
		reasons := map[string]int{}
		for _, p := range g.parts {
			reasons[p.Reason]++
		}
		if reasons["total"] != 1 || reasons["included"] != 2 {
			t.Fatalf("part reasons = %v", reasons)
		}
	})
	t.Run("same quantity and price with different vesting are additive", func(t *testing.T) {
		rows := []PlaidHolding{
			vestRow(d("10"), d("100"), d("10"), d("100"), true),
			vestRow(d("10"), d("100"), d("0"), d("0"), true),
		}
		check(t, rows, "20", model.VestingComplete, d("10"), d("10"), d("0"), "")
	})
	t.Run("explicit zero is known unvested", func(t *testing.T) {
		rows := []PlaidHolding{vestRow(d("100"), d("1000"), d("0"), d("0"), true)}
		check(t, rows, "100", model.VestingComplete, d("0"), d("100"), d("0"), "")
	})
	t.Run("null vested fields in a stock plan are unknown not zero", func(t *testing.T) {
		rows := []PlaidHolding{vestRow(d("100"), d("1000"), nil, nil, true)}
		check(t, rows, "100", model.VestingUnknown, nil, nil, d("100"), "Vesting details missing from this report")
	})
	t.Run("out of range and negative values are unknown", func(t *testing.T) {
		rows := []PlaidHolding{vestRow(d("100"), d("1000"), d("101"), d("400"), true)}
		check(t, rows, "100", model.VestingUnknown, nil, nil, d("100"), "Vested quantity is greater than the reported quantity")
		rows = []PlaidHolding{vestRow(d("100"), d("1000"), d("-1"), d("400"), true)}
		check(t, rows, "100", model.VestingUnknown, nil, nil, d("100"), "Vested quantity is negative")
	})
	t.Run("total contradicting its parts is unknown", func(t *testing.T) {
		rows := []PlaidHolding{
			vestRow(d("100"), d("1000"), d("80"), d("800"), true),
			vestRow(d("40"), d("400"), d("40"), d("400"), true),
			vestRow(d("60"), d("600"), d("0"), d("0"), true),
		}
		check(t, rows, "100", model.VestingUnknown, nil, nil, d("100"), "Reported total and its parts disagree on vesting")
	})
	t.Run("total above confirmed part bounds is unknown", func(t *testing.T) {
		// The total claims 60 vested of 100, but a detail row confirms 60
		// unvested and the other 40 lack a state, so at most 40 can be vested.
		rows := []PlaidHolding{
			vestRow(d("100"), d("1000"), d("60"), d("600"), true),
			vestRow(d("60"), d("600"), d("0"), d("0"), true),
			vestRow(d("40"), d("400"), nil, nil, true),
		}
		check(t, rows, "100", model.VestingUnknown, nil, nil, d("100"), "Reported total and its parts disagree on vesting")
	})
	t.Run("total within confirmed part bounds resolves missing detail", func(t *testing.T) {
		rows := []PlaidHolding{
			vestRow(d("100"), d("1000"), d("40"), d("400"), true),
			vestRow(d("60"), d("600"), d("0"), d("0"), true),
			vestRow(d("40"), d("400"), nil, nil, true),
		}
		check(t, rows, "100", model.VestingComplete, d("40"), d("60"), d("0"), "")
	})
	t.Run("ordinary holding without vesting fields is unchanged", func(t *testing.T) {
		rows := []PlaidHolding{
			vestRow(d("4"), d("40"), nil, nil, false),
			vestRow(d("6"), d("60"), nil, nil, false),
		}
		// Same quantity/price/value rows without evidence are ordinary.
		g := groupHoldings(rows, "USD")[key]
		if g.quantity == nil || !g.quantity.Equal(decimal.NewFromInt(10)) || g.vestingState != "" {
			t.Fatalf("ordinary group = %+v", g)
		}
	})
	t.Run("shared ticker across accounts is not deducted", func(t *testing.T) {
		otherRow := vestRow(d("60"), d("600"), nil, nil, false)
		otherRow.PlaidAccountID, otherRow.PlaidSecurityID = "other", "plain"
		rows := []PlaidHolding{
			vestRow(d("40"), d("400"), d("40"), d("400"), true),
			otherRow,
		}
		groups := groupHoldings(rows, "USD")
		if got := groups[key].vestedQuantity; got == nil || !got.Equal(decimal.NewFromInt(40)) {
			t.Fatalf("stock plan vested = %v, want 40", got)
		}
		other := groups[investmentSecurityKey{"other", "plain"}]
		if other.quantity == nil || !other.quantity.Equal(decimal.NewFromInt(60)) || other.vestingState != "" {
			t.Fatalf("other account holding changed: %+v", other)
		}
	})
}

func reversed(rows []PlaidHolding) []PlaidHolding {
	out := make([]PlaidHolding, len(rows))
	for i := range rows {
		out[len(rows)-1-i] = rows[i]
	}
	return out
}

func equalPtr(t *testing.T, name string, got, want *decimal.Decimal) {
	t.Helper()
	if got == nil || want == nil {
		if got != nil || want != nil {
			t.Errorf("%s = %v, want %v", name, got, want)
		}
		return
	}
	if !got.Equal(*want) {
		t.Errorf("%s = %s, want %s", name, got, want)
	}
}

func TestStockPlanIdentity(t *testing.T) {
	name := "Shareworks"
	item := &model.PlaidItem{InstitutionName: &name}
	if !knownStockPlanConnection(item) {
		t.Fatal("Shareworks institution name must be a stock plan identity")
	}
	if knownStockPlanConnection(&model.PlaidItem{}) || knownStockPlanAccount(&model.PlaidItem{}, accountRef{InstitutionSlug: "fixture"}) {
		t.Fatal("unrelated identity treated as stock plan")
	}
	if !knownStockPlanAccount(&model.PlaidItem{}, accountRef{InstitutionSlug: "shareworks"}) {
		t.Fatal("Shareworks institution slug must identify a stock plan")
	}
}
