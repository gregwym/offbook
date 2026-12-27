package ingestion

import (
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestWithActivityCashNamesAsset(t *testing.T) {
	for _, tc := range []struct {
		name, activity, symbol, amount, description string
		wantAmount                                  string
	}{
		{"dividend", "dividend", "ACME", "100.00", "Dividend (Cash)", "100"},
		{"withholding", "withholding", "ACME", "-10.00", "IRS Nonresident Alien Withholding", "-10"},
		{"cash transfer out", "cash transfer out", "ACME", "-90.00", "Cash Transfer Out", "-90"},
		{"fee", "fee", "ACME", "-1.25", "Wire Fee", "-1.25"},
		{"interest", "interest", "ACME", "0.42", "Interest", "0.42"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := NewRow(1, "2025-03-10", tc.amount, tc.description, 1)
			got := WithActivity(row, tc.activity, tc.symbol, "equity", "", tc.amount, tc.description)
			if !got.Valid() {
				t.Fatalf("valid cash line rejected: %s", got.Err)
			}
			if got.Symbol != "" {
				t.Errorf("symbol = %q, want empty cash row", got.Symbol)
			}
			if got.Cash != nil {
				t.Errorf("cash trade leg set on cash line: %v", got.Cash)
			}
			if got.Amount.String() != tc.wantAmount {
				t.Errorf("amount = %s, want %s", got.Amount, tc.wantAmount)
			}
			if !strings.Contains(strings.ToUpper(got.Description), tc.symbol) {
				t.Errorf("description = %q, want it to keep %s", got.Description, tc.symbol)
			}
			if got.Activity != tc.activity {
				t.Errorf("activity = %q, want %q", got.Activity, tc.activity)
			}
		})
	}

	// A trade or reward without units is still rejected: cash-with-symbol only
	// covers lines that are none of those.
	for _, activity := range []string{"buy", "sell", "reward"} {
		row := NewRow(1, "2025-03-10", "100.00", "Odd line", 1)
		got := WithActivity(row, activity, "ACME", "equity", "", "100.00", "Odd line")
		if got.Valid() {
			t.Errorf("%s with symbol and no units was accepted: %+v", activity, got)
		}
	}
}

func TestWithActivityEquityPlan(t *testing.T) {
	// Release, vest and distribution of shares are transfers in of the net
	// units delivered; no cash movement is invented.
	for _, tc := range []struct{ activity, units, want string }{
		{"release", "31", "31"},
		{"release (RB12345678)", "31", "31"},
		{"vest", "12.5", "12.5"},
		{"vesting", "12.5", "12.5"},
		{"distribution of shares", "5", "5"},
	} {
		t.Run(tc.activity, func(t *testing.T) {
			row := NewRow(1, "2025-07-15", tc.units, "Release", 1)
			got := WithActivity(row, tc.activity, "acme", "equity", tc.units, tc.units, "Release")
			if !got.Valid() || got.Activity != "transfer" || got.Symbol != "ACME" || got.Cash != nil {
				t.Fatalf("got %+v", got)
			}
			if got.Amount.String() != tc.want {
				t.Errorf("amount = %s, want %s", got.Amount, tc.want)
			}
		})
	}

	// Purchase, bought and reinvest are buys with opposite-sign cash.
	for _, activity := range []string{"purchase", "bought", "reinvest"} {
		t.Run(activity, func(t *testing.T) {
			row := NewRow(1, "2025-06-30", "-400.00", "Purchase", 1)
			got := WithActivity(row, activity, "ACME", "equity", "4", "-400.00", "Purchase")
			if !got.Valid() || got.Activity != "buy" || got.Cash == nil || got.Cash.String() != "-400" || got.Amount.String() != "4" {
				t.Fatalf("got %+v", got)
			}
		})
	}

	// Sale, sold and sell are sells with opposite-sign cash.
	for _, activity := range []string{"sale", "sold", "sell"} {
		t.Run(activity, func(t *testing.T) {
			row := NewRow(1, "2025-10-20", "700.00", "Sale", 1)
			got := WithActivity(row, activity, "ACME", "equity", "-10", "700.00", "Sale")
			if !got.Valid() || got.Activity != "sell" || got.Cash == nil || got.Cash.String() != "700" || got.Amount.String() != "-10" {
				t.Fatalf("got %+v", got)
			}
		})
	}

	// Existing buy, sell, reward and position cases are unchanged.
	base := func(amount string) ParsedRow {
		r := NewRow(1, "2026-05-15", amount, "Original", 1)
		return r
	}
	if got := WithActivity(base("-100.00"), "buy", "VTI", "fund", "10", "-100.00", "Buy VTI"); !got.Valid() || got.Activity != "buy" || got.Amount.String() != "10" || got.Cash == nil || got.Cash.String() != "-100" {
		t.Errorf("original buy = %+v", got)
	}
	if got := WithActivity(base("100.00"), "sell", "VTI", "fund", "-10", "100.00", "Sell VTI"); !got.Valid() || got.Activity != "sell" || got.Amount.String() != "-10" || got.Cash == nil || got.Cash.String() != "100" {
		t.Errorf("original sell = %+v", got)
	}
	if got := WithActivity(base("5"), "reward", "BTT", "", "5", "", "Reward"); !got.Valid() || got.Activity != "reward" || got.AssetKind != "crypto" || got.Amount.String() != "5" {
		t.Errorf("original reward = %+v", got)
	}
	pos := ParsedRow{Date: time.Date(2026, 5, 15, 0, 0, 0, 0, time.UTC), Amount: decimal.RequireFromString("12")}
	if got := WithActivity(pos, "position", "VTI", "fund", "12", "", "Holding"); !got.Valid() || got.Activity != "position" || !got.Report() || got.Amount.String() != "12" {
		t.Errorf("original position = %+v", got)
	}
	// Wrong sign relations are still rejected.
	if got := WithActivity(base("100.00"), "buy", "VTI", "fund", "10", "100.00", "Bad buy"); got.Valid() {
		t.Errorf("buy with positive cash accepted: %+v", got)
	}
	// So is a sale without its money: only a statement read by AI can have one.
	if got := WithActivity(base(""), "sell", "VTI", "fund", "-10", "", "Bad sale"); got.Valid() {
		t.Errorf("sale without cash accepted: %+v", got)
	}
	if got := WithActivity(base("-5"), "reward", "BTT", "crypto", "-5", "", "Bad reward"); got.Valid() {
		t.Errorf("negative reward accepted: %+v", got)
	}
}

