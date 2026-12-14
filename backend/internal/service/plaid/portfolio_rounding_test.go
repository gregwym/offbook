package plaid

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestCompletePortfolios_ReportedPrecision(t *testing.T) {
	for _, tc := range []struct {
		name, code, total, part string
		want                    bool
	}{
		{"round sum once", "USD", "12.35", "6.174", true},
		{"wrong cent", "USD", "12.34", "6.174", false},
		{"precise match", "USD", "12.348", "6.174", true},
		{"more precise report", "USD", "12.349", "6.174", false},
		{"half cent", "USD", "12.35", "6.1725", true},
		{"yen", "JPY", "12", "6.174", true},
		{"three decimals", "KWD", "12.35", "6.174", false},
		{"unknown currency", "ZZZ", "12.35", "6.174", false},
		{"zero must be exact", "USD", "0", "0.001", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := ReportedBalances{currency: tc.code, Current: decimal.NewNullDecimal(decimal.RequireFromString(tc.total))}
			snapshot := HoldingsResult{PortfolioBalances: map[string]ReportedBalances{"acct": b}}
			assets := map[investmentSecurityKey]int64{}
			for i, id := range []string{"a", "b"} {
				snapshot.Holdings = append(snapshot.Holdings, PlaidHolding{
					PlaidAccountID: "acct", PlaidSecurityID: id, IsoCurrencyCode: tc.code,
					Quantity: decimal.NewFromInt(1), InstitutionValue: decimal.RequireFromString(tc.part),
				})
				assets[investmentSecurityKey{"acct", id}] = int64(i + 1)
			}
			_, ok := completePortfolios(snapshot, assets, time.Now())["acct"]
			if ok != tc.want {
				t.Errorf("complete = %t, want %t", ok, tc.want)
			}
		})
	}
}
