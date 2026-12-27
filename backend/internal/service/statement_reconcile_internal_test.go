package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

func statementExt(rows []ingestion.ParsedRow, summary ingestion.StatementSummary, accountType string) *ingestion.Extraction {
	return &ingestion.Extraction{
		Source: "pdf",
		Rows:   rows,
		Statement: &ingestion.StatementMetadata{
			AccountType: accountType,
			PageCount:   1,
			Summary:     summary,
		},
	}
}

func TestReconcileStructuredStatementSignedEvidence(t *testing.T) {
	rows := []ingestion.ParsedRow{
		ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.98),
		ingestion.NewRow(2, "2026-05-16", "-12.00", "Books", 0.98),
	}
	good := statementExt(rows, ingestion.StatementSummary{
		Opening: "100.00", Net: "-16.50", Closing: "83.50",
	}, "checking")
	res := &ImportResult{}
	reconcile(res, good)
	if res.Reconciled == nil || !*res.Reconciled || res.RowSum != "-16.5" {
		t.Fatalf("signed matching statement = %+v", res)
	}

	// Flipped row signs must not pass by absolute equality with doc_totals.
	flipped := statementExt(rows, ingestion.StatementSummary{
		Opening: "100.00", Net: "-16.50", Closing: "83.50",
	}, "checking")
	flipped.Rows = []ingestion.ParsedRow{
		ingestion.NewRow(1, "2026-05-15", "4.50", "Coffee", 0.98),
		ingestion.NewRow(2, "2026-05-16", "12.00", "Books", 0.98),
	}
	flipped.DocTotals = []string{"-16.50"}
	res = &ImportResult{}
	reconcile(res, flipped)
	if res.Reconciled == nil || *res.Reconciled {
		t.Fatalf("flipped signs reconciled: %+v", res)
	}

	// Arbitrary doc_totals without structured signed evidence do not claim a match.
	arbitrary := statementExt(rows, ingestion.StatementSummary{}, "checking")
	arbitrary.DocTotals = []string{"16.50"}
	res = &ImportResult{}
	reconcile(res, arbitrary)
	if res.Reconciled != nil {
		t.Fatalf("doc_totals alone produced a match: %v", *res.Reconciled)
	}

	// Paired same-net omission: one +20 credit and one -20 debit omitted.
	// Gross income/expense summary still proves the omission even though no
	// per-row running balances are present. The complete set passes.
	completeRows := append(append([]ingestion.ParsedRow{}, rows...),
		ingestion.NewRow(3, "2026-05-17", "20.00", "Transfer in", 0.98),
		ingestion.NewRow(4, "2026-05-18", "-20.00", "Transfer out", 0.98),
	)
	gross := ingestion.StatementSummary{
		Opening: "100.00", Net: "-16.50", Closing: "83.50",
		Debits: "36.50", Credits: "20.00", DebitCount: 3, CreditCount: 1,
	}
	complete := statementExt(completeRows, gross, "checking")
	res = &ImportResult{}
	reconcile(res, complete)
	if res.Reconciled == nil || !*res.Reconciled {
		t.Fatalf("complete statement with gross summary = %+v", res)
	}
	pairedOmission := statementExt(rows, gross, "checking")
	res = &ImportResult{}
	reconcile(res, pairedOmission)
	if res.Reconciled == nil || *res.Reconciled {
		t.Fatalf("same-net paired omission reconciled: %+v", res)
	}

	// Missing per-row balances still carry the balance forward for later rows.
	withPartialBalances := []ingestion.ParsedRow{
		ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.98),
		ingestion.NewRow(2, "2026-05-16", "-12.00", "Books", 0.98),
		ingestion.NewRow(3, "2026-05-17", "2.00", "Refund", 0.98),
	}
	withPartialBalances[0].BalanceAfter = "95.50"
	withPartialBalances[2].BalanceAfter = "85.50"
	partial := statementExt(withPartialBalances, ingestion.StatementSummary{
		Opening: "100.00", Net: "-14.50", Closing: "85.50",
	}, "checking")
	res = &ImportResult{}
	reconcile(res, partial)
	if res.Reconciled == nil || !*res.Reconciled {
		t.Fatalf("partial running balances = %+v", res)
	}
	brokenPartial := statementExt(withPartialBalances, ingestion.StatementSummary{
		Opening: "100.00", Net: "-14.50", Closing: "85.50",
	}, "checking")
	broken := append([]ingestion.ParsedRow{}, withPartialBalances...)
	broken[2].BalanceAfter = "97.50" // ignores the unprinted middle row
	brokenPartial.Rows = broken
	res = &ImportResult{}
	reconcile(res, brokenPartial)
	if res.Reconciled == nil || *res.Reconciled {
		t.Fatalf("broken partial balance chain reconciled: %+v", res)
	}

	// Credit cards may print charges as positive while rows are signed
	// negative = money out; both budget and card semantics stay accepted.
	cardRows := []ingestion.ParsedRow{
		ingestion.NewRow(1, "2026-05-15", "-12.00", "Shop", 0.98),
		ingestion.NewRow(2, "2026-05-20", "5.00", "Payment", 0.98),
	}
	card := statementExt(cardRows, ingestion.StatementSummary{
		Opening: "100.00", Net: "7.00", Closing: "107.00",
	}, "credit_card")
	res = &ImportResult{}
	reconcile(res, card)
	if res.Reconciled == nil || !*res.Reconciled {
		t.Fatalf("credit card semantics = %+v", res)
	}

	// The money of a trade is cash. The units and the account total are not.
	brokerRows := []ingestion.ParsedRow{
		ingestion.NewRow(1, "2026-05-15", "-4.50", "Fee", 0.98),
		ingestion.WithActivity(ingestion.NewRow(2, "2026-05-16", "-1000.00", "Buy VTI", 0.98), "buy", "VTI", "fund", "10", "-1000.00", "Buy VTI"),
	}
	total := decimal.NewFromInt(5000)
	broker := statementExt(brokerRows, ingestion.StatementSummary{
		Opening: "1100.00", Net: "-1004.50", Closing: "95.50",
	}, "brokerage")
	at := time.Date(2026, 5, 31, 0, 0, 0, 0, time.UTC)
	broker.ClosingBalance = &total
	broker.ClosingBalanceAt = &at
	broker.Positions = []ingestion.ParsedPosition{{Line: 1, Symbol: "VTI", AssetKind: "fund", Quantity: decimal.NewFromInt(12), AsOf: at, Confidence: 0.98}}
	for _, tc := range []struct {
		opening *decimal.Decimal // of the fund
		want    *bool
	}{{nil, nil}, {new(decimal.NewFromInt(2)), new(true)}, {new(decimal.NewFromInt(3)), new(false)}} {
		broker.Positions[0].Opening = tc.opening
		res = &ImportResult{}
		reconcile(res, broker)
		if fmt.Sprint(res.Reconciled != nil, tc.want != nil && *tc.want) != fmt.Sprint(tc.want != nil, res.Reconciled != nil && *res.Reconciled) || res.RowSum != "-1004.5" {
			t.Fatalf("brokerage with opening %v = %+v", tc.opening, res)
		}
	}
}

func TestStructuredReconcileZeroNet(t *testing.T) {
	rows := []ingestion.ParsedRow{
		ingestion.NewRow(1, "2026-05-15", "-10.00", "Out", 0.98),
		ingestion.NewRow(2, "2026-05-16", "10.00", "In", 0.98),
	}
	ext := statementExt(rows, ingestion.StatementSummary{Opening: "50.00", Net: "0", Closing: "50.00"}, "checking")
	res := &ImportResult{}
	reconcile(res, ext)
	if res.Reconciled == nil || !*res.Reconciled {
		t.Fatalf("zero net statement = %+v", res)
	}
	extBad := statementExt(rows[:1], ingestion.StatementSummary{Opening: "50.00", Net: "0", Closing: "50.00"}, "checking")
	res = &ImportResult{}
	reconcile(res, extBad)
	if res.Reconciled == nil || *res.Reconciled {
		t.Fatalf("zero net with missing inflow reconciled: %+v", res)
	}
}
