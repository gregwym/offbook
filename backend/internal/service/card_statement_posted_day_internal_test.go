package service

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

func postedDay(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// closedLedger agrees with the settlement engine at every statement day of the
// same book, including rows posted later than their transaction date.
func TestClosedLedgerMatchesSettlementOnStatementDays(t *testing.T) {
	posted := func(day string) *time.Time { d := postedDay(t, day); return &d }
	rows := []model.Transaction{
		{ID: 1, Kind: model.KindFlow, Amount: decimal.RequireFromString("95000"), TransactionDate: postedDay(t, "2023-02-25"), PostedDate: posted("2023-02-27")},
		{ID: 2, Kind: model.KindFlow, Amount: decimal.RequireFromString("0.13"), TransactionDate: postedDay(t, "2023-02-28")},
		{ID: 3, Kind: model.KindFlow, Amount: decimal.RequireFromString("-50"), TransactionDate: postedDay(t, "2023-02-27"), PostedDate: posted("2023-03-01")},
		{ID: 4, Kind: model.KindFlow, Amount: decimal.RequireFromString("10"), TransactionDate: postedDay(t, "2023-03-02"), PostedDate: posted("2023-02-28")},
		{ID: 5, Kind: model.KindFlow, Amount: decimal.RequireFromString("-999"), TransactionDate: postedDay(t, "2023-02-20"), Pending: true},
	}
	reports := []model.AccountBalanceObservation{
		{ID: 1, Source: "statement", ReportKind: "opening", AsOf: postedDay(t, "2023-02-27"), ObservedQuantity: decimal.Zero, AssetID: 1},
		{ID: 2, Source: "statement", ReportKind: "closing", AsOf: postedDay(t, "2023-02-28"), ObservedQuantity: decimal.RequireFromString("95000.13"), AssetID: 1},
		{ID: 3, Source: "statement", ReportKind: "closing", AsOf: postedDay(t, "2023-03-02"), ObservedQuantity: decimal.RequireFromString("94960.13"), AssetID: 1},
	}
	b := &balanceBook{
		account: &model.Account{AccountType: "checking"},
		rows:    rows,
		reports: reports,
		listed:  map[int64]map[int64]bool{},
		exports: map[int64]bool{},
	}
	plan := b.plan()
	if plan == nil {
		t.Fatal("no settlement plan")
	}
	if len(plan.adjustments) != 0 {
		t.Fatalf("settlement adjustments = %+v, want none when statements match the ledger", plan.adjustments)
	}
	if !plan.opening.amount.IsZero() {
		t.Errorf("settlement opening = %s, want 0", plan.opening.amount)
	}
	expected := map[string]string{
		"2023-02-26": "0",
		"2023-02-28": "95000.13",
		"2023-03-02": "94960.13",
	}
	for day, want := range expected {
		got := closedLedger(rows, day, nil)
		if !got.Equal(decimal.RequireFromString(want)) {
			t.Errorf("closedLedger(%s) = %s, want %s (same as the settlement engine)", day, got, want)
		}
	}
	if got := closedLedger(rows, "2023-02-28", []int64{2}); !got.Equal(decimal.RequireFromString("95000")) {
		t.Errorf("closedLedger with excluded row = %s, want 95000", got)
	}
	// No posted day on an old row: it counts from its transaction date.
	legacy := []model.Transaction{{ID: 9, Kind: model.KindFlow, Amount: decimal.RequireFromString("50"), TransactionDate: postedDay(t, "2023-02-26")}}
	if got := closedLedger(legacy, "2023-02-26", nil); !got.Equal(decimal.RequireFromString("50")) {
		t.Errorf("closedLedger legacy row = %s, want 50", got)
	}
}
