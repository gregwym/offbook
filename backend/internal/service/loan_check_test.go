package service_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

func loanCheckEnv(t *testing.T) (*service.TransactionService, int64, int64, *gorm.DB) {
	t.Helper()
	svc, uid, acct, g := newLoanStatementAccount(t)
	if err := g.Model(&model.Account{}).Where("id = ?", acct).Update("last_four", "4821").Error; err != nil {
		t.Fatal(err)
	}
	return svc, uid, acct, g
}

func previewIssueMessages(p *service.ImportResult) []string {
	if p == nil || p.Statement == nil {
		return nil
	}
	out := make([]string, 0, len(p.Statement.Issues))
	for _, issue := range p.Statement.Issues {
		out = append(out, issue.Message)
	}
	return out
}

// Acceptance 1: a regular payment and an extra principal payment whose
// statement counts one payment are Ready; entry counts are not compared with
// the principal rows.
func TestLoanCheck_TwoPaymentsOneCreditCountIsReady(t *testing.T) {
	svc, uid, acct, g := loanCheckEnv(t)
	ctx := context.Background()
	w := batchLoanWant[4] // regular payment plus a 250.00 extra principal
	ext := batchLoanExtraction(w)
	ext.Statement.Summary.CreditCount = 1

	view := stagedDocument(t, svc, uid, acct, batchLoanDoc(w), ext, false)
	if view.Summary == nil || view.Summary.State != service.ImportStateReady || view.Summary.Reason != "" {
		t.Fatalf("summary = %+v, want ready with no reason", view.Summary)
	}
	active, err := svc.ListActiveImportJobs(ctx, uid, acct)
	if err != nil || len(active) != 1 || active[0].Summary == nil {
		t.Fatalf("list = %+v err=%v", active, err)
	}
	if active[0].Summary.State != service.ImportStateReady || active[0].Summary.Reason != "" {
		t.Fatalf("list summary = %+v, want ready", active[0].Summary)
	}
	job, err := svc.GetImportJob(ctx, uid, view.ID)
	if err != nil || job.Preview == nil {
		t.Fatalf("get job: %+v err=%v", job, err)
	}
	if job.Preview.Reconciled == nil || !*job.Preview.Reconciled || !job.Preview.TotalsProveRows {
		t.Fatalf("reconciled=%v proven=%v, want both true", job.Preview.Reconciled, job.Preview.TotalsProveRows)
	}
	for _, msg := range previewIssueMessages(job.Preview) {
		if strings.Contains(strings.ToLower(msg), "entr") || strings.Contains(strings.ToLower(msg), "count") {
			t.Errorf("unexpected count notice: %q", msg)
		}
	}
	if len(job.Preview.Statement.Issues) != 0 {
		t.Errorf("issues = %+v, want none", job.Preview.Statement.Issues)
	}
	// Opening the preview and both save paths use that same result and save
	// the two payments; nothing needs the old count check.
	fresh, err := svc.GetImportJob(ctx, uid, view.ID)
	if err != nil || fresh.Summary == nil || fresh.Summary.State != service.ImportStateReady || fresh.Preview == nil || len(fresh.Preview.Statement.Issues) != 0 {
		t.Fatalf("fresh preview = %+v err=%v, want ready with no issues", fresh, err)
	}
	commitStatement(t, svc, uid, fresh)
	var saved int64
	if err := g.Model(&model.LoanPayment{}).Where("account_id = ?", acct).Count(&saved).Error; err != nil || saved != 2 {
		t.Fatalf("saved payments = %d err=%v, want 2", saved, err)
	}
}

