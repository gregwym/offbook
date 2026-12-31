package service_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// printedBank builds a synthetic checking statement that prints its own
// opening and closing balance, with rows like "2026-02-10 -30 Food".
func printedBank(start, end, opening, closing string, rows ...string) *ingestion.Extraction {
	ext := &ingestion.Extraction{Source: "pdf"}
	for i, line := range rows {
		part := strings.SplitN(line, " ", 3)
		ext.Rows = append(ext.Rows, ingestion.NewRow(i+1, part[0], part[1], part[2], 1))
	}
	open, close := decimal.RequireFromString(opening), decimal.RequireFromString(closing)
	endDay, _ := time.Parse(time.DateOnly, end)
	ext.Statement = &ingestion.StatementMetadata{
		AccountType: "checking", PageCount: 1, ProcessedPages: 1,
		PeriodStart: start, PeriodEnd: end, ClosingDate: end,
		Pages: []ingestion.StatementPage{{Page: 1, Complete: true}},
		Summary: ingestion.StatementSummary{
			Opening: opening, Closing: closing, Net: close.Sub(open).String(),
		},
	}
	ext.ClosingBalance, ext.ClosingBalanceAt = &close, &endDay
	return ext
}

func (b *statementBook) openingRow() model.Transaction {
	b.Helper()
	var row model.Transaction
	if err := b.db.Where("account_id = ? AND kind = ? AND deleted_at IS NULL", b.aid, model.KindOpeningBalance).First(&row).Error; err != nil {
		b.Fatal(err)
	}
	return row
}

func (b *statementBook) report() *service.ReconciliationReport {
	b.Helper()
	report, err := service.NewReconciliationService(repository.NewTransactionRepository(b.db), repository.NewBalanceObservationRepository(b.db),
		repository.NewAccountRepository(b.db), 0.01).WithDB(b.db).Report(context.Background(), b.uid, b.aid)
	b.ok(err)
	return report
}

func (b *statementBook) importPrinted(name string, ext *ingestion.Extraction) (*service.ImportResult, *service.ImportResult) {
	b.Helper()
	return b.importPrintedReview(name, ext, service.ImportReview{})
}

func (b *statementBook) importPrintedReview(name string, ext *ingestion.Extraction, review service.ImportReview) (*service.ImportResult, *service.ImportResult) {
	b.Helper()
	preview, committed := previewAndCommitAutoLink(b.T, b.svc, b.uid, b.aid, name, ext, review)
	b.consistent()
	return preview, committed
}

const ledgerThroughMarch = "Date,Description,Amount,Balance\n" +
	"2026-02-10,Food,-30.00,170.00\n" +
	"2026-02-20,Pay,50.00,220.00\n" +
	"2026-03-01,Fee,-5.00,215.00\n"

// 1. A printed opening that agrees with the ledger is the opening and nothing
// is flagged.
func TestStatementOpeningMatchesLedger(t *testing.T) {
	b := newStatementBook(t)
	b.add("ledger.csv", mustExtract(t, ledgerThroughMarch))
	preview, _ := b.importPrinted("feb", printedBank("2026-02-01", "2026-02-28", "200.00", "220.00",
		"2026-02-10 -30.00 Food", "2026-02-20 50.00 Pay"))
	if d := preview.Balance.Differences; len(d) != 0 {
		t.Errorf("preview differences = %+v, want none", d)
	}
	if got := b.openingRow().Amount; !got.Equal(decimal.RequireFromString("200")) {
		t.Errorf("opening = %s, want 200", got)
	}
	if total := b.total(); !total.Equal(decimal.RequireFromString("215")) {
		t.Errorf("current balance = %s, want 215", total)
	}
	if d := b.report().StatementDifferences; len(d) != 0 {
		t.Errorf("reconciliation differences = %+v, want none", d)
	}
}

