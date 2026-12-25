package plaid

import (
	"slices"
	"testing"

	"github.com/shopspring/decimal"
)

func TestGroupHoldings(t *testing.T) {
	row := func(account string, q int64) PlaidHolding {
		return PlaidHolding{PlaidAccountID: account, PlaidSecurityID: "same", Quantity: decimal.NewFromInt(q), InstitutionPrice: decimal.NewFromInt(10), InstitutionValue: decimal.NewFromInt(q * 10), IsoCurrencyCode: "USD"}
	}
	a, b, c := row("a", 4), row("a", 6), row("a", 10)
	key := investmentSecurityKey{"a", "same"}
	for _, rows := range [][]PlaidHolding{{a, b}, {a, a, b}, {a, b, c, c}, {c, b, a, a, row("b", 17)}} {
		for range 2 {
			groups := groupHoldings(rows, "USD")
			g := groups[key]
			if g.quantity == nil || g.quantity.String() != "10" || g.price.String() != "10" {
				t.Fatalf("wrong total: %+v", g)
			}
			if other := groups[investmentSecurityKey{"b", "same"}]; other != nil && other.quantity.String() != "17" {
				t.Fatal("crossed accounts")
			}
			if len(rows) >= 4 {
				reasons := map[string]int{}
				for _, p := range g.parts {
					reasons[p.Reason]++
				}
				if reasons["duplicate"] != 1 || reasons["total"] != 1 || reasons["included"] != 2 {
					t.Fatalf("wrong breakdown: %v", reasons)
				}
			}
			slices.Reverse(rows)
		}
	}
	d := a
	d.CostBasis = decimal.NewFromInt(1)
	if groupHoldings([]PlaidHolding{a, d}, "USD")[key].quantity.String() != "8" {
		t.Fatal("different cost basis lost")
	}
	d.MissingQuantity = true
	if groupHoldings([]PlaidHolding{a, d}, "USD")[key].quantity != nil {
		t.Fatal("unknown quantity treated as zero")
	}
	d = a
	d.IsoCurrencyCode = "EUR"
	if groupHoldings([]PlaidHolding{a, d}, "USD")[key].quantity != nil {
		t.Fatal("mixed currencies")
	}
}

func TestGroupHoldings_PartCosts(t *testing.T) {
	row := func(cost int64, currency string, missing bool) PlaidHolding {
		return PlaidHolding{PlaidAccountID: "a", PlaidSecurityID: "same", Quantity: decimal.NewFromInt(3), CostBasis: decimal.NewFromInt(cost), IsoCurrencyCode: currency, MissingCost: missing}
	}
	for _, tt := range []struct {
		name string
		row  PlaidHolding
		want bool
	}{
		{"reported", row(7, "USD", false), true},
		{"free", row(0, "USD", false), true},
		{"left out", row(0, "USD", true), false},
		{"another currency", row(7, "EUR", false), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := groupHoldings([]PlaidHolding{tt.row}, "USD")[investmentSecurityKey{"a", "same"}].parts[0].Cost
			if (got != nil) != tt.want || tt.want && !got.Equal(tt.row.CostBasis) {
				t.Fatalf("cost = %v", got)
			}
		})
	}
}

func TestHoldingIdentity(t *testing.T) {
	a := PlaidSecurity{TickerSymbol: "TEST", Type: "equity", ISIN: "A", IsoCurrencyCode: "USD"}
	b := a
	b.PlaidSecurityID = "other"
	if !sameInstrument(a, b) {
		t.Fatal("matching ISIN")
	}
	for _, id := range []string{"", "B"} {
		b.ISIN = id
		if sameInstrument(a, b) {
			t.Fatal("ticker alone is ambiguous")
		}
	}
}