// Acceptance 2: paid escrow 600 and next-due escrow 750 in the same statement
// are Ready; the payment is saved with 600, the terms with 750 from the next
// due date, and the next statement paying 750 is Ready too.
func TestLoanCheck_EscrowPaidDiffersFromNextDue(t *testing.T) {
	svc, uid, acct, g := loanCheckEnv(t)
	makeExt := func(opening, closing, principal, interest, escrowPaid, escrowDue, total, periodStart, period, effective string) *ingestion.Extraction {
		rowDay := periodStart[:8] + "01"
		bal, at, ok := ingestion.ParseClosingBalance(closing, period)
		if !ok {
			t.Fatalf("closing %q did not parse", closing)
		}
		zero := dptr("0")
		return &ingestion.Extraction{
			Source: "pdf", Rows: []ingestion.ParsedRow{ingestion.NewRow(1, rowDay, principal, "Principal payment", 1)},
			ClosingBalance: &bal, ClosingBalanceAt: &at,
			Loan: &ingestion.LoanDetails{
				PrincipalAndInterest: dptr("2500.00"), Escrow: dptr(escrowDue), EffectiveOn: dayptr(effective),
				Payments: []ingestion.LoanPayment{{
					Date: *dayptr(rowDay), Total: dptr(total), Principal: dptr(principal),
					Interest: dptr(interest), Escrow: dptr(escrowPaid), Fees: zero,
				}},
				PaidInPeriod: &ingestion.LoanPeriod{
					Total: dptr(total), Principal: dptr(principal), Interest: dptr(interest),
					Escrow: dptr(escrowPaid), Fees: zero,
				},
			},
			Statement: &ingestion.StatementMetadata{
				Institution: "Harborline Mortgage", AccountType: "loan", AccountLastFour: "4821", Currency: "USD",
				PeriodStart: periodStart, PeriodEnd: period, ClosingDate: period, PageCount: 1, ProcessedPages: 1,
				Pages: []ingestion.StatementPage{{Page: 1, Kind: "transactions", Rows: 1, Complete: true}},
			},
		}
	}
	firstExt := makeExt("-400000.00", "-399500.00", "500.00", "2000.00", "600.00", "750.00", "3100.00", "2030-02-17", "2030-03-16", "2030-04-01")
	first := stagedDocument(t, svc, uid, acct, batchLoanDoc(loanWant{file: "escrow-mar"}), firstExt, false)
	if first.Summary == nil || first.Summary.State != service.ImportStateReady || first.Summary.Reason != "" {
		t.Fatalf("first summary = %+v, want ready", first.Summary)
	}
	if first.Preview.Loan == nil || len(first.Preview.Loan.Payments) != 1 || first.Preview.Loan.Payments[0].Escrow == nil || !first.Preview.Loan.Payments[0].Escrow.Equal(dec("600")) {
		t.Fatalf("first preview payments = %+v, want paid escrow 600", first.Preview.Loan)
	}
	if first.Preview.Loan.Terms.Escrow == nil || !first.Preview.Loan.Terms.Escrow.Equal(dec("750")) || first.Preview.Loan.EffectiveOn != "2030-04-01" {
		t.Fatalf("first preview terms = %+v, want escrow 750 effective 2030-04-01", first.Preview.Loan)
	}
	commitStatement(t, svc, uid, first)

	var savedPayments []model.LoanPayment
	if err := g.Where("account_id = ?", acct).Find(&savedPayments).Error; err != nil || len(savedPayments) != 1 {
		t.Fatalf("saved payments = %+v err=%v", savedPayments, err)
	}
	if savedPayments[0].Escrow == nil || !savedPayments[0].Escrow.Equal(dec("600")) {
		t.Fatalf("saved payment escrow = %v, want 600", savedPayments[0].Escrow)
	}
	var terms []model.LoanTerm
	if err := g.Where("account_id = ?", acct).Order("effective_on").Find(&terms).Error; err != nil || len(terms) != 1 {
		t.Fatalf("saved terms = %+v err=%v", terms, err)
	}
	if terms[0].Escrow == nil || !terms[0].Escrow.Equal(dec("750")) || terms[0].EffectiveOn.Format(time.DateOnly) != "2030-04-01" {
		t.Fatalf("saved terms = %+v, want escrow 750 from 2030-04-01", terms[0])
	}

	secondExt := makeExt("-399500.00", "-398997.50", "502.50", "1997.50", "750.00", "750.00", "3250.00", "2030-03-17", "2030-04-16", "2030-05-01")
	second := stagedDocument(t, svc, uid, acct, batchLoanDoc(loanWant{file: "escrow-apr"}), secondExt, false)
	if second.Summary == nil || second.Summary.State != service.ImportStateReady || second.Summary.Reason != "" {
		t.Fatalf("second summary = %+v, want ready while paying 750", second.Summary)
	}
	if second.Preview.Loan == nil || len(second.Preview.Loan.Payments) != 1 || second.Preview.Loan.Payments[0].Escrow == nil || !second.Preview.Loan.Payments[0].Escrow.Equal(dec("750")) {
		t.Fatalf("second preview = %+v, want paid escrow 750", second.Preview.Loan)
	}
	commitStatement(t, svc, uid, second)
	var paymentCount int64
	if err := g.Model(&model.LoanPayment{}).Where("account_id = ?", acct).Count(&paymentCount).Error; err != nil || paymentCount != 2 {
		t.Fatalf("saved payment count = %d err=%v, want 2", paymentCount, err)
	}
}