// Entries before the first statement belong to its printed opening; the
// account opening is what remains before them, with no adjustment or difference.
func TestStatementOpeningPriorActivity(t *testing.T) {
	b := newStatementBook(t)
	b.add("jan.csv", mustExtract(t, "Date,Description,Amount\n2026-01-15,Pay,100.00\n"))
	preview, _ := b.importPrinted("feb", printedBank("2026-02-01", "2026-02-28", "1000.00", "1000.00",
		"2026-02-10 -30.00 Food", "2026-02-20 30.00 Refund"))
	if d := preview.Balance.Differences; len(d) != 0 {
		t.Errorf("preview differences = %+v, want none", d)
	}
	if got := b.openingRow().Amount; !got.Equal(decimal.RequireFromString("900")) {
		t.Errorf("opening = %s, want printed opening less January 100 = 900", got)
	}
	if total := b.total(); !total.Equal(decimal.RequireFromString("1000")) {
		t.Errorf("current balance = %s, want 1000", total)
	}
	if d := b.report().StatementDifferences; len(d) != 0 {
		t.Errorf("reconciliation differences = %+v, want none", d)
	}
	var adjustments int64
	b.ok(b.db.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND deleted_at IS NULL", b.aid, model.KindAdjustment).Count(&adjustments).Error)
	if adjustments != 0 {
		t.Errorf("adjustments = %d, want none", adjustments)
	}
}

// 2. A transaction the statement does not list is visible at the statement's
// close; the opening is not raised to hide it.
func TestStatementOpeningShowsDifference(t *testing.T) {
	b := newStatementBook(t)
	b.add("ledger.csv", mustExtract(t, ledgerThroughMarch))
	extraDay, _ := time.Parse(time.DateOnly, "2026-02-15")
	if _, err := b.svc.Create(t.Context(), b.uid, service.CreateTransactionInput{
		AccountID: b.aid, Amount: decimal.NewFromInt(-5000), Description: new("Duplicate transfer"), TransactionDate: extraDay,
	}); err != nil {
		t.Fatal(err)
	}
	preview, _ := b.importPrintedReview("feb", printedBank("2026-02-01", "2026-02-28", "200.00", "220.00",
		"2026-02-10 -30.00 Food", "2026-02-20 50.00 Pay"), service.ImportReview{LeaveOut: []int64{}})
	diffs := preview.Balance.Differences
	if len(diffs) != 1 {
		t.Fatalf("preview differences = %+v, want one", diffs)
	}
	d := diffs[0]
	if d.Day.Format(time.DateOnly) != "2026-02-28" || !d.Reported.Equal(decimal.RequireFromString("220")) ||
		!d.Ledger.Equal(decimal.RequireFromString("-4780")) || !d.Difference.Equal(decimal.RequireFromString("5000")) {
		t.Errorf("difference = %+v, want 2026-02-28 reported 220 ledger -4780 difference 5000", d)
	}
	if got := b.openingRow(); !got.Amount.Equal(decimal.RequireFromString("200")) {
		t.Errorf("opening = %s, want 200 (not raised to hide the difference)", got.Amount)
	}
	if total := b.total(); !total.Equal(decimal.RequireFromString("215")) {
		t.Errorf("current balance = %s, want latest reported 215", total)
	}
	report := b.report()
	if len(report.StatementDifferences) != 1 {
		t.Fatalf("reconciliation differences = %+v, want one", report.StatementDifferences)
	}
	if rd := report.StatementDifferences[0]; rd.Day.Format(time.DateOnly) != "2026-02-28" || !rd.Difference.Equal(decimal.RequireFromString("5000")) ||
		!rd.Reported.Equal(decimal.RequireFromString("220")) || !rd.Ledger.Equal(decimal.RequireFromString("-4780")) {
		t.Errorf("reconciliation difference = %+v, want same as preview", rd)
	}
	found := false
	for _, cp := range report.Checkpoints {
		if cp.ReportKind == "closing" && cp.AsOf.Format(time.DateOnly) == "2026-02-28" {
			found = true
			if !cp.Delta.Equal(decimal.RequireFromString("5000")) || !cp.PriorFold.Equal(decimal.RequireFromString("-4780")) || !cp.ObservedQuantity.Equal(decimal.RequireFromString("220")) {
				t.Errorf("checkpoint = %+v, want reported 220, transactions -4780, difference 5000", cp)
			}
		}
	}
	if !found {
		t.Errorf("no closing checkpoint on 2026-02-28: %+v", report.Checkpoints)
	}
}

// 3. Removing the extra transaction clears the hint and leaves the printed opening.
func TestStatementOpeningClearsAfterFix(t *testing.T) {
	b := newStatementBook(t)
	b.add("ledger.csv", mustExtract(t, ledgerThroughMarch))
	extraDay, _ := time.Parse(time.DateOnly, "2026-02-15")
	extra, err := b.svc.Create(t.Context(), b.uid, service.CreateTransactionInput{
		AccountID: b.aid, Amount: decimal.NewFromInt(-5000), Description: new("Duplicate transfer"), TransactionDate: extraDay,
	})
	if err != nil {
		t.Fatal(err)
	}
	b.importPrintedReview("feb", printedBank("2026-02-01", "2026-02-28", "200.00", "220.00",
		"2026-02-10 -30.00 Food", "2026-02-20 50.00 Pay"), service.ImportReview{LeaveOut: []int64{}})
	b.ok(b.svc.SoftDelete(t.Context(), b.uid, extra.ID))
	b.consistent()
	if got := b.openingRow().Amount; !got.Equal(decimal.RequireFromString("200")) {
		t.Errorf("opening after removing extra = %s, want 200", got)
	}
	if total := b.total(); !total.Equal(decimal.RequireFromString("215")) {
		t.Errorf("current balance after removing extra = %s, want 215", total)
	}
	if d := b.report().StatementDifferences; len(d) != 0 {
		t.Errorf("reconciliation differences after removing extra = %+v, want none", d)
	}
}

func TestStatementOpeningAnyOrder(t *testing.T) {
	files := []struct {
		name string
		ext  *ingestion.Extraction
	}{
		{"jan", printedBank("2026-01-01", "2026-01-31", "1000.00", "1150.00", "2026-01-05 -50.00 Food", "2026-01-20 200.00 Pay")},
		{"feb", printedBank("2026-02-01", "2026-02-28", "1150.00", "1250.00", "2026-02-03 -100.00 Food", "2026-02-20 200.00 Pay")},
		{"mar", printedBank("2026-03-01", "2026-03-31", "1250.00", "1220.00", "2026-03-09 -30.00 Food")},
	}
	for _, order := range permutations(len(files)) {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			b := newStatementBook(t)
			for _, i := range order {
				b.importPrinted(files[i].name, files[i].ext)
			}
			if got := b.openingRow().Amount; !got.Equal(decimal.RequireFromString("1000")) {
				t.Errorf("opening = %s, want earliest printed opening 1000", got)
			}
			if total := b.total(); !total.Equal(decimal.RequireFromString("1220")) {
				t.Errorf("current balance = %s, want 1220", total)
			}
			var flows int64
			b.ok(b.db.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND deleted_at IS NULL", b.aid, model.KindFlow).Count(&flows).Error)
			if flows != 5 {
				t.Errorf("flows = %d, want 5", flows)
			}
			if d := b.report().StatementDifferences; len(d) != 0 {
				t.Errorf("differences = %+v, want none", d)
			}
		})
	}
}

