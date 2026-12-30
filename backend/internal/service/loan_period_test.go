package service_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// periodLoan builds a loan statement whose only printed breakdown is the
// period total (paid_in_period), with the synthetic July 2031 numbers.
func periodLoan(t *testing.T, paidTotal, paidPrincipal, paidInterest, paidEscrow string, withPeriod bool) *ingestion.Extraction {
	t.Helper()
	extraRow := ingestion.NewRow(1, "2031-06-01", "250.00", "Principal curtailment", 1)
	ext := loanStatementExtraction(t, []ingestion.ParsedRow{extraRow}, "-399250.00", "2031-06-16")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2031-05-17", "2031-06-16", "2031-06-16"
	zero := dptr("0")
	extra := ingestion.LoanPayment{
		Date: *dayptr("2031-06-01"), Total: dptr("250.00"), Principal: dptr("250.00"),
		Interest: zero, Escrow: zero, Fees: zero, Unapplied: zero,
	}
	regular := ingestion.LoanPayment{Date: *dayptr("2031-06-01"), Total: dptr("3100.00")}
	ext.Loan = &ingestion.LoanDetails{Payments: []ingestion.LoanPayment{regular, extra}}
	if withPeriod {
		ext.Loan.PaidInPeriod = &ingestion.LoanPeriod{
			Total: dptr(paidTotal), Principal: dptr(paidPrincipal), Interest: dptr(paidInterest),
			Escrow: dptr(paidEscrow), Fees: dptr("0"), Unapplied: dptr("0"),
		}
	}
	return ext
}

func previewRowAmounts(r *service.ImportResult) []string {
	out := make([]string, 0, len(r.Rows))
	for _, row := range r.Rows {
		out = append(out, row.Amount.String())
	}
	return out
}

func hasRowAmount(r *service.ImportResult, amount string) bool {
	for _, row := range r.Rows {
		if row.Amount.Equal(dec(amount)) {
			return true
		}
	}
	return false
}