// Acceptance 3: each of the three checks is off by 12.00 once. None is Ready,
// and the list and the preview give the same reason naming the item and 12.00.
func TestLoanCheck_EachOfThreeChecksOffByTwelveNeedsLook(t *testing.T) {
	cases := []struct {
		name   string
		tweak  func(*ingestion.Extraction)
		reason []string
	}{
		{
			name: "payment parts vs payment total",
			tweak: func(ext *ingestion.Extraction) {
				ext.Loan.Payments[0].Total = dptr("3112.00")
			},
			reason: []string{"Payment on 2030-07-01", "parts add up to 3100.00", "printed total is 3112.00", "12.00"},
		},
		{
			name: "payments vs printed period totals",
			tweak: func(ext *ingestion.Extraction) {
				ext.Loan.PaidInPeriod.Total = dptr("3362.00")
			},
			reason: []string{"total paid in this period", "3362.00", "3350.00", "12.00"},
		},
		{
			name: "principal rows vs printed period principal",
			tweak: func(ext *ingestion.Extraction) {
				ext.Loan.PaidInPeriod.Principal = dptr("772.08")
			},
			reason: []string{"principal paid in this period", "772.08", "760.08", "12.00"},
		},
		{
			name: "principal rows vs opening to closing change",
			tweak: func(ext *ingestion.Extraction) {
				ext.Statement.Summary.Opening = "-400000.00"
				ext.Statement.Summary.Closing = "-399227.92"
				bal, at, ok := ingestion.ParseClosingBalance("-399227.92", batchLoanWant[4].period)
				if !ok {
					t.Fatal("closing did not parse")
				}
				ext.ClosingBalance, ext.ClosingBalanceAt = &bal, &at
			},
			reason: []string{"balance goes from", "-400000.00", "-399227.92", "a change of 772.08", "rows add up to 760.08", "12.00"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, uid, acct, _ := loanCheckEnv(t)
			ctx := context.Background()
			w := batchLoanWant[4]
			ext := batchLoanExtraction(w)
			tc.tweak(ext)
			view := stagedDocument(t, svc, uid, acct, batchLoanDoc(w), ext, false)
			if view.Summary == nil || view.Summary.State != service.ImportStateNeedsLook {
				t.Fatalf("summary = %+v, want needs_look", view.Summary)
			}
			reason := view.Summary.Reason
			for _, want := range tc.reason {
				if !strings.Contains(reason, want) {
					t.Errorf("list reason = %q, want %q", reason, want)
				}
			}
			active, err := svc.ListActiveImportJobs(ctx, uid, acct)
			if err != nil || len(active) != 1 || active[0].Summary == nil || active[0].Summary.Reason != reason {
				t.Fatalf("list = %+v err=%v, want same reason %q", active, err, reason)
			}
			job, err := svc.GetImportJob(ctx, uid, view.ID)
			if err != nil || job.Preview == nil {
				t.Fatalf("get job: %+v err=%v", job, err)
			}
			if job.Preview.Reconciled == nil || *job.Preview.Reconciled || job.Preview.TotalsProveRows {
				t.Fatalf("reconciled=%v proven=%v, want false", job.Preview.Reconciled, job.Preview.TotalsProveRows)
			}
			found := false
			for _, msg := range previewIssueMessages(job.Preview) {
				if msg == reason {
					found = true
				}
			}
			if !found {
				t.Errorf("preview issues %q do not carry list reason %q", previewIssueMessages(job.Preview), reason)
			}
		})
	}
}