func TestStatementOpeningMissingMonth(t *testing.T) {
	b := newStatementBook(t)
	b.add("ledger.csv", mustExtract(t, "Date,Description,Amount,Balance\n2026-03-05,Food,-30.00,90.00\n2026-03-20,Pay,40.00,130.00\n"))
	jan, _ := b.importPrinted("jan", printedBank("2026-01-01", "2026-01-31", "100.00", "110.00", "2026-01-05 -20.00 Food", "2026-01-20 30.00 Pay"))
	if len(jan.Balance.Differences) != 1 {
		t.Fatalf("jan import differences = %+v, want missing-month difference", jan.Balance.Differences)
	}
	if d := jan.Balance.Differences[0]; d.MissingFrom == nil || d.MissingTo == nil || d.MissingFrom.Format(time.DateOnly) != "2026-02-01" || d.MissingTo.Format(time.DateOnly) != "2026-03-04" {
		t.Errorf("preview missing span = %v..%v, want 2026-02-01..2026-03-04", d.MissingFrom, d.MissingTo)
	}
	if got := b.total(); !got.Equal(decimal.RequireFromString("130")) {
		t.Errorf("current balance = %s, want latest reported 130", got)
	}
	if got := b.openingRow().Amount; !got.Equal(decimal.RequireFromString("100")) {
		t.Errorf("opening = %s, want printed 100", got)
	}
	report := b.report()
	if len(report.StatementDifferences) != 1 {
		var adj []model.Transaction
		b.db.Where("account_id = ? AND kind = ?", b.aid, model.KindAdjustment).Find(&adj)
		for _, a := range adj {
			t.Logf("adj id=%d day=%s amt=%s cause=%v", a.ID, a.TransactionDate.Format(time.DateOnly), a.Amount, a.CausedByObservationID)
		}
		for _, cp := range report.Checkpoints {
			t.Logf("cp id=%d kind=%q reportkind=%q asof=%s obs=%s delta=%s tx=%v", cp.ObservationID, cp.Kind, cp.ReportKind, cp.AsOf.Format(time.DateOnly), cp.ObservedQuantity, cp.Delta, cp.TransactionID)
		}
		var obs []model.AccountBalanceObservation
		b.db.Where("account_id = ?", b.aid).Find(&obs)
		for _, o := range obs {
			t.Logf("obs id=%d kind=%q job=%v asset=%d asof=%s qty=%s", o.ID, o.ReportKind, o.ImportJobID, o.AssetID, o.AsOf.Format(time.DateOnly), o.ObservedQuantity)
		}
		t.Fatalf("reconciliation differences = %+v, want one", report.StatementDifferences)
	}
	d := report.StatementDifferences[0]
	if d.MissingFrom == nil || d.MissingTo == nil || d.MissingFrom.Format(time.DateOnly) != "2026-02-01" || d.MissingTo.Format(time.DateOnly) != "2026-03-04" {
		t.Errorf("missing span = %v..%v, want 2026-02-01..2026-03-04", d.MissingFrom, d.MissingTo)
	}
	feb, _ := b.importPrinted("feb", printedBank("2026-02-01", "2026-02-28", "110.00", "120.00", "2026-02-10 -20.00 Food", "2026-02-20 30.00 Pay"))
	if len(feb.Balance.Differences) != 0 {
		t.Errorf("feb import differences = %+v, want none after filling the gap", feb.Balance.Differences)
	}
	if d := b.report().StatementDifferences; len(d) != 0 {
		t.Errorf("reconciliation differences after filling gap = %+v, want none", d)
	}
	if got := b.openingRow().Amount; !got.Equal(decimal.RequireFromString("100")) {
		t.Errorf("opening after filling gap = %s, want earliest printed 100", got)
	}
	if got := b.total(); !got.Equal(decimal.RequireFromString("130")) {
		t.Errorf("current balance after filling gap = %s, want 130", got)
	}
}

