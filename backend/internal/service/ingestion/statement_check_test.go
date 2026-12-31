package ingestion

import (
	"cmp"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

// A card or loan prints what is owed, so its running balance grows with every
// purchase while the rows are negative.
func TestCheckTotals_RunningBalance(t *testing.T) {
	for _, tc := range []struct {
		name, account, opening string
		after                  [3]string
		wrong                  string
	}{
		{"checking", "checking", "100", [3]string{"80", "", "85"}, ""},
		{"checking, wrong", "checking", "100", [3]string{"80", "", "86"}, "lead to 85"},
		{"card owed as positive", "credit_card", "100", [3]string{"120", "", "115"}, ""},
		{"card owed as negative", "credit_card", "-100", [3]string{"-120", "", "-115"}, ""},
		{"card, wrong", "credit_card", "100", [3]string{"120", "", "116"}, "lead to 115"},
		{"loan", "Loan", "100", [3]string{"120", "110", "115"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext := &Extraction{Statement: &StatementMetadata{AccountType: tc.account, Summary: StatementSummary{Opening: tc.opening}}}
			for i, amount := range []string{"-20", "10", "-5"} {
				row := NewRow(i+1, "2026-05-15", amount, "Row", 1)
				row.BalanceAfter = tc.after[i]
				ext.Rows = append(ext.Rows, row)
			}
			checked, notices := CheckTotals(ext)
			if !checked || len(notices) > 0 != (tc.wrong != "") {
				t.Fatalf("checked %v, notices %+v", checked, notices)
			}
			if tc.wrong != "" && !strings.Contains(notices[0].Message, tc.wrong) {
				t.Errorf("notice %q", notices[0].Message)
			}
		})
	}
}

// A loan lists only the principal of its payments; summary payment totals
// and entry counts are not compared with those principal rows and neither
// raise a difference nor prove them (#1258). Only a printed period principal
// or opening-to-closing change can prove the rows.
func TestCheckTotals_LoanSummaryNotComparedWithPrincipal(t *testing.T) {
	money := func(s string) *decimal.Decimal { return new(decimal.RequireFromString(s)) }
	build := func(summary StatementSummary, period *LoanPeriod) *Extraction {
		return &Extraction{
			Rows:      []ParsedRow{NewRow(1, "2030-03-01", "500.00", "Payment received", 1)},
			Loan:      &LoanDetails{Payments: []LoanPayment{{Date: time.Date(2030, 3, 1, 0, 0, 0, 0, time.UTC), Total: money("3100"), Principal: money("500")}}, PaidInPeriod: period},
			Statement: &StatementMetadata{AccountType: "loan", Summary: summary},
		}
	}
	for _, summary := range []StatementSummary{
		{Debits: "0.00", Credits: "3100.00"},
		{Debits: "0.00", Credits: "500.00"},
		{Debits: "0.00", Credits: "3000.00"},
		{Debits: "3100.00", Credits: "0.00"},
		{Credits: "3100.00"},
		{Net: "3100.00"},
		{Net: "-500.00"},
		{Net: "3000.00"},
		{DebitCount: 1, CreditCount: 1},
	} {
		ext := build(summary, nil)
		if _, notices := CheckTotals(ext); len(notices) > 0 {
			t.Errorf("%+v: notices %+v, want none from summary totals or counts", summary, notices)
		}
		if RowsAddUp(ext) {
			t.Errorf("%+v: summary totals/counts proved the principal rows", summary)
		}
	}
	ext := build(StatementSummary{}, &LoanPeriod{Total: money("3100"), Principal: money("500")})
	if _, notices := CheckTotals(ext); len(notices) > 0 {
		t.Errorf("printed period principal: notices %+v, want none", notices)
	}
	if !RowsAddUp(ext) {
		t.Error("printed period principal matching the principal rows did not prove them")
	}
}

func TestCheckAssets(t *testing.T) {
	units := func(n int64) *decimal.Decimal { return new(decimal.NewFromInt(n)) }
	at := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	held := func(symbol string, opening *decimal.Decimal, closing int64) ParsedPosition {
		return ParsedPosition{Symbol: symbol, AssetKind: "equity", Quantity: decimal.NewFromInt(closing), Opening: opening, AsOf: at}
	}
	row := func(symbol string, amount int64, cash *decimal.Decimal) ParsedRow {
		return ParsedRow{Date: at, Symbol: symbol, Amount: decimal.NewFromInt(amount), Cash: cash, Activity: "transfer"}
	}
	for _, tc := range []struct {
		name             string
		account          string
		opening, closing string // of the cash
		positions        []ParsedPosition
		rows             []ParsedRow
		want             string
	}{
		{"the money of a trade is cash", "brokerage", "100", "20",
			[]ParsedPosition{held("ACME", units(5), 7)}, []ParsedRow{row("ACME", 2, units(-80))}, "ACME matched 1, cash matched 1"},
		{"two lots of one asset", "brokerage", "", "",
			[]ParsedPosition{held("ACME", units(5), 7), held("ACME", units(1), 1)}, []ParsedRow{row("ACME", 2, nil)}, "ACME matched 1"},
		{"one lot without an opening", "brokerage", "", "",
			[]ParsedPosition{held("ACME", units(5), 7), held("ACME", nil, 1)}, []ParsedRow{row("ACME", 2, nil)}, "ACME unchecked 1"},
		{"an asset sold out and not listed", "brokerage", "0", "80", nil, []ParsedRow{row("ACME", -2, units(80))}, "ACME unchecked 1, cash matched 1"},
		{"a row too few", "brokerage", "", "",
			[]ParsedPosition{held("ACME", units(5), 8)}, []ParsedRow{row("ACME", 2, nil)}, "ACME different 1"},
		{"only an account value is printed", "brokerage", "", "900",
			[]ParsedPosition{held("ACME", units(5), 5)}, []ParsedRow{row("", 10, nil)}, "ACME matched 0, cash unchecked 1"},
		// A deposit account now checks its printed opening and closing too.
		{"a bank account", "checking", "100", "90", nil, []ParsedRow{row("", -10, nil)}, "cash matched 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext := &Extraction{Rows: tc.rows, Positions: tc.positions, Statement: &StatementMetadata{AccountType: tc.account, Summary: StatementSummary{Opening: tc.opening, Closing: tc.closing}}}
			var got []string
			for _, c := range CheckAssets(ext) {
				got = append(got, fmt.Sprint(cmp.Or(c.Asset, "cash"), " ", c.State, " ", c.Rows))
			}
			if strings.Join(got, ", ") != tc.want {
				t.Errorf("checks = %v, want %s", got, tc.want)
			}
		})
	}
}

// Non-loan statements keep checking entry counts against their rows.
func TestCheckTotals_NonLoanCountsStillChecked(t *testing.T) {
	for _, account := range []string{"checking", "credit_card", "investment"} {
		t.Run(account, func(t *testing.T) {
			ext := &Extraction{
				Rows: []ParsedRow{
					NewRow(1, "2026-05-15", "10.00", "In one", 1),
					NewRow(2, "2026-05-16", "5.00", "In two", 1),
				},
				Statement: &StatementMetadata{AccountType: account, Summary: StatementSummary{CreditCount: 1}},
			}
			checked, notices := CheckTotals(ext)
			if !checked || len(notices) != 1 {
				t.Fatalf("checked=%v notices=%+v, want one count notice", checked, notices)
			}
			if !strings.Contains(notices[0].Message, "counts 1 entries of money in, but 2 were read") {
				t.Errorf("notice = %q", notices[0].Message)
			}
		})
	}
}