// Acceptance 4: no printed principal, only the count differs. It takes the
// existing no-proof path; dropping the count check must not make it Ready.
func TestLoanCheck_NoPrintedPrincipalOnlyCountDiffIsNotProven(t *testing.T) {
	svc, uid, acct, _ := loanCheckEnv(t)
	ctx := context.Background()
	w := batchLoanWant[4]
	ext := batchLoanExtraction(w)
	ext.Loan.PaidInPeriod.Principal = nil
	ext.Statement.Summary.CreditCount = 1 // two principal rows

	view := stagedDocument(t, svc, uid, acct, batchLoanDoc(w), ext, false)
	if view.Summary == nil || view.Summary.State != service.ImportStateNeedsLook {
		t.Fatalf("summary = %+v, want needs_look", view.Summary)
	}
	if !strings.Contains(view.Summary.Reason, "proves every row") {
		t.Fatalf("reason = %q, want the existing no-proof reason", view.Summary.Reason)
	}
	if strings.Contains(strings.ToLower(view.Summary.Reason), "count") {
		t.Fatalf("reason = %q, still mentions counts", view.Summary.Reason)
	}
	job, err := svc.GetImportJob(ctx, uid, view.ID)
	if err != nil || job.Preview == nil {
		t.Fatalf("get job: %+v err=%v", job, err)
	}
	if job.Preview.TotalsProveRows {
		t.Fatal("totals_prove_rows = true, want false without a printed principal")
	}
	if job.Preview.Reconciled == nil || !*job.Preview.Reconciled {
		t.Fatalf("reconciled = %v, want true (no conflicting totals)", job.Preview.Reconciled)
	}
}

// HELOC fixture with a new advance and a repayment. Summary debits/credits
// include non-principal amounts and counts don't match the principal rows.
func helocCheckExtraction(closing string) *ingestion.Extraction {
	bal, at, _ := ingestion.ParseClosingBalance(closing, "2030-05-31")
	zero := dptr("0")
	return &ingestion.Extraction{
		Source: "pdf",
		Rows: []ingestion.ParsedRow{
			ingestion.NewRow(1, "2030-05-06", "-2500.00", "Advance", 1),
			ingestion.NewRow(2, "2030-05-20", "250.00", "Payment - thank you", 1),
		},
		ClosingBalance: &bal, ClosingBalanceAt: &at,
		Loan: &ingestion.LoanDetails{
			CreditLimit: dptr("50000.00"),
			Payments: []ingestion.LoanPayment{{
				Date: *dayptr("2030-05-20"), Total: dptr("380.55"), Principal: dptr("250.00"),
				Interest: dptr("130.55"), Escrow: zero, Fees: zero, Unapplied: zero,
			}},
			PaidInPeriod: &ingestion.LoanPeriod{
				Total: dptr("380.55"), Principal: dptr("250.00"), Interest: dptr("130.55"),
				Escrow: zero, Fees: zero, Unapplied: zero,
			},
		},
		Statement: &ingestion.StatementMetadata{
			Institution: "Example Bank", AccountType: "loan", AccountLastFour: "4821", Currency: "USD",
			PeriodStart: "2030-05-01", PeriodEnd: "2030-05-31", ClosingDate: "2030-05-31",
			PageCount: 1, ProcessedPages: 1,
			Pages: []ingestion.StatementPage{{Page: 1, Kind: "transactions", Rows: 2, Complete: true}},
			Summary: ingestion.StatementSummary{
				Opening: "-20000.00", Closing: closing, Debits: "2630.55", Credits: "405.55",
				DebitCount: 2, CreditCount: 1,
			},
		},
	}
}

// Acceptance 5: a credit line with a new advance and a repayment is Ready;
// its debits/credits totals no longer raise a false difference, while an
// opening-to-closing mismatch of 12.00 is still blocked.
func TestLoanCheck_CreditLineDrawAndRepayment(t *testing.T) {
	svc, uid, acct, _ := loanCheckEnv(t)
	doc := func(tag string) ingestion.Document {
		return ingestion.Document{Filename: "heloc-" + tag + ".pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic heloc " + tag)}
	}
	good := stagedDocument(t, svc, uid, acct, doc("good"), helocCheckExtraction("-22250.00"), false)
	if good.Summary == nil || good.Summary.State != service.ImportStateReady || good.Summary.Reason != "" {
		t.Fatalf("heloc summary = %+v, want ready", good.Summary)
	}
	if len(good.Preview.Statement.Issues) != 0 {
		t.Fatalf("heloc issues = %+v, want none", good.Preview.Statement.Issues)
	}
	if good.Preview.Reconciled == nil || !*good.Preview.Reconciled || !good.Preview.TotalsProveRows {
		t.Fatalf("heloc reconciled=%v proven=%v, want both true", good.Preview.Reconciled, good.Preview.TotalsProveRows)
	}

	bad := stagedDocument(t, svc, uid, acct, doc("bad"), helocCheckExtraction("-22262.00"), false)
	if bad.Summary == nil || bad.Summary.State != service.ImportStateNeedsLook {
		t.Fatalf("bad heloc summary = %+v, want needs_look", bad.Summary)
	}
	for _, want := range []string{"balance goes from", "-20000.00", "-22262.00", "a change of -2262.00", "rows add up to -2250.00", "12.00"} {
		if !strings.Contains(bad.Summary.Reason, want) {
			t.Errorf("bad heloc reason = %q, want %q", bad.Summary.Reason, want)
		}
	}
}

