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
			groups := groupHoldings(rows)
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
	if groupHoldings([]PlaidHolding{a, d})[key].quantity.String() != "8" {
		t.Fatal("different cost basis lost")
	}
	d.MissingQuantity = true
	if groupHoldings([]PlaidHolding{a, d})[key].quantity != nil {
		t.Fatal("unknown quantity treated as zero")
	}
	d = a
	d.IsoCurrencyCode = "EUR"
	if groupHoldings([]PlaidHolding{a, d})[key].quantity != nil {
		t.Fatal("mixed currencies")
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
