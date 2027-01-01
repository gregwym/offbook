package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/service/organize"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

func newLoanDash(t *testing.T, g *gorm.DB) *service.DashboardService {
	t.Helper()
	accounts := repository.NewAccountRepository(g)
	dash := service.NewDashboardService(
		repository.NewDashboardRepository(g),
		valuation.NewService(repository.NewPositionRepository(g), repository.NewPriceRepository(g), repository.NewAssetRepository(g), accounts),
	)
	dash.SetClock(func() time.Time { return time.Date(2030, 1, 25, 12, 0, 0, 0, time.UTC) })
	return dash
}

func categorySpendOf(t *testing.T, g *gorm.DB, uid int64, slug, from, to string) decimal.Decimal {
	t.Helper()
	var raw string
	if err := g.Raw(`SELECT COALESCE(SUM(-sl.amount), 0)::text FROM spend_lines sl
		JOIN categories c ON c.id = sl.category_id
		WHERE sl.user_id = ? AND sl.deleted_at IS NULL AND sl.kind = 'flow' AND NOT sl.is_transfer
		  AND (sl.amount < 0 OR sl.is_refund) AND c.slug = ?
		  AND sl.transaction_date >= ? AND sl.transaction_date <= ?`, uid, slug, from, to).Scan(&raw).Error; err != nil {
		t.Fatal(err)
	}
	return decimal.RequireFromString(raw)
}

func loanTxnPart(t *testing.T, g *gorm.DB, acct, paymentID int64, part string) model.Transaction {
	t.Helper()
	var tx model.Transaction
	if err := g.Where("account_id = ? AND loan_payment_id = ? AND loan_payment_part = ? AND deleted_at IS NULL", acct, paymentID, part).First(&tx).Error; err != nil {
		t.Fatalf("transaction %s of payment %d: %v", part, paymentID, err)
	}
	return tx
}

func categorySlugOf(t *testing.T, g *gorm.DB, id int64) (string, int64) {
	t.Helper()
	var row struct {
		Slug     string
		ParentID int64
	}
	if err := g.Raw(`SELECT slug, COALESCE(parent_id, 0)::bigint AS parent_id FROM categories WHERE id = ?`, id).Scan(&row).Error; err != nil {
		t.Fatal(err)
	}
	return row.Slug, row.ParentID
}

func importLoanPayments(t *testing.T, e *loanEnv, tag, closing string, rows []ingestion.ParsedRow, payments []ingestion.LoanPayment) *service.ImportResult {
	t.Helper()
	ext := loanStatementExtraction(t, rows, closing, "2030-01-31")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2030-01-01", "2030-01-31", "2030-01-31"
	ext.Loan = &ingestion.LoanDetails{
		EffectiveOn: dayptr("2030-02-01"), Rate: dptr("6"), PrincipalAndInterest: dptr("2398.20"),
		Payments: payments,
	}
	res, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes(tag), ext, true)
	if err != nil {
		t.Fatalf("import %s: %v", tag, err)
	}
	return res
}

func mortgagePayment(day string, total, principal, interest, escrow, fees, unapplied string) ingestion.LoanPayment {
	return ingestion.LoanPayment{
		Date: *dayptr(day), Total: dptr(total), Principal: dptr(principal), Interest: dptr(interest),
		Escrow: dptr(escrow), Fees: dptr(fees), Unapplied: dptr(unapplied),
	}
}