// Acceptance 7: previews read before the upgrade show the new rules when
// reopened, without being read again, and keep their payments and terms.
func TestLoanCheck_OldPreviewReopensWithNewRules(t *testing.T) {
	svc, uid, acct, g := loanCheckEnv(t)
	ctx := context.Background()
	w := batchLoanWant[4]

	// Old preview marked Needs a look only by the old count check: it stored
	// the old notice and had one credit_count for two payment rows.
	oldLook := batchLoanExtraction(w)
	oldLook.Statement.Summary.CreditCount = 1
	oldLook.Statement.Issues = []ingestion.StatementIssue{{
		Code: "unbalanced", Message: "The statement counts 1 entries of money in, but 2 were read.",
	}}
	lookView := stagedDocument(t, svc, uid, acct, batchLoanDoc(w), oldLook, false)
	if lookView.Summary == nil || lookView.Summary.State != service.ImportStateReady || lookView.Summary.Reason != "" {
		t.Fatalf("old needs-look preview reopened as %+v, want ready", lookView.Summary)
	}
	if len(lookView.Preview.Statement.Issues) != 0 {
		t.Fatalf("old stale notice still shown: %+v", lookView.Preview.Statement.Issues)
	}
	if lookView.Preview.Loan == nil || len(lookView.Preview.Loan.Payments) != 2 ||
		lookView.Preview.Loan.Terms.PrincipalAndInterest != nil || lookView.Preview.Loan.Payments[0].Total == nil ||
		!lookView.Preview.Loan.Payments[0].Total.Equal(dec("3100.00")) || !lookView.Preview.Loan.Payments[1].Principal.Equal(dec("250.00")) {
		t.Fatalf("payments/terms changed on reopen: %+v", lookView.Preview.Loan)
	}
	// It stays Ready in the list and saves with the same payments.
	active, err := svc.ListActiveImportJobs(ctx, uid, acct)
	if err != nil || len(active) != 1 || active[0].Summary.State != service.ImportStateReady {
		t.Fatalf("list after reopen = %+v err=%v", active, err)
	}
	commitStatement(t, svc, uid, lookView)
	var pays []model.LoanPayment
	if err := g.Where("account_id = ?", acct).Order("payment_date, id").Find(&pays).Error; err != nil || len(pays) != 2 {
		t.Fatalf("saved payments = %+v err=%v, want 2", pays, err)
	}

	// A stored preview that looked Ready under the old rules, but whose printed
	// period total is 12.00 off the payment list, now needs a look.
	svc2, uid2, acct2, _ := loanCheckEnv(t)
	oldReady := batchLoanExtraction(w)
	oldReady.Loan.PaidInPeriod.Total = dptr("3362.00")
	view2 := stagedDocument(t, svc2, uid2, acct2, batchLoanDoc(w), oldReady, false)
	if view2.Summary == nil || view2.Summary.State != service.ImportStateNeedsLook {
		t.Fatalf("old ready preview reopened as %+v, want needs_look", view2.Summary)
	}
	for _, want := range []string{"total paid in this period", "3362.00", "3350.00", "12.00"} {
		if !strings.Contains(view2.Summary.Reason, want) {
			t.Errorf("reopened reason = %q, want %q", view2.Summary.Reason, want)
		}
	}
	if view2.Preview.Loan == nil || len(view2.Preview.Loan.Payments) != 2 ||
		!view2.Preview.Loan.Payments[0].Total.Equal(dec("3100.00")) || !view2.Preview.Loan.Payments[1].Principal.Equal(dec("250.00")) {
		t.Fatalf("payments changed on reopen: %+v", view2.Preview.Loan)
	}
}

