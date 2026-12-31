package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

func loanTermsDetails(effective, rate, principalAndInterest, escrow, balance, matures string) ingestion.LoanDetails {
	d := ingestion.LoanDetails{EffectiveOn: dayptr(effective)}
	if rate != "" {
		d.Rate = dptr(rate)
	}
	if principalAndInterest != "" {
		d.PrincipalAndInterest = dptr(principalAndInterest)
	}
	if escrow != "" {
		d.Escrow = dptr(escrow)
	}
	if balance != "" {
		d.EscrowBalance = dptr(balance)
	}
	if matures != "" {
		d.MaturesOn = dayptr(matures)
	}
	return d
}

func importLoanTerms(t *testing.T, svc *service.TransactionService, uid, acct int64, tag string, details ingestion.LoanDetails, commit bool) *service.ImportResult {
	t.Helper()
	ext := loanStatementExtraction(t, nil, "-380000.00", "2049-12-31")
	ext.Statement.Pages[0].Kind = "summary"
	ext.Loan = &details
	res, err := importLoanExt(t, svc, uid, acct, docBytes("terms-"+tag), ext, commit)
	if err != nil {
		t.Fatalf("loan terms %s: %v", tag, err)
	}
	return res
}

func TestLoanImport_NoEarlierTermsHasNoChangedPreview(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })

	importLoanTerms(t, svc, uid, acct, "feb", loanTermsDetails(
		"2032-02-01", "6", "2400", "600", "1200", "2057-01-01",
	), true)
	preview := importLoanTerms(t, svc, uid, acct, "jan", loanTermsDetails(
		"2032-01-01", "6", "2400", "600", "1000", "2057-01-01",
	), false)
	if preview.Loan == nil {
		t.Fatal("preview loan is nil")
	}
	if len(preview.Loan.Changed) != 0 || preview.Loan.Previous != nil {
		t.Fatalf("no earlier terms produced changes: changed=%v previous=%+v", preview.Loan.Changed, preview.Loan.Previous)
	}
	body, err := json.Marshal(preview.Loan)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), `"changed"`) || strings.Contains(string(body), `"previous"`) {
		t.Fatalf("preview payload still carries an empty comparison: %s", body)
	}
}

func TestLoanImport_FirstStatementHasNoChangedPreview(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })

	preview := importLoanTerms(t, svc, uid, acct, "first", loanTermsDetails(
		"2032-01-01", "6", "2400", "600", "1000", "2057-01-01",
	), false)
	if preview.Loan == nil {
		t.Fatal("preview loan is nil")
	}
	if len(preview.Loan.Changed) != 0 || preview.Loan.Previous != nil {
		t.Fatalf("first statement produced changes: changed=%v previous=%+v", preview.Loan.Changed, preview.Loan.Previous)
	}
}

func TestLoanImport_EscrowBalanceOnlyChangeHasNoChangedPreviewAndStillSaves(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })

	importLoanTerms(t, svc, uid, acct, "jan", loanTermsDetails(
		"2032-01-01", "6", "2400", "600", "1000", "2057-01-01",
	), true)
	preview := importLoanTerms(t, svc, uid, acct, "feb", loanTermsDetails(
		"2032-02-01", "6", "2400", "600", "1400", "2057-01-01",
	), false)
	if preview.Loan == nil {
		t.Fatal("preview loan is nil")
	}
	if len(preview.Loan.Changed) != 0 || preview.Loan.Previous != nil {
		t.Fatalf("escrow balance change produced a terms change: changed=%v previous=%+v", preview.Loan.Changed, preview.Loan.Previous)
	}
	if preview.Loan.Terms.EscrowBalance == nil || !preview.Loan.Terms.EscrowBalance.Equal(dec("1400")) {
		t.Fatalf("preview escrow balance = %v, want 1400", preview.Loan.Terms.EscrowBalance)
	}

	importLoanTerms(t, svc, uid, acct, "feb", loanTermsDetails(
		"2032-02-01", "6", "2400", "600", "1400", "2057-01-01",
	), true)
	var feb model.LoanTerm
	if err := g.Where("user_id = ? AND account_id = ? AND effective_on = ?", uid, acct, time.Date(2032, 2, 1, 0, 0, 0, 0, time.UTC)).First(&feb).Error; err != nil {
		t.Fatalf("load saved feb term: %v", err)
	}
	if feb.EscrowBalance == nil || !feb.EscrowBalance.Equal(dec("1400")) {
		t.Fatalf("saved escrow balance = %v, want 1400", feb.EscrowBalance)
	}
	view, err := graphLoan(t, g, uid, acct).View(context.Background(), uid, acct)
	if err != nil {
		t.Fatalf("view: %v", err)
	}
	if view.CurrentTerms.EscrowBalance == nil || !view.CurrentTerms.EscrowBalance.Equal(dec("1400")) {
		t.Fatalf("current escrow balance = %v, want 1400", view.CurrentTerms.EscrowBalance)
	}
	if len(view.TermsHistory) != 1 || view.TermsHistory[0].EffectiveOn != "2032-01-01" {
		t.Fatalf("history after escrow balance movement = %+v, want only the first period", view.TermsHistory)
	}
}

