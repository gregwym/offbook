package ai

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

func loadLoanAnswer(t *testing.T, name string) *ingestion.Extraction {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "loan_model_outputs", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed documentExtraction
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	ext, err := buildExtraction(&parsed, "pdf", ingestion.Document{}, "page_images")
	if err != nil {
		t.Fatal(err)
	}
	return ext
}

// Real-model outputs on the five synthetic baseline statements plus a sixth
// with a different layout and two payments each carrying a breakdown. The
// statements are synthetic; these assertions pin every printed term and
// payment part and that missing ones stay empty.
func TestLoanAnswers_PrintedTermsAndPayments(t *testing.T) {
	type pay struct{ date, total, principal, interest, escrow, fees, unapplied string }
	cases := []struct {
		name      string
		rate      string
		rateType  string
		changes   string
		pi        string
		escrow    string
		effective string
		matures   string
		ioUntil   string
		opened    string
		original  string
		limit     string
		escrowBal string
		payments  []pay
	}{
		{name: "a", rate: "4.75", rateType: "variable", changes: "2031-10-01", pi: "1434.53", escrow: "235.18", effective: "2031-04-01", escrowBal: "1870.22",
			payments: []pay{{"2031-03-05", "1669.71", "", "", "", "", ""}}},
		{name: "b", rate: "6.125", effective: "2031-01-01", matures: "2054-11-01", escrowBal: "4102.55",
			payments: []pay{{"2030-12-01", "4021.90", "498.65", "2617.64", "905.61", "", ""}, {"2030-12-08", "1000.00", "1000.00", "0.00", "0.00", "", ""}}},
		{name: "c", payments: []pay{{"2030-05-20", "380.55", "250.00", "130.55", "", "", ""}}},
		{name: "d", pi: "240.00", effective: "2030-09-12",
			payments: []pay{{"2030-08-12", "240.00", "", "", "", "", ""}}},
		{name: "e", rate: "5.875", rateType: "variable", changes: "2033-10-01", pi: "4394.01", escrow: "1210.44", effective: "2030-10-01", matures: "2056-10-01", ioUntil: "2033-10-01", opened: "2026-10-01", original: "900000.00",
			payments: []pay{{"2030-09-01", "5616.69", "0.00", "4406.25", "1210.44", "", "0.00"}, {"2030-09-09", "2500.00", "2500.00", "0.00", "0.00", "", "0.00"}, {"2030-09-15", "150.00", "0.00", "0.00", "0.00", "", "150.00"}}},
		{name: "f", rate: "7.250", pi: "2120.15", escrow: "410.00", effective: "2032-07-01", matures: "2057-05-01", opened: "2027-05-15", original: "380000.00",
			payments: []pay{{"2032-06-05", "2530.15", "1163.12", "1367.03", "0.00", "0.00", ""}, {"2032-06-20", "2530.15", "1000.00", "1120.15", "410.00", "0.00", ""}}},
		// g is an older answer where the model had already joined printed PMI
		// into escrow for both the terms and the payment; it still reads the same.
		{name: "g", rate: "6.000", pi: "2500.00", escrow: "500.00", effective: "2032-09-01", matures: "2057-08-01",
			payments: []pay{{"2032-08-15", "3000.00", "1000.00", "1500.00", "500.00", "", ""}}},
	}
	checkDec := func(t *testing.T, label string, p *decimal.Decimal, want string) {
		t.Helper()
		if want == "" {
			if p != nil {
				t.Errorf("%s = %s, want empty", label, p)
			}
			return
		}
		if p == nil || !p.Equal(decimal.RequireFromString(want)) {
			t.Errorf("%s = %v, want %s", label, p, want)
		}
	}
	day := func(d *time.Time) string {
		if d == nil {
			return ""
		}
		return d.Format(time.DateOnly)
	}
	checkDay := func(t *testing.T, label string, d *time.Time, want string) {
		t.Helper()
		if got := day(d); got != want {
			t.Errorf("%s = %q, want %q", label, got, want)
		}
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ext := loadLoanAnswer(t, c.name)
			l := ext.Loan
			if l == nil {
				t.Fatalf("no loan block")
			}
			checkDec(t, "rate", l.Rate, c.rate)
			if l.RateType != c.rateType {
				t.Errorf("rate_type = %q, want %q", l.RateType, c.rateType)
			}
			checkDay(t, "rate_changes_on", l.RateChangesOn, c.changes)
			checkDec(t, "principal_and_interest", l.PrincipalAndInterest, c.pi)
			checkDec(t, "escrow", l.Escrow, c.escrow)
			checkDay(t, "effective_on", l.EffectiveOn, c.effective)
			checkDay(t, "matures_on", l.MaturesOn, c.matures)
			checkDay(t, "interest_only_until", l.InterestOnlyUntil, c.ioUntil)
			checkDay(t, "opened_on", l.OpenedOn, c.opened)
			checkDec(t, "original_amount", l.OriginalAmount, c.original)
			checkDec(t, "credit_limit", l.CreditLimit, c.limit)
			checkDec(t, "escrow_balance", l.EscrowBalance, c.escrowBal)
			if len(l.Payments) != len(c.payments) {
				t.Fatalf("payments = %+v, want %d", l.Payments, len(c.payments))
			}
			for i, want := range c.payments {
				p := l.Payments[i]
				if got := p.Date.Format(time.DateOnly); got != want.date {
					t.Errorf("payment %d date = %s, want %s", i, got, want.date)
				}
				label := "payment " + want.date + " "
				checkDec(t, label+"total", p.Total, want.total)
				checkDec(t, label+"principal", p.Principal, want.principal)
				checkDec(t, label+"interest", p.Interest, want.interest)
				checkDec(t, label+"escrow", p.Escrow, want.escrow)
				checkDec(t, label+"fees", p.Fees, want.fees)
				checkDec(t, label+"unapplied", p.Unapplied, want.unapplied)
			}
		})
	}
}

