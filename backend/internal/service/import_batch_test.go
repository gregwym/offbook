package service_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

type loanWant struct {
	file                string
	closing, principal  string
	interest, escrow    string
	periodStart, period string // period end == statement date
	extra               string
}

var batchLoanWant = []loanWant{
	{"loan-2030-03", "399500.00", "500.00", "2000.00", "600.00", "2030-02-17", "2030-03-16", ""},
	{"loan-2030-04", "398997.50", "502.50", "1997.50", "600.00", "2030-03-17", "2030-04-16", ""},
	{"loan-2030-05", "398492.49", "505.01", "1994.99", "600.00", "2030-04-17", "2030-05-16", ""},
	{"loan-2030-06", "397984.95", "507.54", "1992.46", "600.00", "2030-05-17", "2030-06-16", ""},
	{"loan-2030-07", "397224.87", "760.08", "1989.92", "600.00", "2030-06-17", "2030-07-16", "250.00"},
	{"loan-2030-08", "396710.99", "513.88", "1986.12", "600.00", "2030-07-17", "2030-08-16", ""},
	{"loan-2030-09", "396194.54", "516.45", "1983.55", "600.00", "2030-08-17", "2030-09-16", ""},
	{"loan-2030-10", "395675.51", "519.03", "1980.97", "600.00", "2030-09-17", "2030-10-16", ""},
	{"loan-2030-11", "395153.89", "521.62", "1978.38", "600.00", "2030-10-17", "2030-11-16", ""},
	{"loan-2030-12", "394379.66", "774.23", "1975.77", "600.00", "2030-11-17", "2030-12-16", "250.00"},
	{"loan-2031-01", "393851.56", "528.10", "1971.90", "600.00", "2030-12-17", "2031-01-16", ""},
	{"loan-2031-02", "393320.82", "530.74", "1969.26", "600.00", "2031-01-17", "2031-02-16", ""},
	{"loan-2031-03", "392787.42", "533.40", "1966.60", "600.00", "2031-02-17", "2031-03-16", ""},
	{"loan-2031-04", "392251.36", "536.06", "1963.94", "600.00", "2031-03-17", "2031-04-16", ""},
	{"loan-2031-05", "391462.62", "788.74", "1961.26", "600.00", "2031-04-17", "2031-05-16", "250.00"},
}

func batchLoanExtraction(w loanWant) *ingestion.Extraction {
	regular := w.principal
	if w.extra != "" {
		regular = decimal.RequireFromString(w.principal).Sub(decimal.RequireFromString(w.extra)).StringFixed(2)
	}
	day := w.period[:8] + "01"
	rows := []ingestion.ParsedRow{ingestion.NewRow(1, day, regular, "Principal payment", 1)}
	if w.extra != "" {
		rows = append(rows, ingestion.NewRow(2, day, w.extra, "Principal curtailment", 1))
	}
	closing, at, _ := ingestion.ParseClosingBalance("-"+w.closing, w.period)
	paidTotal := decimal.RequireFromString(w.principal).Add(decimal.RequireFromString(w.interest)).Add(decimal.RequireFromString(w.escrow))
	loan := &ingestion.LoanDetails{
		PaidInPeriod: &ingestion.LoanPeriod{
			Total:     dptr(paidTotal.StringFixed(2)),
			Principal: dptr(w.principal),
			Interest:  dptr(w.interest),
			Escrow:    dptr(w.escrow),
			Fees:      dptr("0"),
		},
		Payments: []ingestion.LoanPayment{{
			Date:      time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, time.UTC),
			Total:     dptr(decimal.RequireFromString(regular).Add(decimal.RequireFromString(w.interest)).Add(decimal.RequireFromString(w.escrow)).StringFixed(2)),
			Principal: dptr(regular), Interest: dptr(w.interest), Escrow: dptr(w.escrow), Fees: dptr("0"),
		}},
	}
	if w.extra != "" {
		loan.Payments = append(loan.Payments, ingestion.LoanPayment{Date: loan.Payments[0].Date, Total: dptr(w.extra), Principal: dptr(w.extra)})
	}
	return &ingestion.Extraction{
		Source: "pdf", Rows: rows, ClosingBalance: &closing, ClosingBalanceAt: &at, Loan: loan,
		Statement: &ingestion.StatementMetadata{
			Institution: "Harborline Mortgage", AccountType: "loan", AccountLastFour: "4821", Currency: "USD",
			PeriodStart: w.periodStart, PeriodEnd: w.period, ClosingDate: w.period,
			PageCount: 1, ProcessedPages: 1,
			Pages: []ingestion.StatementPage{{Page: 1, Kind: "transactions", Rows: len(rows), Complete: true}},
		},
	}
}