func TestLoanImport_EscrowMonthlyChangeListsOnlyEscrow(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })

	importLoanTerms(t, svc, uid, acct, "jan", loanTermsDetails(
		"2032-01-01", "6", "2400", "600", "1000", "2057-01-01",
	), true)
	preview := importLoanTerms(t, svc, uid, acct, "feb", loanTermsDetails(
		"2032-02-01", "6", "2400", "750", "1000", "2057-01-01",
	), false)
	if preview.Loan == nil {
		t.Fatal("preview loan is nil")
	}
	if want := []string{"escrow"}; !reflect.DeepEqual(preview.Loan.Changed, want) {
		t.Fatalf("changed = %v, want %v", preview.Loan.Changed, want)
	}
	if preview.Loan.Previous == nil {
		t.Fatal("previous terms missing")
	}
	if preview.Loan.Previous.Escrow == nil || !preview.Loan.Previous.Escrow.Equal(dec("600")) {
		t.Fatalf("previous escrow = %v, want 600", preview.Loan.Previous.Escrow)
	}
	if preview.Loan.Terms.Escrow == nil || !preview.Loan.Terms.Escrow.Equal(dec("750")) {
		t.Fatalf("preview escrow = %v, want 750", preview.Loan.Terms.Escrow)
	}
}

func TestLoanImport_RateAndMonthlyPaymentChangeListsBoth(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })

	importLoanTerms(t, svc, uid, acct, "jan", loanTermsDetails(
		"2032-01-01", "6", "2400", "600", "1000", "2057-01-01",
	), true)
	preview := importLoanTerms(t, svc, uid, acct, "feb", loanTermsDetails(
		"2032-02-01", "6.25", "2600", "600", "1000", "2057-01-01",
	), false)
	if preview.Loan == nil {
		t.Fatal("preview loan is nil")
	}
	if want := []string{"rate", "principal_and_interest"}; !reflect.DeepEqual(preview.Loan.Changed, want) {
		t.Fatalf("changed = %v, want %v", preview.Loan.Changed, want)
	}
	if preview.Loan.Previous == nil {
		t.Fatal("previous terms missing")
	}
	if preview.Loan.Previous.Rate == nil || !preview.Loan.Previous.Rate.Equal(dec("6")) ||
		preview.Loan.Previous.PrincipalAndInterest == nil || !preview.Loan.Previous.PrincipalAndInterest.Equal(dec("2400")) {
		t.Fatalf("previous terms = %+v, want rate 6 and principal_and_interest 2400", preview.Loan.Previous)
	}
}