func TestStatementPrompt_PMIJoinsEscrow(t *testing.T) {
	for _, want := range []string{
		"Mortgage insurance (PMI) printed on its own line belongs in escrow for both the loan terms and each payment",
		"it never reduces principal and is not part of principal_and_interest, and never add it to escrow yourself",
		"escrow (without any mortgage insurance (PMI) printed on its own line)",
		"pmi (mortgage insurance (PMI) printed on its own line, copied as printed; leave blank when not printed on its own line)",
		"pmi: mortgage insurance (PMI) printed on its own line for that payment, copied as printed; leave it blank when not printed on its own line",
	} {
		if !strings.Contains(statementSystemPrompt, want) {
			t.Errorf("statement prompt is missing %q", want)
		}
	}
	for _, gone := range []string{
		"escrow (including mortgage insurance (PMI) when printed on its own line)",
		"including mortgage insurance (PMI) when printed on its own line",
	} {
		if strings.Contains(statementSystemPrompt, gone) {
			t.Errorf("statement prompt still asks the model to combine PMI: %q", gone)
		}
	}
}

// Acceptance 1/4: next payment principal and interest are copied apart and
// summed in code; the model is never asked to add them.
func TestStatementPrompt_NextPaymentPartsCopiedNotAdded(t *testing.T) {
	for _, want := range []string{
		"principal_and_interest: the printed combined regular principal and interest part of the next monthly payment, without escrow, fees or past due amounts; copy it when printed and leave it blank when principal and interest are printed only apart.",
		"next_principal and next_interest: the printed separate principal and interest parts of that next monthly payment; copy each when printed apart and leave it blank when the statement prints only their combined figure. Never add them yourself.",
		"next_payment_total: the printed regular monthly payment total for the next payment",
	} {
		if !strings.Contains(statementSystemPrompt, want) {
			t.Errorf("statement prompt is missing %q", want)
		}
	}
	if strings.Contains(statementSystemPrompt, "add the two when they are printed apart") {
		t.Error("statement prompt still asks the model to add principal and interest")
	}
}

