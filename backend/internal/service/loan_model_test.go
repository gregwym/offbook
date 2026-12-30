package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

func dec(s string) decimal.Decimal   { return decimal.RequireFromString(s) }
func dptr(s string) *decimal.Decimal { d := dec(s); return &d }
func dayptr(s string) *time.Time     { t, _ := time.Parse(time.DateOnly, s); return &t }

func dayOf(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func graphLoan(t *testing.T, g *gorm.DB, uid, acct int64) *service.LoanService {
	t.Helper()
	return service.NewLoanService(g, repository.NewAccountRepository(g))
}

func cleanupLoanRows(t *testing.T, g *gorm.DB, uid int64) {
	t.Helper()
	g.Unscoped().Where("user_id = ?", uid).Delete(&model.LoanPayment{})
	g.Unscoped().Where("user_id = ?", uid).Delete(&model.LoanTerm{})
}

func importLoanExt(t *testing.T, svc *service.TransactionService, uid, acct int64, doc ingestion.Document, ext *ingestion.Extraction, commit bool) (*service.ImportResult, error) {
	t.Helper()
	preview, err := statementfile.Import(context.Background(), svc, service.ImportReview{}, uid, acct, doc, ext, false, nil)
	if err != nil {
		return nil, err
	}
	if !commit {
		return preview, nil
	}
	return statementfile.Import(context.Background(), svc, service.ImportReview{Version: preview.Version}, uid, acct, doc, ext, true, nil)
}

func docBytes(tag string) ingestion.Document {
	return ingestion.Document{Filename: "loan-" + tag + ".pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic loan " + tag)}
}

// A. Projection math: acceptance 3.
func TestLoanProjection_AmortizationAndExtraPayments(t *testing.T) {
	start := dayOf(time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC))
	rate := dec("6")
	payment := dec("2398.20")
	terms := []model.LoanTerm{{
		ID: 1, EffectiveOn: start, Rate: &rate, PrincipalAndInterest: &payment,
		MaturesOn: dayptr("2057-01-01"), Source: "statement",
	}}
	proj := service.ProjectLoan(service.ProjectionParams{Balance: dec("400000"), Today: dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)), Terms: terms})
	if proj.Missing != nil || proj.Note != "" {
		t.Fatalf("projection = %+v, want none missing", proj)
	}
	if proj.PayoffDate == nil || *proj.PayoffDate != "2057-01-01" {
		t.Fatalf("payoff = %v, want 2057-01-01", proj.PayoffDate)
	}
	if len(proj.Schedule) != 360 {
		t.Fatalf("periods = %d, want 360", len(proj.Schedule))
	}
	// Independent loop.
	bal := dec("400000")
	interestSum := decimal.Zero
	for i, row := range proj.Schedule {
		interest := bal.Mul(dec("0.06")).Div(dec("12")).Round(2)
		interestSum = interestSum.Add(interest)
		if !row.Interest.Equal(interest) {
			t.Fatalf("row %d interest = %s, want %s", i, row.Interest, interest)
		}
		if !row.Principal.Add(row.Interest).Equal(row.Payment) {
			t.Fatalf("row %d principal %s + interest %s != payment %s", i, row.Principal, row.Interest, row.Payment)
		}
		principal := payment.Sub(interest)
		if principal.GreaterThan(bal) {
			principal = bal
		}
		bal = bal.Sub(principal)
		if i == len(proj.Schedule)-1 {
			bal = decimal.Zero
		}
		if i < len(proj.Schedule)-1 && !row.Payment.Equal(payment) {
			t.Fatalf("row %d payment = %s, want %s", i, row.Payment, payment)
		}
	}
	_ = interestSum
	if !bal.IsZero() || !proj.Schedule[len(proj.Schedule)-1].Balance.IsZero() {
		t.Fatalf("final balance = %s / %s, want zero", bal, proj.Schedule[len(proj.Schedule)-1].Balance)
	}
	if !proj.RemainingInterest.Equal(interestSum) {
		t.Fatalf("remaining interest = %s, want independent %s", proj.RemainingInterest, interestSum)
	}

	// $500 monthly extra: independent calculation of payoff and interest.
	extraProj := service.ProjectLoanWithExtras(service.ProjectionParams{
		Balance: dec("400000"), Today: dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)), Terms: terms,
		ExtraMonthly: dec("500"),
	})
	bal = dec("400000")
	sum := decimal.Zero
	months := 0
	for bal.IsPositive() && months < 1000 {
		months++
		interest := bal.Mul(dec("0.06")).Div(dec("12")).Round(2)
		sum = sum.Add(interest)
		pay := payment.Add(dec("500"))
		principal := pay.Sub(interest)
		if principal.GreaterThan(bal) {
			principal = bal
		}
		bal = bal.Sub(principal)
	}
	if extraProj.Projection.TotalMonths != months {
		t.Fatalf("extra periods = %d, want %d", extraProj.Projection.TotalMonths, months)
	}
	if !extraProj.InterestSaved.Equal(interestSum.Sub(sum)) {
		t.Fatalf("interest saved = %s, want %s", extraProj.InterestSaved, interestSum.Sub(sum))
	}
	if extraProj.MonthsEarlier <= 0 {
		t.Fatalf("months earlier = %d, want > 0", extraProj.MonthsEarlier)
	}
}