func TestLoanImport_AddedOrMissingPrintedFieldsAreNotChanges(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })

	importLoanTerms(t, svc, uid, acct, "jan", loanTermsDetails(
		"2032-01-01", "6", "2400", "600", "1000", "2057-01-01",
	), true)

	febDetails := loanTermsDetails("2032-02-01", "6", "2400", "600", "1000", "")
	febDetails.OriginalAmount = dptr("400000")
	febPreview := importLoanTerms(t, svc, uid, acct, "feb", febDetails, false)
	if febPreview.Loan == nil {
		t.Fatal("feb preview loan is nil")
	}
	if len(febPreview.Loan.Changed) != 0 || febPreview.Loan.Previous != nil {
		t.Fatalf("new or omitted printed fields produced changes: changed=%v previous=%+v", febPreview.Loan.Changed, febPreview.Loan.Previous)
	}
	if febPreview.Loan.Terms.OriginalAmount == nil || !febPreview.Loan.Terms.OriginalAmount.Equal(dec("400000")) {
		t.Fatalf("preview original amount = %v, want 400000", febPreview.Loan.Terms.OriginalAmount)
	}
	if febPreview.Loan.Terms.MaturesOn != nil {
		t.Fatalf("preview included an omitted maturity: %v", febPreview.Loan.Terms.MaturesOn)
	}
	importLoanTerms(t, svc, uid, acct, "feb", febDetails, true)

	marPreview := importLoanTerms(t, svc, uid, acct, "mar", loanTermsDetails(
		"2032-03-01", "6.25", "2400", "", "1000", "2057-01-01",
	), false)
	if marPreview.Loan == nil {
		t.Fatal("mar preview loan is nil")
	}
	if want := []string{"rate"}; !reflect.DeepEqual(marPreview.Loan.Changed, want) {
		t.Fatalf("changed = %v, want only the existing changed rate %v", marPreview.Loan.Changed, want)
	}
	importLoanTerms(t, svc, uid, acct, "mar", loanTermsDetails(
		"2032-03-01", "6.25", "2400", "", "1000", "2057-01-01",
	), true)

	view, err := graphLoan(t, g, uid, acct).View(context.Background(), uid, acct)
	if err != nil {
		t.Fatalf("view: %v", err)
	}
	if len(view.TermsHistory) != 2 || view.TermsHistory[0].EffectiveOn != "2032-01-01" || view.TermsHistory[1].EffectiveOn != "2032-03-01" {
		t.Fatalf("history = %+v, want only the first period and the rate change", view.TermsHistory)
	}
	if want := []string{"rate"}; !reflect.DeepEqual(view.TermsHistory[1].Changed, want) {
		t.Fatalf("rate history changed = %v, want %v", view.TermsHistory[1].Changed, want)
	}
}

func TestLoanView_TwelveMonthsOnlyShowFirstAndEscrowMonthlyAdjustment(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })
	_ = svc

	assetID := usdID(t, g, acct)
	if err := g.Create(&model.Transaction{
		UserID: uid, AccountID: acct, AssetID: assetID, Kind: model.KindOpeningBalance,
		Source: "manual", TransactionDate: time.Date(2049, 12, 1, 0, 0, 0, 0, time.UTC), Amount: dec("-400000"),
	}).Error; err != nil {
		t.Fatalf("opening balance: %v", err)
	}
	if err := g.Create(&model.LoanPayment{
		UserID: uid, AccountID: acct, PaymentDate: time.Date(2050, 1, 15, 0, 0, 0, 0, time.UTC),
		Total: dptr("3000"), Principal: dptr("700"), Interest: dptr("1700"), Escrow: dptr("600"), Source: model.LoanTermStatement,
	}).Error; err != nil {
		t.Fatalf("payment: %v", err)
	}
	for i := 0; i < 12; i++ {
		escrow := "600"
		if i >= 5 {
			escrow = "750"
		}
		row := model.LoanTerm{
			UserID: uid, AccountID: acct,
			EffectiveOn:          time.Date(2050, time.Month(i+1), 1, 0, 0, 0, 0, time.UTC),
			Rate:                 dptr("6"),
			PrincipalAndInterest: dptr("2400"),
			Escrow:               dptr(escrow),
			MaturesOn:            dayptr("2080-01-01"),
			EscrowBalance:        dptr(fmt.Sprintf("%d", 1000+i*40)),
			Source:               model.LoanTermStatement,
		}
		if err := g.Create(&row).Error; err != nil {
			t.Fatalf("create month %d term: %v", i+1, err)
		}
	}

	view, err := graphLoan(t, g, uid, acct).View(context.Background(), uid, acct)
	if err != nil {
		t.Fatalf("view: %v", err)
	}
	if len(view.TermsHistory) != 2 {
		t.Fatalf("history = %+v, want only first month and escrow adjustment", view.TermsHistory)
	}
	if view.TermsHistory[0].EffectiveOn != "2050-01-01" || view.TermsHistory[1].EffectiveOn != "2050-06-01" {
		t.Fatalf("history dates = %s, %s; want 2050-01-01 and 2050-06-01", view.TermsHistory[0].EffectiveOn, view.TermsHistory[1].EffectiveOn)
	}
	if want := []string{"rate", "principal_and_interest", "escrow", "matures_on", "escrow_balance"}; !reflect.DeepEqual(view.TermsHistory[0].Changed, want) {
		t.Fatalf("first period changed = %v, want all initial terms %v", view.TermsHistory[0].Changed, want)
	}
	if want := []string{"escrow"}; !reflect.DeepEqual(view.TermsHistory[1].Changed, want) {
		t.Fatalf("adjustment changed = %v, want %v", view.TermsHistory[1].Changed, want)
	}
	if len(view.TermRows) != 12 {
		t.Fatalf("term rows = %d, want all 12 rows kept for editing and deleting", len(view.TermRows))
	}
	if view.CurrentTerms.Rate == nil || !view.CurrentTerms.Rate.Equal(dec("6")) ||
		view.CurrentTerms.Escrow == nil || !view.CurrentTerms.Escrow.Equal(dec("750")) ||
		view.CurrentTerms.EscrowBalance == nil || !view.CurrentTerms.EscrowBalance.Equal(dec("1440")) {
		t.Fatalf("current terms = %+v, want latest escrow 750 and balance 1440", view.CurrentTerms)
	}
	if !view.Balance.Equal(dec("-400000")) || !view.Principal.Equal(dec("400000")) {
		t.Fatalf("balance/principal = %s/%s, want -400000/400000", view.Balance, view.Principal)
	}
	if len(view.Payments) != 1 || !view.Payments[0].Total.Equal(dec("3000")) ||
		!view.Payments[0].Principal.Equal(dec("700")) || !view.Payments[0].Interest.Equal(dec("1700")) ||
		!view.Payments[0].Escrow.Equal(dec("600")) {
		t.Fatalf("payment split = %+v, want the saved 3000 = 700 + 1700 + 600", view.Payments)
	}
	if view.NextPaymentOn == nil || *view.NextPaymentOn != "2050-12-01" {
		t.Fatalf("next payment = %v, want 2050-12-01", view.NextPaymentOn)
	}
	if view.Projection.PayoffDate == nil || view.Projection.Estimated || len(view.Projection.Missing) != 0 {
		t.Fatalf("projection = %+v, want the unchanged payoff calculation", view.Projection)
	}
}