// Acceptance 1: the example payment plus an extra principal payment. The
// ledger shows Rent/Mortgage at 0, Mortgage Interest 2,000, Escrow 600,
// spending 2,600 and Principal paid 750; the loan balance is unchanged from
// the old calculation; Reports, Insights and MCP read the same numbers.
func TestLoanEntries_ExampleAndPrincipalPaidAcrossReports(t *testing.T) {
	e := newLoanEnv(t)
	ctx := context.Background()
	rentCat := categorySlugID(t, e.g, "rent-mortgage")
	e.addOpening(t, e.loan, "2029-12-01", "-100000")
	bank := e.addFlow(t, e.checking, "2030-01-15", "-3350", &rentCat)
	rows := []ingestion.ParsedRow{
		ingestion.NewRow(1, "2030-01-15", "500.00", "Principal payment", 1),
		ingestion.NewRow(2, "2030-01-20", "250.00", "Principal curtailment", 1),
	}
	payments := []ingestion.LoanPayment{
		mortgagePayment("2030-01-15", "3100.00", "500.00", "2000.00", "600.00", "0", "0"),
		mortgagePayment("2030-01-20", "250.00", "250.00", "0", "0", "0", "0"),
	}
	importLoanPayments(t, e, "example", "-99250.00", rows, payments)

	if got := spendingBetween(t, e.g, e.uid, "2030-01-01", "2030-01-31"); !got.Equal(dec("2600")) {
		t.Fatalf("total spending = %s, want 2600", got)
	}
	if got := categorySpendOf(t, e.g, e.uid, "rent-mortgage", "2030-01-01", "2030-01-31"); !got.IsZero() {
		t.Fatalf("Rent/Mortgage = %s, want 0", got)
	}
	if got := categorySpendOf(t, e.g, e.uid, "mortgage-interest", "2030-01-01", "2030-01-31"); !got.Equal(dec("2000")) {
		t.Fatalf("Mortgage Interest = %s, want 2000", got)
	}
	if got := categorySpendOf(t, e.g, e.uid, "escrow", "2030-01-01", "2030-01-31"); !got.Equal(dec("600")) {
		t.Fatalf("Escrow = %s, want 600", got)
	}
	if got := principalPosition(t, e.g, e); !got.Equal(dec("-99250")) {
		t.Fatalf("loan balance = %s, want -99250", got)
	}
	var afterBank model.Transaction
	e.g.First(&afterBank, bank.ID)
	if !afterBank.Amount.Equal(dec("-3350")) || afterBank.CategoryID == nil || *afterBank.CategoryID != rentCat {
		t.Fatalf("bank payment changed: %+v", afterBank)
	}
	// Two system subcategories under Housing.
	for _, slug := range []string{"mortgage-interest", "escrow"} {
		id := categorySlugID(t, e.g, slug)
		got, parent := categorySlugOf(t, e.g, id)
		if got != slug || parent != categorySlugID(t, e.g, "housing") {
			t.Fatalf("category %s parent = %d, want Housing (%d)", slug, parent, categorySlugID(t, e.g, "housing"))
		}
	}
	var groupRows []model.Transaction
	e.g.Where("account_id = ? AND loan_payment_id IS NOT NULL AND deleted_at IS NULL", e.loan.ID).Find(&groupRows)
	if len(groupRows) != 4 {
		t.Fatalf("loan ledger group rows = %d, want 4", len(groupRows))
	}
	var net decimal.Decimal
	for _, row := range groupRows {
		net = net.Add(row.Amount)
		if row.TransferPairID != nil {
			t.Fatalf("loan group row %+v was paired as a transfer", row)
		}
	}
	if !net.Equal(dec("750")) {
		t.Fatalf("group rows net = %s, want 750 principal", net)
	}

	dash := newLoanDash(t, e.g)
	book := repository.PersonalBook(e.uid)
	summary, err := dash.Summarize(ctx, book, service.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("summarize: %v", err)
	}
	if got, _ := decimal.NewFromString(summary.Spending); !got.Equal(dec("2600")) {
		t.Fatalf("Insights spending = %s, want 2600", summary.Spending)
	}
	if summary.PrincipalPaid == nil || *summary.PrincipalPaid != "750" {
		t.Fatalf("Insights principal paid = %v, want 750", summary.PrincipalPaid)
	}
	for _, row := range summary.ByCategory {
		if row.Name == "Rent/Mortgage" {
			t.Fatalf("zero Rent/Mortgage still in Insights categories: %+v", summary.ByCategory)
		}
	}
	jan1, feb1 := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2030, 2, 1, 0, 0, 0, 0, time.UTC)
	reports, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: jan1, To: feb1, Every: service.EveryMonth, GroupBy: service.ReportByCategory})
	if err != nil {
		t.Fatalf("reports summary: %v", err)
	}
	if reports.Spending != "2600" || reports.PrincipalPaid == nil || *reports.PrincipalPaid != "750" {
		t.Fatalf("Reports spending=%s principal=%v, want 2600 and 750", reports.Spending, reports.PrincipalPaid)
	}
	if _, ok := reportGroups(reports)["category:"+itoa(categorySlugID(t, e.g, "rent-mortgage"))]; ok {
		t.Fatalf("zero Rent/Mortgage still in Reports groups: %+v", reports.Groups)
	}
	// Principal is not spending but it is cash paid out: every net subtracts
	// it, in Reports, its trend, its transaction list and Insights alike.
	if len(reports.Trend) != 1 || outflows(reports.Trend[0].OtherOutflows) != "fixed_assets 750" || outflows(reports.OtherOutflows) != "fixed_assets 750" || reports.Net != "-3350" || reports.Trend[0].Net != "-3350" {
		t.Fatalf("Reports net = %s, trend = %+v, want -3350 with 750 principal", reports.Net, reports.Trend)
	}
	netRows, err := dash.ReportsTransactions(ctx, book, service.ReportDetailQuery{From: jan1, To: feb1, Direction: "net", GroupBy: service.ReportByCategory, Limit: 50})
	if err != nil || netRows.AmountTotal != "-3350" || outflows(netRows.OtherOutflows) != "fixed_assets 750" {
		t.Fatalf("net detail = %+v err=%v, want -3350 with 750 principal", netRows, err)
	}
	flow, err := dash.CashFlow(ctx, book, service.Span{From: jan1, To: feb1, Every: service.EveryWeek})
	if err != nil {
		t.Fatal(err)
	}
	flowNet, flowPrincipal := decimal.Zero, decimal.Zero
	for _, step := range flow {
		flowNet = flowNet.Add(dec(step.Net))
		for _, o := range step.OtherOutflows {
			flowPrincipal = flowPrincipal.Add(dec(o.Amount))
		}
	}
	if !flowNet.Equal(dec("-3350")) || !flowPrincipal.Equal(dec("750")) {
		t.Fatalf("Insights cash flow net = %s principal = %s, want -3350 and 750", flowNet, flowPrincipal)
	}
	// Principal has no category, merchant or tag, so those filters leave it
	// out; an account filter keeps the principal of that account.
	for _, tc := range []struct {
		name   string
		filter service.ReportFilter
		want   bool
	}{
		{"category", service.ReportFilter{CategoryIDs: []int64{categorySlugID(t, e.g, "escrow")}}, false},
		{"merchant", service.ReportFilter{Merchants: []string{"Escrow payment"}}, false},
		{"tag", service.ReportFilter{Tags: []string{"home"}}, false},
		{"loan account", service.ReportFilter{AccountIDs: []int64{e.loan.ID}}, true},
		{"other account", service.ReportFilter{AccountIDs: []int64{e.checking.ID}}, false},
	} {
		got, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: jan1, To: feb1, Every: service.EveryMonth, Filter: tc.filter})
		if err != nil {
			t.Fatal(err)
		}
		if (got.PrincipalPaid != nil) != tc.want || (len(got.Trend[0].OtherOutflows) > 0) != tc.want || (len(got.OtherOutflows) > 0) != tc.want {
			t.Errorf("%s filter: principal = %v, want present %v", tc.name, got.PrincipalPaid, tc.want)
		}
	}
	details, err := dash.ReportsTransactions(ctx, book, service.ReportDetailQuery{From: jan1, To: feb1, Direction: "principal", GroupBy: service.ReportByCategory, Limit: 50})
	if err != nil {
		t.Fatalf("principal detail: %v", err)
	}
	if details.Total != 4 || details.AmountTotal != "750" || len(details.Data) != 4 {
		t.Fatalf("principal detail total=%d amount=%s rows=%d, want 4 and 750", details.Total, details.AmountTotal, len(details.Data))
	}
	capped, err := dash.ReportsTransactions(ctx, book, service.ReportDetailQuery{From: jan1, To: feb1, Direction: "principal", GroupBy: service.ReportByCategory, Limit: 500})
	if err != nil || capped.Limit != 200 {
		t.Fatalf("principal detail cap = %+v err=%v, want limit 200", capped, err)
	}
	// The loan's own setting says whether an asset is behind it. Changing it
	// moves the principal of past months too and leaves the rest alone.
	accounts := service.NewAccountService(e.g, repository.NewAccountRepository(e.g), repository.NewAssetRepository(e.g), repository.NewPositionRepository(e.g))
	for _, tc := range []struct {
		unsecured bool
		key, none string
	}{{true, service.OutflowDebt, service.OutflowFixedAssets}, {false, service.OutflowFixedAssets, service.OutflowDebt}} {
		if _, err := accounts.Update(ctx, e.uid, e.loan.ID, service.UpdateAccountInput{Unsecured: &tc.unsecured}); err != nil {
			t.Fatal(err)
		}
		got, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: jan1, To: feb1, Every: service.EveryMonth, GroupBy: service.ReportByCategory})
		if err != nil || outflows(got.OtherOutflows) != tc.key+" 750" || outflows(got.Trend[0].OtherOutflows) != tc.key+" 750" || got.Net != "-3350" || got.Spending != "2600" {
			t.Fatalf("unsecured=%v: %+v err=%v, want %s 750", tc.unsecured, got, err, tc.key)
		}
		for key, want := range map[string]string{tc.key: "750", tc.none: "0"} {
			rows, err := dash.ReportsTransactions(ctx, book, service.ReportDetailQuery{From: jan1, To: feb1, Direction: "principal", GroupKey: key, GroupBy: service.ReportByCategory})
			if err != nil || rows.AmountTotal != want {
				t.Fatalf("unsecured=%v rows of %s = %+v err=%v, want %s", tc.unsecured, key, rows, err, want)
			}
		}
	}
	var bad *service.InputError
	if _, err := dash.ReportsTransactions(ctx, book, service.ReportDetailQuery{From: jan1, To: feb1, Direction: "principal", GroupKey: "category:1", GroupBy: service.ReportByCategory}); !errors.As(err, &bad) {
		t.Fatalf("unknown kind of outflow: err = %v, want an input error", err)
	}
	pp, err := dash.PrincipalPaid(ctx, book, jan1, feb1)
	if err != nil || pp.PrincipalPaid == nil || *pp.PrincipalPaid != "750" || !pp.Complete {
		t.Fatalf("dashboard principal paid = %+v err=%v, want 750", pp, err)
	}

	// Recurring, top merchants and category rankings leave the internal loan
	// rows out and keep zero Rent/Mortgage out of the ranking.
	spend, err := dash.SpendByCategory(ctx, book, jan1, feb1)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range spend {
		if item.Name == "Rent/Mortgage" || item.Amount == "0" {
			t.Fatalf("zero category in ranking: %+v", spend)
		}
	}
	merchants, err := dash.TopMerchants(ctx, book, jan1, feb1, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range merchants {
		if m.Merchant == "Loan payment received" || m.Merchant == "Mortgage interest" || m.Merchant == "Escrow payment" || m.Amount == "0" || m.Amount[0] == '-' {
			t.Fatalf("internal loan merchant in ranking: %+v", merchants)
		}
	}
	org := organize.New(e.g, func(context.Context) (*service.ResolvedProvider, error) { return nil, nil }, nil, organize.Config{})
	view, err := org.View(ctx, e.uid)
	if err != nil {
		t.Fatalf("organize view: %v", err)
	}
	for _, g := range view.Groups {
		for _, tx := range g.Transactions {
			if tx.AccountID == e.loan.ID {
				t.Fatalf("Organize asks about loan group row: %+v", g)
			}
		}
	}
}

func itoa(v int64) string { return decimal.NewFromInt(v).String() }