func TestStatementOpeningUndo(t *testing.T) {
	b := newStatementBook(t)
	b.add("ledger.csv", mustExtract(t, ledgerThroughMarch))
	before := b.report()
	_, feb := b.importPrinted("feb", printedBank("2026-02-01", "2026-02-28", "200.00", "220.00",
		"2026-02-10 -30.00 Food", "2026-02-20 50.00 Pay"))
	_, err := b.svc.UndoImport(t.Context(), b.uid, *feb.JobID)
	b.ok(err)
	b.consistent()
	if got := b.openingRow().Amount; !got.Equal(decimal.RequireFromString("200")) {
		t.Errorf("opening after undo = %s, want before 200", got)
	}
	after := b.report()
	if len(after.StatementDifferences) != len(before.StatementDifferences) {
		t.Errorf("differences after undo = %+v, before = %+v", after.StatementDifferences, before.StatementDifferences)
	}
	if got := b.total(); !got.Equal(decimal.RequireFromString("215")) {
		t.Errorf("current balance after undo = %s, want 215", got)
	}
}

// An entry before the statement's period also shows at the opening day, and
// the opening stays the printed one.
func TestStatementOpeningBeforePeriod(t *testing.T) {
	b := newStatementBook(t)
	b.add("ledger.csv", mustExtract(t, ledgerThroughMarch))
	// A December closing is another balance basis; the January entry conflicts
	// with it and shows at the opening day.
	b.add("dec", statementFile{"", "200", "2025-12-31", nil}.extraction())
	early, _ := time.Parse(time.DateOnly, "2026-01-15")
	if _, err := b.svc.Create(t.Context(), b.uid, service.CreateTransactionInput{
		AccountID: b.aid, Amount: decimal.NewFromInt(-5000), Description: new("Duplicate transfer"), TransactionDate: early,
	}); err != nil {
		t.Fatal(err)
	}
	preview, _ := b.importPrinted("feb", printedBank("2026-02-01", "2026-02-28", "200.00", "220.00",
		"2026-02-10 -30.00 Food", "2026-02-20 50.00 Pay"))
	if len(preview.Balance.Differences) != 1 {
		t.Fatalf("preview differences = %+v, want opening-day difference", preview.Balance.Differences)
	}
	d := preview.Balance.Differences[0]
	if d.Kind != "opening" || d.Day.Format(time.DateOnly) != "2026-02-01" || !d.Reported.Equal(decimal.RequireFromString("200")) ||
		!d.Ledger.Equal(decimal.RequireFromString("-4800")) || !d.Difference.Equal(decimal.RequireFromString("5000")) {
		t.Errorf("difference = %+v, want opening 2026-02-01 reported 200 ledger -4800 difference 5000", d)
	}
	if got := b.openingRow().Amount; !got.Equal(decimal.RequireFromString("200")) {
		t.Errorf("opening = %s, want 200", got)
	}
	if total := b.total(); !total.Equal(decimal.RequireFromString("215")) {
		t.Errorf("current balance = %s, want 215", total)
	}
	report := b.report()
	if len(report.StatementDifferences) != 1 || !report.StatementDifferences[0].Difference.Equal(decimal.RequireFromString("5000")) ||
		report.StatementDifferences[0].Day.Format(time.DateOnly) != "2026-02-01" {
		t.Errorf("reconciliation differences = %+v, want opening-day 5000", report.StatementDifferences)
	}
	found := false
	for _, cp := range report.Checkpoints {
		if cp.ReportKind == "opening" && cp.AsOf.Format(time.DateOnly) == "2026-02-01" {
			found = true
			if !cp.Delta.Equal(decimal.RequireFromString("5000")) || !cp.PriorFold.Equal(decimal.RequireFromString("-4800")) {
				t.Errorf("opening checkpoint = %+v, want delta 5000 prior -4800", cp)
			}
		}
	}
	if !found {
		t.Errorf("no opening checkpoint: %+v", report.Checkpoints)
	}
}