// B. Types table rows (acceptance 4).
func TestLoanTypes_FixedAndRateChange(t *testing.T) {
	start := dayptr("2027-02-01")
	terms := []model.LoanTerm{{
		ID: 1, EffectiveOn: *start, Rate: dptr("6"), PrincipalAndInterest: dptr("2500"), MaturesOn: dayptr("2057-01-01"), Source: "statement",
	}}
	base := service.ProjectLoan(service.ProjectionParams{Balance: dec("300000"), Today: dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)), Terms: terms})
	if base.Note != "" || base.PayoffDate == nil {
		t.Fatalf("fixed projection = %+v", base)
	}
	terms = append(terms, model.LoanTerm{
		ID: 2, EffectiveOn: time.Date(2028, 2, 1, 0, 0, 0, 0, time.UTC), Rate: dptr("6.5"), Source: "manual",
	})
	arm := service.ProjectLoan(service.ProjectionParams{Balance: dec("300000"), Today: dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)), Terms: terms})
	if arm.Note != "" || arm.PayoffDate == nil {
		t.Fatalf("ARM projection = %+v", arm)
	}
	if arm.Estimated {
		t.Fatalf("maturity inherited, not estimated")
	}
	var before, after *service.AmortRow
	for i := range arm.Schedule {
		if arm.Schedule[i].Date == "2027-12-01" {
			before = &arm.Schedule[i]
		}
		if arm.Schedule[i].Date == "2028-02-01" {
			after = &arm.Schedule[i]
		}
	}
	if before == nil || after == nil || !before.Rate.Equal(dec("6")) || !after.Rate.Equal(dec("6.5")) {
		t.Fatalf("rates before=%v after=%v", before, after)
	}
	if after.Payment.Equal(before.Payment) {
		t.Fatalf("payment did not recalculate at the rate change (%s)", after.Payment)
	}
	// A row with an explicit new payment uses it.
	terms = append(terms, model.LoanTerm{ID: 3, EffectiveOn: time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC), PrincipalAndInterest: dptr("2800"), Source: "manual"})
	recast := service.ProjectLoan(service.ProjectionParams{Balance: dec("300000"), Today: dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)), Terms: terms})
	for _, row := range recast.Schedule {
		if row.Date == "2027-06-01" && !row.Payment.Equal(dec("2800")) {
			t.Fatalf("recast payment = %s, want 2800", row.Payment)
		}
	}
}

// A future payment change takes effect from the next monthly due date even
// when its effective day is not itself a due date.
func TestLoanProjection_PaymentChangeMidMonthAppliesNextDueDate(t *testing.T) {
	terms := []model.LoanTerm{{
		ID: 1, EffectiveOn: *dayptr("2027-02-01"), Rate: dptr("6"), PrincipalAndInterest: dptr("2400"),
		MaturesOn: dayptr("2057-01-01"), Source: "statement",
	}, {
		ID: 2, EffectiveOn: *dayptr("2027-06-15"), PrincipalAndInterest: dptr("2800"), Source: "manual",
	}}
	proj := service.ProjectLoan(service.ProjectionParams{
		Balance: dec("300000"), Today: dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)), Terms: terms,
	})
	var june, july *service.AmortRow
	for i := range proj.Schedule {
		switch proj.Schedule[i].Date {
		case "2027-06-01":
			june = &proj.Schedule[i]
		case "2027-07-01":
			july = &proj.Schedule[i]
		}
	}
	if june == nil || july == nil || !june.Payment.Equal(dec("2400")) || !july.Payment.Equal(dec("2800")) {
		t.Fatalf("payment before/after mid-month change: june=%v july=%v, want 2400 then 2800", june, july)
	}
}

func TestLoanTypes_InterestOnly(t *testing.T) {
	terms := []model.LoanTerm{{
		ID: 1, EffectiveOn: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Rate: dptr("6"),
		PrincipalAndInterest: dptr("2400"), MaturesOn: dayptr("2057-01-01"),
		InterestOnlyUntil: dayptr("2028-01-01"), Source: "statement",
	}}
	proj := service.ProjectLoan(service.ProjectionParams{Balance: dec("400000"), Today: dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)), Terms: terms})
	if proj.PayoffDate == nil {
		t.Fatalf("projection missing = %v note=%s", proj.Missing, proj.Note)
	}
	after := false
	var paymentAfter decimal.Decimal
	for _, row := range proj.Schedule {
		if row.Date <= "2028-01-01" {
			if !row.Principal.IsZero() {
				t.Fatalf("interest-only row %s has principal %s", row.Date, row.Principal)
			}
		} else if !after {
			after = true
			paymentAfter = row.Payment
			if row.Principal.IsZero() {
				t.Fatalf("first amortizing row has zero principal")
			}
		}
	}
	if !after || paymentAfter.LessThan(dec("2400")) {
		t.Fatalf("amortizing payment after interest-only = %s", paymentAfter)
	}
}

func TestLoanTypes_Balloon(t *testing.T) {
	terms := []model.LoanTerm{{
		ID: 1, EffectiveOn: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Rate: dptr("6"),
		PrincipalAndInterest: dptr("1200"), MaturesOn: dayptr("2032-01-01"), Source: "statement",
	}}
	proj := service.ProjectLoan(service.ProjectionParams{Balance: dec("200000"), Today: dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)), Terms: terms})
	if proj.Note != "" || proj.PayoffDate == nil || *proj.PayoffDate != "2032-01-01" {
		t.Fatalf("balloon payoff = %v note=%s", proj.PayoffDate, proj.Note)
	}
	last := proj.Schedule[len(proj.Schedule)-1]
	if !last.Balance.IsZero() || !last.Extra.IsPositive() {
		t.Fatalf("last row = %+v, want balloon clearing balance", last)
	}
}

func TestLoanTypes_HELOC(t *testing.T) {
	terms := []model.LoanTerm{{
		ID: 1, EffectiveOn: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Rate: dptr("8.5"), CreditLimit: dptr("100000"), Source: "statement",
	}}
	proj := service.ProjectLoan(service.ProjectionParams{Balance: dec("20000"), Today: dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)), Terms: terms})
	if proj.PayoffDate != nil || len(proj.Missing) == 0 {
		t.Fatalf("HELOC projection = %+v, want missing payoff reason", proj)
	}
}