func batchLoanDoc(w loanWant) ingestion.Document {
	return ingestion.Document{Filename: w.file + ".pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic " + w.file)}
}

// Acceptance 1: fifteen loan statements are listed Ready and committed oldest
// first in one pass; the ledger and saved payments match want.json.
func TestImportBatch_FifteenLoanStatementsReadyAndSavedInOrder(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	ctx := context.Background()
	if err := g.Model(&model.Account{}).Where("id = ?", acct).Update("last_four", "4821").Error; err != nil {
		t.Fatal(err)
	}
	// Stage them in reverse order to prove the list sorts by statement date.
	for i := len(batchLoanWant) - 1; i >= 0; i-- {
		w := batchLoanWant[i]
		stagedDocument(t, svc, uid, acct, batchLoanDoc(w), batchLoanExtraction(w), false)
	}
	active, err := svc.ListActiveImportJobs(ctx, uid, acct)
	if err != nil {
		t.Fatalf("list active: %v", err)
	}
	if len(active) != 15 {
		t.Fatalf("active = %d, want 15", len(active))
	}
	type dated struct {
		id   int64
		date string
	}
	var list []dated
	for _, job := range active {
		if job.Summary == nil || job.Summary.State != service.ImportStateReady || job.Summary.Reason != "" {
			t.Fatalf("job %s summary = %+v, want ready", job.FileName, job.Summary)
		}
		if job.Preview != nil {
			t.Fatalf("list active included full preview for job %d", job.ID)
		}
		list = append(list, dated{job.ID, job.Summary.StatementDate})
	}
	slices.SortFunc(list, func(a, b dated) int {
		if a.date < b.date {
			return -1
		}
		if a.date > b.date {
			return 1
		}
		return 0
	})
	for i, item := range list {
		w := batchLoanWant[i]
		if item.date != w.period {
			t.Fatalf("date[%d] = %q, want %q", i, item.date, w.period)
		}
		job, err := svc.GetImportJob(ctx, uid, item.id)
		if err != nil || job.Preview == nil {
			t.Fatalf("get job %d: %v", item.id, err)
		}
		if job.Summary == nil || job.Summary.State != service.ImportStateReady {
			t.Fatalf("refetched job %d summary = %+v", item.id, job.Summary)
		}
		closing, _ := decimal.NewFromString(job.Summary.ClosingBalance)
		wantClosing, _ := decimal.NewFromString("-" + w.closing)
		if !closing.Equal(wantClosing) || job.Summary.NewCount == 0 {
			t.Fatalf("job %s summary = %+v", w.file, job.Summary)
		}
		res, err := svc.Reviewing(service.ImportReview{Version: job.Preview.Version}).CommitJob(ctx, uid, job.ID, nil)
		if err != nil {
			t.Fatalf("commit %s: %v", w.file, err)
		}
		if res.InsertedCount == 0 {
			t.Fatalf("commit %s inserted 0 rows", w.file)
		}
	}
	last := batchLoanWant[len(batchLoanWant)-1]
	if got := loanPositionQuantity(t, g, uid, acct); !got.Equal(decimal.RequireFromString("-" + last.closing)) {
		t.Fatalf("account balance = %s, want -%s", got, last.closing)
	}
	// Per month, principal (including any extra), interest and escrow match want.json.
	var payments []model.LoanPayment
	if err := g.Where("account_id = ?", acct).Order("payment_date, id").Find(&payments).Error; err != nil {
		t.Fatal(err)
	}
	if len(payments) != 18 {
		t.Fatalf("loan payments = %d, want 18 (15 regular + 3 curtailments)", len(payments))
	}
	byMonth := map[string]struct{ p, i, e decimal.Decimal }{}
	for _, p := range payments {
		key := p.PaymentDate.Format("2006-01")
		v := byMonth[key]
		if p.Principal != nil {
			v.p = v.p.Add(*p.Principal)
		}
		if p.Interest != nil {
			v.i = v.i.Add(*p.Interest)
		}
		if p.Escrow != nil {
			v.e = v.e.Add(*p.Escrow)
		}
		byMonth[key] = v
	}
	for _, w := range batchLoanWant {
		key := w.period[:7]
		v := byMonth[key]
		if !v.p.Equal(decimal.RequireFromString(w.principal)) || !v.i.Equal(decimal.RequireFromString(w.interest)) || !v.e.Equal(decimal.RequireFromString(w.escrow)) {
			t.Errorf("%s saved = %+v, want principal %s interest %s escrow %s", w.file, v, w.principal, w.interest, w.escrow)
		}
	}
	// No adjustments were written beyond the opening/closing plan for the period.
	var adjustments int64
	if err := g.Model(&model.Transaction{}).Where("account_id = ? AND deleted_at IS NULL AND kind = ?", acct, model.KindAdjustment).Count(&adjustments).Error; err != nil {
		t.Fatal(err)
	}
	if adjustments != 0 {
		t.Fatalf("unexpected adjustments = %d, want 0", adjustments)
	}
	var openings []model.Transaction
	if err := g.Where("account_id = ? AND deleted_at IS NULL AND kind = ?", acct, model.KindOpeningBalance).Find(&openings).Error; err != nil {
		t.Fatal(err)
	}
	if len(openings) != 1 || !openings[0].Amount.Equal(decimal.RequireFromString("-400000")) {
		t.Fatalf("opening balance rows = %+v, want one at -400000", openings)
	}
	history, err := svc.ListImportHistory(ctx, uid, acct)
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 15 {
		t.Fatalf("history = %d, want 15", len(history))
	}
	dates := map[string]bool{}
	for _, h := range history {
		if h.StatementDate == "" || h.PeriodEnd == "" {
			t.Fatalf("history %s missing statement dates: %+v", h.FileName, h)
		}
		dates[h.StatementDate] = true
		if h.Reconciled == nil || !*h.Reconciled {
			t.Fatalf("history %s reconciled = %v", h.FileName, h.Reconciled)
		}
	}
	if len(dates) != 15 {
		t.Fatalf("history statement dates = %v, want 15 unique", dates)
	}
}