// Acceptance 2: the bank payment first and the statement first reach the same
// result. With only the bank payment the whole amount is Rent/Mortgage.
func TestLoanEntries_OrderDoesNotChangeTheResult(t *testing.T) {
	build := func(t *testing.T, bankFirst bool) (*loanEnv, int64, *model.Transaction) {
		e := newLoanEnv(t)
		rentCat := categorySlugID(t, e.g, "rent-mortgage")
		e.addOpening(t, e.loan, "2029-12-01", "-100000")
		var bank *model.Transaction
		if bankFirst {
			bank = e.addFlow(t, e.checking, "2030-01-28", "-3100", &rentCat)
		}
		rows := []ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "500.00", "Principal payment", 1)}
		importLoanPayments(t, e, "order", "-99500.00", rows, []ingestion.LoanPayment{
			mortgagePayment("2030-01-15", "3100.00", "500.00", "2000.00", "600.00", "0", "0"),
		})
		if !bankFirst {
			bank = e.addFlow(t, e.checking, "2030-01-28", "-3100", &rentCat)
		}
		return e, rentCat, bank
	}
	first, _, _ := build(t, true)
	second, _, _ := build(t, false)
	for _, e := range []*loanEnv{first, second} {
		if got := spendingBetween(t, e.g, e.uid, "2030-01-01", "2030-01-31"); !got.Equal(dec("2600")) {
			t.Fatalf("spending = %s, want 2600", got)
		}
		if got := categorySpendOf(t, e.g, e.uid, "rent-mortgage", "2030-01-01", "2030-01-31"); !got.IsZero() {
			t.Fatalf("Rent/Mortgage = %s, want 0", got)
		}
		if got := principalPosition(t, e.g, e); !got.Equal(dec("-99500")) {
			t.Fatalf("balance = %s, want -99500", got)
		}
		dash := newLoanDash(t, e.g)
		sum, err := dash.Summarize(context.Background(), repository.PersonalBook(e.uid), service.PeriodCurrentMonth)
		if err != nil || sum.PrincipalPaid == nil || *sum.PrincipalPaid != "500" {
			t.Fatalf("principal paid = %+v err=%v, want 500", sum, err)
		}
	}

	// Only the bank payment: all of it is Rent/Mortgage.
	only := newLoanEnv(t)
	rentCat := categorySlugID(t, only.g, "rent-mortgage")
	only.addOpening(t, only.loan, "2029-12-01", "-100000")
	only.addFlow(t, only.checking, "2030-01-28", "-3100", &rentCat)
	if got := categorySpendOf(t, only.g, only.uid, "rent-mortgage", "2030-01-01", "2030-01-31"); !got.Equal(dec("3100")) {
		t.Fatalf("only bank Rent/Mortgage = %s, want 3100", got)
	}
	dash := newLoanDash(t, only.g)
	sum, err := dash.Summarize(context.Background(), repository.PersonalBook(only.uid), service.PeriodCurrentMonth)
	if err != nil || sum.PrincipalPaid != nil {
		t.Fatalf("principal paid without loan rows = %v err=%v, want absent", sum.PrincipalPaid, err)
	}
}

// Acceptance 3: an interest-only payment leaves the balance unchanged, counts
// its interest and reports Principal paid as 0 rather than hiding it.
func TestLoanEntries_InterestOnly(t *testing.T) {
	e := newLoanEnv(t)
	rentCat := categorySlugID(t, e.g, "rent-mortgage")
	e.addOpening(t, e.loan, "2029-12-01", "-100000")
	e.addFlow(t, e.checking, "2030-01-15", "-2000", &rentCat)
	importLoanPayments(t, e, "interest-only", "-100000.00", nil, []ingestion.LoanPayment{
		mortgagePayment("2030-01-15", "2000.00", "0", "2000.00", "0", "0", "0"),
	})
	if got := principalPosition(t, e.g, e); !got.Equal(dec("-100000")) {
		t.Fatalf("balance = %s, want -100000", got)
	}
	if got := categorySpendOf(t, e.g, e.uid, "mortgage-interest", "2030-01-01", "2030-01-31"); !got.Equal(dec("2000")) {
		t.Fatalf("Mortgage Interest = %s, want 2000", got)
	}
	if got := spendingBetween(t, e.g, e.uid, "2030-01-01", "2030-01-31"); !got.Equal(dec("2000")) {
		t.Fatalf("spending = %s, want 2000", got)
	}
	dash := newLoanDash(t, e.g)
	sum, err := dash.Summarize(context.Background(), repository.PersonalBook(e.uid), service.PeriodCurrentMonth)
	if err != nil || sum.PrincipalPaid == nil || *sum.PrincipalPaid != "0" {
		t.Fatalf("principal paid = %v err=%v, want 0 shown", sum.PrincipalPaid, err)
	}
}

// Acceptance 4: fees go to the fee category and unapplied money is not part of
// the receipt, so it stays in Rent/Mortgage.
func TestLoanEntries_FeesAndUnapplied(t *testing.T) {
	e := newLoanEnv(t)
	rentCat := categorySlugID(t, e.g, "rent-mortgage")
	e.addOpening(t, e.loan, "2029-12-01", "-100000")
	e.addFlow(t, e.checking, "2030-01-15", "-1150", &rentCat)
	importLoanPayments(t, e, "fees-unapplied", "-99500.00",
		[]ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "500.00", "Principal payment", 1)},
		[]ingestion.LoanPayment{mortgagePayment("2030-01-15", "1150.00", "500.00", "300.00", "200.00", "100.00", "50.00")},
	)
	if got := categorySpendOf(t, e.g, e.uid, "rent-mortgage", "2030-01-01", "2030-01-31"); !got.Equal(dec("50")) {
		t.Fatalf("Rent/Mortgage = %s, want 50 (unapplied stays)", got)
	}
	feeCat := categorySlugID(t, e.g, "fees-and-charges")
	if got := categorySpendOf(t, e.g, e.uid, "fees-and-charges", "2030-01-01", "2030-01-31"); !got.Equal(dec("100")) {
		t.Fatalf("fees = %s, want 100 (category %d)", got, feeCat)
	}
	if got := spendingBetween(t, e.g, e.uid, "2030-01-01", "2030-01-31"); !got.Equal(dec("650")) {
		t.Fatalf("spending = %s, want 650", got)
	}
	if got := principalPosition(t, e.g, e); !got.Equal(dec("-99500")) {
		t.Fatalf("balance = %s, want -99500", got)
	}
}

// Acceptance 5: a car loan offsets Transportation, files interest under the
// fee category and never uses the mortgage categories.
func TestLoanEntries_CarLoan(t *testing.T) {
	e := newLoanEnv(t)
	e.loan.Name = "Car loan"
	if err := e.g.Save(e.loan).Error; err != nil {
		t.Fatal(err)
	}
	trans := categorySlugID(t, e.g, "transportation")
	e.addOpening(t, e.loan, "2029-12-01", "-20000")
	e.addFlow(t, e.checking, "2030-01-15", "-400", &trans)
	ext := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "300.00", "Principal payment", 1)}, "-19700.00", "2030-01-31")
	ext.Statement.Institution = "Example Auto Finance"
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2030-01-01", "2030-01-31", "2030-01-31"
	ext.Loan = &ingestion.LoanDetails{EffectiveOn: dayptr("2030-02-01"), Rate: dptr("5"), PrincipalAndInterest: dptr("400"),
		Payments: []ingestion.LoanPayment{mortgagePayment("2030-01-15", "400", "300", "100", "0", "0", "0")}}
	if _, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes("car"), ext, true); err != nil {
		t.Fatalf("import car: %v", err)
	}
	if got := categorySpendOf(t, e.g, e.uid, "transportation", "2030-01-01", "2030-01-31"); !got.IsZero() {
		t.Fatalf("Transportation = %s, want 0", got)
	}
	if got := categorySpendOf(t, e.g, e.uid, "fees-and-charges", "2030-01-01", "2030-01-31"); !got.Equal(dec("100")) {
		t.Fatalf("car interest = %s, want 100", got)
	}
	for _, slug := range []string{"mortgage-interest", "escrow"} {
		if got := categorySpendOf(t, e.g, e.uid, slug, "2030-01-01", "2030-01-31"); !got.IsZero() {
			t.Fatalf("%s = %s, want 0 for a car loan", slug, got)
		}
		if id := categorySlugID(t, e.g, slug); id != 0 {
			var n int64
			e.g.Model(&model.Transaction{}).Where("account_id = ? AND category_id = ? AND deleted_at IS NULL", e.loan.ID, id).Count(&n)
			if n != 0 {
				t.Fatalf("car loan used %s", slug)
			}
		}
	}
	if got := spendingBetween(t, e.g, e.uid, "2030-01-01", "2030-01-31"); !got.Equal(dec("100")) {
		t.Fatalf("car spending = %s, want 100", got)
	}
}