func TestStatementPrompt_PaidInPeriodCopied(t *testing.T) {
	for _, want := range []string{
		`"paid_in_period":{"total":"","principal":"","interest":"","escrow":"","fees":"","unapplied":""}`,
		"- loan.paid_in_period: how all payments received in this period were applied together, copied when the document prints it as a total for the period, next to or instead of the year-to-date figures. Such a column can be headed paid last period, paid last month or since your last statement; it means the period of this statement. Leave it blank when it is not printed. Never use year-to-date totals and never add it up yourself.",
	} {
		if !strings.Contains(statementSystemPrompt, want) {
			t.Errorf("statement prompt is missing %q", want)
		}
	}
	props := statementFormat()["properties"].(map[string]any)["loan"].(map[string]any)["properties"].(map[string]any)
	period, ok := props["paid_in_period"].(map[string]any)
	if !ok {
		t.Fatalf("statementFormat loan has no paid_in_period: %+v", props)
	}
	for _, field := range []string{"total", "principal", "interest", "escrow", "fees", "unapplied"} {
		if _, ok := period["properties"].(map[string]any)[field]; !ok {
			t.Errorf("statementFormat paid_in_period lacks %q", field)
		}
	}
}

func TestLoanAnswers_PaidInPeriodRead(t *testing.T) {
	raw := `{"statement":{"account_type":"loan","currency":"USD","page_count":1,"period_start":"2031-05-17","period_end":"2031-06-16","closing_date":"2031-06-16"},
		"pages":[{"page":1,"kind":"transactions","rows_count":1,"complete":true}],
		"rows":[{"date":"2031-06-01","amount":"250.00","description":"Principal curtailment","confidence":0.99,"page":1,"source_text":"06/01 Principal Curtailment 250.00","source_locator":"p1:line 2"}],
		"summary":{},"closing_balance":"-399250.00","statement_date":"2031-06-16",
		"loan":{"paid_in_period":{"total":"3350.00","principal":"750.00","interest":"2000.00","escrow":"600.00","fees":"0.00","unapplied":"0.00"},
			"payments":[{"date":"2031-06-01","total":"3100.00"},{"date":"2031-06-01","total":"250.00","principal":"250.00"}]}}`
	var parsed documentExtraction
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatal(err)
	}
	ext, err := buildExtraction(&parsed, "pdf", ingestion.Document{}, "page_images")
	if err != nil {
		t.Fatal(err)
	}
	if ext.Loan == nil || ext.Loan.PaidInPeriod == nil {
		t.Fatalf("loan paid_in_period = %+v", ext.Loan)
	}
	want := map[string]*decimal.Decimal{
		"total": ext.Loan.PaidInPeriod.Total, "principal": ext.Loan.PaidInPeriod.Principal,
		"interest": ext.Loan.PaidInPeriod.Interest, "escrow": ext.Loan.PaidInPeriod.Escrow,
		"fees": ext.Loan.PaidInPeriod.Fees, "unapplied": ext.Loan.PaidInPeriod.Unapplied,
	}
	for name, got := range want {
		if got == nil {
			t.Errorf("paid_in_period %s = nil", name)
		}
	}
	if !ext.Loan.PaidInPeriod.Principal.Equal(decimal.RequireFromString("750")) {
		t.Errorf("paid_in_period principal = %v, want 750", ext.Loan.PaidInPeriod.Principal)
	}
	if len(ext.Loan.Payments) != 2 || ext.Loan.Payments[0].Principal != nil {
		t.Errorf("payments = %+v, want two payments with the first unsplit", ext.Loan.Payments)
	}
}