// Overlay 3: importing out of order, or undoing one statement and importing
// it again, leaves every statement's checks the same; a missing middle
// statement never makes another statement look wrong.
func TestLoanCheck_OrderUndoAndReimportKeepChecks(t *testing.T) {
	svc, uid, acct, _ := loanCheckEnv(t)
	ctx := context.Background()
	months := []int{4, 5, 6} // 2030-07, 2030-08, 2030-09
	docs := make([]ingestion.Document, len(months))
	exts := make([]*ingestion.Extraction, len(months))
	views := make([]*service.ImportJobView, len(months))
	for i, idx := range months {
		w := batchLoanWant[idx]
		docs[i] = batchLoanDoc(w)
		exts[i] = batchLoanExtraction(w)
		views[i] = stagedDocument(t, svc, uid, acct, docs[i], exts[i], false)
		if views[i].Summary == nil || views[i].Summary.State != service.ImportStateReady || views[i].Preview == nil || views[i].Preview.Reconciled == nil || !*views[i].Preview.Reconciled || !views[i].Preview.TotalsProveRows {
			t.Fatalf("month %s summary = %+v, want ready and proven", w.file, views[i].Summary)
		}
	}
	// Import the middle one first; the earlier and later ones stay Ready.
	commitStatement(t, svc, uid, views[1])
	for _, i := range []int{0, 2} {
		job, err := svc.GetImportJob(ctx, uid, views[i].ID)
		if err != nil || job.Summary == nil || job.Summary.State != service.ImportStateReady || job.Preview == nil || !job.Preview.TotalsProveRows {
			t.Fatalf("month index %d after middle import = %+v err=%v, want ready", i, job, err)
		}
		commitStatement(t, svc, uid, job)
	}
	// Undo the middle statement and import it again with new bytes.
	if _, err := svc.UndoImport(ctx, uid, views[1].ID); err != nil {
		t.Fatalf("undo middle: %v", err)
	}
	againDoc := ingestion.Document{Filename: "loan-2030-08-again.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic loan again")}
	again := stagedDocument(t, svc, uid, acct, againDoc, batchLoanExtraction(batchLoanWant[5]), false)
	if again.Summary == nil || again.Summary.State != service.ImportStateReady || again.Summary.Reason != "" {
		t.Fatalf("re-imported middle summary = %+v, want ready", again.Summary)
	}
	if again.Preview == nil || again.Preview.Reconciled == nil || !*again.Preview.Reconciled || !again.Preview.TotalsProveRows {
		t.Fatalf("re-imported middle preview = %+v, want reconciled and proven", again.Preview)
	}
	commitStatement(t, svc, uid, again)
}

// Supplement 16:53 acceptance 5-7: the printed regular monthly payment total
// is checked against the next payment terms; a mismatch needs a look with the
// printed, read and difference figures, and a missing total or part skips it.
func TestLoanCheck_NextPaymentRegularTotal(t *testing.T) {
	base := func() (*ingestion.Document, *ingestion.Extraction) {
		w := batchLoanWant[4]
		ext := batchLoanExtraction(w)
		ext.Loan.PrincipalAndInterest = dptr("2500.00")
		ext.Loan.Escrow = dptr("600.00")
		ext.Loan.EffectiveOn = dayptr("2030-09-01")
		doc := batchLoanDoc(w)
		return &doc, ext
	}
	t.Run("mismatch needs a look and can still be saved", func(t *testing.T) {
		svc, uid, acct, _ := loanCheckEnv(t)
		ctx := context.Background()
		doc, ext := base()
		ext.Loan.NextPaymentTotal = dptr("3110.00")
		view := stagedDocument(t, svc, uid, acct, *doc, ext, false)
		if view.Summary == nil || view.Summary.State != service.ImportStateNeedsLook {
			t.Fatalf("summary = %+v, want needs_look", view.Summary)
		}
		reason := view.Summary.Reason
		for _, want := range []string{"regular monthly payment", "3110.00", "3100.00", "10.00"} {
			if !strings.Contains(reason, want) {
				t.Errorf("reason = %q, want %q", reason, want)
			}
		}
		active, err := svc.ListActiveImportJobs(ctx, uid, acct)
		if err != nil || len(active) != 1 || active[0].Summary == nil || active[0].Summary.State != service.ImportStateNeedsLook || active[0].Summary.Reason != reason {
			t.Fatalf("list = %+v err=%v, want same needs_look reason", active, err)
		}
		job, err := svc.GetImportJob(ctx, uid, view.ID)
		if err != nil || job.Preview == nil {
			t.Fatalf("get job: %+v err=%v", job, err)
		}
		found := false
		for _, msg := range previewIssueMessages(job.Preview) {
			if msg == reason {
				found = true
			}
		}
		if !found {
			t.Errorf("preview issues %q do not carry list reason %q", previewIssueMessages(job.Preview), reason)
		}
		commitStatement(t, svc, uid, job)
	})
	for _, tc := range []struct {
		name  string
		apply func(*ingestion.LoanDetails)
	}{
		{"matching total is ready", func(l *ingestion.LoanDetails) { l.NextPaymentTotal = dptr("3100.00") }},
		{"old preview without total is ready", func(l *ingestion.LoanDetails) { l.NextPaymentTotal = nil }},
		{"late fee total left blank is ready", func(l *ingestion.LoanDetails) { l.NextPaymentTotal = nil }},
		{"missing escrow skips the check", func(l *ingestion.LoanDetails) {
			l.Escrow = nil
			l.NextPaymentTotal = dptr("3100.00")
		}},
		{"missing principal and interest skips the check", func(l *ingestion.LoanDetails) {
			l.PrincipalAndInterest = nil
			l.NextPaymentTotal = dptr("3100.00")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, uid, acct, _ := loanCheckEnv(t)
			doc, ext := base()
			tc.apply(ext.Loan)
			view := stagedDocument(t, svc, uid, acct, *doc, ext, false)
			if view.Summary == nil || view.Summary.State != service.ImportStateReady || view.Summary.Reason != "" {
				t.Fatalf("summary = %+v, want ready with no reason", view.Summary)
			}
			for _, msg := range previewIssueMessages(view.Preview) {
				if strings.Contains(msg, "regular monthly payment") {
					t.Fatalf("unexpected notice %q", msg)
				}
			}
		})
	}
}