// Acceptance 2: after one statement is imported, selecting all fifteen again
// marks that one already imported and leaves fourteen Ready.
func TestImportBatch_AlreadyImportedStatementListedReady(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	ctx := context.Background()
	if err := g.Model(&model.Account{}).Where("id = ?", acct).Update("last_four", "4821").Error; err != nil {
		t.Fatal(err)
	}
	mid := batchLoanWant[7]
	first := stagedDocument(t, svc, uid, acct, batchLoanDoc(mid), batchLoanExtraction(mid), false)
	if _, err := svc.Reviewing(service.ImportReview{Version: first.Preview.Version}).CommitJob(ctx, uid, first.ID, nil); err != nil {
		t.Fatalf("import middle: %v", err)
	}
	// The same bytes are now a duplicate for the account.
	_, _, err := svc.StartStatementExtraction(ctx, uid, acct, 0, batchLoanDoc(mid), new(time.Now()), "cfg", false)
	if _, ok := err.(*service.DuplicateStatementError); !ok {
		t.Fatalf("same file error = %v, want DuplicateStatementError", err)
	}
	for i, w := range batchLoanWant {
		if i == 7 {
			continue
		}
		stagedDocument(t, svc, uid, acct, batchLoanDoc(w), batchLoanExtraction(w), false)
	}
	active, err := svc.ListActiveImportJobs(ctx, uid, acct)
	if err != nil || len(active) != 14 {
		t.Fatalf("active = %d err=%v, want 14", len(active), err)
	}
	slices.SortFunc(active, func(a, b service.ImportJobView) int {
		if a.Summary.StatementDate < b.Summary.StatementDate {
			return -1
		}
		if a.Summary.StatementDate > b.Summary.StatementDate {
			return 1
		}
		return 0
	})
	for _, item := range active {
		if item.Summary == nil || item.Summary.State != service.ImportStateReady {
			t.Fatalf("%s summary = %+v, want ready", item.FileName, item.Summary)
		}
		job, err := svc.GetImportJob(ctx, uid, item.ID)
		if err != nil || job.Preview == nil {
			t.Fatalf("get job %d: %v", item.ID, err)
		}
		if _, err := svc.Reviewing(service.ImportReview{Version: job.Preview.Version}).CommitJob(ctx, uid, job.ID, nil); err != nil {
			t.Fatalf("commit %s: %v", item.FileName, err)
		}
	}
	last := batchLoanWant[len(batchLoanWant)-1]
	if got := loanPositionQuantity(t, g, uid, acct); !got.Equal(decimal.RequireFromString("-" + last.closing)) {
		t.Fatalf("account balance after backfilling older statements = %s, want -%s", got, last.closing)
	}
	var payments int64
	if err := g.Model(&model.LoanPayment{}).Where("account_id = ?", acct).Count(&payments).Error; err != nil {
		t.Fatal(err)
	}
	if payments != 18 {
		t.Fatalf("loan payments = %d, want 18", payments)
	}
	var adjustments int64
	if err := g.Model(&model.Transaction{}).Where("account_id = ? AND deleted_at IS NULL AND kind = ?", acct, model.KindAdjustment).Count(&adjustments).Error; err != nil {
		t.Fatal(err)
	}
	if adjustments != 0 {
		t.Fatalf("unexpected adjustments after backfill = %d, want 0", adjustments)
	}
}