func noteText(r *service.ImportResult) string {
	var parts []string
	if r.Loan != nil {
		parts = append(parts, r.Loan.Notes...)
	}
	if r.Statement != nil {
		for _, issue := range r.Statement.Issues {
			if issue.Code == "statement_note" || issue.Code == "loan_payment_mismatch" || issue.Code == "loan_payment_missing" || issue.Code == "loan_principal_mismatch" {
				parts = append(parts, issue.Message)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func hasNoteContaining(r *service.ImportResult, want string) bool {
	return strings.Contains(strings.ToLower(noteText(r)), strings.ToLower(want))
}

// Acceptance 1: a fixed payment and an extra principal payment whose period
// breakdown is printed only as a total: the fixed payment gets the remainder
// and its own principal row; both principal rows file under one category and
// each links to its own payment after import.
func TestLoanPeriod_SupplementFixedPaymentAndParts(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := periodLoan(t, "3350.00", "750.00", "2000.00", "600.00", true)
	doc := docBytes("period-1")
	preview, err := importLoanExt(t, svc, uid, acct, doc, ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Rows) != 4 || !hasRowAmount(preview, "250") || !hasRowAmount(preview, "3100") || !hasRowAmount(preview, "-2000") || !hasRowAmount(preview, "-600") {
		t.Fatalf("preview rows = %s, want the payment groups: receipt 3100, interest -2000, escrow -600 and extra principal 250", previewRowAmounts(preview))
	}
	if preview.Loan == nil || len(preview.Loan.Payments) != 2 {
		t.Fatalf("preview loan = %+v, want two payments", preview.Loan)
	}
	fixed := preview.Loan.Payments[0]
	if fixed.Principal == nil || !fixed.Principal.Equal(dec("500")) ||
		fixed.Interest == nil || !fixed.Interest.Equal(dec("2000")) ||
		fixed.Escrow == nil || !fixed.Escrow.Equal(dec("600")) {
		t.Fatalf("fixed payment breakdown = %+v, want principal 500 interest 2000 escrow 600", fixed)
	}
	if preview.Balance == nil || preview.Balance.Opening == nil || !preview.Balance.Opening.After.Equal(dec("-400000")) {
		t.Fatalf("preview balance = %+v, want opening -400000", preview.Balance)
	}
	if hasNoteContaining(preview, "parts add up") || hasNoteContaining(preview, "principal was not printed") {
		t.Fatalf("preview notes = %q, want no parts-add-up or missing-principal note", noteText(preview))
	}
	if preview.Reconciled == nil || !*preview.Reconciled {
		t.Fatalf("reconciled = %v, want true for row total 750 against period principal 750", preview.Reconciled)
	}
	for _, row := range preview.Rows {
		if row.Amount.Equal(dec("3100")) {
			if !strings.Contains(strings.ToLower(row.SourceText), "period total") || row.SourceLocator == "" {
				t.Errorf("derived receipt row source = %q [%q], want a visible derived source note", row.SourceText, row.SourceLocator)
			}
		}
	}
	var receiptTotal decimal.Decimal
	for _, row := range preview.Rows {
		receiptTotal = receiptTotal.Add(row.Amount)
	}
	if !receiptTotal.Equal(dec("750")) {
		t.Fatalf("preview row net = %s, want 750 principal", receiptTotal)
	}
	saved, err := importLoanExt(t, svc, uid, acct, doc, ext, true)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if saved.InsertedCount != 4 {
		t.Fatalf("inserted = %d, want the four ledger rows of the two payment groups", saved.InsertedCount)
	}
	var pays []model.LoanPayment
	if err := g.Where("account_id = ?", acct).Order("principal").Find(&pays).Error; err != nil {
		t.Fatal(err)
	}
	if len(pays) != 2 {
		t.Fatalf("payments = %+v, want two", pays)
	}
	var cat int64
	for i := range pays {
		p := pays[i]
		var rows []model.Transaction
		if err := g.Where("loan_payment_id = ? AND deleted_at IS NULL", p.ID).Order("id").Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		if p.Principal == nil {
			t.Fatalf("payment %+v has no principal", p)
		}
		var net decimal.Decimal
		for _, tx := range rows {
			net = net.Add(tx.Amount)
		}
		if len(rows) == 0 || !net.Equal(*p.Principal) {
			t.Fatalf("payment %+v group rows %+v net = %s, want principal %s", p, rows, net, p.Principal)
		}
		var receipt model.Transaction
		if err := g.Where("loan_payment_id = ? AND loan_payment_part = ?", p.ID, model.LoanPartReceipt).First(&receipt).Error; err != nil {
			t.Fatalf("payment %+v has no receipt row: %v", p, err)
		}
		if receipt.CategoryID == nil {
			t.Fatalf("receipt row %s has no category", receipt.Amount)
		}
		if cat == 0 {
			cat = *receipt.CategoryID
		} else if *receipt.CategoryID != cat {
			t.Fatalf("receipt rows categories = %d and %d, want same", cat, *receipt.CategoryID)
		}
	}
	var adjustments int64
	g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND deleted_at IS NULL", acct, model.KindAdjustment).Count(&adjustments)
	if adjustments != 0 {
		t.Fatalf("adjustments = %d, want none", adjustments)
	}
	if got := loanPositionQuantity(t, g, uid, acct); !got.Equal(dec("-399250")) {
		t.Fatalf("balance = %s, want -399250", got)
	}
}

// Acceptance 2: two fixed payments and only a period total: one combined
// principal row dated at the last payment; payments stay without a breakdown.
func TestLoanPeriod_MultipleUnsplitPaymentsCombinedRow(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := loanStatementExtraction(t, nil, "-199398.50", "2031-06-16")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2031-05-17", "2031-06-16", "2031-06-16"
	ext.Loan = &ingestion.LoanDetails{
		Payments: []ingestion.LoanPayment{
			{Date: *dayptr("2031-05-20"), Total: dptr("1500.00")},
			{Date: *dayptr("2031-06-03"), Total: dptr("1500.00")},
		},
		PaidInPeriod: &ingestion.LoanPeriod{
			Total: dptr("3000.00"), Principal: dptr("601.50"), Interest: dptr("1998.50"),
			Escrow: dptr("400.00"), Fees: dptr("0"), Unapplied: dptr("0"),
		},
	}
	preview, err := importLoanExt(t, svc, uid, acct, docBytes("period-multi"), ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Rows) != 3 || !hasRowAmount(preview, "3000") || !hasRowAmount(preview, "-1998.5") || !hasRowAmount(preview, "-400") {
		t.Fatalf("preview rows = %s, want one group: receipt 3000, interest -1998.50 and escrow -400", previewRowAmounts(preview))
	}
	r := preview.Rows[0]
	if r.Date.Format(time.DateOnly) != "2031-06-03" {
		t.Errorf("combined group date = %s, want last payment date 2031-06-03", r.Date.Format(time.DateOnly))
	}
	if !strings.Contains(strings.ToLower(r.Description), "received") {
		t.Errorf("combined receipt description = %q, want payment received", r.Description)
	}
	if !strings.Contains(strings.ToLower(r.SourceText), "period total") || r.SourceLocator == "" {
		t.Errorf("combined receipt source = %q [%q], want a visible derived source note", r.SourceText, r.SourceLocator)
	}
	if preview.Loan == nil || len(preview.Loan.Payments) != 2 {
		t.Fatalf("preview loan = %+v, want the two payments only", preview.Loan)
	}
	for _, p := range preview.Loan.Payments {
		if p.Principal != nil || p.Interest != nil || p.Escrow != nil {
			t.Errorf("payment %+v got split although several payments were unsplit", p)
		}
	}
	if preview.Balance == nil || preview.Balance.Opening == nil || !preview.Balance.Opening.After.Equal(dec("-200000")) {
		t.Fatalf("preview balance = %+v, want opening -200000", preview.Balance)
	}
	if hasNoteContaining(preview, "parts add up") {
		t.Fatalf("preview notes = %q, want no parts-add-up note", noteText(preview))
	}
	if hasNoteContaining(preview, "principal was not printed") {
		t.Errorf("preview notes = %q, want no missing-principal note once the combined row lists it", noteText(preview))
	}
	if preview.Reconciled == nil || !*preview.Reconciled {
		t.Fatalf("reconciled = %v, want true for row total 601.50 against period principal 601.50", preview.Reconciled)
	}
}

// Two unsplit payments plus a separately printed extra principal: the period
// total belongs to all three, so the combined group gets only what is left
// after the extra payment's 250 (#1247).
func TestLoanPeriod_MultipleUnsplitWithSeparateExtra(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	extraRow := ingestion.NewRow(1, "2031-06-01", "250.00", "Principal curtailment", 1)
	ext := loanStatementExtraction(t, []ingestion.ParsedRow{extraRow}, "-398750.00", "2031-06-16")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2031-05-17", "2031-06-16", "2031-06-16"
	zero := dptr("0")
	ext.Loan = &ingestion.LoanDetails{
		Payments: []ingestion.LoanPayment{
			{Date: *dayptr("2031-05-20"), Total: dptr("3100.00")},
			{Date: *dayptr("2031-06-03"), Total: dptr("3100.00")},
			{Date: *dayptr("2031-06-01"), Total: dptr("250.00"), Principal: dptr("250.00"), Interest: zero, Escrow: zero, Fees: zero, Unapplied: zero},
		},
		PaidInPeriod: &ingestion.LoanPeriod{
			Total: dptr("6450.00"), Principal: dptr("1250.00"), Interest: dptr("4000.00"),
			Escrow: dptr("1200.00"), Fees: dptr("0"), Unapplied: dptr("0"),
		},
	}
	preview, err := importLoanExt(t, svc, uid, acct, docBytes("period-multi-extra"), ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Rows) != 4 || !hasRowAmount(preview, "6200") || !hasRowAmount(preview, "-4000") || !hasRowAmount(preview, "-1200") || !hasRowAmount(preview, "250") {
		t.Fatalf("preview rows = %s, want the combined remainder group 6200/-4000/-1200 plus the extra 250", previewRowAmounts(preview))
	}
	net := decimal.Zero
	for _, row := range preview.Rows {
		net = net.Add(row.Amount)
	}
	if !net.Equal(dec("1250")) {
		t.Fatalf("preview rows net = %s, want 1250 principal", net)
	}
	for _, row := range preview.Rows {
		if row.Amount.Equal(dec("6200")) && row.Date.Format(time.DateOnly) != "2031-06-03" {
			t.Fatalf("combined group date = %s, want 2031-06-03", row.Date.Format(time.DateOnly))
		}
	}
	if preview.Reconciled == nil || !*preview.Reconciled {
		t.Fatalf("reconciled = %v, want true for 1250 principal", preview.Reconciled)
	}
	saved, err := importLoanExt(t, svc, uid, acct, docBytes("period-multi-extra"), ext, true)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if saved.InsertedCount != 4 {
		t.Fatalf("inserted = %d, want 4 rows", saved.InsertedCount)
	}
	var pays []model.LoanPayment
	if err := g.Where("account_id = ?", acct).Order("payment_date, id").Find(&pays).Error; err != nil {
		t.Fatal(err)
	}
	if len(pays) != 3 {
		t.Fatalf("payments = %d, want 3", len(pays))
	}
	var combinedRows []model.Transaction
	if err := g.Where("account_id = ? AND loan_payment_id IS NOT NULL AND deleted_at IS NULL", acct).Order("id").Find(&combinedRows).Error; err != nil {
		t.Fatal(err)
	}
	combinedNet := decimal.Zero
	combinedCount := 0
	for _, row := range combinedRows {
		if row.LoanPaymentID != nil && *row.LoanPaymentID == pays[2].ID {
			combinedNet = combinedNet.Add(row.Amount)
			combinedCount++
			if row.TransactionDate.Format(time.DateOnly) != "2031-06-03" {
				t.Fatalf("combined row date = %s, want 2031-06-03", row.TransactionDate.Format(time.DateOnly))
			}
		}
	}
	if combinedCount != 3 || !combinedNet.Equal(dec("1000")) {
		t.Fatalf("combined group rows=%d net=%s, want 3 and 1000", combinedCount, combinedNet)
	}
	if got := loanPositionQuantity(t, g, uid, acct); !got.Equal(dec("-398750")) {
		t.Fatalf("balance = %s, want -398750", got)
	}
}

// Several interest-only payments covered by one period total still book the
// receipt and interest rows, with zero principal and an unchanged balance.
func TestLoanPeriod_MultipleUnsplitInterestOnly(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := loanStatementExtraction(t, nil, "-200000.00", "2031-06-16")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2031-05-17", "2031-06-16", "2031-06-16"
	ext.Loan = &ingestion.LoanDetails{
		Payments: []ingestion.LoanPayment{
			{Date: *dayptr("2031-05-20"), Total: dptr("1000.00")},
			{Date: *dayptr("2031-06-03"), Total: dptr("1000.00")},
		},
		PaidInPeriod: &ingestion.LoanPeriod{
			Total: dptr("2000.00"), Principal: dptr("0"), Interest: dptr("2000.00"),
			Escrow: dptr("0"), Fees: dptr("0"), Unapplied: dptr("0"),
		},
	}
	preview, err := importLoanExt(t, svc, uid, acct, docBytes("period-multi-interest-only"), ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Rows) != 2 || !hasRowAmount(preview, "2000") || !hasRowAmount(preview, "-2000") {
		t.Fatalf("preview rows = %s, want receipt 2000 and interest -2000", previewRowAmounts(preview))
	}
	for _, row := range preview.Rows {
		if row.Date.Format(time.DateOnly) != "2031-06-03" {
			t.Fatalf("row %s date = %s, want last payment date 2031-06-03", row.Amount, row.Date.Format(time.DateOnly))
		}
	}
	saved, err := importLoanExt(t, svc, uid, acct, docBytes("period-multi-interest-only"), ext, true)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if saved.InsertedCount != 2 {
		t.Fatalf("inserted = %d, want 2 rows", saved.InsertedCount)
	}
	var rows []model.Transaction
	if err := g.Where("account_id = ? AND loan_payment_id IS NOT NULL AND deleted_at IS NULL", acct).Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	net := decimal.Zero
	for _, row := range rows {
		net = net.Add(row.Amount)
	}
	if len(rows) != 2 || !net.IsZero() {
		t.Fatalf("ledger rows=%d net=%s, want 2 and 0", len(rows), net)
	}
	if got := loanPositionQuantity(t, g, uid, acct); !got.Equal(dec("-200000")) {
		t.Fatalf("balance = %s, want unchanged -200000", got)
	}
}

// Acceptance 3: the period total leaves out the separately printed extra
// principal; matching it directly against the remaining payment gives the same
// result as acceptance 1.
func TestLoanPeriod_TableExcludesSeparateExtraPrincipal(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := periodLoan(t, "3100.00", "500.00", "2000.00", "600.00", true)
	preview, err := importLoanExt(t, svc, uid, acct, docBytes("period-excludes-extra"), ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Rows) != 4 || !hasRowAmount(preview, "3100") || !hasRowAmount(preview, "-2000") || !hasRowAmount(preview, "-600") || !hasRowAmount(preview, "250") {
		t.Fatalf("preview rows = %s, want the fixed payment group plus the extra principal row", previewRowAmounts(preview))
	}
	fixed := preview.Loan.Payments[0]
	if fixed.Principal == nil || !fixed.Principal.Equal(dec("500")) || fixed.Interest == nil || !fixed.Interest.Equal(dec("2000")) || fixed.Escrow == nil || !fixed.Escrow.Equal(dec("600")) {
		t.Fatalf("fixed payment breakdown = %+v, want 500 / 2000 / 600", fixed)
	}
	if preview.Balance == nil || preview.Balance.Opening == nil || !preview.Balance.Opening.After.Equal(dec("-400000")) {
		t.Fatalf("preview balance = %+v, want opening -400000", preview.Balance)
	}
	if hasNoteContaining(preview, "parts add up") {
		t.Fatalf("preview notes = %q, want no parts-add-up note", noteText(preview))
	}
	if preview.Reconciled == nil || !*preview.Reconciled {
		t.Fatalf("reconciled = %v, want true for total principal 750 (period 500 plus separate extra 250)", preview.Reconciled)
	}
}

// Acceptance 6: a statement that prints every payment's own breakdown is left
// alone even when a period total is also present.
func TestLoanPeriod_AllPaymentsSplitUnchanged(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := loanStatementExtraction(t, []ingestion.ParsedRow{
		ingestion.NewRow(1, "2031-06-01", "500.00", "Principal payment", 1),
		ingestion.NewRow(2, "2031-06-01", "250.00", "Principal curtailment", 1),
	}, "-399250.00", "2031-06-16")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2031-05-17", "2031-06-16", "2031-06-16"
	zero := dptr("0")
	ext.Loan = &ingestion.LoanDetails{
		Payments: []ingestion.LoanPayment{
			{Date: *dayptr("2031-06-01"), Total: dptr("3100.00"), Principal: dptr("500.00"), Interest: dptr("2000.00"), Escrow: dptr("600.00"), Fees: zero, Unapplied: zero},
			{Date: *dayptr("2031-06-01"), Total: dptr("250.00"), Principal: dptr("250.00"), Interest: zero, Escrow: zero, Fees: zero, Unapplied: zero},
		},
		PaidInPeriod: &ingestion.LoanPeriod{
			Total: dptr("3350.00"), Principal: dptr("750.00"), Interest: dptr("2000.00"),
			Escrow: dptr("600.00"), Fees: dptr("0"), Unapplied: dptr("0"),
		},
	}
	preview, err := importLoanExt(t, svc, uid, acct, docBytes("period-all-split"), ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Rows) != 4 || !hasRowAmount(preview, "3100") || !hasRowAmount(preview, "-2000") || !hasRowAmount(preview, "-600") || !hasRowAmount(preview, "250") {
		t.Fatalf("preview rows = %s, want the two payment groups only", previewRowAmounts(preview))
	}
	if len(preview.Loan.Payments) != 2 || !preview.Loan.Payments[0].Principal.Equal(dec("500")) || !preview.Loan.Payments[1].Principal.Equal(dec("250")) {
		t.Fatalf("payments = %+v, want the printed breakdowns unchanged", preview.Loan.Payments)
	}
	if note := noteText(preview); note != "" {
		t.Fatalf("notes = %q, want none", note)
	}
	if preview.Balance == nil || preview.Balance.Opening == nil || !preview.Balance.Opening.After.Equal(dec("-400000")) {
		t.Fatalf("preview balance = %+v, want opening -400000", preview.Balance)
	}
}

// Acceptance 4: the period table differs by one cent from the payment totals:
// do not supplement, say the principal is missing, and do not tick.
func TestLoanPeriod_PennyMismatchDoesNotSupplement(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := periodLoan(t, "3350.01", "750.00", "2000.00", "600.00", true)
	preview, err := importLoanExt(t, svc, uid, acct, docBytes("period-penny"), ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Rows) != 1 || !preview.Rows[0].Amount.Equal(dec("250")) {
		t.Fatalf("preview rows = %s, want the printed extra row only", previewRowAmounts(preview))
	}
	if preview.Loan.Payments[0].Principal != nil {
		t.Fatalf("fixed payment = %+v, want no guessed breakdown", preview.Loan.Payments[0])
	}
	if hasNoteContaining(preview, "parts add up") {
		t.Fatalf("preview notes = %q, want no parts-add-up note", noteText(preview))
	}
	if !hasNoteContaining(preview, "principal was not printed") {
		t.Fatalf("preview notes = %q, want a missing-principal note", noteText(preview))
	}
	if preview.Reconciled != nil && *preview.Reconciled {
		t.Fatalf("reconciled = true, want no tick for a missing principal row")
	}
}

// Acceptance 5: no period table: keep current behavior, explain the missing
// principal clearly, and do not tick.
func TestLoanPeriod_NoPeriodTableDoesNotSupplement(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := periodLoan(t, "0", "0", "0", "0", false)
	preview, err := importLoanExt(t, svc, uid, acct, docBytes("period-absent"), ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Rows) != 1 || !preview.Rows[0].Amount.Equal(dec("250")) {
		t.Fatalf("preview rows = %s, want the printed extra row only", previewRowAmounts(preview))
	}
	if preview.Loan.Payments[0].Principal != nil {
		t.Fatalf("fixed payment = %+v, want no breakdown", preview.Loan.Payments[0])
	}
	if hasNoteContaining(preview, "parts add up") {
		t.Fatalf("preview notes = %q, want no parts-add-up note", noteText(preview))
	}
	if !hasNoteContaining(preview, "principal was not printed") {
		t.Fatalf("preview notes = %q, want the clear missing-principal note", noteText(preview))
	}
	if preview.Reconciled != nil && *preview.Reconciled {
		t.Fatalf("reconciled = true, want no tick when no total is printed and principal is missing")
	}
}

// Period tables that are not for this statement's period must not be used.
func TestLoanPeriod_MultiMonthFileDoesNotMixTotals(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := loanStatementExtraction(t, nil, "-399250.00", "2031-06-30")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2031-06-01", "2031-06-30", "2031-06-30"
	ext.Loan = &ingestion.LoanDetails{
		Payments: []ingestion.LoanPayment{
			{Date: *dayptr("2031-05-15"), Total: dptr("3100.00")},
			{Date: *dayptr("2031-06-15"), Total: dptr("3100.00")},
		},
		PaidInPeriod: &ingestion.LoanPeriod{
			Total: dptr("6200.00"), Principal: dptr("1000.00"), Interest: dptr("4000.00"),
			Escrow: dptr("1200.00"), Fees: dptr("0"), Unapplied: dptr("0"),
		},
	}
	preview, err := importLoanExt(t, svc, uid, acct, docBytes("period-multimonth"), ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Rows) != 0 {
		t.Fatalf("rows = %s, want no supplement when payments span periods", previewRowAmounts(preview))
	}
	for _, p := range preview.Loan.Payments {
		if p.Principal != nil {
			t.Fatalf("payment %+v got a split from an unclear period total", p)
		}
	}
	if preview.Reconciled != nil && *preview.Reconciled {
		t.Fatalf("reconciled = true, want no tick")
	}
}

// Model notes that contradict the supplemented payment, or name internal
// fields, are not shown; unrelated useful notes stay.
func TestLoanPeriod_ModelNotesContradictingSupplementHidden(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := periodLoan(t, "3350.00", "750.00", "2000.00", "600.00", true)
	ext.Statement.Issues = []ingestion.StatementIssue{
		{Code: "statement_note", Message: "The fixed payment's principal is not listed because loan.payments has no escrow_balance breakdown."},
		{Code: "statement_note", Message: "Only the extra principal payment was listed; the regular payment was not listed."},
		{Code: "statement_note", Message: "Interest, escrow and fees are not part of the principal rows."},
	}
	preview, err := importLoanExt(t, svc, uid, acct, docBytes("period-notes"), ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	all := noteText(preview)
	for _, bad := range []string{"loan.payments", "escrow_balance", "was not listed", "is not listed"} {
		if strings.Contains(strings.ToLower(all), bad) {
			t.Errorf("preview notices contain %q: %s", bad, all)
		}
	}
	if !strings.Contains(all, "Interest, escrow and fees are not part of the principal rows.") {
		t.Errorf("preview notices dropped the unrelated model note: %s", all)
	}
}

// Acceptance 7: importing the same statement twice, or undoing and importing
// again, does not add rows or duplicate payments.
func TestLoanPeriod_ReimportAndUndoNoDuplicates(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := periodLoan(t, "3350.00", "750.00", "2000.00", "600.00", true)
	doc := docBytes("period-repeat")
	if _, err := importLoanExt(t, svc, uid, acct, doc, ext, true); err != nil {
		t.Fatalf("first import: %v", err)
	}
	if _, err := importLoanExt(t, svc, uid, acct, doc, ext, true); err != nil {
		t.Logf("repeat import refused: %v", err)
	}
	check := func(stage string, flows, pays int64) {
		t.Helper()
		var f, p int64
		g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND amount > 0 AND deleted_at IS NULL", acct, model.KindFlow).Count(&f)
		g.Model(&model.LoanPayment{}).Where("account_id = ?", acct).Count(&p)
		if f != flows || p != pays {
			t.Fatalf("%s: principal rows=%d payments=%d, want %d and %d", stage, f, p, flows, pays)
		}
	}
	check("after repeat", 2, 2)

	// A fresh account: import, undo, import again.
	svc2, uid2, acct2, g2 := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g2, uid2) })
	first2, err := importLoanExt(t, svc2, uid2, acct2, doc, ext, true)
	if err != nil {
		t.Fatalf("import for undo: %v", err)
	}
	if _, err := svc2.UndoImport(context.Background(), uid2, *first2.JobID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	var f, p int64
	g2.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND amount > 0 AND deleted_at IS NULL", acct2, model.KindFlow).Count(&f)
	g2.Model(&model.LoanPayment{}).Where("account_id = ?", acct2).Count(&p)
	if f != 0 || p != 0 {
		t.Fatalf("after undo: principal rows=%d payments=%d, want 0 and 0", f, p)
	}
	if _, err := importLoanExt(t, svc2, uid2, acct2, doc, ext, true); err != nil {
		t.Fatalf("import after undo: %v", err)
	}
	g2.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND amount > 0 AND deleted_at IS NULL", acct2, model.KindFlow).Count(&f)
	g2.Model(&model.LoanPayment{}).Where("account_id = ?", acct2).Count(&p)
	if f != 2 || p != 2 {
		t.Fatalf("after import again: principal rows=%d payments=%d, want 2 and 2", f, p)
	}
	if got := loanPositionQuantity(t, g2, uid2, acct2); !got.Equal(dec("-399250")) {
		t.Fatalf("balance after reimport = %s, want -399250", got)
	}
}

// Overlay 2: next month's statement continues from last month's closing and
// principal rows without a difference adjustment.
func TestLoanPeriod_NextStatementNeedsNoAdjustment(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	first := periodLoan(t, "3350.00", "750.00", "2000.00", "600.00", true)
	if _, err := importLoanExt(t, svc, uid, acct, docBytes("period-next-a"), first, true); err != nil {
		t.Fatalf("first import: %v", err)
	}
	extraRow := ingestion.NewRow(1, "2031-07-01", "250.00", "Principal curtailment", 1)
	second := loanStatementExtraction(t, []ingestion.ParsedRow{extraRow}, "-398500.00", "2031-07-16")
	second.Statement.PeriodStart, second.Statement.PeriodEnd, second.Statement.ClosingDate = "2031-06-17", "2031-07-16", "2031-07-16"
	zero := dptr("0")
	second.Loan = &ingestion.LoanDetails{
		Payments: []ingestion.LoanPayment{
			{Date: *dayptr("2031-07-01"), Total: dptr("3100.00")},
			{Date: *dayptr("2031-07-01"), Total: dptr("250.00"), Principal: dptr("250.00"), Interest: zero, Escrow: zero, Fees: zero, Unapplied: zero},
		},
		PaidInPeriod: &ingestion.LoanPeriod{
			Total: dptr("3350.00"), Principal: dptr("750.00"), Interest: dptr("2000.00"),
			Escrow: dptr("600.00"), Fees: dptr("0"), Unapplied: dptr("0"),
		},
	}
	preview, err := importLoanExt(t, svc, uid, acct, docBytes("period-next-b"), second, false)
	if err != nil {
		t.Fatalf("second preview: %v", err)
	}
	if preview.Balance != nil && len(preview.Balance.Adjustments) != 0 {
		t.Fatalf("second statement adjustments = %+v, want none", preview.Balance.Adjustments)
	}
	if _, err := importLoanExt(t, svc, uid, acct, docBytes("period-next-b"), second, true); err != nil {
		t.Fatalf("second import: %v", err)
	}
	var adjustments int64
	g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND deleted_at IS NULL", acct, model.KindAdjustment).Count(&adjustments)
	if adjustments != 0 {
		t.Fatalf("adjustments = %d, want none", adjustments)
	}
	if got := loanPositionQuantity(t, g, uid, acct); !got.Equal(dec("-398500")) {
		t.Fatalf("balance after second statement = %s, want -398500", got)
	}
}

// Acceptance 8: an empty loan account is not "Paid off"; a loan that had debt
// and is now zero is.
func TestLoanPeriod_EmptyAccountIsNotPaidOff(t *testing.T) {
	_, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	loans := graphLoan(t, g, uid, acct)
	view, err := loans.View(context.Background(), uid, acct)
	if err != nil {
		t.Fatalf("empty view: %v", err)
	}
	if view.Projection.PaidOff || view.Projection.PayoffDate != nil || !view.Projection.RemainingInterest.IsZero() {
		t.Fatalf("empty account projection = %+v, want no Paid off and no payoff date", view.Projection)
	}
	usd := usdID(t, g, acct)
	day := dayOf(time.Now().UTC())
	opening := &model.Transaction{UserID: uid, AccountID: acct, AssetID: usd, Kind: model.KindOpeningBalance, Source: "manual",
		Amount: dec("-100000"), TransactionDate: day}
	payoff := &model.Transaction{UserID: uid, AccountID: acct, AssetID: usd, Kind: model.KindFlow, Source: "manual",
		Amount: dec("100000"), TransactionDate: day}
	for _, tx := range []*model.Transaction{opening, payoff} {
		if err := g.Create(tx).Error; err != nil {
			t.Fatal(err)
		}
	}
	view, err = loans.View(context.Background(), uid, acct)
	if err != nil {
		t.Fatalf("paid-off view: %v", err)
	}
	if !view.Projection.PaidOff || view.Projection.PayoffDate != nil {
		t.Fatalf("paid-off projection = %+v, want Paid off", view.Projection)
	}
}

// Two unsplit payments covered by one combined row: neither our notice nor the
// model's explanation may still say that the principal was not listed.
func TestLoanPeriod_CombinedRowLeavesNoMissingPrincipalNotice(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := loanStatementExtraction(t, nil, "-199398.50", "2031-06-16",
		ingestion.StatementIssue{Code: "statement_note", Message: "The table prints aggregate principal of $601.50 for the period but does not print how that principal was allocated between the two payments, so no principal transaction rows were created. The printed interest rate applies until June 2036."},
		ingestion.StatementIssue{Code: "statement_note", Message: "Page 2 was not included."})
	ext.Loan = &ingestion.LoanDetails{
		Payments: []ingestion.LoanPayment{
			{Date: *dayptr("2031-05-20"), Total: dptr("1500.00")},
			{Date: *dayptr("2031-06-03"), Total: dptr("1500.00")},
		},
		PaidInPeriod: &ingestion.LoanPeriod{Total: dptr("3000.00"), Principal: dptr("601.50"), Interest: dptr("1998.50"), Escrow: dptr("400.00")},
	}
	preview, err := importLoanExt(t, svc, uid, acct, docBytes("period-combined-notes"), ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Rows) != 3 || !hasRowAmount(preview, "3000") || !hasRowAmount(preview, "-1998.5") || !hasRowAmount(preview, "-400") {
		t.Fatalf("preview rows = %s, want one combined payment group netting 601.50", previewRowAmounts(preview))
	}
	all := noteText(preview)
	for _, bad := range []string{"was not printed", "not listed", "no principal transaction rows"} {
		if strings.Contains(all, bad) {
			t.Errorf("preview notices contain %q: %s", bad, all)
		}
	}
	for _, want := range []string{"The printed interest rate applies until June 2036.", "Page 2 was not included."} {
		if !strings.Contains(all, want) {
			t.Errorf("preview notices lost %q: %s", want, all)
		}
	}
}

// An extra payment listed as a principal row but given without its own split
// is still a payment that went to principal in full.
func TestLoanPeriod_ExtraPaymentWithoutSplitUsesItsPrincipalRow(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := periodLoan(t, "3350.00", "750.00", "2000.00", "600.00", true)
	ext.Loan.Payments[1] = ingestion.LoanPayment{Date: *dayptr("2031-06-01"), Total: dptr("250.00")}
	preview, err := importLoanExt(t, svc, uid, acct, docBytes("period-extra-nosplit"), ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Rows) != 4 || !hasRowAmount(preview, "3100") || !hasRowAmount(preview, "-2000") || !hasRowAmount(preview, "-600") || !hasRowAmount(preview, "250") || len(preview.Loan.Payments) != 2 {
		t.Fatalf("preview rows = %s payments = %+v, want the two payment groups", previewRowAmounts(preview), preview.Loan.Payments)
	}
	if preview.Balance == nil || preview.Balance.Opening == nil || !preview.Balance.Opening.After.Equal(dec("-400000")) {
		t.Fatalf("preview balance = %+v, want opening -400000", preview.Balance)
	}
	if preview.Reconciled == nil || !*preview.Reconciled {
		t.Fatalf("reconciled = %v, want true", preview.Reconciled)
	}
}

// A draw in the same period is not part of the principal paid.
func TestLoanPeriod_DrawDoesNotBreakPrincipalCheck(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := periodLoan(t, "3350.00", "750.00", "2000.00", "600.00", true)
	ext.Rows = append(ext.Rows, ingestion.NewRow(2, "2031-06-05", "-1000.00", "Advance", 1))
	preview, err := importLoanExt(t, svc, uid, acct, docBytes("period-draw"), ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if preview.Reconciled == nil || !*preview.Reconciled {
		t.Fatalf("reconciled = %v, want true", preview.Reconciled)
	}
}