// Supplement 16:53 acceptance 9: undo an imported statement, select the same
// file again and re-read it; the terms take the new read, payments do not
// duplicate, and the ending balance matches the balance before undo.
func TestLoanCheck_UndoAndReselectSameFileUsesNewRead(t *testing.T) {
	svc, uid, acct, g := loanCheckEnv(t)
	ctx := context.Background()
	w := batchLoanWant[0]
	doc := batchLoanDoc(w)
	read := func(pi, escrow, total string) *ingestion.Extraction {
		ext := batchLoanExtraction(w)
		ext.Loan.PrincipalAndInterest = dptr(pi)
		ext.Loan.Escrow = dptr(escrow)
		ext.Loan.NextPaymentTotal = dptr(total)
		ext.Loan.EffectiveOn = dayptr("2030-04-01")
		return ext
	}
	first := stagedDocument(t, svc, uid, acct, doc, read("2500.00", "600.00", "3100.00"), false)
	if first.Summary == nil || first.Summary.State != service.ImportStateReady || first.Summary.Reason != "" {
		t.Fatalf("first summary = %+v, want ready", first.Summary)
	}
	commitStatement(t, svc, uid, first)
	before := loanPositionQuantity(t, g, uid, acct)
	if _, err := svc.UndoImport(ctx, uid, first.ID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	second := stagedDocument(t, svc, uid, acct, doc, read("2600.00", "600.00", "3200.00"), false)
	if second.Summary == nil || second.Summary.State != service.ImportStateReady || second.Summary.Reason != "" {
		t.Fatalf("second summary = %+v, want ready", second.Summary)
	}
	commitStatement(t, svc, uid, second)
	var terms []model.LoanTerm
	if err := g.Where("account_id = ?", acct).Find(&terms).Error; err != nil || len(terms) != 1 {
		t.Fatalf("terms = %+v err=%v, want one", terms, err)
	}
	if terms[0].PrincipalAndInterest == nil || !terms[0].PrincipalAndInterest.Equal(dec("2600.00")) ||
		terms[0].Escrow == nil || !terms[0].Escrow.Equal(dec("600.00")) {
		t.Fatalf("terms after re-read = %+v, want principal_and_interest 2600.00 and escrow 600.00", terms[0])
	}
	var payments int64
	if err := g.Model(&model.LoanPayment{}).Where("account_id = ?", acct).Count(&payments).Error; err != nil || payments != 1 {
		t.Fatalf("payments = %d err=%v, want 1 without duplication", payments, err)
	}
	after := loanPositionQuantity(t, g, uid, acct)
	if !after.Equal(before) {
		t.Fatalf("ending balance after undo and re-import = %s, want %s", after, before)
	}
}
