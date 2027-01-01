package service_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// referencedStatement is a checking statement whose printed totals prove its
// rows. Each row is day, amount, description, reference.
func referencedStatement(t *testing.T, start, end, opening, net, closing string, rows ...[4]string) *ingestion.Extraction {
	t.Helper()
	balance, at, ok := ingestion.ParseClosingBalance(closing, end)
	if !ok {
		t.Fatalf("closing balance %q did not parse", closing)
	}
	page := checkingPage(ingestion.StatementSummary{Opening: opening, Net: net, Closing: closing})
	page.PeriodStart, page.PeriodEnd, page.ClosingDate = start, end, end
	ext := &ingestion.Extraction{Source: "pdf", ClosingBalance: &balance, ClosingBalanceAt: &at, Statement: page}
	for i, r := range rows {
		row := ingestion.NewRow(i+1, r[0], r[1], r[2], 1)
		row.Reference = r[3]
		ext.Rows = append(ext.Rows, row)
	}
	return ext
}

// A bank prints the same company ID on every payment to that company. Reading
// it as the reference of a row must not stop the statements of later months.
func TestImportBatch_CompanyIDSharedByMonthsIsNoTransactionID(t *testing.T) {
	b := newStatementBook(t)
	ctx := context.Background()
	autopay := "Card Autopay PPD ID: 1234500000"
	var views []*service.ImportJobView
	for _, ext := range []*ingestion.Extraction{
		referencedStatement(t, "2026-03-01", "2026-03-31", "1000.00", "-40.00", "960.00",
			[4]string{"2026-03-28", "-40.00", autopay, "PPD ID: 1234500000"}),
		referencedStatement(t, "2026-04-01", "2026-04-30", "960.00", "-55.00", "905.00",
			[4]string{"2026-04-28", "-55.00", autopay, "PPD ID: 1234500000"}),
		// The same amount as in March is still another payment.
		referencedStatement(t, "2026-05-01", "2026-05-31", "905.00", "-40.00", "865.00",
			[4]string{"2026-05-28", "-40.00", autopay, "PPD ID: 1234500000"}),
		// Two equal payments on one day.
		referencedStatement(t, "2026-06-01", "2026-06-30", "865.00", "-20.00", "845.00",
			[4]string{"2026-06-10", "-10.00", "Transfer out Web ID: 99", "Web ID: 99"},
			[4]string{"2026-06-10", "-10.00", "Transfer out Web ID: 99", "Web ID: 99"}),
	} {
		views = append(views, stagedStatement(t, b.svc, b.uid, b.aid, ext))
	}
	// The one-click save: every preview is made again just before its save.
	for i, v := range views {
		fresh, err := b.svc.GetImportJob(ctx, b.uid, v.ID)
		if err != nil {
			t.Fatal(err)
		}
		if fresh.Summary == nil || fresh.Summary.State != service.ImportStateReady {
			t.Fatalf("statement %d is not ready after the earlier ones were saved: %+v", i+1, fresh.Summary)
		}
		if res := commitStatement(t, b.svc, b.uid, fresh); res.InsertedCount != len(fresh.Preview.Rows) {
			t.Errorf("statement %d saved %d of %d rows", i+1, res.InsertedCount, len(fresh.Preview.Rows))
		}
	}
	if n := liveFlows(t, b); n != 5 {
		t.Errorf("%d entries, want 5", n)
	}
	if got := b.total().StringFixed(2); got != "845.00" {
		t.Errorf("balance %s, want 845.00", got)
	}
	b.consistent()

	// Another file that shows a saved payment again adds no second entry.
	again := stagedStatement(t, b.svc, b.uid, b.aid, referencedStatement(t, "2026-05-15", "2026-06-15", "905.00", "-60.00", "845.00",
		[4]string{"2026-05-28", "-40.00", autopay, "PPD ID: 1234500000"},
		[4]string{"2026-06-10", "-10.00", "Transfer out Web ID: 99", "Web ID: 99"},
		[4]string{"2026-06-10", "-10.00", "Transfer out Web ID: 99", "Web ID: 99"}))
	for _, r := range again.Preview.Rows {
		if r.Status != service.ImportDuplicate || r.Match == 0 {
			t.Errorf("overlap line is not recognized: %s", fmt.Sprintf("%+v", r))
		}
	}
}

// A broker prints one number on every entry of a grant or a program.
func TestStatementImport_NumberSharedByInvestmentEntries(t *testing.T) {
	b := newStatementBook(t)
	b.ok(b.db.Exec("UPDATE accounts SET account_type = 'investment' WHERE id = ?", b.aid).Error)
	quarter := func(day, amount string) *ingestion.Extraction {
		row := ingestion.NewRow(1, day, amount, "Interest on cash program 77", 1)
		row.Reference = "77"
		return &ingestion.Extraction{Source: "pdf", Rows: []ingestion.ParsedRow{row}}
	}
	commitStatement(t, b.svc, b.uid, stagedStatement(t, b.svc, b.uid, b.aid, quarter("2026-03-31", "4.00")))
	for _, tc := range []struct {
		day, amount string
		want        service.ImportRowStatus
	}{{"2026-06-30", "5.00", service.ImportNew}, {"2026-03-31", "4.00", service.ImportDuplicate}} {
		rows := stagedStatement(t, b.svc, b.uid, b.aid, quarter(tc.day, tc.amount)).Preview.Rows
		if len(rows) != 1 || rows[0].Status != tc.want || rows[0].Conflict {
			t.Errorf("%s: %+v, want %s", tc.day, rows, tc.want)
		}
	}
}