func TestReadStatement_InternalFieldNamesNotShown(t *testing.T) {
	ext := readAnswer(t, `{"statement":{"account_type":"loan","currency":"USD","page_count":1},
		"pages":[{"page":1,"kind":"summary","rows_count":0,"complete":true}],
		"rows":[],"closing_balance":"-120000.00","statement_date":"2026-05-31",
		"notes":"No principal row was listed because loan.payments is empty and escrow_balance was printed."}`)
	for _, issue := range ext.Statement.Issues {
		if strings.Contains(issue.Message, "loan.payments") || strings.Contains(issue.Message, "escrow_balance") {
			t.Fatalf("issue shows internal field names: %+v", issue)
		}
	}
}

// A loan statement that counts its two payments as one is not a difference:
// entry counts are not compared with the principal rows (#1258).
func TestLoanAnswers_CreditCountDoesNotFlagLoan(t *testing.T) {
	raw := `{"statement":{"account_type":"loan","currency":"USD","page_count":1,"period_start":"2030-06-17","period_end":"2030-07-16","closing_date":"2030-07-16"},
		"pages":[{"page":1,"kind":"transactions","rows_count":2,"complete":true}],
		"rows":[
			{"date":"2030-07-01","amount":"510.08","description":"Payment Received","confidence":0.99,"page":1,"source_text":"07/01 Payment Received","source_locator":"p1:line 1"},
			{"date":"2030-07-01","amount":"250.00","description":"Principal Curtailment","confidence":0.99,"page":1,"source_text":"07/01 Principal Curtailment","source_locator":"p1:line 2"}],
		"summary":{"credit_count":1},
		"closing_balance":"-397224.87","statement_date":"2030-07-16",
		"loan":{"principal_and_interest":"2500.00","escrow":"600.00","effective_on":"2030-08-01",
			"paid_in_period":{"total":"3350.00","principal":"760.08","interest":"1989.92","escrow":"600.00","fees":"0.00","unapplied":"0.00"},
			"payments":[
				{"date":"2030-07-01","total":"3100.00","principal":"510.08","interest":"1989.92","escrow":"600.00","fees":"0.00"},
				{"date":"2030-07-01","total":"250.00","principal":"250.00"}]}}`
	var parsed documentExtraction
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatal(err)
	}
	ext, err := buildExtraction(&parsed, "pdf", ingestion.Document{}, "page_images")
	if err != nil {
		t.Fatal(err)
	}
	for _, issue := range ext.Statement.Issues {
		if issue.Code == "unbalanced" || strings.Contains(strings.ToLower(issue.Message), "counts") {
			t.Fatalf("unexpected loan count/balance notice: %+v", issue)
		}
	}
}

func parseLoanExtraction(t *testing.T, raw, source, method string) *ingestion.Extraction {
	t.Helper()
	var parsed documentExtraction
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatal(err)
	}
	ext, err := buildExtraction(&parsed, source, ingestion.Document{}, method)
	if err != nil {
		t.Fatal(err)
	}
	return ext
}

func loanOnlyJSON(loan string) string {
	return `{"statement":{"account_type":"loan","currency":"USD","page_count":1,"period_start":"2031-05-17","period_end":"2031-06-16","closing_date":"2031-06-16"},
		"pages":[{"page":1,"kind":"transactions","rows_count":0,"complete":true}],
		"rows":[],"summary":{},"closing_balance":"-399250.00","statement_date":"2031-06-16",
		"loan":` + loan + `}`
}