// Acceptance 6 and overlay 2: a principal-only payment makes one receipt row;
// a category the owner chooses for a part is kept on the next payment of the
// account, while the other rows keep their own categories.
func TestLoanEntries_PrincipalOnlyAndOwnerCategoryPerPart(t *testing.T) {
	e := newLoanEnv(t)
	rentCat := categorySlugID(t, e.g, "rent-mortgage")
	groceries := categorySlugID(t, e.g, "groceries")
	dining := categorySlugID(t, e.g, "clothing")
	e.addOpening(t, e.loan, "2029-12-01", "-100000")
	e.addFlow(t, e.checking, "2030-01-15", "-3100", &rentCat)
	importLoanPayments(t, e, "owner-parts-a", "-99500.00",
		[]ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "500.00", "Principal payment", 1)},
		[]ingestion.LoanPayment{mortgagePayment("2030-01-15", "3100.00", "500.00", "2000.00", "600.00", "0", "0")},
	)
	var payment model.LoanPayment
	if err := e.g.Where("account_id = ?", e.loan.ID).First(&payment).Error; err != nil {
		t.Fatal(err)
	}
	receipt := loanTxnPart(t, e.g, e.loan.ID, payment.ID, model.LoanPartReceipt)
	interest := loanTxnPart(t, e.g, e.loan.ID, payment.ID, model.LoanPartInterest)
	if err := e.g.Model(&model.Transaction{}).Where("id = ?", receipt.ID).Updates(map[string]any{"category_id": groceries, "categorization_method": "manual"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := e.g.Model(&model.Transaction{}).Where("id = ?", interest.ID).Updates(map[string]any{"category_id": dining, "categorization_method": "manual"}).Error; err != nil {
		t.Fatal(err)
	}
	// Next statement on the same account follows the owner's choices.
	ext := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2030-02-15", "500.00", "Principal payment", 1)}, "-99000.00", "2030-02-28")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2030-02-01", "2030-02-28", "2030-02-28"
	ext.Loan = &ingestion.LoanDetails{EffectiveOn: dayptr("2030-02-01"), Rate: dptr("6"), Payments: []ingestion.LoanPayment{
		mortgagePayment("2030-02-15", "3100.00", "500.00", "2000.00", "600.00", "0", "0"),
	}}
	if _, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes("owner-parts-b"), ext, true); err != nil {
		t.Fatalf("second import: %v", err)
	}
	var second model.LoanPayment
	if err := e.g.Where("account_id = ?", e.loan.ID).Order("id DESC").First(&second).Error; err != nil {
		t.Fatal(err)
	}
	secondReceipt := loanTxnPart(t, e.g, e.loan.ID, second.ID, model.LoanPartReceipt)
	secondInterest := loanTxnPart(t, e.g, e.loan.ID, second.ID, model.LoanPartInterest)
	secondEscrow := loanTxnPart(t, e.g, e.loan.ID, second.ID, model.LoanPartEscrow)
	if secondReceipt.CategoryID == nil || *secondReceipt.CategoryID != groceries {
		t.Fatalf("second receipt category = %v, want owner's groceries", secondReceipt.CategoryID)
	}
	if secondInterest.CategoryID == nil || *secondInterest.CategoryID != dining {
		t.Fatalf("second interest category = %v, want owner's dining", secondInterest.CategoryID)
	}
	if slug, _ := categorySlugOf(t, e.g, *secondEscrow.CategoryID); slug != "escrow" {
		t.Fatalf("second escrow category = %s, want escrow", slug)
	}

	// Principal-only payment: a single receipt row.
	manualDate := "2030-03-15"
	created, err := e.loans.CreatePayment(context.Background(), e.uid, e.loan.ID, service.LoanPaymentInput{
		Date: &manualDate, Principal: dptr("250"),
	})
	if err != nil {
		t.Fatalf("principal-only payment: %v", err)
	}
	var count int64
	e.g.Model(&model.Transaction{}).Where("loan_payment_id = ? AND deleted_at IS NULL", created.ID).Count(&count)
	if count != 1 {
		t.Fatalf("principal-only payment rows = %d, want 1", count)
	}
}

// Acceptance 7: hand-entered payments can change and be deleted, keeping the
// owner's category edits; undo and reimport and repeat imports keep one group;
// a manual payment later seen in a statement stays one group.
func TestLoanEntries_EditDeleteUndoAndManualOverlap(t *testing.T) {
	e := newLoanEnv(t)
	ctx := context.Background()
	e.addOpening(t, e.loan, "2029-12-01", "-100000")
	payDate := "2030-01-15"
	created, err := e.loans.CreatePayment(ctx, e.uid, e.loan.ID, service.LoanPaymentInput{
		Date: &payDate, Total: dptr("2000"), Principal: dptr("500"), Interest: dptr("1500"),
	})
	if err != nil {
		t.Fatalf("create manual: %v", err)
	}
	if got := principalPosition(t, e.g, e); !got.Equal(dec("-99500")) {
		t.Fatalf("balance after manual = %s, want -99500", got)
	}
	groceries := categorySlugID(t, e.g, "groceries")
	receipt := loanTxnPart(t, e.g, e.loan.ID, created.ID, model.LoanPartReceipt)
	if err := e.g.Model(&model.Transaction{}).Where("id = ?", receipt.ID).Updates(map[string]any{"category_id": groceries, "categorization_method": "manual"}).Error; err != nil {
		t.Fatal(err)
	}
	// Change principal and add a fee: the group follows and keeps the owner's receipt category.
	if _, err := e.loans.UpdatePayment(ctx, e.uid, created.ID, service.LoanPaymentInput{
		Date: &payDate, Total: dptr("2025"), Principal: dptr("300"), Interest: dptr("1650"), Fees: dptr("25"),
	}); err != nil {
		t.Fatalf("update manual: %v", err)
	}
	if got := principalPosition(t, e.g, e); !got.Equal(dec("-99700")) {
		t.Fatalf("balance after edit = %s, want -99700", got)
	}
	receipt = loanTxnPart(t, e.g, e.loan.ID, created.ID, model.LoanPartReceipt)
	if !receipt.Amount.Equal(dec("1975")) || receipt.CategoryID == nil || *receipt.CategoryID != groceries {
		t.Fatalf("edited receipt = %+v, want 1975 under groceries", receipt)
	}
	fees := loanTxnPart(t, e.g, e.loan.ID, created.ID, model.LoanPartFees)
	if fees.CategoryID == nil {
		t.Fatalf("fee row has no category")
	}
	if slug, _ := categorySlugOf(t, e.g, *fees.CategoryID); slug != "fees-and-charges" {
		t.Fatalf("fee category = %s, want fees-and-charges", slug)
	}
	if err := e.loans.DeletePayment(ctx, e.uid, created.ID); err != nil {
		t.Fatalf("delete manual: %v", err)
	}
	if got := principalPosition(t, e.g, e); !got.Equal(dec("-100000")) {
		t.Fatalf("balance after delete = %s, want -100000", got)
	}
	var live int64
	e.g.Model(&model.Transaction{}).Where("loan_payment_id = ? AND deleted_at IS NULL", created.ID).Count(&live)
	if live != 0 {
		t.Fatalf("live rows after delete = %d, want 0", live)
	}

	// Import, same statement again, undo, reimport.
	doc := docBytes("repeat-group")
	buildExt := func() *ingestion.Extraction {
		ext := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "500.00", "Principal payment", 1)}, "-99500.00", "2030-01-31")
		ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2030-01-01", "2030-01-31", "2030-01-31"
		ext.Loan = &ingestion.LoanDetails{EffectiveOn: dayptr("2030-02-01"), Rate: dptr("6"),
			Payments: []ingestion.LoanPayment{mortgagePayment("2030-01-15", "2000.00", "500.00", "1500.00", "0", "0", "0")}}
		return ext
	}
	saved, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, doc, buildExt(), true)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	second, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, doc, buildExt(), true)
	if err != nil {
		t.Fatalf("repeat import: %v", err)
	}
	checkRows := func(stage string, wantRows int64) {
		t.Helper()
		var rows, pays int64
		e.g.Model(&model.Transaction{}).Where("account_id = ? AND loan_payment_id IS NOT NULL AND deleted_at IS NULL", e.loan.ID).Count(&rows)
		e.g.Model(&model.LoanPayment{}).Where("account_id = ?", e.loan.ID).Count(&pays)
		if rows != wantRows || pays != 1 {
			t.Fatalf("%s: rows=%d pays=%d, want %d and 1", stage, rows, pays, wantRows)
		}
	}
	checkRows("after repeat import", 2)
	if got := principalPosition(t, e.g, e); !got.Equal(dec("-99500")) {
		t.Fatalf("balance after repeat import = %s, want -99500", got)
	}
	// Undoing one of the two identical imports leaves the payment and its
	// group while the other still stands; undoing the other removes them.
	if _, err := e.svc.UndoImport(ctx, e.uid, *second.JobID); err != nil {
		t.Fatalf("undo repeat: %v", err)
	}
	checkRows("after undo one of two", 2)
	if _, err := e.svc.UndoImport(ctx, e.uid, *saved.JobID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	var rowsLeft int64
	e.g.Model(&model.Transaction{}).Where("account_id = ? AND loan_payment_id IS NOT NULL AND deleted_at IS NULL", e.loan.ID).Count(&rowsLeft)
	var paysLeft int64
	e.g.Model(&model.LoanPayment{}).Where("account_id = ?", e.loan.ID).Count(&paysLeft)
	if rowsLeft != 0 || paysLeft != 0 {
		t.Fatalf("after undo rows=%d pays=%d, want 0 and 0", rowsLeft, paysLeft)
	}
	if got := principalPosition(t, e.g, e); !got.Equal(dec("-100000")) {
		t.Fatalf("balance after undo = %s, want -100000", got)
	}
	if _, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, doc, buildExt(), true); err != nil {
		t.Fatalf("reimport: %v", err)
	}
	checkRows("after reimport", 2)
	if got := principalPosition(t, e.g, e); !got.Equal(dec("-99500")) {
		t.Fatalf("balance after reimport = %s, want -99500", got)
	}

	// A manual payment that later appears in a statement stays one group.
	e2 := newLoanEnv(t)
	e2.addOpening(t, e2.loan, "2029-12-01", "-100000")
	manual, err := e2.loans.CreatePayment(ctx, e2.uid, e2.loan.ID, service.LoanPaymentInput{
		Date: &payDate, Total: dptr("2000"), Principal: dptr("500"), Interest: dptr("1500"),
	})
	if err != nil {
		t.Fatalf("manual before statement: %v", err)
	}
	ext := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "500.00", "Principal payment", 1)}, "-99500.00", "2030-01-31")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2030-01-01", "2030-01-31", "2030-01-31"
	ext.Loan = &ingestion.LoanDetails{EffectiveOn: dayptr("2030-02-01"), Rate: dptr("6"),
		Payments: []ingestion.LoanPayment{mortgagePayment("2030-01-15", "2000.00", "500.00", "1500.00", "0", "0", "0")}}
	if _, err := importLoanExt(t, e2.svc, e2.uid, e2.loan.ID, docBytes("manual-overlap"), ext, true); err != nil {
		t.Fatalf("import overlapping manual: %v", err)
	}
	var pays, rows2 int64
	e2.g.Model(&model.LoanPayment{}).Where("account_id = ?", e2.loan.ID).Count(&pays)
	e2.g.Model(&model.Transaction{}).Where("account_id = ? AND loan_payment_id = ? AND deleted_at IS NULL", e2.loan.ID, manual.ID).Count(&rows2)
	if pays != 1 || rows2 != 2 {
		t.Fatalf("overlap pays=%d rows=%d, want 1 and 2", pays, rows2)
	}
	if got := principalPosition(t, e2.g, e2); !got.Equal(dec("-99500")) {
		t.Fatalf("overlap balance = %s, want -99500", got)
	}
}