func TestLoanTypes_SecondLienAndRefinance(t *testing.T) {
	terms := []model.LoanTerm{{
		ID: 1, EffectiveOn: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Rate: dptr("6"),
		PrincipalAndInterest: dptr("2398.20"), MaturesOn: dayptr("2057-01-01"), Source: "statement",
	}}
	second := service.ProjectLoan(service.ProjectionParams{Balance: dec("100000"), Today: dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)), Terms: terms})
	first := service.ProjectLoan(service.ProjectionParams{Balance: dec("400000"), Today: dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)), Terms: terms})
	if first.PayoffDate == nil || second.PayoffDate == nil {
		t.Fatalf("two liens should project independently")
	}
	paid := service.ProjectLoan(service.ProjectionParams{Balance: decimal.Zero, Today: dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)), Terms: terms})
	if !paid.PaidOff || paid.PayoffDate != nil {
		t.Fatalf("paid old loan = %+v, want paid off", paid)
	}
	refi := service.ProjectLoan(service.ProjectionParams{Balance: dec("420000"), Today: dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)), Terms: terms})
	if refi.PayoffDate == nil || len(refi.Schedule) == 0 {
		t.Fatalf("new refinance loan should project")
	}
}

func TestLoanTypes_ExtraPrincipalAndEscrowChange(t *testing.T) {
	terms := []model.LoanTerm{{
		ID: 1, EffectiveOn: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Rate: dptr("6"),
		PrincipalAndInterest: dptr("2398.20"), Escrow: dptr("500"), MaturesOn: dayptr("2057-01-01"), Source: "statement",
	}}
	today := dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC))
	base := service.ProjectLoan(service.ProjectionParams{Balance: dec("400000"), Today: today, Terms: terms})
	withOnce := service.ProjectLoanWithExtras(service.ProjectionParams{
		Balance: dec("400000"), Today: today, Terms: terms, ExtraOnceDay: dayptr("2027-06-01"), ExtraOnce: dec("10000"),
	})
	if withOnce.MonthsEarlier <= 0 || withOnce.InterestSaved.Sign() <= 0 || withOnce.Projection.PayoffDate == nil || base.PayoffDate == nil {
		t.Fatalf("one-time extra = %+v", withOnce)
	}
	if *withOnce.Projection.PayoffDate >= *base.PayoffDate {
		t.Fatalf("one-time extra did not move payoff earlier")
	}
	escrowChange := append(terms, model.LoanTerm{ID: 2, EffectiveOn: time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC), Escrow: dptr("650"), Source: "manual"})
	diff := service.ProjectLoan(service.ProjectionParams{Balance: dec("400000"), Today: today, Terms: escrowChange})
	if !diff.RemainingInterest.Equal(base.RemainingInterest) || len(diff.Schedule) != len(base.Schedule) {
		t.Fatalf("escrow change altered schedule: base=%s/%d diff=%s/%d", base.RemainingInterest, len(base.Schedule), diff.RemainingInterest, len(diff.Schedule))
	}
}

func TestLoanTypes_CapitalizedInterest(t *testing.T) {
	// A negative principal row increases the debt; from the ledger balance the
	// projection simply starts higher.
	today := dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC))
	terms := []model.LoanTerm{{
		ID: 1, EffectiveOn: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Rate: dptr("6"),
		PrincipalAndInterest: dptr("2398.20"), MaturesOn: dayptr("2057-01-01"), Source: "statement",
	}}
	normal := service.ProjectLoan(service.ProjectionParams{Balance: dec("400000"), Today: today, Terms: terms})
	capped := service.ProjectLoan(service.ProjectionParams{Balance: dec("400200"), Today: today, Terms: terms})
	if capped.RemainingInterest.LessThanOrEqual(normal.RemainingInterest) {
		t.Fatalf("higher balance should pay more interest")
	}
}

func TestLoanTypes_PaymentBelowInterestStops(t *testing.T) {
	terms := []model.LoanTerm{{
		ID: 1, EffectiveOn: time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), Rate: dptr("6"),
		PrincipalAndInterest: dptr("1000"), MaturesOn: dayptr("2057-01-01"), Source: "statement",
	}}
	proj := service.ProjectLoan(service.ProjectionParams{Balance: dec("400000"), Today: dayOf(time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)), Terms: terms})
	if proj.Note == "" || proj.PayoffDate != nil || len(proj.Schedule) != 0 {
		t.Fatalf("below-interest projection = %+v, want note and no payoff", proj)
	}
}

// C. Missing terms (acceptance 5).
func TestLoanService_MissingMaturityEstimatedAndFillRate(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	today := time.Now().UTC().Format(time.DateOnly)

	ext := loanStatementExtraction(t, nil, "-400000.00", today)
	ext.Statement.Pages[0].Kind = "summary"
	ext.Loan = &ingestion.LoanDetails{
		EffectiveOn: dayptr(today), Rate: dptr("6"), PrincipalAndInterest: dptr("2398.20"),
	}
	if _, err := importLoanExt(t, svc, uid, acct, docBytes("nomaturity"), ext, true); err != nil {
		t.Fatalf("import: %v", err)
	}
	loans := graphLoan(t, g, uid, acct)
	view, err := loans.View(context.Background(), uid, acct)
	if err != nil {
		t.Fatalf("view: %v", err)
	}
	if !view.Projection.Estimated || view.Projection.PayoffDate == nil {
		t.Fatalf("missing maturity projection = %+v, want estimated payoff", view.Projection)
	}

	svc2, uid2, acct2, g2 := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g2, uid2) })
	ext2 := loanStatementExtraction(t, nil, "-400000.00", today)
	ext2.Statement.Pages[0].Kind = "summary"
	ext2.Loan = &ingestion.LoanDetails{EffectiveOn: dayptr(today), PrincipalAndInterest: dptr("2398.20")}
	if _, err := importLoanExt(t, svc2, uid2, acct2, docBytes("norate"), ext2, true); err != nil {
		t.Fatalf("import norate: %v", err)
	}
	loans2 := graphLoan(t, g2, uid2, acct2)
	view2, err := loans2.View(context.Background(), uid2, acct2)
	if err != nil {
		t.Fatalf("view norate: %v", err)
	}
	if view2.Projection.PayoffDate != nil || len(view2.Projection.Missing) == 0 {
		t.Fatalf("missing rate projection = %+v, want missing", view2.Projection)
	}
	if _, err := loans2.CreateTerm(context.Background(), uid2, acct2, service.LoanTermInput{
		EffectiveOn: &today, Rate: dptr("6"),
	}); err != nil {
		t.Fatalf("fill rate: %v", err)
	}
	view2, err = loans2.View(context.Background(), uid2, acct2)
	if err != nil {
		t.Fatalf("view after fill: %v", err)
	}
	if view2.Projection.PayoffDate == nil {
		t.Fatalf("payoff not shown after filling rate: %+v", view2.Projection)
	}
}