// Acceptance 1: printed next principal and interest are copied apart by the
// model and added in decimal code.
func TestLoanAnswers_NextPaymentPartsAddedInCode(t *testing.T) {
	ext := parseLoanExtraction(t, loanOnlyJSON(`{"principal_and_interest":"","next_principal":"1,234.56","next_interest":"2,345.67","escrow":"400.00","pmi":"100.00","effective_on":"2031-06-01",
		"payments":[{"date":"2031-06-01","total":"3000.00","principal":"1000.00","interest":"1500.00","escrow":"400.00","pmi":"100.00"}]}`), "pdf", "page_images")
	if ext.Loan == nil {
		t.Fatal("no loan")
	}
	check := func(name string, got *decimal.Decimal, want string) {
		t.Helper()
		if want == "" {
			if got != nil {
				t.Errorf("%s = %s, want empty", name, got)
			}
			return
		}
		if got == nil || !got.Equal(decimal.RequireFromString(want)) {
			t.Errorf("%s = %v, want %s", name, got, want)
		}
	}
	check("principal_and_interest", ext.Loan.PrincipalAndInterest, "3580.23")
	check("escrow (with printed PMI)", ext.Loan.Escrow, "500.00")
	if len(ext.Loan.Payments) != 1 {
		t.Fatalf("payments = %+v, want one", ext.Loan.Payments)
	}
	check("payment escrow (with printed PMI)", ext.Loan.Payments[0].Escrow, "500.00")
}

// Acceptance 2: a printed combined figure wins; when both forms are printed
// the combined one is used. Only one printed part leaves the sum empty.
func TestLoanAnswers_NextPaymentCombinedAndIncomplete(t *testing.T) {
	check := func(t *testing.T, loan string, want string) {
		t.Helper()
		ext := parseLoanExtraction(t, loanOnlyJSON(loan), "pdf", "page_images")
		if ext.Loan == nil {
			t.Fatal("no loan")
		}
		if want == "" {
			if ext.Loan.PrincipalAndInterest != nil {
				t.Fatalf("principal_and_interest = %v, want empty", ext.Loan.PrincipalAndInterest)
			}
			return
		}
		if ext.Loan.PrincipalAndInterest == nil || !ext.Loan.PrincipalAndInterest.Equal(decimal.RequireFromString(want)) {
			t.Fatalf("principal_and_interest = %v, want %s", ext.Loan.PrincipalAndInterest, want)
		}
	}
	t.Run("combined only", func(t *testing.T) {
		check(t, `{"principal_and_interest":"2,500.00"}`, "2500.00")
	})
	t.Run("both uses printed combined", func(t *testing.T) {
		check(t, `{"principal_and_interest":"2,499.00","next_principal":"1,234.56","next_interest":"2,345.67"}`, "2499.00")
	})
	t.Run("only principal", func(t *testing.T) {
		check(t, `{"next_principal":"1,234.56"}`, "")
	})
	t.Run("only interest", func(t *testing.T) {
		check(t, `{"next_interest":"2,345.67"}`, "")
	})
}

// Overlay 2: PDF and photo share one extraction path, so the sum is the same
// for a photo as for a PDF.
func TestLoanAnswers_NextPaymentPartsForPhotoAndPDF(t *testing.T) {
	loan := `{"next_principal":"1,234.56","next_interest":"2,345.67"}`
	for _, c := range []struct{ source, method string }{{"pdf", "page_images"}, {"pdf", "native_pdf"}, {"photo", "photo"}} {
		t.Run(c.source+"_"+c.method, func(t *testing.T) {
			ext := parseLoanExtraction(t, loanOnlyJSON(loan), c.source, c.method)
			if ext.Loan == nil || ext.Loan.PrincipalAndInterest == nil ||
				!ext.Loan.PrincipalAndInterest.Equal(decimal.RequireFromString("3580.23")) {
				t.Fatalf("principal_and_interest = %+v, want 3580.23", ext.Loan)
			}
		})
	}
}