// combinedLoanEnv imports two unsplit 3,100 payments covered by one period
// total (principal 1,000, interest 4,000, escrow 1,200). The ledger has one
// combined group dated at the second payment.
func combinedLoanEnv(t *testing.T) (*loanEnv, []model.LoanPayment, *service.ImportResult) {
	t.Helper()
	e := newLoanEnv(t)
	e.addOpening(t, e.loan, "2029-12-01", "-100000")
	pays, saved := importCombinedLoan(t, e)
	return e, pays, saved
}

func importCombinedLoan(t *testing.T, e *loanEnv) ([]model.LoanPayment, *service.ImportResult) {
	t.Helper()
	ext := loanStatementExtraction(t, nil, "-99000.00", "2030-01-31")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2030-01-01", "2030-01-31", "2030-01-31"
	ext.Loan = &ingestion.LoanDetails{
		EffectiveOn: dayptr("2030-02-01"), Rate: dptr("6"),
		Payments: []ingestion.LoanPayment{
			{Date: *dayptr("2030-01-05"), Total: dptr("3100.00")},
			{Date: *dayptr("2030-01-20"), Total: dptr("3100.00")},
		},
		PaidInPeriod: &ingestion.LoanPeriod{
			Total: dptr("6200.00"), Principal: dptr("1000.00"), Interest: dptr("4000.00"),
			Escrow: dptr("1200.00"), Fees: dptr("0"), Unapplied: dptr("0"),
		},
	}
	saved, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes("combined-delete-edit"), ext, true)
	if err != nil {
		t.Fatalf("import combined: %v", err)
	}
	var pays []model.LoanPayment
	if err := e.g.Where("account_id = ?", e.loan.ID).Order("payment_date, id").Find(&pays).Error; err != nil {
		t.Fatal(err)
	}
	if len(pays) != 2 {
		t.Fatalf("payments = %d, want 2", len(pays))
	}
	return pays, saved
}