func TestWithActivityCSVBrokerCashNamesAsset(t *testing.T) {
	csv := "Date,Description,Activity,Symbol,Quantity,Amount\n" +
		"2025-03-10,Dividend (Cash),dividend,ACME,,100.00\n" +
		"2025-03-10,IRS Nonresident Alien Withholding,withholding,ACME,,-10.00\n" +
		"2025-03-10,Wire Fee,fee,ACME,,-1.25\n" +
		"2025-03-10,Buy ACME,buy,ACME,,-100.00\n" +
		"2025-03-10,Sell ACME,sell,ACME,,700.00\n" +
		"2025-03-10,Buy ACME,buy,ACME,10,-100.00\n"
	res, err := Parse(strings.NewReader(csv), ColumnMapping{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 6 {
		t.Fatalf("rows = %d, want 6", len(res.Rows))
	}
	for i, want := range []struct {
		good     bool
		activity string
		amount   string
		symbol   string
	}{
		{true, "dividend", "100", ""},
		{true, "withholding", "-10", ""},
		{true, "fee", "-1.25", ""},
		{false, "", "", ""}, // a buy with no units must still be an error
		{false, "", "", ""}, // a sell with no units must still be an error
		{true, "buy", "10", "ACME"},
	} {
		r := res.Rows[i]
		if r.Valid() != want.good {
			t.Errorf("row %d valid=%v err=%q, want valid=%v", i, r.Valid(), r.Err, want.good)
			continue
		}
		if !want.good {
			continue
		}
		if r.Activity != want.activity || r.Amount.String() != want.amount || r.Symbol != want.symbol {
			t.Errorf("row %d = activity %q amount %s symbol %q, want %q/%s/%q", i, r.Activity, r.Amount, r.Symbol, want.activity, want.amount, want.symbol)
		}
		if r.Symbol == "" && !strings.Contains(strings.ToUpper(r.Description), "ACME") {
			t.Errorf("row %d description %q lost the asset name", i, r.Description)
		}
	}
}

// Only a stated activity makes money without an asset a trade.
func TestWithActivityMoneyIsNoTrade(t *testing.T) {
	for _, tc := range []struct {
		activity, err string
	}{{"", ""}, {"sell", "Asset and signed units required"}} {
		const text = "Sale proceeds sent to bank"
		got := WithActivity(NewRow(1, "2025-03-10", "-80.00", text, 1), tc.activity, "", "", "", "-80.00", text)
		if got.Err != tc.err || got.Activity != tc.activity || got.Amount.String() != "-80" || got.Description != text {
			t.Errorf("activity %q = %+v, want error %q", tc.activity, got, tc.err)
		}
	}
}