// Existing model outputs keep their printed escrow when no separate PMI field
// is present, and the format exposes the new copied fields.
func TestLoanAnswers_OldEscrowAndNewFormatFields(t *testing.T) {
	ext := loadLoanAnswer(t, "g")
	if ext.Loan == nil || ext.Loan.Escrow == nil || !ext.Loan.Escrow.Equal(decimal.RequireFromString("500.00")) {
		t.Fatalf("old escrow = %+v, want 500.00", ext.Loan)
	}
	loanProps := statementFormat()["properties"].(map[string]any)["loan"].(map[string]any)["properties"].(map[string]any)
	for _, field := range []string{"next_principal", "next_interest", "pmi", "next_payment_total"} {
		if _, ok := loanProps[field]; !ok {
			t.Errorf("statementFormat loan lacks %q", field)
		}
	}
	payProps := loanProps["payments"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	if _, ok := payProps["pmi"]; !ok {
		t.Errorf("statementFormat loan.payments lacks pmi")
	}
}

// Supplement 16:53 acceptance 5: a fixed model answer whose next interest is
// copied 10.00 wrong is caught against the printed regular monthly payment.
func TestLoanAnswers_NextPaymentTotalMismatchFlagged(t *testing.T) {
	ext := parseLoanExtraction(t, loanOnlyJSON(`{"principal_and_interest":"","next_principal":"1,234.56","next_interest":"2,335.67","escrow":"600.00","next_payment_total":"4,180.23","effective_on":"2031-06-01"}`), "pdf", "page_images")
	if ext.Loan == nil || ext.Loan.PrincipalAndInterest == nil || ext.Loan.NextPaymentTotal == nil {
		t.Fatalf("loan = %+v, want summed principal_and_interest and printed next_payment_total", ext.Loan)
	}
	if !ext.Loan.PrincipalAndInterest.Equal(decimal.RequireFromString("3570.23")) {
		t.Fatalf("principal_and_interest = %s, want 3570.23", ext.Loan.PrincipalAndInterest)
	}
	_, notices := ingestion.CheckTotals(ext)
	if len(notices) != 1 {
		t.Fatalf("notices = %+v, want one regular monthly payment mismatch", notices)
	}
	for _, want := range []string{"regular monthly payment", "4180.23", "4170.23", "10.00"} {
		if !strings.Contains(notices[0].Message, want) {
			t.Errorf("notice = %q, want %q", notices[0].Message, want)
		}
	}
}

// Supplement 16:53 acceptance 6/7: the check compares only a printed regular
// monthly total and skips when the total or a part is missing (late fees,
// old previews, incomplete terms).
func TestLoanAnswers_NextPaymentTotalSkippedWhenNotComparable(t *testing.T) {
	cases := []struct {
		name string
		loan string
	}{
		{"late fee total not copied", `{"next_principal":"1,234.56","next_interest":"2,345.67","escrow":"600.00","next_payment_total":""}`},
		{"old preview without total", `{"principal_and_interest":"2,500.00","escrow":"600.00"}`},
		{"missing escrow", `{"principal_and_interest":"2,500.00","next_payment_total":"3,100.00"}`},
		{"missing next interest", `{"next_principal":"1,234.56","escrow":"600.00","next_payment_total":"3,100.00"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ext := parseLoanExtraction(t, loanOnlyJSON(tc.loan), "pdf", "page_images")
			if _, notices := ingestion.CheckTotals(ext); len(notices) != 0 {
				t.Fatalf("notices = %+v, want none", notices)
			}
		})
	}
}

func TestLoanAnswers_NextPaymentTotalCombinedAndMatching(t *testing.T) {
	for _, c := range []struct {
		name string
		loan string
		bad  bool
	}{
		{"combined matches", `{"principal_and_interest":"2,500.00","escrow":"600.00","next_payment_total":"3,100.00"}`, false},
		{"combined differs", `{"principal_and_interest":"2,500.00","escrow":"600.00","next_payment_total":"3,110.00"}`, true},
		{"separate matches", `{"next_principal":"1,234.56","next_interest":"2,345.67","escrow":"600.00","next_payment_total":"4,180.23"}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			ext := parseLoanExtraction(t, loanOnlyJSON(c.loan), "pdf", "page_images")
			_, notices := ingestion.CheckTotals(ext)
			if c.bad && (len(notices) != 1 || !strings.Contains(notices[0].Message, "10.00")) {
				t.Fatalf("notices = %+v, want one 10.00 mismatch", notices)
			}
			if !c.bad && len(notices) != 0 {
				t.Fatalf("notices = %+v, want none", notices)
			}
		})
	}
}