// The difference follows entries added later.
func TestStatementOpeningDifferenceFollowsEntries(t *testing.T) {
	b := newStatementBook(t)
	b.add("ledger.csv", mustExtract(t, ledgerThroughMarch))
	preview, _ := b.importPrinted("feb", printedBank("2026-02-01", "2026-02-28", "200.00", "220.00",
		"2026-02-10 -30.00 Food", "2026-02-20 50.00 Pay"))
	if len(preview.Balance.Differences) != 0 {
		t.Fatalf("preview differences = %+v, want none", preview.Balance.Differences)
	}
	day, _ := time.Parse(time.DateOnly, "2026-02-15")
	if _, err := b.svc.Create(t.Context(), b.uid, service.CreateTransactionInput{
		AccountID: b.aid, Amount: decimal.NewFromInt(-5000), Description: new("Late duplicate"), TransactionDate: day,
	}); err != nil {
		t.Fatal(err)
	}
	b.consistent()
	if d := b.report().StatementDifferences; len(d) != 1 || !d[0].Difference.Equal(decimal.RequireFromString("5000")) || d[0].Day.Format(time.DateOnly) != "2026-02-28" {
		t.Errorf("differences after adding entry = %+v, want 5000 on 2026-02-28", d)
	}
	if got := b.openingRow().Amount; !got.Equal(decimal.RequireFromString("200")) {
		t.Errorf("opening after adding entry = %s, want 200", got)
	}
	if total := b.total(); !total.Equal(decimal.RequireFromString("215")) {
		t.Errorf("current balance after adding entry = %s, want 215", total)
	}
}

// 3 (later changes). An opening the owner confirmed is not changed by
// statements that print only a closing; a statement that prints its opening is.
func TestStatementOpeningOwnerConfirmed(t *testing.T) {
	b := newStatementBook(t)
	b.add("ledger.csv", mustExtract(t, ledgerThroughMarch))
	opening := b.openingRow()
	confirmed := decimal.RequireFromString("210")
	if _, err := b.svc.Update(t.Context(), b.uid, opening.ID, service.UpdateTransactionInput{Amount: &confirmed}); err != nil {
		t.Fatal(err)
	}
	extraDay, _ := time.Parse(time.DateOnly, "2026-02-15")
	if _, err := b.svc.Create(t.Context(), b.uid, service.CreateTransactionInput{
		AccountID: b.aid, Amount: decimal.NewFromInt(-10), Description: new("Later entry"), TransactionDate: extraDay,
	}); err != nil {
		t.Fatal(err)
	}
	if got := b.openingRow().Amount; !got.Equal(confirmed) {
		t.Errorf("confirmed opening after adding entry = %s, want 210", got)
	}
	b.importPrinted("feb", printedBank("2026-02-01", "2026-02-28", "200.00", "220.00",
		"2026-02-10 -30.00 Food", "2026-02-20 50.00 Pay"))
	if got := b.openingRow().Amount; !got.Equal(decimal.RequireFromString("200")) {
		t.Errorf("opening after printed statement = %s, want printed 200", got)
	}
}