func TestLoanImport_EarlierStatementBecomesFirstHistoryAndDropsUnchangedLaterMonth(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	t.Cleanup(func() { cleanupLoanRows(t, g, uid) })

	importLoanTerms(t, svc, uid, acct, "feb", loanTermsDetails(
		"2032-02-01", "6", "2400", "600", "1400", "2057-01-01",
	), true)
	view, err := graphLoan(t, g, uid, acct).View(context.Background(), uid, acct)
	if err != nil {
		t.Fatalf("view after feb: %v", err)
	}
	if len(view.TermsHistory) != 1 || view.TermsHistory[0].EffectiveOn != "2032-02-01" {
		t.Fatalf("history after feb = %+v, want only 2032-02-01", view.TermsHistory)
	}

	preview := importLoanTerms(t, svc, uid, acct, "jan", loanTermsDetails(
		"2032-01-01", "6", "2400", "600", "1000", "2057-01-01",
	), false)
	if preview.Loan == nil {
		t.Fatal("preview loan is nil")
	}
	if len(preview.Loan.Changed) != 0 || preview.Loan.Previous != nil {
		t.Fatalf("earlier statement preview produced changes: changed=%v previous=%+v", preview.Loan.Changed, preview.Loan.Previous)
	}
	importLoanTerms(t, svc, uid, acct, "jan", loanTermsDetails(
		"2032-01-01", "6", "2400", "600", "1000", "2057-01-01",
	), true)

	view, err = graphLoan(t, g, uid, acct).View(context.Background(), uid, acct)
	if err != nil {
		t.Fatalf("view after jan: %v", err)
	}
	if len(view.TermsHistory) != 1 || view.TermsHistory[0].EffectiveOn != "2032-01-01" {
		t.Fatalf("history after backfilling jan = %+v, want only the new first period 2032-01-01", view.TermsHistory)
	}
	if view.CurrentTerms.EscrowBalance == nil || !view.CurrentTerms.EscrowBalance.Equal(dec("1400")) {
		t.Fatalf("current escrow balance = %v, want latest saved feb balance 1400", view.CurrentTerms.EscrowBalance)
	}
}
