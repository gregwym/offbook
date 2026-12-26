package ai

import (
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
			if !slices.EqualFunc(ext.Rows, again.Rows, func(a, b ingestion.ParsedRow) bool { return a.Line == b.Line && a.Description == b.Description && a.Date.Equal(b.Date) }) {
				t.Error("a second reading numbers the lines in another way")
			}
		})
	}
}