// D. Manual same-day term wins and calculator does not write (acceptance 6).
func TestLoanService_ManualTermWinsSameDayAndCalculatorWritesNothing(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	today := time.Now().UTC().Format(time.DateOnly)
	loans := graphLoan(t, g, uid, acct)
	if _, err := loans.CreateTerm(context.Background(), uid, acct, service.LoanTermInput{
		EffectiveOn: &today, Rate: dptr("5.5"), PrincipalAndInterest: dptr("2398.20"),
	}); err != nil {
		t.Fatalf("manual term: %v", err)
	}
	ext := loanStatementExtraction(t, nil, "-400000.00", today)
	ext.Statement.Pages[0].Kind = "summary"
	ext.Loan = &ingestion.LoanDetails{EffectiveOn: dayptr(today), Rate: dptr("6"), Escrow: dptr("500")}
	if _, err := importLoanExt(t, svc, uid, acct, docBytes("samemanual"), ext, true); err != nil {
		t.Fatalf("import: %v", err)
	}
	view, err := loans.View(context.Background(), uid, acct)
	if err != nil {
		t.Fatalf("view: %v", err)
	}
	if view.CurrentTerms.Rate == nil || !view.CurrentTerms.Rate.Equal(dec("5.5")) {
		t.Fatalf("same-day rate = %v, want manual 5.5", view.CurrentTerms.Rate)
	}
	if view.CurrentTerms.Escrow == nil || !view.CurrentTerms.Escrow.Equal(dec("500")) {
		t.Fatalf("same-day escrow = %v, want statement 500", view.CurrentTerms.Escrow)
	}
	var before int64
	g.Model(&model.LoanTerm{}).Where("account_id = ?", acct).Count(&before)
	var payBefore int64
	g.Model(&model.LoanPayment{}).Where("account_id = ?", acct).Count(&payBefore)
	summary, err := loans.ProjectWithExtras(context.Background(), uid, acct, service.LoanProjectionInput{
		ExtraMonthly: dec("500"), ExtraOnceOn: &today, ExtraOnce: dec("2000"),
	})
	if err != nil || summary.Projection.PayoffDate == nil {
		t.Fatalf("projection extra = %+v err=%v", summary, err)
	}
	var after int64
	g.Model(&model.LoanTerm{}).Where("account_id = ?", acct).Count(&after)
	var payAfter int64
	g.Model(&model.LoanPayment{}).Where("account_id = ?", acct).Count(&payAfter)
	if before != after || payBefore != payAfter {
		t.Fatalf("calculator wrote rows: terms %d->%d payments %d->%d", before, after, payBefore, payAfter)
	}
}

// E. Three statements in 6 orders; undo middle equals never imported (acceptance 2).
func loanMonthly(t *testing.T, month string, closing, principal, rate, payment, escrow string, withRate, withEscrow bool) (*ingestion.Document, *ingestion.Extraction) {
	t.Helper()
	dates := map[string][2]string{
		"2027-01": {"2027-01-31", "2027-02-01"},
		"2027-02": {"2027-02-28", "2027-03-01"},
		"2027-03": {"2027-03-31", "2027-04-01"},
	}
	closeDay, dueDay := dates[month][0], dates[month][1]
	rows := []ingestion.ParsedRow{ingestion.NewRow(1, closeDay, principal, "Principal payment", 1)}
	total := dec(principal).Add(dec("1800")).Add(dec("500"))
	loan := &ingestion.LoanDetails{
		EffectiveOn: dayptr(dueDay), PrincipalAndInterest: dptr(payment), MaturesOn: dayptr("2057-01-01"),
		Payments: []ingestion.LoanPayment{{Date: *dayptr(closeDay[:8] + "15"), Total: &total, Principal: dptr(principal), Interest: dptr("1800"), Escrow: dptr("500")}},
	}
	if withRate {
		loan.Rate = dptr(rate)
	}
	if withEscrow {
		loan.Escrow = dptr(escrow)
	}
	ext := loanStatementExtraction(t, rows, closing, closeDay)
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = closeDay[:8]+"01", closeDay, closeDay
	ext.Loan = loan
	doc := docBytes(month)
	return &doc, ext
}

type loanSnapshot struct {
	TermsHistory []service.LoanTermDay
	Payments     []service.LoanPaymentData
	Balance      string
}

func snapshotLoan(t *testing.T, g *gorm.DB, uid, acct int64) loanSnapshot {
	t.Helper()
	loans := graphLoan(t, g, uid, acct)
	view, err := loans.View(context.Background(), uid, acct)
	if err != nil {
		t.Fatalf("view: %v", err)
	}
	terms, _, _ := (&loanRowsReader{g: g}).rows(uid, acct)
	hist := service.LoanTermHistory(terms)
	// Normalize source/id noise out of the payment snapshot.
	pays := make([]service.LoanPaymentData, len(view.Payments))
	for i, p := range view.Payments {
		p.ImportJobID = nil
		p.ID = 0
		p.Source = ""
		pays[i] = p
	}
	return loanSnapshot{TermsHistory: hist, Payments: pays, Balance: view.Balance.String()}
}

