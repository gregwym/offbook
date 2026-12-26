package ai

import (
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil/planstatement"
)

func readPlan(t *testing.T, s *planstatement.Statement, reader func(first, last int) string) *ingestion.Extraction {
	t.Helper()
	srv := httptest.NewServer(&planstatement.Model{Statement: s, Reader: reader})
	t.Cleanup(srv.Close)
	ext, err := NewOpenAIExtractor(OpenAIConfig{BaseURL: srv.URL}, "invented", nil, true).Extract(t.Context(), s.Document())
	if err != nil {
		t.Fatal(err)
	}
	return ext
}

// tally counts the entries of a statement and adds up its shares.
func tally(ext *ingestion.Extraction) (count map[string]int, shares, cash decimal.Decimal) {
	count = map[string]int{}
	for _, r := range ext.Rows {
		if !r.Valid() {
			count["error: "+r.Err]++
			continue
		}
		if r.Report() {
			if r.Activity == "opening" && r.Symbol != "" {
				shares = shares.Add(r.Amount)
			}
			continue
		}
		if r.Cash != nil {
			cash = cash.Add(*r.Cash)
		}
		if r.Symbol == "" {
			count["money"]++
			cash = cash.Add(r.Amount)
			continue
		}
		shares = shares.Add(r.Amount)
		switch {
		case r.Activity == "sell":
			count["sell"]++
		case strings.HasPrefix(r.Description, "Shares withheld"):
			count["withheld"]++
		case strings.HasPrefix(r.Description, "Release"):
			count["release"]++
		default:
			count["purchase"]++
		}
	}
	return count, shares, cash
}

func TestReadStatement_StockPlanEventsCountOnce(t *testing.T) {
	for _, tc := range []struct {
		style  planstatement.Style
		symbol string
		named  bool // the name stands in for the ticker
	}{
		{planstatement.Northwind, "NWRB", false},
		{planstatement.Halden, "HALDEN-MARINE-HOLDINGS-PLC", true},
	} {
		t.Run(tc.style.Company, func(t *testing.T) {
			s := planstatement.New(tc.style)
			ext := readPlan(t, s, nil)
			count, shares, cash := tally(ext)
			// Six releases were sold at once: these are sales too.
			want := map[string]int{"release": s.Releases, "withheld": s.Releases, "sell": s.Sales + 6, "purchase": s.Purchases, "money": s.Sales + 6}
			for kind, n := range want {
				if count[kind] != n {
					t.Errorf("%s = %d, want %d", kind, count[kind], n)
				}
			}
			if len(count) != len(want) {
				t.Errorf("entries = %v, want %v", count, want)
			}
			if !shares.Equal(s.Closing) || !cash.IsZero() {
				t.Errorf("shares = %s, cash = %s, want %s and 0", shares, cash, s.Closing)
			}
			for _, r := range ext.Rows {
				if r.Symbol != "" && (r.Symbol != tc.symbol || (r.Security != "") != tc.named) || r.Reference != "" {
					t.Fatalf("row %+v, want symbol %s", r, tc.symbol)
				}
			}
			if len(ext.Positions) != 1 || ext.Positions[0].Symbol != tc.symbol || !ext.Positions[0].Quantity.Equal(s.Closing) {
				t.Errorf("positions = %+v", ext.Positions)
			}
			if len(ext.Statement.Issues) > 0 {
				t.Errorf("issues = %+v", ext.Statement.Issues)
			}
			if checked, notices := ingestion.CheckTotals(ext); !checked || len(notices) > 0 {
				t.Errorf("checked = %t, notices = %v", checked, notices)
			}
			for _, bank := range s.Bank {
				var arrived decimal.Decimal
				for _, r := range ext.Rows {
					if r.Date.Equal(bank.Day) && r.Amount.IsPositive() && !r.Report() {
						arrived = arrived.Add(r.Amount)
					}
				}
				if !arrived.Equal(decimal.NewFromInt(bank.Shares)) {
					t.Errorf("%s: %s shares arrived, the bank says %d", bank.Day.Format(time.DateOnly), arrived, bank.Shares)
				}
			}
			// Line numbers name a line for good, so a second reading matches.
			again := readPlan(t, s, nil)
			if !slices.EqualFunc(ext.Rows, again.Rows, func(a, b ingestion.ParsedRow) bool {
				return a.Line == b.Line && a.Description == b.Description && a.Date.Equal(b.Date)
			}) {
				t.Error("a second reading numbers the lines in another way")
			}
		})
	}
}

