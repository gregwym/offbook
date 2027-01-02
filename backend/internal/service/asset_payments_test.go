package service_test

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// faTxnService wires the transaction writer onto the same database as e.
func (e *faEnv) txnService() *service.TransactionService {
	return service.NewTransactionService(repository.NewTransactionRepository(e.g),
		repository.NewAccountRepository(e.g), repository.NewCategoryRepository(e.g)).
		WithStatementPositions(e.g, repository.NewAssetRepository(e.g))
}

func (e *faEnv) accountAsset(a *model.Account) int64 {
	switch {
	case a.PrimaryQuoteAssetID != 0:
		return a.PrimaryQuoteAssetID
	case a.Currency == "EUR":
		return e.eur
	default:
		return e.usd
	}
}

func (e *faEnv) post(tx *model.Transaction) *model.Transaction {
	e.t.Helper()
	desc := "asset payment"
	if tx.Description == nil {
		tx.Description = &desc
	}
	if tx.Source == "" {
		tx.Source = "manual"
	}
	if err := e.g.Create(tx).Error; err != nil {
		e.t.Fatalf("insert transaction: %v", err)
	}
	return tx
}

func (e *faEnv) cat(slug string) int64 {
	e.t.Helper()
	return categorySlugID(e.t, e.g, slug)
}

// record creates a flow row on a bank account, with its category if given.
func (e *faEnv) entry(acct *model.Account, day time.Time, amount string, category *int64, merchant string, tags ...string) *model.Transaction {
	e.t.Helper()
	t := &model.Transaction{UserID: e.uid, AccountID: acct.ID, AssetID: e.accountAsset(acct),
		Kind: model.KindFlow, Amount: fdec(amount), TransactionDate: day, CategoryID: category, Tags: model.Tags(tags)}
	if merchant != "" {
		t.MerchantName = &merchant
	}
	return e.post(t)
}

// statementLoanPayment posts the three ledger rows of one monthly payment:
// the receipt, interest and escrow. The net is the principal.
func (e *faEnv) statementLoanPayment(loan *model.Account, day time.Time, receipt, interest, escrow string) *model.LoanPayment {
	e.t.Helper()
	pay := &model.LoanPayment{UserID: e.uid, AccountID: loan.ID, PaymentDate: day, Source: "manual"}
	if err := e.g.Create(pay).Error; err != nil {
		e.t.Fatal(err)
	}
	rent, interestCat, escrowCat := e.cat("rent-mortgage"), e.cat("mortgage-interest"), e.cat("escrow")
	rows := []struct {
		cat    int64
		amount string
		part   string
	}{
		{rent, receipt, model.LoanPartReceipt},
		{interestCat, "-" + interest, model.LoanPartInterest},
		{escrowCat, "-" + escrow, model.LoanPartEscrow},
	}
	for _, r := range rows {
		cat, part := r.cat, r.part
		e.post(&model.Transaction{UserID: e.uid, AccountID: loan.ID, AssetID: e.accountAsset(loan),
			Kind: model.KindFlow, Amount: fdec(r.amount), TransactionDate: day,
			CategoryID: &cat, LoanPaymentID: &pay.ID, LoanPaymentPart: &part})
	}
	return pay
}

func summaryFor(t *testing.T, e *faEnv, from, to time.Time, filter service.ReportFilter) *service.ReportSummary {
	t.Helper()
	sum, err := e.dash.ReportsSummary(context.Background(), repository.PersonalBook(e.uid), service.ReportQuery{
		From: from, To: to, Every: service.EveryMonth, Filter: filter,
	})
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	return sum
}

func outflowRow(rows []service.OtherOutflow, key string) (service.OtherOutflow, bool) {
	for _, row := range rows {
		if row.Key == key {
			return row, true
		}
	}
	return service.OtherOutflow{}, false
}

func createInvalid(t *testing.T, svc *service.TransactionService, uid int64, in service.CreateTransactionInput) error {
	t.Helper()
	if _, err := svc.Create(context.Background(), uid, in); err == nil {
		t.Fatalf("create %+v succeeded, want error", in)
	} else {
		return err
	}
	return nil
}