type loanRowsReader struct{ g *gorm.DB }

func (r *loanRowsReader) rows(uid, acct int64) ([]model.LoanTerm, []model.LoanPayment, error) {
	var terms []model.LoanTerm
	if err := r.g.Where("user_id = ? AND account_id = ?", uid, acct).Order("effective_on ASC, id ASC").Find(&terms).Error; err != nil {
		return nil, nil, err
	}
	var pays []model.LoanPayment
	if err := r.g.Where("user_id = ? AND account_id = ?", uid, acct).Order("payment_date DESC, id DESC").Find(&pays).Error; err != nil {
		return nil, nil, err
	}
	return terms, pays, nil
}

func TestLoanImport_OrdersAndUndoMiddle(t *testing.T) {
	months := []string{"2027-01", "2027-02", "2027-03"}
	build := func(m string) (*ingestion.Document, *ingestion.Extraction) {
		switch m {
		case "2027-01":
			return loanMonthly(t, m, "-399000.00", "1000.00", "6", "2400.00", "500", true, true)
		case "2027-02":
			return loanMonthly(t, m, "-398000.00", "1000.00", "6.25", "2400.00", "500", true, false)
		default:
			return loanMonthly(t, m, "-397000.00", "1000.00", "6.25", "2400.00", "600", false, true)
		}
	}
	orders := [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	var want loanSnapshot
	for oi, order := range orders {
		svc, uid, acct, g := newLoanStatementAccount(t)
		t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
		for _, idx := range order {
			doc, ext := build(months[idx])
			if _, err := importLoanExt(t, svc, uid, acct, *doc, ext, true); err != nil {
				t.Fatalf("order %v import %s: %v", order, months[idx], err)
			}
		}
		got := snapshotLoan(t, g, uid, acct)
		if len(got.Payments) != 3 || len(got.TermsHistory) != 3 {
			t.Fatalf("order %v: payments=%d history=%d, want 3 and 3", order, len(got.Payments), len(got.TermsHistory))
		}
		if got.TermsHistory[0].EffectiveOn == "" || got.TermsHistory[0].Changed == nil {
			t.Fatalf("order %v: empty history %+v", order, got.TermsHistory)
		}
		if oi == 0 {
			want = got
			continue
		}
		if !reflect.DeepEqual(got, want) {
			jb, _ := json.Marshal(got)
			ja, _ := json.Marshal(want)
			t.Fatalf("order %v differs from order %v:\n got %s\nwant %s", order, orders[0], jb, ja)
		}
	}

	// Undo the middle statement: equals importing only the first and third.
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	var mid int64
	for i, m := range months {
		doc, ext := build(m)
		res, err := importLoanExt(t, svc, uid, acct, *doc, ext, true)
		if err != nil {
			t.Fatalf("import %s: %v", m, err)
		}
		if i == 1 {
			mid = *res.JobID
		}
	}
	if _, err := svc.UndoImport(context.Background(), uid, mid); err != nil {
		t.Fatalf("undo middle: %v", err)
	}
	afterUndo := snapshotLoan(t, g, uid, acct)

	svc2, uid2, acct2, g2 := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g2, uid2) })
	for _, m := range []string{"2027-01", "2027-03"} {
		doc, ext := build(m)
		if _, err := importLoanExt(t, svc2, uid2, acct2, *doc, ext, true); err != nil {
			t.Fatalf("import only %s: %v", m, err)
		}
	}
	never := snapshotLoan(t, g2, uid2, acct2)
	if !reflect.DeepEqual(afterUndo, never) {
		jb, _ := json.Marshal(afterUndo)
		jn, _ := json.Marshal(never)
		t.Fatalf("after undo middle:\n got %s\nwant %s", jb, jn)
	}
}