// A table of a security can have a column of cash too. What it hands to the
// table of cash never left the account, and units that are not shares yet are
// no holding.
func TestReadStatement_CashOfAStockTable(t *testing.T) {
	s := planstatement.New(planstatement.Northwind)
	line := func(day, activity, security, quantity, amount string) string {
		return fmt.Sprintf(`{"page":1,"date":%q,"description":%q,"activity":%q,"table":"activity","security":%q,"quantity":%q,"amount":%q,"confidence":1,"source_text":"x"}`,
			day, activity, activity, security, quantity, amount)
	}
	reply := `{"statement":{"account_type":"brokerage","currency":"USD"},"rows":[` + strings.Join([]string{
		line("2026-01-01", "opening", "Cash - USD", "", "10.00"),
		line("2026-03-10", "Cash transfer in", "Cash - USD", "", "90.00"),
		line("2026-03-11", "Transfer out", "Cash - USD", "", "-90.00"),
		line("2026-04-02", "Deposit", "Cash - USD", "", "7.00"),
		line("2026-12-15", "closing", "Cash - USD", "", "17.00"),
		line("2026-01-01", "opening", "Northwind Robotics Inc - NYSE", "5", "0.00"),
		line("2026-03-10", "Dividend", "Northwind Robotics Inc - NYSE", "0.000", "100.00"),
		line("2026-03-10", "Withholding", "Northwind Robotics Inc - NYSE", "", "-6.00"),
		line("2026-03-10", "Cash transfer out", "Northwind Robotics Inc - NYSE", "", "-90.00"),
		line("2026-04-02", "Fee", "Northwind Robotics Inc - NYSE", "", "-7.00"),
		line("2026-12-15", "closing", "Northwind Robotics Inc - NYSE", "5", "-3.00"),
	}, ",") + `],"positions":[{"symbol":"NWRB","name":"Northwind Robotics Inc","asset_kind":"equity","quantity":"5","unvested":"1,250","confidence":1}],"statement_date":"2026-12-15"}`
	ext := readPlan(t, s, func(first, _ int) string {
		if first == 1 {
			return reply
		}
		return `{"rows":[]}`
	})
	var money []string
	for _, r := range ext.Rows {
		if r.Symbol == "" && !r.Report() {
			money = append(money, r.Amount.String())
		}
	}
	if !slices.Equal(money, []string{"-90", "7", "100", "-6", "-7"}) {
		t.Errorf("money = %v, want the dividend, its tax, what was paid out, and a fee and a deposit of one amount", money)
	}
	if _, notices := ingestion.CheckTotals(ext); len(notices) > 0 {
		t.Errorf("notices = %+v", notices)
	}
	// The table proves its own lines, so none asks for a look at the page.
	if slices.ContainsFunc(ext.Statement.Issues, func(i ingestion.StatementIssue) bool { return strings.HasPrefix(i.Code, "source_") }) {
		t.Errorf("issues = %+v", ext.Statement.Issues)
	}
	if len(ext.Positions) != 1 || len(ext.Vesting) != 1 || ext.Vesting[0].Symbol != "NWRB" || ext.Vesting[0].VestedQuantity.String() != "5" || ext.Vesting[0].UnvestedQuantity.String() != "1250" {
		t.Errorf("positions = %+v, unvested = %+v", ext.Positions, ext.Vesting)
	}
}