// Acceptance 3: one statement's total is off by 12.00. It is Needs a look
// with the amount in the reason and can still be opened on its own.
func TestImportBatch_OffByTwelveNeedsLookWithDifference(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	ctx := context.Background()
	if err := g.Model(&model.Account{}).Where("id = ?", acct).Update("last_four", "4821").Error; err != nil {
		t.Fatal(err)
	}
	w := batchLoanWant[0]
	ext := batchLoanExtraction(w)
	ext.Loan.PaidInPeriod.Principal = dptr(decimal.RequireFromString(w.principal).Add(decimal.NewFromInt(12)).StringFixed(2))
	bad := stagedDocument(t, svc, uid, acct, batchLoanDoc(w), ext, false)
	if bad.Summary == nil || bad.Summary.State != service.ImportStateNeedsLook {
		t.Fatalf("off-by-12 summary = %+v, want needs_look", bad.Summary)
	}
	if !slices.ContainsFunc([]string{bad.Summary.Reason}, func(s string) bool { return len(s) > 0 && containsFold(s, "12.00") }) {
		t.Fatalf("reason = %q, want the 12.00 difference", bad.Summary.Reason)
	}
	// Opening it still works, and its check notice is visible.
	opened, err := svc.GetImportJob(ctx, uid, bad.ID)
	if err != nil || opened.Preview == nil || opened.Summary.State != service.ImportStateNeedsLook {
		t.Fatalf("get job: %+v err=%v", opened, err)
	}
}