// Acceptance 1-5 and 7 through the example: salary 60,000; a 3,350 mortgage
// payment (750 principal, 2,100 interest, 500 escrow) with the loan linked to
// Home; a 50,000 payment split Home 30,000, Car 15,000 and fees 5,000. Before
// the split the whole payment is Other fixed assets. Deleting Car moves its
// 15,000 to Other fixed assets without changing the total or Net.
func TestAssetPayments_SimulationSharesDetailsAndDelete(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	svc := e.txnService()
	now := e.today
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	end := start.AddDate(0, 1, 0)
	at := func(d int) time.Time { return start.AddDate(0, 0, d-1).Add(12 * time.Hour) }

	home := e.asset("Home", "USD", "500000", start)
	car := e.asset("Car", "USD", "30000", start)
	mortgage := e.loan("Mortgage", "USD", "-300000", start, false, ptr(home.ID))
	checking := e.checking("Checking", "USD", "100000", start)
	salaryCat, fixedCat, feesCat, rentCat := e.cat("income"), e.cat("fixed-assets"), e.cat("groceries"), e.cat("rent-mortgage")
	if _, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &salaryCat,
		Amount: fdec("60000"), TransactionDate: at(1), MerchantName: ptr("Employer")}); err != nil {
		t.Fatal(err)
	}
	// The bank payment and the loan ledger rows both exist; principal is only
	// the net of the ledger rows.
	e.entry(checking, at(10), "-3350", &rentCat, "Home Lender")
	e.statementLoanPayment(mortgage, at(10), "3350", "2100", "500")

	pay, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &fixedCat,
		Amount: fdec("-50000"), TransactionDate: at(15), MerchantName: ptr("Builder")})
	if err != nil {
		t.Fatal(err)
	}
	if pay.FixedAssetAccountID != nil {
		t.Fatalf("default payment asset = %v, want Not added here", *pay.FixedAssetAccountID)
	}
	beforeSplit := e.detail(checking.ID).Balance

	// Before splitting: the whole direct payment is Other fixed assets.
	pre := summaryFor(t, e, start, end, service.ReportFilter{})
	if pre.Income != "60000" || pre.Spending != "2600" || pre.Net != "6650" {
		t.Fatalf("before split income/spending/net = %s/%s/%s", pre.Income, pre.Spending, pre.Net)
	}
	fixed, ok := outflowRow(pre.OtherOutflows, service.OutflowFixedAssets)
	if !ok || fixed.Amount != "50750" || !sameJSON(shareNames(fixed), []string{"Other fixed assets=50000", "Home=750"}) {
		t.Fatalf("before split fixed assets = %+v", fixed)
	}
	if pre.PrincipalPaid == nil || *pre.PrincipalPaid != "750" {
		t.Fatalf("principal paid before split = %v", pre.PrincipalPaid)
	}

	// Split Home 30,000, Car 15,000, fees 5,000.
	lines := []service.SplitInput{
		{CategoryID: &fixedCat, Amount: fdec("-30000"), FixedAssetAccountID: ptr(home.ID)},
		{CategoryID: &fixedCat, Amount: fdec("-15000"), FixedAssetAccountID: ptr(car.ID)},
		{CategoryID: &feesCat, Amount: fdec("-5000"), Note: ptr("Fees")},
	}
	if _, err := svc.ReplaceSplits(ctx, e.uid, pay.ID, lines); err != nil {
		t.Fatalf("split: %v", err)
	}
	if after := e.detail(checking.ID).Balance; !after.Equal(beforeSplit) {
		t.Errorf("checking balance after split = %s, want unchanged %s", after, beforeSplit)
	}
	stored, err := svc.Get(ctx, e.uid, pay.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Splits) != 3 {
		t.Fatalf("saved splits = %+v", stored.Splits)
	}
	if stored.Splits[0].FixedAssetAccountID == nil || *stored.Splits[0].FixedAssetAccountID != home.ID ||
		stored.Splits[1].FixedAssetAccountID == nil || *stored.Splits[1].FixedAssetAccountID != car.ID ||
		stored.Splits[2].FixedAssetAccountID != nil {
		t.Errorf("saved split assets = %+v", stored.Splits)
	}

	sum := summaryFor(t, e, start, end, service.ReportFilter{})
	if sum.Income != "60000" || sum.Spending != "7600" || sum.Net != "6650" || !sum.Complete {
		t.Fatalf("summary income/spending/net/complete = %s/%s/%s/%v", sum.Income, sum.Spending, sum.Net, sum.Complete)
	}
	if sum.PrincipalPaid == nil || *sum.PrincipalPaid != "750" || sum.PrincipalPaidComplete == nil || !*sum.PrincipalPaidComplete {
		t.Errorf("principal paid = %v/%v, want 750/true (loan principal only)", sum.PrincipalPaid, sum.PrincipalPaidComplete)
	}
	fixed, ok = outflowRow(sum.OtherOutflows, service.OutflowFixedAssets)
	if !ok || fixed.Amount != "45750" || !fixed.Complete {
		t.Fatalf("fixed assets = %+v", fixed)
	}
	if !sameJSON(shareNames(fixed), []string{"Home=30750", "Car=15000"}) {
		t.Errorf("shares = %v, want Home=30750, Car=15000", shareNames(fixed))
	}
	if _, ok := outflowRow(sum.OtherOutflows, service.OutflowDebt); ok {
		t.Errorf("secured mortgage showed debt repayment: %+v", sum.OtherOutflows)
	}
	if len(sum.Trend) != 1 || sum.Trend[0].Net != "6650" {
		t.Fatalf("trend = %+v", sum.Trend)
	}
	trendFixed, ok := outflowRow(sum.Trend[0].OtherOutflows, service.OutflowFixedAssets)
	if !ok || trendFixed.Amount != "45750" || !sameJSON(shareNames(trendFixed), []string{"Home=30750", "Car=15000"}) {
		t.Errorf("trend fixed assets = %+v", trendFixed)
	}

	// Insights CashFlow uses the same daily outflows.
	steps, err := e.dash.CashFlow(ctx, repository.PersonalBook(e.uid), service.Span{From: start, To: end, Every: service.EveryMonth})
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].Inflow != "60000" || steps[0].Outflow != "7600" || steps[0].Net != "6650" {
		t.Fatalf("cash flow steps = %+v", steps)
	}
	cfFixed, ok := outflowRow(steps[0].OtherOutflows, service.OutflowFixedAssets)
	if !ok || cfFixed.Amount != "45750" || !sameJSON(shareNames(cfFixed), []string{"Home=30750", "Car=15000"}) {
		t.Errorf("cash flow fixed assets = %+v", cfFixed)
	}

	// Acceptance 5: parent and share details include loan rows and the direct
	// payment, and add up to the chart.
	detail := func(key string) *service.ReportDetails {
		t.Helper()
		d, err := e.dash.ReportsTransactions(ctx, repository.PersonalBook(e.uid), service.ReportDetailQuery{
			From: start, To: end, Direction: service.ReportPrincipal, GroupKey: key, Limit: 50,
		})
		if err != nil {
			t.Fatalf("detail %s: %v", key, err)
		}
		return d
	}
	parent := detail(service.OutflowFixedAssets)
	if parent.AmountTotal != "45750" || parent.Total != 4 {
		t.Fatalf("parent detail total/amount = %d/%s, want 4/45750", parent.Total, parent.AmountTotal)
	}
	rowsSum, sawLoan, sawDirect := decimal.Zero, false, false
	for _, row := range parent.Data {
		rowsSum = rowsSum.Add(fdec(row.Amount))
		if row.AccountName == "Mortgage" {
			sawLoan = true
		}
		if row.AccountName == "Checking" && row.Amount == "45000" {
			sawDirect = true
		}
	}
	if !rowsSum.Equal(fdec("45750")) || !sawLoan || !sawDirect {
		t.Errorf("parent rows sum=%s loan=%v direct=%v rows=%+v", rowsSum, sawLoan, sawDirect, parent.Data)
	}
	homeDetail := detail(service.OutflowSharePrefix + itoa64(home.ID))
	if homeDetail.Total != 4 || homeDetail.AmountTotal != "30750" {
		t.Errorf("Home detail = total %d amount %s", homeDetail.Total, homeDetail.AmountTotal)
	}
	carDetail := detail(service.OutflowSharePrefix + itoa64(car.ID))
	if carDetail.Total != 1 || carDetail.AmountTotal != "15000" || len(carDetail.Data) != 1 || carDetail.Data[0].Amount != "15000" {
		t.Errorf("Car detail = %+v", carDetail)
	}
	if _, err := e.dash.ReportsTransactions(ctx, repository.PersonalBook(e.uid), service.ReportDetailQuery{
		From: start, To: end, Direction: service.ReportPrincipal, GroupKey: "fixed_assets:bogus",
	}); err == nil {
		t.Error("bogus principal group key accepted")
	} else {
		var input *service.InputError
		if !errors.As(err, &input) {
			t.Errorf("bogus group key error = %v, want input error", err)
		}
	}
	// Net detail subtracts the same other outflows.
	netDetail, err := e.dash.ReportsTransactions(ctx, repository.PersonalBook(e.uid), service.ReportDetailQuery{
		From: start, To: end, Direction: service.ReportNet, Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if netDetail.AmountTotal != "6650" || len(netDetail.OtherOutflows) == 0 {
		t.Errorf("net detail = amount %s other %+v", netDetail.AmountTotal, netDetail.OtherOutflows)
	}

	// Deleting Car moves its 15,000 to Other fixed assets; total and Net stay.
	if err := e.accounts.SoftDelete(ctx, e.uid, car.ID); err != nil {
		t.Fatalf("delete Car: %v", err)
	}
	stored, _ = svc.Get(ctx, e.uid, pay.ID)
	for _, s := range stored.Splits {
		if s.FixedAssetAccountID != nil && *s.FixedAssetAccountID == car.ID {
			t.Errorf("split still points at deleted Car: %+v", s)
		}
	}
	after := summaryFor(t, e, start, end, service.ReportFilter{})
	if after.Net != "6650" || after.Spending != "7600" {
		t.Errorf("after delete net/spending = %s/%s", after.Net, after.Spending)
	}
	fixed, _ = outflowRow(after.OtherOutflows, service.OutflowFixedAssets)
	if fixed.Amount != "45750" || !sameJSON(shareNames(fixed), []string{"Home=30750", "Other fixed assets=15000"}) {
		t.Errorf("after delete shares = %v amount %s", shareNames(fixed), fixed.Amount)
	}
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }

// Acceptance 2: a payment picks the asset later, so a past month's share
// moves while Fixed assets and Net stay. An old page saving notes or the same
// category keeps the link; changing the category clears it.
func TestAssetPayments_AttributionFollowsLinkAndOldPageSave(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	svc := e.txnService()
	now := e.today
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	end := start.AddDate(0, 1, 0)
	day := start.AddDate(0, 0, 4).Add(12 * time.Hour)
	checking := e.checking("Checking", "USD", "10000", start)
	fixedCat, feesCat := e.cat("fixed-assets"), e.cat("groceries")

	pay, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &fixedCat,
		Amount: fdec("-5000"), TransactionDate: day, Notes: ptr("deposit")})
	if err != nil {
		t.Fatal(err)
	}
	fixed := func() service.OtherOutflow {
		t.Helper()
		sum := summaryFor(t, e, start, end, service.ReportFilter{})
		row, ok := outflowRow(sum.OtherOutflows, service.OutflowFixedAssets)
		if !ok {
			t.Fatalf("no fixed assets in %+v", sum.OtherOutflows)
		}
		return row
	}
	row := fixed()
	if row.Amount != "5000" || !sameJSON(shareNames(row), []string{"Other fixed assets=5000"}) {
		t.Fatalf("before asset added = %v amount %s", shareNames(row), row.Amount)
	}
	home := e.asset("Home", "USD", "400000", e.today)
	updated, err := svc.Update(ctx, e.uid, pay.ID, service.UpdateTransactionInput{FixedAssetAccountID: ptr(home.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if updated.FixedAssetAccountID == nil || *updated.FixedAssetAccountID != home.ID {
		t.Fatalf("updated link = %v", updated.FixedAssetAccountID)
	}
	row = fixed()
	if row.Amount != "5000" || !sameJSON(shareNames(row), []string{"Home=5000"}) {
		t.Errorf("after asset added = %v amount %s", shareNames(row), row.Amount)
	}
	if sum := summaryFor(t, e, start, end, service.ReportFilter{}); sum.Net != "-5000" {
		t.Errorf("net after attribution = %s, want -5000", sum.Net)
	}

	// Old page saves notes without the asset field: link kept.
	if _, err := svc.Update(ctx, e.uid, pay.ID, service.UpdateTransactionInput{Notes: ptr("new note")}); err != nil {
		t.Fatal(err)
	}
	stored, _ := svc.Get(ctx, e.uid, pay.ID)
	if stored.FixedAssetAccountID == nil || *stored.FixedAssetAccountID != home.ID {
		t.Errorf("old page notes save link = %v, want %d", stored.FixedAssetAccountID, home.ID)
	}
	// Old page sends the same category without the asset field: link kept.
	if _, err := svc.Update(ctx, e.uid, pay.ID, service.UpdateTransactionInput{CategoryID: &fixedCat}); err != nil {
		t.Fatal(err)
	}
	stored, _ = svc.Get(ctx, e.uid, pay.ID)
	if stored.FixedAssetAccountID == nil || *stored.FixedAssetAccountID != home.ID {
		t.Errorf("old page same-category save link = %v, want %d", stored.FixedAssetAccountID, home.ID)
	}
	// Explicit null clears.
	if _, err := svc.Update(ctx, e.uid, pay.ID, service.UpdateTransactionInput{ClearFixedAssetAccountID: true}); err != nil {
		t.Fatal(err)
	}
	stored, _ = svc.Get(ctx, e.uid, pay.ID)
	if stored.FixedAssetAccountID != nil {
		t.Errorf("explicit clear left link %v", stored.FixedAssetAccountID)
	}
	if _, err := svc.Update(ctx, e.uid, pay.ID, service.UpdateTransactionInput{FixedAssetAccountID: ptr(home.ID)}); err != nil {
		t.Fatal(err)
	}
	// Category moved away clears the link.
	if _, err := svc.Update(ctx, e.uid, pay.ID, service.UpdateTransactionInput{CategoryID: &feesCat}); err != nil {
		t.Fatal(err)
	}
	stored, _ = svc.Get(ctx, e.uid, pay.ID)
	if stored.FixedAssetAccountID != nil {
		t.Errorf("category change left link %v", stored.FixedAssetAccountID)
	}
	sum := summaryFor(t, e, start, end, service.ReportFilter{})
	if sum.Spending != "5000" || sum.Net != "-5000" || len(sum.OtherOutflows) != 0 {
		t.Errorf("after moving category: spending=%s net=%s other=%+v", sum.Spending, sum.Net, sum.OtherOutflows)
	}
	// Back to Fixed assets with no asset: Other fixed assets.
	if _, err := svc.Update(ctx, e.uid, pay.ID, service.UpdateTransactionInput{CategoryID: &fixedCat}); err != nil {
		t.Fatal(err)
	}
	row = fixed()
	if !sameJSON(shareNames(row), []string{"Other fixed assets=5000"}) {
		t.Errorf("back in category = %v", shareNames(row))
	}
}

// Stale split saves keep a saved asset link by matching category and amount,
// explicit null clears, and a line moved to another category loses it.
func TestAssetPayments_StaleSplitsKeepLinks(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	svc := e.txnService()
	start := time.Date(e.today.Year(), e.today.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	day := start.AddDate(0, 0, 4).Add(12 * time.Hour)
	checking := e.checking("Checking", "USD", "10000", start)
	fixedCat, feesCat := e.cat("fixed-assets"), e.cat("groceries")
	home := e.asset("Home", "USD", "100000", start)
	car := e.asset("Car", "USD", "20000", start)

	pay, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &fixedCat,
		Amount: fdec("-10000"), TransactionDate: day})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReplaceSplits(ctx, e.uid, pay.ID, []service.SplitInput{
		{CategoryID: &fixedCat, Amount: fdec("-6000"), FixedAssetAccountID: ptr(home.ID)},
		{CategoryID: &fixedCat, Amount: fdec("-4000"), FixedAssetAccountID: ptr(car.ID)},
	}); err != nil {
		t.Fatal(err)
	}
	// Old page: no asset fields, only notes.
	got, err := svc.ReplaceSplits(ctx, e.uid, pay.ID, []service.SplitInput{
		{CategoryID: &fixedCat, Amount: fdec("-6000"), Note: ptr("home")},
		{CategoryID: &fixedCat, Amount: fdec("-4000"), Note: ptr("car")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Splits[0].FixedAssetAccountID == nil || *got.Splits[0].FixedAssetAccountID != home.ID ||
		got.Splits[1].FixedAssetAccountID == nil || *got.Splits[1].FixedAssetAccountID != car.ID {
		t.Fatalf("stale save lost links: %+v", got.Splits)
	}
	// First line moved to another category without an asset field: it loses
	// the link, the second keeps Car.
	got, err = svc.ReplaceSplits(ctx, e.uid, pay.ID, []service.SplitInput{
		{CategoryID: &feesCat, Amount: fdec("-6000")},
		{CategoryID: &fixedCat, Amount: fdec("-4000")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Splits[0].FixedAssetAccountID != nil || got.Splits[1].FixedAssetAccountID == nil || *got.Splits[1].FixedAssetAccountID != car.ID {
		t.Fatalf("category moved split links = %+v", got.Splits)
	}
	// Explicit null clears the second line.
	got, err = svc.ReplaceSplits(ctx, e.uid, pay.ID, []service.SplitInput{
		{CategoryID: &feesCat, Amount: fdec("-6000")},
		{CategoryID: &fixedCat, Amount: fdec("-4000"), ClearFixedAssetAccountID: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Splits[1].FixedAssetAccountID != nil {
		t.Errorf("explicit split null left %v", got.Splits[1].FixedAssetAccountID)
	}
	// Explicit value sets it again; a line not in Fixed assets ignores one.
	got, err = svc.ReplaceSplits(ctx, e.uid, pay.ID, []service.SplitInput{
		{CategoryID: &feesCat, Amount: fdec("-6000"), FixedAssetAccountID: ptr(home.ID)},
		{CategoryID: &fixedCat, Amount: fdec("-4000"), FixedAssetAccountID: ptr(home.ID)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Splits[0].FixedAssetAccountID != nil || got.Splits[1].FixedAssetAccountID == nil || *got.Splits[1].FixedAssetAccountID != home.ID {
		t.Errorf("explicit split values = %+v", got.Splits)
	}
	// A hidden fixed asset is still one of the owner's assets.
	hidden := &model.Account{UserID: e.uid, Name: "Hidden home", AccountType: "fixed_asset",
		PrimaryQuoteAssetID: e.usd, IsActive: false}
	if err := e.g.Create(hidden).Error; err != nil {
		t.Fatal(err)
	}
	got, err = svc.ReplaceSplits(ctx, e.uid, pay.ID, []service.SplitInput{
		{CategoryID: &feesCat, Amount: fdec("-6000")},
		{CategoryID: &fixedCat, Amount: fdec("-4000"), FixedAssetAccountID: ptr(hidden.ID)},
	})
	if err != nil {
		t.Fatalf("hidden asset split: %v", err)
	}
	if got.Splits[1].FixedAssetAccountID == nil || *got.Splits[1].FixedAssetAccountID != hidden.ID {
		t.Errorf("hidden split asset = %+v", got.Splits[1].FixedAssetAccountID)
	}
	// A non-fixed-asset or someone else's account is refused.
	other := seedTestUser(t, e.g)
	their := &model.Account{UserID: other, Name: "Theirs", AccountType: "fixed_asset", PrimaryQuoteAssetID: e.usd, IsActive: true}
	if err := e.g.Create(their).Error; err != nil {
		t.Fatal(err)
	}
	for _, bad := range []int64{checking.ID, their.ID} {
		_, err := svc.ReplaceSplits(ctx, e.uid, pay.ID, []service.SplitInput{
			{CategoryID: &feesCat, Amount: fdec("-6000")},
			{CategoryID: &fixedCat, Amount: fdec("-4000"), FixedAssetAccountID: ptr(bad)},
		})
		if err == nil || !errors.Is(err, service.ErrInvalidSplits) || !errors.Is(err, service.ErrInvalidFixedAssetLink) {
			t.Errorf("bad split asset %d error = %v", bad, err)
		}
	}
}

// Validation on create/update uses the same asset rule as loans.
func TestAssetPayments_TransactionAssetValidation(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	svc := e.txnService()
	start := e.today.AddDate(0, 0, -5)
	checking := e.checking("Checking", "USD", "1000", start)
	fixedCat, feesCat := e.cat("fixed-assets"), e.cat("groceries")
	home := e.asset("Home", "USD", "100000", start)
	other := seedTestUser(t, e.g)
	their := &model.Account{UserID: other, Name: "Theirs", AccountType: "fixed_asset", PrimaryQuoteAssetID: e.usd, IsActive: true}
	if err := e.g.Create(their).Error; err != nil {
		t.Fatal(err)
	}
	_ = ctx
	base := func() service.CreateTransactionInput {
		return service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &fixedCat,
			Amount: fdec("-1000"), TransactionDate: start.Add(12 * time.Hour)}
	}
	for _, bad := range []int64{checking.ID, their.ID} {
		in := base()
		in.FixedAssetAccountID = ptr(bad)
		if err := createInvalid(t, svc, e.uid, in); !errors.Is(err, service.ErrInvalidFixedAssetLink) {
			t.Errorf("bad asset %d error = %v", bad, err)
		}
	}
	in := base()
	in.CategoryID = &feesCat
	in.FixedAssetAccountID = ptr(home.ID)
	tx, err := svc.Create(ctx, e.uid, in)
	if err != nil {
		t.Fatalf("non-fixed category with valid asset: %v", err)
	}
	if tx.FixedAssetAccountID != nil {
		t.Errorf("non-fixed category saved asset %v", *tx.FixedAssetAccountID)
	}
	if _, err := svc.Update(ctx, e.uid, tx.ID, service.UpdateTransactionInput{FixedAssetAccountID: ptr(checking.ID)}); !errors.Is(err, service.ErrInvalidFixedAssetLink) {
		t.Errorf("update bad asset error = %v", err)
	}
}

// Acceptance 6: a positive flow in Fixed assets (sale, returned deposit) is a
// negative outflow, not income, and nets against purchases.
func TestAssetPayments_PositiveFlowReversesSign(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	svc := e.txnService()
	now := e.today
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	end := start.AddDate(0, 1, 0)
	checking := e.checking("Checking", "USD", "1000", start)
	fixedCat := e.cat("fixed-assets")
	home := e.asset("Home", "USD", "100000", start)

	sale, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &fixedCat,
		Amount: fdec("10000"), TransactionDate: start.AddDate(0, 0, 4).Add(12 * time.Hour),
		MerchantName: ptr("Buyer")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(ctx, e.uid, sale.ID, service.UpdateTransactionInput{FixedAssetAccountID: ptr(home.ID)}); err != nil {
		t.Fatal(err)
	}
	sum := summaryFor(t, e, start, end, service.ReportFilter{})
	if sum.Income != "0" || sum.Spending != "0" || sum.Net != "10000" {
		t.Fatalf("sale summary income/spending/net = %s/%s/%s, want 0/0/10000", sum.Income, sum.Spending, sum.Net)
	}
	fixed, ok := outflowRow(sum.OtherOutflows, service.OutflowFixedAssets)
	if !ok || fixed.Amount != "-10000" || !sameJSON(shareNames(fixed), []string{"Home=-10000"}) {
		t.Fatalf("sale fixed assets = %+v", fixed)
	}
	steps, err := e.dash.CashFlow(ctx, repository.PersonalBook(e.uid), service.Span{From: start, To: end, Every: service.EveryMonth})
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].Net != "10000" {
		t.Errorf("sale cash flow = %+v", steps)
	}
	if cf, _ := outflowRow(steps[0].OtherOutflows, service.OutflowFixedAssets); cf.Amount != "-10000" {
		t.Errorf("sale cash flow fixed assets = %+v", cf)
	}
	d, err := e.dash.ReportsTransactions(ctx, repository.PersonalBook(e.uid), service.ReportDetailQuery{
		From: start, To: end, Direction: service.ReportPrincipal, GroupKey: service.OutflowFixedAssets,
	})
	if err != nil {
		t.Fatal(err)
	}
	if d.AmountTotal != "-10000" || d.Total != 1 || !d.Data[0].Refund || d.Data[0].Amount != "-10000" {
		t.Errorf("sale detail = %+v", d)
	}

	// A purchase later that month nets against the sale, still not income.
	purchase, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &fixedCat,
		Amount: fdec("-3000"), TransactionDate: start.AddDate(0, 0, 8).Add(12 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(ctx, e.uid, purchase.ID, service.UpdateTransactionInput{FixedAssetAccountID: ptr(home.ID)}); err != nil {
		t.Fatal(err)
	}
	sum = summaryFor(t, e, start, end, service.ReportFilter{})
	fixed, _ = outflowRow(sum.OtherOutflows, service.OutflowFixedAssets)
	if sum.Income != "0" || sum.Net != "7000" || fixed.Amount != "-7000" {
		t.Errorf("sale plus purchase income=%s net=%s fixed=%+v", sum.Income, sum.Net, fixed)
	}
	if sum.PrincipalPaid != nil {
		t.Errorf("direct payments showed principal paid %v", *sum.PrincipalPaid)
	}
}

// Filters: category, merchant and tag hide both branches as they did for
// principal; account filters put a direct payment on its payment account and
// loan principal on the loan account.
func TestAssetPayments_FiltersAndAccountScope(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	svc := e.txnService()
	now := e.today
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	end := start.AddDate(0, 1, 0)
	at := func(d int) time.Time { return start.AddDate(0, 0, d-1).Add(12 * time.Hour) }
	checkA := e.checking("Checking A", "USD", "100000", start)
	checkB := e.checking("Checking B", "USD", "100000", start)
	home := e.asset("Home", "USD", "500000", start)
	loan := e.loan("Mortgage", "USD", "-300000", start, false, ptr(home.ID))
	fixedCat, salaryCat, transferCat := e.cat("fixed-assets"), e.cat("income"), e.cat("transfer")

	post := func(acct *model.Account, day time.Time, amount string, category int64, asset *int64, merchant string, tags ...string) *model.Transaction {
		t.Helper()
		in := service.CreateTransactionInput{AccountID: acct.ID, CategoryID: &category, Amount: fdec(amount),
			TransactionDate: day, MerchantName: &merchant, FixedAssetAccountID: asset}
		tx, err := svc.Create(ctx, e.uid, in)
		if err != nil {
			t.Fatal(err)
		}
		if len(tags) > 0 {
			if tx, err = svc.Update(ctx, e.uid, tx.ID, service.UpdateTransactionInput{Tags: &tags}); err != nil {
				t.Fatal(err)
			}
		}
		return tx
	}
	post(checkA, at(1), "10000", salaryCat, nil, "Employer")
	post(checkA, at(5), "-5000", fixedCat, ptr(home.ID), "Dealer", "car")
	post(checkB, at(6), "-2000", fixedCat, nil, "Other Shop", "misc")
	// Loan ledger rows (secured): receipt plus interest leaves 750 principal.
	transfer := transferCat
	e.entry(checkA, at(7), "-1000", &transfer, "Bank")
	pay := &model.LoanPayment{UserID: e.uid, AccountID: loan.ID, PaymentDate: at(7), Source: "manual"}
	if err := e.g.Create(pay).Error; err != nil {
		t.Fatal(err)
	}
	interestCat := e.cat("mortgage-interest")
	for _, r := range []struct {
		cat    int64
		amount string
		part   string
	}{{transferCat, "1000", model.LoanPartReceipt}, {interestCat, "-250", model.LoanPartInterest}} {
		cat, part := r.cat, r.part
		e.post(&model.Transaction{UserID: e.uid, AccountID: loan.ID, AssetID: e.accountAsset(loan),
			Kind: model.KindFlow, Amount: fdec(r.amount), TransactionDate: at(7),
			CategoryID: &cat, LoanPaymentID: &pay.ID, LoanPaymentPart: &part})
	}
	all := summaryFor(t, e, start, end, service.ReportFilter{})
	fixed, _ := outflowRow(all.OtherOutflows, service.OutflowFixedAssets)
	if all.Net != "2000" || fixed.Amount != "7750" ||
		!sameJSON(shareNames(fixed), []string{"Home=5750", "Other fixed assets=2000"}) {
		t.Fatalf("unfiltered net=%s fixed=%+v", all.Net, fixed)
	}
	if all.PrincipalPaid == nil || *all.PrincipalPaid != "750" {
		t.Errorf("unfiltered principal paid = %v", all.PrincipalPaid)
	}
	for _, f := range []service.ReportFilter{
		{CategoryIDs: []int64{e.cat("groceries")}},
		{Merchants: []string{"Dealer"}},
		{Tags: []string{"car"}},
		{AccountIDs: []int64{checkA.ID}, Tags: []string{"car"}},
	} {
		sum := summaryFor(t, e, start, end, f)
		if len(sum.OtherOutflows) != 0 || sum.PrincipalPaid != nil {
			t.Errorf("filter %+v showed outflows %+v principal %v", f, sum.OtherOutflows, sum.PrincipalPaid)
		}
		wantNet := fdec(sum.Income).Sub(fdec(sum.Spending)).String()
		if sum.Net != wantNet {
			t.Errorf("filter %+v net = %s, want income minus spending %s", f, sum.Net, wantNet)
		}
	}
	for _, tc := range []struct {
		accounts  []int64
		amount    string
		shares    []string
		principal *string
	}{
		{[]int64{checkA.ID}, "5000", []string{"Home=5000"}, nil},
		{[]int64{checkB.ID}, "2000", []string{"Other fixed assets=2000"}, nil},
		{[]int64{loan.ID}, "750", []string{"Home=750"}, ptr("750")},
		{[]int64{checkA.ID, loan.ID}, "5750", []string{"Home=5750"}, ptr("750")},
	} {
		sum := summaryFor(t, e, start, end, service.ReportFilter{AccountIDs: tc.accounts})
		row, ok := outflowRow(sum.OtherOutflows, service.OutflowFixedAssets)
		if !ok || row.Amount != tc.amount || !sameJSON(shareNames(row), tc.shares) {
			t.Errorf("accounts %v fixed = %+v (%v), want %s %v", tc.accounts, row, ok, tc.amount, tc.shares)
		}
		if tc.principal == nil && sum.PrincipalPaid != nil || tc.principal != nil && (sum.PrincipalPaid == nil || *sum.PrincipalPaid != *tc.principal) {
			t.Errorf("accounts %v principal = %v, want %v", tc.accounts, sum.PrincipalPaid, tc.principal)
		}
		d, err := e.dash.ReportsTransactions(ctx, repository.PersonalBook(e.uid), service.ReportDetailQuery{
			From: start, To: end, Direction: service.ReportPrincipal, GroupKey: service.OutflowFixedAssets,
			Filter: service.ReportFilter{AccountIDs: tc.accounts},
		})
		if err != nil {
			t.Fatal(err)
		}
		if d.AmountTotal != tc.amount {
			t.Errorf("accounts %v detail amount = %s, want %s", tc.accounts, d.AmountTotal, tc.amount)
		}
	}
}

// Different currencies convert at the payment day's rate; a missing rate
// marks the branch incomplete instead of silently counting it as a complete 0.
func TestAssetPayments_CurrencyAndMissingRate(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	svc := e.txnService()
	now := e.today
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	end := start.AddDate(0, 1, 0)
	at := func(d int) time.Time { return start.AddDate(0, 0, d-1).Add(12 * time.Hour) }
	eurChecking := e.create("Euro Checking", "checking", "EUR", "10000", &start, nil)
	gbpChecking := e.create("Pound Checking", "checking", "GBP", "10000", &start, nil)
	home := e.asset("Home", "USD", "500000", start)
	fixedCat := e.cat("fixed-assets")

	post := func(acct *model.Account, day time.Time, asset int64, amount string) {
		t.Helper()
		if _, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: acct.ID, CategoryID: &fixedCat,
			Amount: fdec(amount), TransactionDate: day, FixedAssetAccountID: &asset}); err != nil {
			t.Fatal(err)
		}
	}
	post(eurChecking, at(5), home.ID, "-1000")
	sum := summaryFor(t, e, start, end, service.ReportFilter{})
	fixed, ok := outflowRow(sum.OtherOutflows, service.OutflowFixedAssets)
	if !ok || fixed.Complete || sum.Complete || len(fixed.Shares) != 1 || fixed.Shares[0].Complete {
		t.Fatalf("missing rate summary = complete %v fixed %+v", sum.Complete, fixed)
	}
	if fixed.Amount != "0" || fixed.Shares[0].Amount != "0" {
		t.Errorf("unpriced row counted a value: %+v", fixed)
	}
	// Price on the payment day: 1000 EUR at 1.2 = 1200 USD.
	price := &model.Price{AssetID: e.eur, QuoteAssetID: e.usd, AsOf: at(5).Truncate(24 * time.Hour), Price: fdec("1.2"), Source: "fa-test"}
	if err := e.g.Create(price).Error; err != nil {
		t.Fatal(err)
	}
	sum = summaryFor(t, e, start, end, service.ReportFilter{})
	fixed, _ = outflowRow(sum.OtherOutflows, service.OutflowFixedAssets)
	if fixed.Amount != "1200" || !fixed.Complete || !sum.Complete || sum.Net != "-1200" {
		t.Fatalf("priced rate fixed = %+v complete %v net %s", fixed, sum.Complete, sum.Net)
	}
	// A second payment on a day with a different rate converts at that day's.
	post(eurChecking, at(10), home.ID, "-1000")
	if err := e.g.Create(&model.Price{AssetID: e.eur, QuoteAssetID: e.usd, AsOf: at(10).Truncate(24 * time.Hour), Price: fdec("1.5"), Source: "fa-test"}).Error; err != nil {
		t.Fatal(err)
	}
	sum = summaryFor(t, e, start, end, service.ReportFilter{})
	fixed, _ = outflowRow(sum.OtherOutflows, service.OutflowFixedAssets)
	if fixed.Amount != "2700" || !fixed.Complete {
		t.Errorf("two-day rates fixed = %+v, want 2700 complete", fixed)
	}
	// A third payment in a currency without a rate makes it incomplete while
	// keeping the priced amount.
	post(gbpChecking, at(12), home.ID, "-100")
	sum = summaryFor(t, e, start, end, service.ReportFilter{})
	fixed, _ = outflowRow(sum.OtherOutflows, service.OutflowFixedAssets)
	if fixed.Amount != "2700" || fixed.Complete || sum.Complete {
		t.Errorf("missing rate added: fixed = %+v summary complete %v", fixed, sum.Complete)
	}
}

// Bulk category edits can move rows into Fixed assets with no asset chosen and
// move rows out, clearing an existing asset link.
func TestAssetPayments_BulkEditCategoryAndRole(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	svc := e.txnService()
	start := e.today.AddDate(0, 0, -10)
	checking := e.checking("Checking", "USD", "10000", start)
	fixedCat, feesCat := e.cat("fixed-assets"), e.cat("groceries")
	home := e.asset("Home", "USD", "100000", start)
	day := start.Add(12 * time.Hour)
	mk := func(cat int64, asset *int64) *model.Transaction {
		t.Helper()
		tx, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &cat,
			Amount: fdec("-100"), TransactionDate: day, FixedAssetAccountID: asset})
		if err != nil {
			t.Fatal(err)
		}
		return tx
	}
	into := mk(feesCat, nil)
	if _, err := svc.BulkEdit(ctx, e.uid, []int64{into.ID}, service.BulkEditInput{CategoryID: &fixedCat}); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.Get(ctx, e.uid, into.ID)
	if got.CategoryID == nil || *got.CategoryID != fixedCat || got.FixedAssetAccountID != nil {
		t.Errorf("bulk into fixed assets = cat %v asset %v", got.CategoryID, got.FixedAssetAccountID)
	}
	out := mk(fixedCat, ptr(home.ID))
	if out.FixedAssetAccountID == nil || *out.FixedAssetAccountID != home.ID {
		t.Fatalf("fixture link = %v", out.FixedAssetAccountID)
	}
	if _, err := svc.BulkEdit(ctx, e.uid, []int64{out.ID}, service.BulkEditInput{CategoryID: &feesCat}); err != nil {
		t.Fatal(err)
	}
	got, _ = svc.Get(ctx, e.uid, out.ID)
	if got.FixedAssetAccountID != nil || got.CategoryID == nil || *got.CategoryID != feesCat {
		t.Errorf("bulk out of fixed assets = cat %v asset %v", got.CategoryID, got.FixedAssetAccountID)
	}

	// System category exists in the shared catalog, is protected as a role
	// category and is uncounted in the Go rules too.
	var row model.Category
	if err := e.g.Where("slug = ? AND deleted_at IS NULL", model.FixedAssetsCategorySlug).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.ParentID != nil || !row.IsSystem || !row.IsRoleCategory() || !model.IsUncountedCategory(&row, nil) {
		t.Errorf("fixed assets category = %+v", row)
	}
	if child := (model.Category{Slug: "custom-fixed", ParentID: &row.ID}); !model.IsUncountedCategory(&child, &row) || child.IsRoleCategory() {
		t.Errorf("child category uncounted/role wrong")
	}
	list, err := repository.NewCategoryRepository(e.g).List(ctx, e.uid)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range list {
		if c.Slug == model.FixedAssetsCategorySlug {
			found = true
		}
	}
	if !found {
		t.Errorf("Fixed assets missing from category list")
	}
}

// Acceptance 8: with no flows in Fixed assets and no loans, reports are the
// same income minus spending numbers as before.
func TestAssetPayments_NoFixedAssetFlowsUnchanged(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	svc := e.txnService()
	now := e.today
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	end := start.AddDate(0, 1, 0)
	checking := e.checking("Checking", "USD", "10000", start)
	salaryCat, feesCat := e.cat("income"), e.cat("groceries")
	day := start.AddDate(0, 0, 4).Add(12 * time.Hour)
	if _, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &salaryCat,
		Amount: fdec("1000"), TransactionDate: day}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &feesCat,
		Amount: fdec("-200"), TransactionDate: day}); err != nil {
		t.Fatal(err)
	}
	sum := summaryFor(t, e, start, end, service.ReportFilter{})
	if sum.Income != "1000" || sum.Spending != "200" || sum.Net != "800" || len(sum.OtherOutflows) != 0 || sum.PrincipalPaid != nil || !sum.Complete {
		t.Fatalf("no fixed assets summary = %+v", sum)
	}
	if len(sum.Trend) != 1 || sum.Trend[0].Net != "800" || len(sum.Trend[0].OtherOutflows) != 0 {
		t.Errorf("no fixed assets trend = %+v", sum.Trend)
	}
	steps, err := e.dash.CashFlow(ctx, repository.PersonalBook(e.uid), service.Span{From: start, To: end, Every: service.EveryMonth})
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].Inflow != "1000" || steps[0].Outflow != "200" || steps[0].Net != "800" || len(steps[0].OtherOutflows) != 0 {
		t.Errorf("no fixed assets cash flow = %+v", steps)
	}
	d, err := e.dash.ReportsTransactions(ctx, repository.PersonalBook(e.uid), service.ReportDetailQuery{
		From: start, To: end, Direction: service.ReportNet, Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if d.AmountTotal != "800" || len(d.OtherOutflows) != 0 {
		t.Errorf("no fixed assets net detail = %+v", d)
	}
}

// Moving a category out of Fixed assets, or merging/deleting it into a
// non-fixed category, clears old asset pointers. Merging inside Fixed assets
// keeps them.
func TestAssetPayments_CategoryChangesClearStaleAssetLinks(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	svc := e.txnService()
	cats := service.NewCategoryService(e.g)
	fixedRoot, groceries := e.cat("fixed-assets"), e.cat("groceries")
	day := e.today.Add(12 * time.Hour)
	checking := e.checking("Checking", "USD", "10000", e.today.AddDate(0, 0, -1))
	home := e.asset("Home", "USD", "100000", e.today.AddDate(0, 0, -1))
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	mkSub := func(name string) *model.Category {
		t.Helper()
		c, err := cats.Create(ctx, e.uid, service.CreateCategoryInput{Name: name + suffix, ParentID: &fixedRoot})
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		return c
	}
	// A direct payment and a split line in the merged category both lose the
	// pointer when the category merges outside Fixed assets.
	merged := mkSub("Merged fixed")
	direct, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &merged.ID,
		Amount: fdec("-100"), TransactionDate: day, FixedAssetAccountID: ptr(home.ID)})
	if err != nil {
		t.Fatal(err)
	}
	split, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &fixedRoot,
		Amount: fdec("-100"), TransactionDate: day})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReplaceSplits(ctx, e.uid, split.ID, []service.SplitInput{
		{CategoryID: &merged.ID, Amount: fdec("-60"), FixedAssetAccountID: ptr(home.ID)},
		{CategoryID: &groceries, Amount: fdec("-40")},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := cats.Delete(ctx, e.uid, merged.ID, &groceries); err != nil {
		t.Fatalf("merge fixed category: %v", err)
	}
	var row model.Transaction
	e.g.First(&row, direct.ID)
	if row.FixedAssetAccountID != nil {
		t.Errorf("merged direct payment kept asset %v", *row.FixedAssetAccountID)
	}
	var sp model.TransactionSplit
	if err := e.g.Where("transaction_id = ? AND category_id = ?", split.ID, groceries).First(&sp).Error; err != nil {
		t.Fatal(err)
	}
	if sp.FixedAssetAccountID != nil {
		t.Errorf("merged split line kept asset %v", *sp.FixedAssetAccountID)
	}

	// Moving a Fixed assets subcategory to a non-fixed parent also clears.
	movedCat := mkSub("Moved fixed")
	movedPay, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &movedCat.ID,
		Amount: fdec("-50"), TransactionDate: day, FixedAssetAccountID: ptr(home.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cats.Update(ctx, e.uid, movedCat.ID, service.UpdateCategoryInput{SetParent: true, ParentID: &groceries}); err != nil {
		t.Fatalf("move fixed category: %v", err)
	}
	row = model.Transaction{}
	e.g.First(&row, movedPay.ID)
	if row.FixedAssetAccountID != nil {
		t.Errorf("moved category payment kept asset %v", *row.FixedAssetAccountID)
	}

	// Merging into the Fixed assets root stays inside the tree and keeps links.
	keptCat := mkSub("Kept fixed")
	keptPay, err := svc.Create(ctx, e.uid, service.CreateTransactionInput{AccountID: checking.ID, CategoryID: &keptCat.ID,
		Amount: fdec("-25"), TransactionDate: day, FixedAssetAccountID: ptr(home.ID)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cats.Delete(ctx, e.uid, keptCat.ID, &fixedRoot); err != nil {
		t.Fatalf("merge within fixed assets: %v", err)
	}
	row = model.Transaction{}
	e.g.First(&row, keptPay.ID)
	if row.FixedAssetAccountID == nil || *row.FixedAssetAccountID != home.ID {
		t.Errorf("within fixed assets merge lost asset %v", row.FixedAssetAccountID)
	}
}