func loanGroupRows(t *testing.T, e *loanEnv) []model.Transaction {
	t.Helper()
	var rows []model.Transaction
	if err := e.g.Where("account_id = ? AND loan_payment_id IS NOT NULL AND deleted_at IS NULL", e.loan.ID).Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

func loanLedgerSum(t *testing.T, e *loanEnv) decimal.Decimal {
	t.Helper()
	var raw string
	if err := e.g.Raw(`SELECT COALESCE(SUM(amount), 0)::text FROM transactions WHERE account_id = ? AND loan_payment_id IS NOT NULL AND deleted_at IS NULL`, e.loan.ID).Scan(&raw).Error; err != nil {
		t.Fatal(err)
	}
	return decimal.RequireFromString(raw)
}

func checkLoanGroup(t *testing.T, e *loanEnv, label string, paymentID int64, day, net string, rows int) []model.Transaction {
	t.Helper()
	var group []model.Transaction
	for _, row := range loanGroupRows(t, e) {
		if row.LoanPaymentID != nil && *row.LoanPaymentID == paymentID {
			group = append(group, row)
		}
	}
	sum := decimal.Zero
	for _, row := range group {
		sum = sum.Add(row.Amount)
		if row.TransactionDate.Format(time.DateOnly) != day {
			t.Fatalf("%s: row date = %s, want %s", label, row.TransactionDate.Format(time.DateOnly), day)
		}
	}
	if len(group) != rows || !sum.Equal(dec(net)) {
		t.Fatalf("%s: rows=%d net=%s, want rows=%d net=%s", label, len(group), sum, rows, net)
	}
	return group
}

// Acceptance 7: deleting a payment that was part of one combined group keeps
// the ledger group on the payments that remain, with their scaled parts.
func TestLoanEntries_CombinedPaymentsDeleteKeepsLedgerInStep(t *testing.T) {
	ctx := context.Background()

	t.Run("delete last payment", func(t *testing.T) {
		e, pays, _ := combinedLoanEnv(t)
		if err := e.loans.DeletePayment(ctx, e.uid, pays[1].ID); err != nil {
			t.Fatalf("delete last: %v", err)
		}
		if got := loanLedgerSum(t, e); !got.Equal(dec("500")) {
			t.Fatalf("group net after deleting last = %s, want 500", got)
		}
		if rows := loanGroupRows(t, e); len(rows) != 3 {
			t.Fatalf("live group rows = %d, want 3", len(rows))
		}
		checkLoanGroup(t, e, "remaining first payment", pays[0].ID, "2030-01-05", "500", 3)
		if rows := loanGroupRows(t, e); rows[0].Amount.Equal(dec("3100")) == false {
			t.Fatalf("remaining receipt = %s, want 3100", rows[0].Amount)
		}
		var paysLeft int64
		e.g.Model(&model.LoanPayment{}).Where("account_id = ?", e.loan.ID).Count(&paysLeft)
		if paysLeft != 1 {
			t.Fatalf("payments left = %d, want 1", paysLeft)
		}
	})

	t.Run("delete earlier payment", func(t *testing.T) {
		e, pays, _ := combinedLoanEnv(t)
		if err := e.loans.DeletePayment(ctx, e.uid, pays[0].ID); err != nil {
			t.Fatalf("delete earlier: %v", err)
		}
		if got := loanLedgerSum(t, e); !got.Equal(dec("500")) {
			t.Fatalf("group net after deleting earlier = %s, want 500", got)
		}
		checkLoanGroup(t, e, "remaining last payment", pays[1].ID, "2030-01-20", "500", 3)
		if rows := loanGroupRows(t, e); len(rows) != 3 {
			t.Fatalf("live group rows = %d, want 3", len(rows))
		}
	})
}

// Acceptance 7: editing one payment of a combined group moves its share out
// of the group and books the edited payment as its own group.
func TestLoanEntries_CombinedPaymentsUpdateKeepsLedgerInStep(t *testing.T) {
	ctx := context.Background()
	editDay := "2030-01-20"

	t.Run("edit last payment", func(t *testing.T) {
		e, pays, _ := combinedLoanEnv(t)
		if _, err := e.loans.UpdatePayment(ctx, e.uid, pays[1].ID, service.LoanPaymentInput{
			Date: &editDay, Total: dptr("3100"), Principal: dptr("400"), Interest: dptr("2100"), Escrow: dptr("600"),
		}); err != nil {
			t.Fatalf("edit last: %v", err)
		}
		if got := loanLedgerSum(t, e); !got.Equal(dec("900")) {
			t.Fatalf("group net after editing last = %s, want 900", got)
		}
		checkLoanGroup(t, e, "other combined payment", pays[0].ID, "2030-01-05", "500", 3)
		checkLoanGroup(t, e, "edited last payment", pays[1].ID, "2030-01-20", "400", 3)
	})

	t.Run("edit earlier payment", func(t *testing.T) {
		e, pays, _ := combinedLoanEnv(t)
		day := "2030-01-05"
		if _, err := e.loans.UpdatePayment(ctx, e.uid, pays[0].ID, service.LoanPaymentInput{
			Date: &day, Total: dptr("3100"), Principal: dptr("400"), Interest: dptr("2100"), Escrow: dptr("600"),
		}); err != nil {
			t.Fatalf("edit earlier: %v", err)
		}
		if got := loanLedgerSum(t, e); !got.Equal(dec("900")) {
			t.Fatalf("group net after editing earlier = %s, want 900", got)
		}
		checkLoanGroup(t, e, "other combined payment", pays[1].ID, "2030-01-20", "500", 3)
		checkLoanGroup(t, e, "edited earlier payment", pays[0].ID, "2030-01-05", "400", 3)
	})
}

// Acceptance 10 (ADR 0065): a reports-only household share counts the loan's
// principal paid and category totals, while making the share private removes
// them from the household book at once.
func TestLoanEntries_ReportsOnlyHouseholdShareCountsTotalsAndPrivateHidesThem(t *testing.T) {
	e := newLoanEnv(t)
	ctx := context.Background()
	partner := seedTestUser(t, e.g)
	rentCat := categorySlugID(t, e.g, "rent-mortgage")
	e.addOpening(t, e.loan, "2029-12-01", "-100000")
	e.addFlow(t, e.checking, "2030-01-15", "-3100", &rentCat)
	importLoanPayments(t, e, "share", "-99500.00",
		[]ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "500.00", "Principal payment", 1)},
		[]ingestion.LoanPayment{mortgagePayment("2030-01-15", "3100.00", "500.00", "2000.00", "600.00", "0", "0")},
	)
	homes := household.NewService(e.g, "household-secret")
	home, err := homes.Create(ctx, e.uid, "Home")
	if err != nil {
		t.Fatal(err)
	}
	invite, err := homes.CreateInvite(ctx, e.uid, model.RoleContributor)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := homes.AcceptInvite(ctx, partner, invite.Token); err != nil {
		t.Fatal(err)
	}
	if _, err := homes.SetShare(ctx, e.uid, e.loan.ID, home.ID, model.VisibilityReportsOnly); err != nil {
		t.Fatal(err)
	}
	book, err := homes.Book(ctx, partner)
	if err != nil {
		t.Fatal(err)
	}
	from, to := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2030, 2, 1, 0, 0, 0, 0, time.UTC)
	res, err := e.repoPrincipalPaid(t, book, from, to)
	if err != nil || !res.Present || !res.Amount.Equal(dec("500")) {
		t.Fatalf("reports-only partner principal paid = %+v err=%v, want 500", res, err)
	}
	dash := newLoanDash(t, e.g)
	rep, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth})
	if err != nil {
		t.Fatal(err)
	}
	if rep.PrincipalPaid == nil || *rep.PrincipalPaid != "500" {
		t.Fatalf("reports-only partner sees principal paid %v, want 500", rep.PrincipalPaid)
	}
	// The partner's net list adds up too: the loan rows stay unlisted and the
	// principal is named on its own.
	net, err := dash.ReportsTransactions(ctx, book, service.ReportDetailQuery{From: from, To: to, Direction: "net", GroupBy: service.ReportByCategory})
	if err != nil || net.AmountTotal != rep.Net || outflows(net.OtherOutflows) != "fixed_assets 500" {
		t.Fatalf("partner net detail = %+v err=%v, want %s with 500 principal", net, err, rep.Net)
	}
	sawBreakdown := false
	for _, g := range rep.Groups {
		sawBreakdown = sawBreakdown || g.Name == "Mortgage Interest" || g.Name == "Escrow"
	}
	if !sawBreakdown {
		t.Fatalf("reports-only partner sees category totals only, got %+v", rep.Groups)
	}
	if _, err := homes.SetShare(ctx, e.uid, e.loan.ID, home.ID, model.VisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	book, err = homes.Book(ctx, partner)
	if err != nil {
		t.Fatal(err)
	}
	if res, err = e.repoPrincipalPaid(t, book, from, to); err != nil || res.Present {
		t.Fatalf("private partner principal paid = %+v err=%v, want none", res, err)
	}
	rep, err = dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth})
	if err != nil {
		t.Fatal(err)
	}
	if rep.PrincipalPaid != nil || len(rep.Groups) != 0 {
		t.Fatalf("private partner sees loan data: principal %v groups %+v", rep.PrincipalPaid, rep.Groups)
	}
}

func (e *loanEnv) repoPrincipalPaid(t *testing.T, book repository.Book, from, to time.Time) (repository.PrincipalPaid, error) {
	t.Helper()
	return repository.NewDashboardRepository(e.g).PrincipalPaid(context.Background(), book, from, to, repository.LoanFilter{})
}

// Overlay 3: a bank payment on Nov 30 and the lender's payment on Dec 1 keep
// their own dates and still total correctly over the year.
func TestLoanEntries_CrossMonthDatesStayPut(t *testing.T) {
	e := newLoanEnv(t)
	rentCat := categorySlugID(t, e.g, "rent-mortgage")
	e.addOpening(t, e.loan, "2029-12-01", "-100000")
	e.addFlow(t, e.checking, "2029-11-30", "-3100", &rentCat)
	ext := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2029-12-01", "500.00", "Principal payment", 1)}, "-99500.00", "2029-12-31")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2029-12-01", "2029-12-31", "2029-12-31"
	ext.Loan = &ingestion.LoanDetails{EffectiveOn: dayptr("2030-01-01"), Rate: dptr("6"),
		Payments: []ingestion.LoanPayment{mortgagePayment("2029-12-01", "3100.00", "500.00", "2000.00", "600.00", "0", "0")}}
	if _, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes("cross-month"), ext, true); err != nil {
		t.Fatalf("import: %v", err)
	}
	if got := spendingBetween(t, e.g, e.uid, "2029-11-01", "2029-11-30"); !got.Equal(dec("3100")) {
		t.Fatalf("November spending = %s, want 3100 (bank payment only)", got)
	}
	if got := spendingBetween(t, e.g, e.uid, "2029-12-01", "2029-12-31"); !got.Equal(dec("-500")) {
		t.Fatalf("December spending = %s, want -500 (receipt against interest and escrow)", got)
	}
	if got := spendingBetween(t, e.g, e.uid, "2029-11-01", "2029-12-31"); !got.Equal(dec("2600")) {
		t.Fatalf("year spending = %s, want 2600", got)
	}
	var dates []string
	e.g.Table("transactions").Where("account_id = ? AND loan_payment_id IS NOT NULL AND deleted_at IS NULL", e.loan.ID).
		Order("loan_payment_part").Pluck("to_char(transaction_date, 'YYYY-MM-DD')", &dates)
	for _, d := range dates {
		if d != "2029-12-01" {
			t.Fatalf("loan group row dates = %v, want all 2029-12-01", dates)
		}
	}
}