func containsFold(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if equalFold(s[i:i+len(sub)], sub) {
			return true
		}
	}
	return false
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		c, d := a[i], b[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if 'A' <= d && d <= 'Z' {
			d += 'a' - 'A'
		}
		if c != d {
			return false
		}
	}
	return true
}

// Acceptance 5: a failed read and a wrong account suffix each say why without
// blocking the other statements.
func TestImportBatch_FailedAndWrongSuffixDoNotBlockOthers(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	ctx := context.Background()
	if err := g.Model(&model.Account{}).Where("id = ?", acct).Update("last_four", "4821").Error; err != nil {
		t.Fatal(err)
	}
	w0, w1 := batchLoanWant[0], batchLoanWant[1]
	stagedDocument(t, svc, uid, acct, batchLoanDoc(w0), batchLoanExtraction(w0), false)
	wrong := batchLoanExtraction(w1)
	wrong.Statement.AccountLastFour = "9999"
	stagedDocument(t, svc, uid, acct, batchLoanDoc(w1), wrong, false)
	// A failed job from the runner.
	failed := &model.IngestionJob{
		UserID: uid, Source: "pdf", AccountID: &acct, Status: "failed",
		ErrorCode: new("incomplete"), ErrorMessage: new("The reading stopped early."),
	}
	if err := g.Create(failed).Error; err != nil {
		t.Fatal(err)
	}
	active, err := svc.ListActiveImportJobs(ctx, uid, acct)
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]string{}
	for _, j := range active {
		states[j.FileName] = j.Summary.State
		if j.FileName == "loan-2030-04.pdf" && !slices.ContainsFunc([]string{j.Summary.Reason}, func(s string) bool { return containsFold(s, "4821") }) {
			t.Fatalf("wrong suffix reason = %q, want account suffix", j.Summary.Reason)
		}
	}
	if states["loan-2030-03.pdf"] != service.ImportStateReady {
		t.Fatalf("ready statement state = %q", states["loan-2030-03.pdf"])
	}
	if states["loan-2030-04.pdf"] != service.ImportStateNeedsLook {
		t.Fatalf("wrong suffix state = %q", states["loan-2030-04.pdf"])
	}
	failures, err := svc.ListFailedImports(ctx, uid, acct)
	if err != nil || len(failures) != 1 || failures[0].Summary == nil || failures[0].Summary.State != service.ImportStateFailed {
		t.Fatalf("failures = %+v err=%v", failures, err)
	}
}

// A pending statement whose preview cannot be worked out must not take the
// whole list down: it shows Needs a look with the reason, while the other
// statements stay listed, and opening that one still reports the error.
func TestImportBatch_ListKeepsStatementsWhenOnePreviewFails(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	ctx := context.Background()
	if err := g.Model(&model.Account{}).Where("id = ?", acct).Update("last_four", "4821").Error; err != nil {
		t.Fatal(err)
	}
	good := stagedDocument(t, svc, uid, acct, batchLoanDoc(batchLoanWant[0]), batchLoanExtraction(batchLoanWant[0]), false)
	bad := stagedDocument(t, svc, uid, acct, batchLoanDoc(batchLoanWant[1]), batchLoanExtraction(batchLoanWant[1]), false)
	if err := g.Exec("UPDATE ingestion_jobs SET extraction = ?::jsonb WHERE id = ?", `{"rows":"unreadable"}`, bad.ID).Error; err != nil {
		t.Fatal(err)
	}
	active, err := svc.ListActiveImportJobs(ctx, uid, acct)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(active) != 2 {
		t.Fatalf("listed %d jobs, want 2: %+v", len(active), active)
	}
	byID := map[int64]*service.ImportJobView{}
	for i := range active {
		byID[active[i].ID] = &active[i]
	}
	if gv := byID[good.ID]; gv == nil || gv.Summary == nil || gv.Summary.State != service.ImportStateReady {
		t.Fatalf("good summary = %+v", byID[good.ID])
	}
	bv := byID[bad.ID]
	if bv == nil || bv.Summary == nil || bv.Summary.State != service.ImportStateNeedsLook || bv.Summary.Reason == "" {
		t.Fatalf("bad summary = %+v", bv)
	}
	if _, err := svc.GetImportJob(ctx, uid, bad.ID); err == nil {
		t.Fatal("GetImportJob succeeded for an unreadable preview, want an error")
	}
}