// Undoing a printed statement restores the opening the owner had confirmed.
func TestStatementOpeningRestoresConfirmedOpening(t *testing.T) {
	b := newStatementBook(t)
	b.add("ledger.csv", mustExtract(t, ledgerThroughMarch))
	opening := b.openingRow()
	confirmed := decimal.RequireFromString("210")
	if _, err := b.svc.Update(t.Context(), b.uid, opening.ID, service.UpdateTransactionInput{Amount: &confirmed}); err != nil {
		t.Fatal(err)
	}
	extraDay, _ := time.Parse(time.DateOnly, "2026-02-15")
	if _, err := b.svc.Create(t.Context(), b.uid, service.CreateTransactionInput{
		AccountID: b.aid, Amount: decimal.NewFromInt(-10), Description: new("Later entry"), TransactionDate: extraDay,
	}); err != nil {
		t.Fatal(err)
	}
	before := b.openingRow()
	_, feb := b.importPrinted("feb", printedBank("2026-02-01", "2026-02-28", "200.00", "220.00",
		"2026-02-10 -30.00 Food", "2026-02-20 50.00 Pay"))
	if got := b.openingRow(); !got.Amount.Equal(decimal.RequireFromString("200")) {
		t.Fatalf("opening after printed statement = %s, want 200", got.Amount)
	}
	_, err := b.svc.UndoImport(t.Context(), b.uid, *feb.JobID)
	b.ok(err)
	b.consistent()
	after := b.openingRow()
	if !after.Amount.Equal(confirmed) || after.AcknowledgedAt == nil || !after.TransactionDate.Equal(before.TransactionDate) {
		t.Errorf("opening after undo = %+v, want owner-confirmed 210 on %s", after, before.TransactionDate.Format(time.DateOnly))
	}
	if got := b.total(); !got.Equal(decimal.RequireFromString("215")) {
		t.Errorf("current balance after undo = %s, want 215", got)
	}
}

// A second statement of the same period keeps its own printed opening when
// the first one is undone.
func TestStatementOpeningDuplicatePeriodUndo(t *testing.T) {
	b := newStatementBook(t)
	b.add("ledger.csv", mustExtract(t, ledgerThroughMarch))
	_, first := b.importPrinted("feb-a", printedBank("2026-02-01", "2026-02-28", "200.00", "220.00",
		"2026-02-10 -30.00 Food", "2026-02-20 50.00 Pay"))
	_, second := b.importPrinted("feb-b", printedBank("2026-02-01", "2026-02-28", "200.00", "220.00",
		"2026-02-10 -30.00 Food", "2026-02-20 50.00 Pay"))
	_, err := b.svc.UndoImport(t.Context(), b.uid, *first.JobID)
	b.ok(err)
	b.consistent()
	var opens []model.AccountBalanceObservation
	b.ok(b.db.Where("account_id = ? AND source = 'statement' AND report_kind = 'opening'", b.aid).Find(&opens).Error)
	if len(opens) != 1 || opens[0].ImportJobID == nil || *opens[0].ImportJobID != *second.JobID {
		t.Errorf("remaining printed openings = %+v, want one from the second import", opens)
	}
	if got := b.openingRow().Amount; !got.Equal(decimal.RequireFromString("200")) {
		t.Errorf("opening = %s, want 200", got)
	}
	if d := b.report().StatementDifferences; len(d) != 0 {
		t.Errorf("reconciliation differences = %+v, want none", d)
	}
	if got := b.total(); !got.Equal(decimal.RequireFromString("215")) {
		t.Errorf("current balance = %s, want 215", got)
	}
}