// A negative statement row that adds interest to the loan balance files under
// Mortgage Interest; one that adds a fee files under the fee category.
func TestLoanEntries_NegativeDebtChargeRows(t *testing.T) {
	e := newLoanEnv(t)
	e.addOpening(t, e.loan, "2029-12-01", "-100000")
	rows := []ingestion.ParsedRow{
		ingestion.NewRow(1, "2030-01-15", "-125.00", "Interest added to principal", 1),
		ingestion.NewRow(2, "2030-01-20", "-40.00", "Late fee added to balance", 1),
	}
	importLoanPayments(t, e, "debt-charges", "-100165.00", rows, nil)
	if got := categorySpendOf(t, e.g, e.uid, "mortgage-interest", "2030-01-01", "2030-01-31"); !got.Equal(dec("125")) {
		t.Fatalf("capitalized interest = %s, want 125", got)
	}
	if got := categorySpendOf(t, e.g, e.uid, "fees-and-charges", "2030-01-01", "2030-01-31"); !got.Equal(dec("40")) {
		t.Fatalf("capitalized fee = %s, want 40", got)
	}
	if got := principalPosition(t, e.g, e); !got.Equal(dec("-100165")) {
		t.Fatalf("balance = %s, want -100165", got)
	}
}

// Acceptance 9: monthly mortgage payments show one bank recurring charge, not
// the loan account's internal interest, escrow or receipt rows.
func TestLoanEntries_RecurringAndMerchantsSkipInternalLoanRows(t *testing.T) {
	e := newLoanEnv(t)
	ctx := context.Background()
	rentCat := categorySlugID(t, e.g, "rent-mortgage")
	e.addOpening(t, e.loan, "2029-12-01", "-100000")
	for _, day := range []string{"2030-01-15", "2030-02-15", "2030-03-15"} {
		e.addFlow(t, e.checking, day, "-3100", &rentCat)
		d := day
		if _, err := e.loans.CreatePayment(ctx, e.uid, e.loan.ID, service.LoanPaymentInput{
			Date: &d, Total: dptr("3100"), Principal: dptr("500"), Interest: dptr("2000"), Escrow: dptr("600"),
		}); err != nil {
			t.Fatalf("payment %s: %v", day, err)
		}
	}
	dash := newLoanDash(t, e.g)
	dash.SetClock(func() time.Time { return time.Date(2030, 4, 1, 12, 0, 0, 0, time.UTC) })
	book := repository.PersonalBook(e.uid)
	items, err := dash.Recurring(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	seenMortgage := false
	for _, item := range items {
		switch item.Merchant {
		case "Loan payment received", "Mortgage interest", "Escrow payment":
			t.Fatalf("internal loan row in Recurring: %+v", items)
		case "Mortgage payment":
			seenMortgage = true
		}
	}
	if !seenMortgage {
		t.Fatalf("bank mortgage missing from Recurring: %+v", items)
	}
	from, to := time.Date(2030, 3, 1, 0, 0, 0, 0, time.UTC), time.Date(2030, 4, 1, 0, 0, 0, 0, time.UTC)
	merchants, err := dash.TopMerchants(ctx, book, from, to, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(merchants) != 1 || merchants[0].Merchant != "Mortgage payment" || merchants[0].Amount != "3100" {
		t.Fatalf("top merchants = %+v, want only the bank mortgage payment", merchants)
	}
}

// Undo of a loan statement keeps the payment's ledger group when another
// active import still uses the receipt row for the same principal (#1247).
func TestLoanEntries_UndoKeepsGroupReferencedByAnotherImport(t *testing.T) {
	e := newLoanEnv(t)
	ctx := context.Background()
	e.addOpening(t, e.loan, "2029-12-01", "-100000")
	ext := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "500.00", "Principal payment", 1)}, "-99500.00", "2030-01-31")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2030-01-01", "2030-01-31", "2030-01-31"
	ext.Loan = &ingestion.LoanDetails{EffectiveOn: dayptr("2030-02-01"), Rate: dptr("6"),
		Payments: []ingestion.LoanPayment{mortgagePayment("2030-01-15", "3100.00", "500.00", "2000.00", "600.00", "0", "0")}}
	first, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes("undo-source"), ext, true)
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	other := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "500.00", "Principal payment", 1)}, "-99500.00", "2030-01-31")
	other.Statement.PeriodStart, other.Statement.PeriodEnd, other.Statement.ClosingDate = "2030-01-01", "2030-01-31", "2030-01-31"
	second, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes("principal-only-other"), other, true)
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if _, err := e.svc.UndoImport(ctx, e.uid, *first.JobID); err != nil {
		t.Fatalf("undo first: %v", err)
	}
	var rows []model.Transaction
	e.g.Where("account_id = ? AND loan_payment_id IS NOT NULL AND deleted_at IS NULL", e.loan.ID).Find(&rows)
	net := decimal.Zero
	for _, row := range rows {
		net = net.Add(row.Amount)
	}
	if len(rows) != 3 || !net.Equal(dec("500")) {
		t.Fatalf("group rows after undo = %d net=%s, want 3 and 500", len(rows), net)
	}
	// The last statement that lists the payment takes the whole group with it.
	if _, err := e.svc.UndoImport(ctx, e.uid, *second.JobID); err != nil {
		t.Fatalf("undo second: %v", err)
	}
	checkLoanLedger(t, e, "after undoing both", 0, "0", "-100000")
}

// checkLoanLedger checks the listed payments, the net of every payment row and
// the loan balance together.
func checkLoanLedger(t *testing.T, e *loanEnv, stage string, payments int64, net, balance string) {
	t.Helper()
	var pays int64
	e.g.Model(&model.LoanPayment{}).Where("account_id = ?", e.loan.ID).Count(&pays)
	rows := loanGroupRows(t, e)
	if sum := loanLedgerSum(t, e); pays != payments || !sum.Equal(dec(net)) || (payments == 0 && len(rows) != 0) {
		t.Fatalf("%s: payments=%d rows=%d net=%s, want %d payments and net %s", stage, pays, len(rows), sum, payments, net)
	}
	if got := principalPosition(t, e.g, e); !got.Equal(dec(balance)) {
		t.Fatalf("%s: balance = %s, want %s", stage, got, balance)
	}
}

// Acceptance 7: a combined group whose principal another statement also lists
// stays whole, with every payment in it, until the last of them is undone.
func TestLoanEntries_UndoCombinedGroupFollowsItsLastStatement(t *testing.T) {
	ctx := context.Background()
	e, _, first := combinedLoanEnv(t)
	other := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-20", "1000.00", "Principal payment", 1)}, "-99000.00", "2030-01-31")
	other.Statement.PeriodStart, other.Statement.PeriodEnd, other.Statement.ClosingDate = "2030-01-01", "2030-01-31", "2030-01-31"
	second, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes("combined-principal-only"), other, true)
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	checkLoanLedger(t, e, "both imported", 2, "1000", "-99000")
	if _, err := e.svc.UndoImport(ctx, e.uid, *first.JobID); err != nil {
		t.Fatalf("undo first: %v", err)
	}
	checkLoanLedger(t, e, "after undoing the first", 2, "1000", "-99000")
	if _, err := e.svc.UndoImport(ctx, e.uid, *second.JobID); err != nil {
		t.Fatalf("undo second: %v", err)
	}
	checkLoanLedger(t, e, "after undoing both", 0, "0", "-100000")
}