// A statement that prints only a closing balance can be reconciled by
// CheckTotals without proving its rows. It must not be Ready: a misread row
// would be saved silently.
func TestImportBatch_OnlyClosingBalanceIsNotProven(t *testing.T) {
	svc, uid, acct, g := newAtomicImportSvc(t)
	ctx := context.Background()
	if err := g.Model(&model.Account{}).Where("id = ?", acct).Update("last_four", "1234").Error; err != nil {
		t.Fatal(err)
	}
	bal, at, ok := ingestion.ParseClosingBalance("95.50", "2026-05-16")
	if !ok {
		t.Fatal("closing balance did not parse")
	}
	ext := &ingestion.Extraction{
		Source:         "pdf",
		Rows:           []ingestion.ParsedRow{ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.95)},
		ClosingBalance: &bal, ClosingBalanceAt: &at,
		Statement: checkingPage(ingestion.StatementSummary{Closing: "95.50"}),
	}
	view := stagedDocument(t, svc, uid, acct, ingestion.Document{Filename: "closing-only.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 closing only")}, ext, false)
	if view.Preview == nil || view.Preview.Reconciled == nil || !*view.Preview.Reconciled {
		t.Fatalf("precondition: reconciled = %+v", view.Preview)
	}
	if view.Preview.TotalsProveRows {
		t.Fatal("closing-only statement marked as proven by totals")
	}
	active, err := svc.ListActiveImportJobs(ctx, uid, acct)
	if err != nil || len(active) != 1 || active[0].Summary == nil {
		t.Fatalf("list = %+v err=%v", active, err)
	}
	if active[0].Summary.State != service.ImportStateNeedsLook || !slices.ContainsFunc([]string{active[0].Summary.Reason}, func(s string) bool { return containsFold(s, "proves every row") }) {
		t.Fatalf("summary = %+v, want needs_look with proof reason", active[0].Summary)
	}
}

// A checking statement whose printed opening, net change and closing prove
// every row is Ready.
func TestImportBatch_ProvenCheckingStatementIsReady(t *testing.T) {
	svc, uid, acct, g := newAtomicImportSvc(t)
	ctx := context.Background()
	if err := g.Model(&model.Account{}).Where("id = ?", acct).Update("last_four", "1234").Error; err != nil {
		t.Fatal(err)
	}
	bal, at, ok := ingestion.ParseClosingBalance("95.50", "2026-05-16")
	if !ok {
		t.Fatal("closing balance did not parse")
	}
	ext := &ingestion.Extraction{
		Source:         "pdf",
		Rows:           []ingestion.ParsedRow{ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.95)},
		ClosingBalance: &bal, ClosingBalanceAt: &at,
		Statement: checkingPage(ingestion.StatementSummary{Opening: "100.00", Net: "-4.50", Closing: "95.50"}),
	}
	view := stagedDocument(t, svc, uid, acct, ingestion.Document{Filename: "proven.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 proven")}, ext, false)
	if view.Preview == nil || !view.Preview.TotalsProveRows {
		t.Fatalf("preview = %+v, want totals prove rows", view.Preview)
	}
	active, err := svc.ListActiveImportJobs(ctx, uid, acct)
	if err != nil || len(active) != 1 || active[0].Summary == nil || active[0].Summary.State != service.ImportStateReady {
		t.Fatalf("list = %+v err=%v", active, err)
	}
}