// F. Preview and import of payment split, mismatch note and original amount report.
func TestLoanImport_PreviewAndOriginalAmountReport(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	row := ingestion.NewRow(1, "2026-09-09", "2500.00", "Principal curtailment", 1)
	payment := ingestion.LoanPayment{
		Date: *dayptr("2026-09-01"), Total: dptr("5616.69"), Principal: dptr("0"), Interest: dptr("4406.25"), Escrow: dptr("1210.44"),
	}
	ext := loanStatementExtraction(t, []ingestion.ParsedRow{row}, "-897500.00", "2026-09-18")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2026-08-19", "2026-09-18", "2026-09-18"
	ext.Loan = &ingestion.LoanDetails{
		EffectiveOn: dayptr("2026-10-01"), Rate: dptr("5.875"), RateType: "variable", RateChangesOn: dayptr("2033-10-01"),
		PrincipalAndInterest: dptr("4394.01"), Escrow: dptr("1210.44"), MaturesOn: dayptr("2056-10-01"),
		InterestOnlyUntil: dayptr("2033-10-01"), OpenedOn: dayptr("2026-10-01"), OriginalAmount: dptr("900000"),
		Payments: []ingestion.LoanPayment{payment},
	}
	doc := docBytes("preview")
	preview, err := importLoanExt(t, svc, uid, acct, doc, ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if preview.Loan == nil || preview.Loan.Terms.Rate == nil || !preview.Loan.Terms.Rate.Equal(dec("5.875")) {
		t.Fatalf("preview loan = %+v", preview.Loan)
	}
	if len(preview.Loan.Payments) != 2 {
		t.Fatalf("preview payments = %+v, want printed + supplemented curtailment", preview.Loan.Payments)
	}
	if len(preview.Loan.Notes) == 0 {
		t.Fatalf("preview notes empty, want missing payment note")
	}
	// Original amount report is visible as a balance observation in preview.
	if preview.Balance == nil {
		t.Fatalf("preview balance nil")
	}
	saved, err := importLoanExt(t, svc, uid, acct, doc, ext, true)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if saved.Loan == nil || len(saved.Loan.Payments) != 2 {
		t.Fatalf("saved loan = %+v", saved.Loan)
	}
	var terms []model.LoanTerm
	if err := g.Where("account_id = ?", acct).Find(&terms).Error; err != nil || len(terms) != 1 {
		t.Fatalf("terms = %+v err=%v, want one", terms, err)
	}
	if !terms[0].EffectiveOn.Equal(*dayptr("2026-10-01")) || terms[0].OriginalAmount == nil || !terms[0].OriginalAmount.Equal(dec("900000")) {
		t.Fatalf("stored term = %+v", terms[0])
	}
	var pays []model.LoanPayment
	if err := g.Where("account_id = ?", acct).Order("payment_date").Find(&pays).Error; err != nil || len(pays) != 2 {
		t.Fatalf("payments = %+v err=%v, want two", pays, err)
	}
	if pays[0].Total == nil || !pays[0].Total.Equal(dec("5616.69")) {
		t.Fatalf("first payment = %+v", pays[0])
	}
	var firstRows, secondRows int64
	g.Model(&model.Transaction{}).Where("loan_payment_id = ? AND deleted_at IS NULL", pays[0].ID).Count(&firstRows)
	g.Model(&model.Transaction{}).Where("loan_payment_id = ? AND deleted_at IS NULL", pays[1].ID).Count(&secondRows)
	if firstRows == 0 || secondRows == 0 {
		t.Fatalf("group rows first=%d second=%d, want both linked", firstRows, secondRows)
	}
	if pays[1].Principal == nil || !pays[1].Principal.Equal(dec("2500")) || pays[1].Total != nil {
		t.Fatalf("supplemented payment = %+v, want only principal", pays[1])
	}
	var reports []model.AccountBalanceObservation
	if err := g.Where("account_id = ? AND source = 'statement'", acct).Order("as_of").Find(&reports).Error; err != nil {
		t.Fatalf("reports: %v", err)
	}
	found := false
	for _, r := range reports {
		if r.AsOf.Format(time.DateOnly) == "2026-10-01" && r.ObservedQuantity.Equal(dec("-900000")) {
			found = true
		}
	}
	if !found {
		t.Fatalf("reports = %+v, want original amount balance report on 2026-10-01", reports)
	}
	// Undo takes back terms, payments and the report.
	if _, err := svc.UndoImport(context.Background(), uid, *saved.JobID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	var tc, pc int64
	g.Model(&model.LoanTerm{}).Where("account_id = ?", acct).Count(&tc)
	g.Model(&model.LoanPayment{}).Where("account_id = ?", acct).Count(&pc)
	if tc != 0 || pc != 0 {
		t.Fatalf("after undo terms=%d payments=%d, want 0", tc, pc)
	}
}

// Payment parts mismatch keeps printed values and adds a preview note; payment batch/partial amounts don't block.
func TestLoanImport_PaymentPartsMismatchKeptAndNoted(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := loanStatementExtraction(t, nil, "-100000.00", "2027-01-31")
	ext.Statement.Pages[0].Kind = "summary"
	ext.Loan = &ingestion.LoanDetails{
		EffectiveOn: dayptr("2027-02-01"), Rate: dptr("6"), PrincipalAndInterest: dptr("2398.20"),
		Payments: []ingestion.LoanPayment{{Date: *dayptr("2027-01-15"), Total: dptr("1000"), Principal: dptr("700"), Interest: dptr("200")}},
	}
	preview, err := importLoanExt(t, svc, uid, acct, docBytes("mismatch"), ext, false)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(preview.Loan.Notes) == 0 || preview.Loan.Payments[0].Total == nil || !preview.Loan.Payments[0].Total.Equal(dec("1000")) {
		t.Fatalf("preview loan = %+v, want note and printed total kept", preview.Loan)
	}
}

// Repeated import of the same document does not double terms or payments.
func TestLoanImport_ReimportDoesNotDuplicate(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	ext := loanStatementExtraction(t, nil, "-100000.00", "2027-01-31")
	ext.Statement.Pages[0].Kind = "summary"
	ext.Loan = &ingestion.LoanDetails{
		EffectiveOn: dayptr("2027-02-01"), Rate: dptr("6"), PrincipalAndInterest: dptr("2398.20"),
		Payments: []ingestion.LoanPayment{{Date: *dayptr("2027-01-15"), Total: dptr("1000"), Principal: dptr("700"), Interest: dptr("300")}},
	}
	doc := docBytes("repeat")
	if _, err := importLoanExt(t, svc, uid, acct, doc, ext, true); err != nil {
		t.Fatalf("first import: %v", err)
	}
	if _, err := importLoanExt(t, svc, uid, acct, doc, ext, true); err != nil {
		t.Fatalf("second import: %v", err)
	}
	var tc, pc int64
	g.Model(&model.LoanTerm{}).Where("account_id = ?", acct).Count(&tc)
	g.Model(&model.LoanPayment{}).Where("account_id = ?", acct).Count(&pc)
	if tc != 1 || pc != 1 {
		t.Fatalf("after repeat import terms=%d payments=%d, want 1,1", tc, pc)
	}
}

// Statement terms whose effective day is the next due date still show as the
// current terms today; a manual future rate waits for its day.
func TestLoanService_StatementTermsDueAheadShowToday(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	today := dayOf(time.Now().UTC())
	due := today.AddDate(0, 0, 10)
	ext := loanStatementExtraction(t, nil, "-400000.00", today.Format(time.DateOnly))
	ext.Statement.Pages[0].Kind = "summary"
	ext.Loan = &ingestion.LoanDetails{
		EffectiveOn: &due, Rate: dptr("6"), PrincipalAndInterest: dptr("2398.20"),
		Escrow: dptr("500"), MaturesOn: dayptr("2057-01-01"),
	}
	if _, err := importLoanExt(t, svc, uid, acct, docBytes("due-ahead"), ext, true); err != nil {
		t.Fatalf("import: %v", err)
	}
	loans := graphLoan(t, g, uid, acct)
	view, err := loans.View(context.Background(), uid, acct)
	if err != nil {
		t.Fatalf("view: %v", err)
	}
	if view.CurrentTerms.Rate == nil || !view.CurrentTerms.Rate.Equal(dec("6")) ||
		view.CurrentTerms.PrincipalAndInterest == nil || !view.CurrentTerms.PrincipalAndInterest.Equal(dec("2398.20")) ||
		view.CurrentTerms.Escrow == nil || !view.CurrentTerms.Escrow.Equal(dec("500")) {
		t.Fatalf("current terms = %+v, want statement's rate, payment and escrow", view.CurrentTerms)
	}
	if view.Projection.PayoffDate == nil {
		t.Fatalf("projection = %+v, want payoff from statement terms", view.Projection)
	}

	future := today.AddDate(0, 2, 0).Format(time.DateOnly)
	if _, err := loans.CreateTerm(context.Background(), uid, acct, service.LoanTermInput{
		EffectiveOn: &future, Rate: dptr("4.5"),
	}); err != nil {
		t.Fatalf("future manual term: %v", err)
	}
	view, err = loans.View(context.Background(), uid, acct)
	if err != nil {
		t.Fatalf("view after future term: %v", err)
	}
	if view.CurrentTerms.Rate == nil || !view.CurrentTerms.Rate.Equal(dec("6")) {
		t.Fatalf("current rate with future manual row = %v, want statement 6", view.CurrentTerms.Rate)
	}
	seenFuture := false
	for _, row := range view.Projection.Schedule {
		if row.Date >= future && row.Rate.Equal(dec("4.5")) {
			seenFuture = true
			break
		}
	}
	if !seenFuture {
		t.Fatalf("projection schedule never uses the manual future rate 4.5 from %s", future)
	}
}

// Correcting a statement's terms before its due date changes only the corrected
// value: the row still prints the terms in force now and still gives the due
// day. A later download of the same statement or its undo does not take the
// correction back, and a hand-entered future rate still waits for its day.
func TestLoanService_CorrectedStatementTermsDueAheadStayCurrent(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	today := dayOf(time.Now().UTC())
	due := today.AddDate(0, 0, 10)
	dueText := due.Format(time.DateOnly)
	statement := func(tag string) *service.ImportResult {
		t.Helper()
		ext := loanStatementExtraction(t, nil, "-400000.00", today.Format(time.DateOnly))
		ext.Statement.Pages[0].Kind = "summary"
		ext.Loan = &ingestion.LoanDetails{
			EffectiveOn: &due, Rate: dptr("6"), PrincipalAndInterest: dptr("2398.20"),
			Escrow: dptr("500"), MaturesOn: dayptr("2057-01-01"),
		}
		res, err := importLoanExt(t, svc, uid, acct, docBytes(tag), ext, true)
		if err != nil {
			t.Fatalf("import %s: %v", tag, err)
		}
		return res
	}
	first := statement("misread-rate")
	loans := graphLoan(t, g, uid, acct)
	check := func(step string) {
		t.Helper()
		view, err := loans.View(context.Background(), uid, acct)
		if err != nil {
			t.Fatalf("%s: view: %v", step, err)
		}
		cur := view.CurrentTerms
		if cur.Rate == nil || !cur.Rate.Equal(dec("5.5")) ||
			cur.PrincipalAndInterest == nil || !cur.PrincipalAndInterest.Equal(dec("2398.20")) ||
			cur.Escrow == nil || !cur.Escrow.Equal(dec("500")) {
			t.Fatalf("%s: current terms = %+v, want the corrected 5.5 with the printed payment and escrow", step, cur)
		}
		if view.NextPaymentOn == nil || *view.NextPaymentOn != dueText {
			t.Fatalf("%s: next payment = %v, want the printed due day %s", step, view.NextPaymentOn, dueText)
		}
		if view.Projection.PayoffDate == nil || len(view.Projection.Schedule) == 0 {
			t.Fatalf("%s: projection = %+v, want a payoff date", step, view.Projection)
		}
		if row := view.Projection.Schedule[0]; row.Date != dueText || !row.Rate.Equal(dec("5.5")) {
			t.Fatalf("%s: first scheduled payment = %+v, want %s at 5.5", step, row, dueText)
		}
	}

	view, err := loans.View(context.Background(), uid, acct)
	if err != nil || len(view.TermRows) != 1 {
		t.Fatalf("term rows = %+v err=%v, want the statement's one", view, err)
	}
	correction := service.LoanTermInput{
		EffectiveOn: &dueText, Rate: dptr("5.5"), PrincipalAndInterest: dptr("2398.20"),
		Escrow: dptr("500"), MaturesOn: new("2057-01-01"),
	}
	// Saving a second time must not turn the row into a future manual one.
	for _, step := range []string{"corrected", "corrected again"} {
		if _, err := loans.UpdateTerm(context.Background(), uid, view.TermRows[0].ID, correction); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		check(step)
	}

	statement("misread-rate-again")
	check("same statement downloaded again")
	if _, err := svc.UndoImport(context.Background(), uid, *first.JobID); err != nil {
		t.Fatalf("undo first import: %v", err)
	}
	check("first import undone")

	nextWeek := today.AddDate(0, 0, 7).Format(time.DateOnly)
	if _, err := loans.CreateTerm(context.Background(), uid, acct, service.LoanTermInput{EffectiveOn: &nextWeek, Rate: dptr("4.5")}); err != nil {
		t.Fatalf("future manual term: %v", err)
	}
	check("hand-entered rate that starts later")
}

// A payment printed on two statements (a re-download with different bytes, or
// an overlapping period) stays one row and survives undoing either import;
// two identical payments within one statement both stay.
func TestLoanImport_PaymentSharedByStatementsStaysOne(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	payment := func() ingestion.LoanPayment {
		return ingestion.LoanPayment{Date: *dayptr("2027-01-15"), Total: dptr("1000"), Principal: dptr("700"), Interest: dptr("300")}
	}
	build := func(docTag, closeDay, periodStart, periodEnd string) (*ingestion.Document, *ingestion.Extraction) {
		ext := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2027-01-15", "700.00", "Principal payment", 1)}, "-999300.00", closeDay)
		ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = periodStart, periodEnd, closeDay
		ext.Loan = &ingestion.LoanDetails{
			EffectiveOn: dayptr("2027-02-01"), Rate: dptr("6"), PrincipalAndInterest: dptr("2398.20"),
			Payments: []ingestion.LoanPayment{payment()},
		}
		doc := docBytes(docTag)
		return &doc, ext
	}
	doc1, ext1 := build("redownload-a", "2027-01-31", "2027-01-01", "2027-01-31")
	doc2, ext2 := build("redownload-b", "2027-01-31", "2027-01-01", "2027-01-31")
	res1, err := importLoanExt(t, svc, uid, acct, *doc1, ext1, true)
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	res2, err := importLoanExt(t, svc, uid, acct, *doc2, ext2, true)
	if err != nil {
		t.Fatalf("second import with different bytes: %v", err)
	}
	var pays []model.LoanPayment
	if err := g.Where("account_id = ?", acct).Find(&pays).Error; err != nil {
		t.Fatal(err)
	}
	if len(pays) != 1 {
		t.Fatalf("payments after re-download = %d, want 1", len(pays))
	}
	if len(pays[0].ImportJobIDs) != 2 {
		t.Fatalf("payment import jobs = %v, want both statements", pays[0].ImportJobIDs)
	}
	if _, err := svc.UndoImport(context.Background(), uid, *res1.JobID); err != nil {
		t.Fatalf("undo first import: %v", err)
	}
	pays = nil
	if err := g.Where("account_id = ?", acct).Find(&pays).Error; err != nil {
		t.Fatal(err)
	}
	if len(pays) != 1 || len(pays[0].ImportJobIDs) != 1 {
		t.Fatalf("after undoing first import payments = %+v, want one owned by the second statement", pays)
	}
	view, err := graphLoan(t, g, uid, acct).View(context.Background(), uid, acct)
	if err != nil {
		t.Fatalf("view after undo: %v", err)
	}
	if view.Balance.String() != "-999300" {
		t.Fatalf("balance after undoing first statement = %s, want -999300", view.Balance)
	}
	var principals int64
	g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND amount = 1000 AND deleted_at IS NULL", acct, model.KindFlow).Count(&principals)
	if principals != 1 {
		t.Fatalf("receipt rows after undoing first statement = %d, want the one the second still lists", principals)
	}
	var net string
	g.Raw(`SELECT COALESCE(SUM(amount), 0)::text FROM transactions WHERE account_id = ? AND loan_payment_id IS NOT NULL AND deleted_at IS NULL`, acct).Scan(&net)
	if d, err := decimal.NewFromString(net); err != nil || !d.Equal(dec("700")) {
		t.Fatalf("payment group net after undoing first statement = %s, want 700", net)
	}
	if _, err := svc.UndoImport(context.Background(), uid, *res2.JobID); err != nil {
		t.Fatalf("undo second import: %v", err)
	}
	var paysLeft, rowsLeft int64
	g.Model(&model.LoanPayment{}).Where("account_id = ?", acct).Count(&paysLeft)
	g.Model(&model.Transaction{}).Where("account_id = ? AND loan_payment_id IS NOT NULL AND deleted_at IS NULL", acct).Count(&rowsLeft)
	if paysLeft != 0 || rowsLeft != 0 {
		t.Fatalf("after undoing both statements payments=%d rows=%d, want none", paysLeft, rowsLeft)
	}

	// The same statement with two identical printed payments keeps both.
	svc2, uid2, acct2, g2 := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g2, uid2) })
	ext := loanStatementExtraction(t, nil, "-100000.00", "2027-01-31")
	ext.Statement.Pages[0].Kind = "summary"
	ext.Loan = &ingestion.LoanDetails{
		EffectiveOn: dayptr("2027-02-01"), Rate: dptr("6"), PrincipalAndInterest: dptr("2398.20"),
		Payments: []ingestion.LoanPayment{{
			Date: *dayptr("2027-01-15"), Total: dptr("500"), Principal: dptr("300"), Interest: dptr("200"),
		}, {
			Date: *dayptr("2027-01-15"), Total: dptr("500"), Principal: dptr("300"), Interest: dptr("200"),
		}},
	}
	if _, err := importLoanExt(t, svc2, uid2, acct2, docBytes("two-identical"), ext, true); err != nil {
		t.Fatalf("import two identical payments: %v", err)
	}
	var count int64
	g2.Model(&model.LoanPayment{}).Where("account_id = ?", acct2).Count(&count)
	if count != 2 {
		t.Fatalf("identical payments in one statement = %d, want 2", count)
	}
}

// Hidden accounts do not expose terms through the loan service (ADR 0059).
func TestLoanService_HiddenAccountNotVisible(t *testing.T) {
	_, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	today := time.Now().UTC().Format(time.DateOnly)
	loans := graphLoan(t, g, uid, acct)
	if _, err := loans.CreateTerm(context.Background(), uid, acct, service.LoanTermInput{EffectiveOn: &today, Rate: dptr("6")}); err != nil {
		t.Fatalf("term: %v", err)
	}
	if err := g.Model(&model.Account{}).Where("id = ?", acct).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := loans.View(context.Background(), uid, acct); err == nil {
		t.Fatalf("hidden account loan view succeeded, want not found")
	}
	if _, err := loans.CreateTerm(context.Background(), uid, acct, service.LoanTermInput{EffectiveOn: &today, Rate: dptr("5")}); err == nil {
		t.Fatalf("hidden account term create succeeded")
	}
}

var _ = fmt.Sprintf