// Acceptance 7: deleting one payment of a combined group is not an edit of the
// rows left, so undoing the statement still removes them.
func TestLoanEntries_UndoAfterDeletingACombinedPayment(t *testing.T) {
	ctx := context.Background()
	e, pays, saved := combinedLoanEnv(t)
	if err := e.loans.DeletePayment(ctx, e.uid, pays[1].ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := e.svc.UndoImport(ctx, e.uid, *saved.JobID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	checkLoanLedger(t, e, "after undo", 0, "0", "-100000")
}

// Acceptance 7: saving a combined payment without a split keeps its share of
// the period on the ledger, on its own day.
func TestLoanEntries_CombinedPaymentsEditWithoutSplitKeepsItsShare(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name                   string
		edited, other          int
		sameDay, day, otherDay string
	}{
		{"last payment", 1, 0, "2030-01-20", "2030-01-22", "2030-01-05"},
		{"earlier payment", 0, 1, "2030-01-05", "2030-01-07", "2030-01-20"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, pays, saved := combinedLoanEnv(t)
			id := pays[tc.edited].ID
			for _, day := range []string{tc.sameDay, tc.day} {
				if _, err := e.loans.UpdatePayment(ctx, e.uid, id, service.LoanPaymentInput{Date: &day, Total: dptr("3100")}); err != nil {
					t.Fatalf("save on %s: %v", day, err)
				}
				checkLoanLedger(t, e, "after saving "+day, 2, "1000", "-99000")
				rows := checkLoanGroup(t, e, "edited payment", id, day, "500", 3)
				for _, row := range rows {
					if row.CategoryID == nil {
						t.Fatalf("row without a category: %+v", row)
					}
				}
				checkLoanGroup(t, e, "other payment", pays[tc.other].ID, tc.otherDay, "500", 3)
			}
			// It is the owner's payment now: undo takes only the statement's.
			if _, err := e.svc.UndoImport(ctx, e.uid, *saved.JobID); err != nil {
				t.Fatalf("undo: %v", err)
			}
			checkLoanLedger(t, e, "after undo", 1, "500", "-99500")
			checkLoanGroup(t, e, "edited payment after undo", id, tc.day, "500", 3)
		})
	}
}

// Clearing the split of a payment the owner had split takes its rows away, the
// same as adding a payment without one.
func TestLoanEntries_ClearingTheSplitRemovesTheRows(t *testing.T) {
	ctx := context.Background()
	e := newLoanEnv(t)
	e.addOpening(t, e.loan, "2029-12-01", "-100000")
	day := "2030-01-15"
	created, err := e.loans.CreatePayment(ctx, e.uid, e.loan.ID, service.LoanPaymentInput{Date: &day, Total: dptr("2000"), Principal: dptr("500"), Interest: dptr("1500")})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := e.loans.UpdatePayment(ctx, e.uid, created.ID, service.LoanPaymentInput{Date: &day, Total: dptr("2000")}); err != nil {
		t.Fatalf("clear split: %v", err)
	}
	checkLoanLedger(t, e, "after clearing", 1, "0", "-100000")
}

// Shares that do not divide evenly are kept in cents and add up to the period.
func TestLoanEntries_CombinedSharesStayInCents(t *testing.T) {
	ctx := context.Background()
	e := newLoanEnv(t)
	e.addOpening(t, e.loan, "2029-12-01", "-100000")
	ext := loanStatementExtraction(t, nil, "-99000.00", "2030-01-31")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2030-01-01", "2030-01-31", "2030-01-31"
	ext.Loan = &ingestion.LoanDetails{
		EffectiveOn: dayptr("2030-02-01"), Rate: dptr("6"),
		Payments: []ingestion.LoanPayment{
			{Date: *dayptr("2030-01-05"), Total: dptr("2000.00")},
			{Date: *dayptr("2030-01-15"), Total: dptr("2000.00")},
			{Date: *dayptr("2030-01-25"), Total: dptr("2000.00")},
		},
		PaidInPeriod: &ingestion.LoanPeriod{Total: dptr("6000.00"), Principal: dptr("1000.00"), Interest: dptr("4000.00"), Escrow: dptr("1000.00"), Fees: dptr("0"), Unapplied: dptr("0")},
	}
	if _, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes("combined-cents"), ext, true); err != nil {
		t.Fatalf("import: %v", err)
	}
	var pays []model.LoanPayment
	if err := e.g.Where("account_id = ?", e.loan.ID).Order("payment_date, id").Find(&pays).Error; err != nil {
		t.Fatal(err)
	}
	day := "2030-01-05"
	if _, err := e.loans.UpdatePayment(ctx, e.uid, pays[0].ID, service.LoanPaymentInput{Date: &day, Total: dptr("2000")}); err != nil {
		t.Fatalf("edit: %v", err)
	}
	checkLoanLedger(t, e, "after edit", 3, "1000", "-99000")
	for _, row := range loanGroupRows(t, e) {
		if !row.Amount.Equal(row.Amount.Round(2)) {
			t.Fatalf("row is not in cents: %s", row.Amount)
		}
	}
	if err := e.loans.DeletePayment(ctx, e.uid, pays[0].ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	// The balance stays at what the statement printed.
	checkLoanLedger(t, e, "after delete", 2, "666.67", "-99000")
}

// Acceptance 7: a payment the owner entered that a statement later covers only
// in its period total is not booked again; the other payment gets the rest.
func TestLoanEntries_ManualPaymentInsideACombinedPeriod(t *testing.T) {
	ctx := context.Background()
	early, late := "2030-01-05", "2030-01-20"
	split := func(day string) service.LoanPaymentInput {
		return service.LoanPaymentInput{Date: &day, Total: dptr("3100"), Principal: dptr("400"), Interest: dptr("2100"), Escrow: dptr("600")}
	}
	// No reconciling entry either: the rows alone reach the printed balance.
	noAdjustment := func(t *testing.T, e *loanEnv) {
		t.Helper()
		var n int64
		e.g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ?", e.loan.ID, model.KindAdjustment).Count(&n)
		if n != 0 {
			t.Fatalf("adjustments = %d, want none", n)
		}
	}
	for _, tc := range []struct {
		name, manual, earlyNet, lateNet string
	}{
		{"earlier payment", early, "400", "600"},
		{"last payment", late, "600", "400"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newLoanEnv(t)
			e.addOpening(t, e.loan, "2029-12-01", "-100000")
			if _, err := e.loans.CreatePayment(ctx, e.uid, e.loan.ID, split(tc.manual)); err != nil {
				t.Fatalf("create: %v", err)
			}
			pays, saved := importCombinedLoan(t, e)
			checkLoanLedger(t, e, "after import", 2, "1000", "-99000")
			checkLoanGroup(t, e, "earlier", pays[0].ID, early, tc.earlyNet, 3)
			checkLoanGroup(t, e, "last", pays[1].ID, late, tc.lateNet, 3)
			noAdjustment(t, e)
			if _, err := e.svc.UndoImport(ctx, e.uid, *saved.JobID); err != nil {
				t.Fatalf("undo: %v", err)
			}
			checkLoanLedger(t, e, "after undo", 1, "400", "-99600")
		})
	}

	t.Run("edited without a split, undone and imported again", func(t *testing.T) {
		e, pays, saved := combinedLoanEnv(t)
		if _, err := e.loans.UpdatePayment(ctx, e.uid, pays[1].ID, service.LoanPaymentInput{Date: &late, Total: dptr("3100")}); err != nil {
			t.Fatalf("edit: %v", err)
		}
		if _, err := e.svc.UndoImport(ctx, e.uid, *saved.JobID); err != nil {
			t.Fatalf("undo: %v", err)
		}
		again, _ := importCombinedLoan(t, e)
		checkLoanLedger(t, e, "after import", 2, "1000", "-99000")
		checkLoanGroup(t, e, "earlier", again[0].ID, early, "500", 3)
		checkLoanGroup(t, e, "last", again[1].ID, late, "500", 3)
		noAdjustment(t, e)
	})
}
