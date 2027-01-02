package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func fdec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

type faEnv struct {
	t        *testing.T
	g        *gorm.DB
	uid      int64
	usd, eur int64
	accounts *service.AccountService
	loans    *service.LoanService
	dash     *service.DashboardService
	today    time.Time
}

func newFAEnv(t *testing.T) *faEnv {
	t.Helper()
	g := openTestDB(t)
	uid := seedTestUser(t, g)
	usd := testutil.LookupUSDAssetID(t, g)
	eur := testutil.LookupAssetID(t, g, "EUR", "fiat")
	t.Cleanup(func() {
		g.Unscoped().Where("account_id IN (SELECT id FROM accounts WHERE user_id = ?)", uid).Delete(&model.AccountBalanceObservation{})
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.BalanceAnchor{})
		g.Unscoped().Where("source = ?", "fa-test").Delete(&model.Price{})
	})
	accounts := repository.NewAccountRepository(g)
	assets := repository.NewAssetRepository(g)
	val := valuation.NewService(repository.NewPositionRepository(g), repository.NewPriceRepository(g), assets, accounts)
	acctSvc := service.NewAccountService(g, accounts, assets, repository.NewPositionRepository(g)).
		WithBalanceObservationRepo(repository.NewBalanceObservationRepository(g)).
		WithValuation(val)
	dash := service.NewDashboardService(repository.NewDashboardRepository(g), val)
	now := time.Now().UTC()
	dash.SetClock(func() time.Time { return now })
	return &faEnv{t: t, g: g, uid: uid, usd: usd, eur: eur, accounts: acctSvc,
		loans: service.NewLoanService(g, accounts), dash: dash, today: now.Truncate(24 * time.Hour)}
}

func (e *faEnv) day(offset int) time.Time {
	return e.today.AddDate(0, 0, offset).Add(12 * time.Hour)
}

func (e *faEnv) create(name, kind, currency, opening string, asOf *time.Time, mod func(*service.CreateAccountInput)) *model.Account {
	e.t.Helper()
	in := service.CreateAccountInput{Name: name, AccountType: kind, Currency: currency, OpeningBalance: fdec(opening), BalanceAsOf: asOf}
	if kind != "fixed_asset" {
		in.InstitutionSlug = "fixture"
	}
	if mod != nil {
		mod(&in)
	}
	a, err := e.accounts.Create(context.Background(), e.uid, in)
	if err != nil {
		e.t.Fatalf("create %s: %v", name, err)
	}
	return a
}

func (e *faEnv) asset(name, currency, value string, on time.Time) *model.Account {
	return e.create(name, "fixed_asset", currency, value, &on, nil)
}

func (e *faEnv) checking(name, currency, opening string, on time.Time) *model.Account {
	return e.create(name, "checking", currency, opening, &on, nil)
}

func (e *faEnv) loan(name, currency, owed string, on time.Time, unsecured bool, link *int64) *model.Account {
	return e.create(name, "loan", currency, owed, &on, func(in *service.CreateAccountInput) {
		in.Unsecured = &unsecured
		in.FixedAssetAccountID = link
	})
}

func (e *faEnv) detail(id int64) *service.AccountResponse {
	e.t.Helper()
	r, err := e.accounts.GetResponse(context.Background(), e.uid, id)
	if err != nil {
		e.t.Fatalf("detail %d: %v", id, err)
	}
	return r
}

func (e *faEnv) flow(a *model.Account, day time.Time, amount string) *model.Transaction {
	e.t.Helper()
	assetID := a.PrimaryQuoteAssetID
	if assetID == 0 {
		if a.Currency == "EUR" {
			assetID = e.eur
		} else {
			assetID = e.usd
		}
	}
	desc := "synthetic flow"
	var created *model.Transaction
	err := e.g.Transaction(func(tx *gorm.DB) error {
		created = &model.Transaction{UserID: e.uid, AccountID: a.ID, AssetID: assetID,
			Kind: model.KindFlow, Amount: fdec(amount), Description: &desc, TransactionDate: day, Source: "manual"}
		if err := tx.Create(created).Error; err != nil {
			return err
		}
		return service.RefreshBalance(context.Background(), tx, e.uid, a.ID, assetID)
	})
	if err != nil {
		e.t.Fatal(err)
	}
	return created
}

// addPrincipal posts one loan payment whose receipt less interest is the given
// principal. The loan account carries the rows, as a lender statement does.
func (e *faEnv) addPrincipal(loan *model.Account, day time.Time, principal, interest string) {
	e.t.Helper()
	assetID := loan.PrimaryQuoteAssetID
	if assetID == 0 {
		if loan.Currency == "EUR" {
			assetID = e.eur
		} else {
			assetID = e.usd
		}
	}
	pay := &model.LoanPayment{UserID: e.uid, AccountID: loan.ID, PaymentDate: day, Source: "manual"}
	err := e.g.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(pay).Error; err != nil {
			return err
		}
		receipt, part := "Loan payment", model.LoanPartReceipt
		if err := tx.Create(&model.Transaction{UserID: e.uid, AccountID: loan.ID, AssetID: assetID,
			Kind: model.KindFlow, Amount: fdec(principal).Add(fdec(interest)), Description: &receipt,
			TransactionDate: day, Source: "manual", LoanPaymentID: &pay.ID, LoanPaymentPart: &part}).Error; err != nil {
			return err
		}
		use, ipart := "Loan interest", model.LoanPartInterest
		if err := tx.Create(&model.Transaction{UserID: e.uid, AccountID: loan.ID, AssetID: assetID,
			Kind: model.KindFlow, Amount: fdec(interest).Neg(), Description: &use,
			TransactionDate: day, Source: "manual", LoanPaymentID: &pay.ID, LoanPaymentPart: &ipart}).Error; err != nil {
			return err
		}
		return service.RefreshBalance(context.Background(), tx, e.uid, loan.ID, assetID)
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

func kindOf(rows []service.KindValue, kind string) (service.KindValue, bool) {
	for _, row := range rows {
		if row.Kind == kind {
			return row, true
		}
	}
	return service.KindValue{}, false
}

func otherOutflow(rows []service.OtherOutflow, key string) (string, bool) {
	for _, row := range rows {
		if row.Key == key {
			return row.Amount, true
		}
	}
	return "", false
}

func ptr[T any](v T) *T { return &v }

// sameJSON compares two values by their JSON form, so pointer fields such as
// OtherOutflowShare.AssetID compare by the id they point at.
func sameJSON(a, b any) bool {
	x, err := json.Marshal(a)
	if err != nil {
		return false
	}
	y, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return string(x) == string(y)
}

func shareNames(row service.OtherOutflow) []string {
	names := make([]string, 0, len(row.Shares))
	for _, sh := range row.Shares {
		names = append(names, sh.Name+"="+sh.Amount)
	}
	return names
}

// Acceptance 1, 4, and the example: a fixed asset with its value and date, no
// attached loan shows only its value, one loan of 300,000 against a value of
// 500,000 gives equity 200,000 and 60%, and a loan over the value gives
// negative equity and more than 100%.
func TestFixedAsset_ValueDetailEquityAndOwedPercent(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	on := e.day(-120)

	home := e.asset("Home", "USD", "500000", on)
	d := e.detail(home.ID)
	if d.AccountType != "fixed_asset" || !d.Balance.Equal(fdec("500000")) || d.Currency != "USD" {
		t.Fatalf("asset = %+v", d.Account)
	}
	if d.FixedAsset == nil {
		t.Fatal("asset detail has no fixed_asset summary")
	}
	if len(d.FixedAsset.Loans) != 0 || !d.FixedAsset.Owed.IsZero() || !d.FixedAsset.Equity.Equal(fdec("500000")) || d.FixedAsset.OwedPercent != nil {
		t.Errorf("no loans summary = %+v", d.FixedAsset)
	}
	if len(d.FixedAsset.ValueHistory) == 0 || d.FixedAsset.ValueHistory[0].Date != on.Format(time.DateOnly) || !d.FixedAsset.ValueHistory[0].Value.Equal(fdec("500000")) {
		t.Errorf("value history = %+v", d.FixedAsset.ValueHistory)
	}

	mortgage := e.loan("Mortgage", "USD", "-300000", on, false, ptr(home.ID))
	if mortgage.FixedAssetAccountID == nil || *mortgage.FixedAssetAccountID != home.ID || mortgage.Unsecured {
		t.Fatalf("loan link = %+v", mortgage)
	}
	d = e.detail(home.ID)
	f := d.FixedAsset
	if len(f.Loans) != 1 || f.Loans[0].ID != mortgage.ID || !f.Loans[0].Balance.Equal(fdec("300000")) || f.Loans[0].Name != "Mortgage" {
		t.Errorf("loans = %+v", f.Loans)
	}
	if !f.Owed.Equal(fdec("300000")) || !f.Equity.Equal(fdec("200000")) {
		t.Errorf("owed=%s equity=%s, want 300000 and 200000", f.Owed, f.Equity)
	}
	if f.OwedPercent == nil || !f.OwedPercent.Equal(fdec("60")) {
		t.Errorf("owed_percent = %v, want 60", f.OwedPercent)
	}
	view, err := e.loans.View(ctx, e.uid, mortgage.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.FixedAsset == nil || view.FixedAsset.ID != home.ID || view.FixedAsset.Name != "Home" || view.FixedAsset.Hidden {
		t.Errorf("loan backlink = %+v", view.FixedAsset)
	}

	// The owner can open the loan from the asset: the attached loan is a real
	// account whose detail response succeeds.
	if _, err := e.accounts.GetResponse(ctx, e.uid, f.Loans[0].ID); err != nil {
		t.Errorf("attached loan page: %v", err)
	}

	cheap := e.asset("Car", "USD", "20000", on)
	e.loan("Car loan", "USD", "-30000", on, false, ptr(cheap.ID))
	f = e.detail(cheap.ID).FixedAsset
	if !f.Equity.Equal(fdec("-10000")) {
		t.Errorf("underwater equity = %s, want -10000", f.Equity)
	}
	if f.OwedPercent == nil || !f.OwedPercent.Equal(fdec("150")) {
		t.Errorf("underwater owed_percent = %v, want 150", f.OwedPercent)
	}
}

// Acceptance 2: updating a value uses UpdateBalance, can be dated in the past,
// records an opening or adjustment instead of flow, and changes only net worth
// and its curve, not Income, Spending, Fixed assets outflow or Net.
func TestFixedAsset_UpdateValuePastDateChangesOnlyNetWorth(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	base := e.today.AddDate(0, -5, 0)
	monthStart := time.Date(base.Year(), base.Month(), 1, 0, 0, 0, 0, time.UTC)

	checking := e.checking("Checking", "USD", "10000", monthStart)
	home := e.asset("Home", "USD", "500000", monthStart)
	mortgage := e.loan("Mortgage", "USD", "-300000", monthStart, false, ptr(home.ID))
	e.addPrincipal(mortgage, monthStart.AddDate(0, 0, 10), "500", "100")
	e.addPrincipal(mortgage, monthStart.AddDate(0, 1, 10), "500", "100")
	e.flow(checking, monthStart.AddDate(0, 0, 15), "2000")
	e.flow(checking, monthStart.AddDate(0, 0, 20), "-500")

	book := repository.PersonalBook(e.uid)
	reportQuery := service.ReportQuery{From: monthStart, To: monthStart.AddDate(0, 6, 0), Every: service.EveryMonth, GroupBy: service.ReportByCategory}
	span := service.Span{From: monthStart, To: monthStart.AddDate(0, 6, 0), Every: service.EveryMonth}
	beforeReport, err := e.dash.ReportsSummary(ctx, book, reportQuery)
	if err != nil {
		t.Fatal(err)
	}
	beforeFlow, err := e.dash.CashFlow(ctx, book, span)
	if err != nil {
		t.Fatal(err)
	}
	beforeWorth, err := e.dash.NetWorth(ctx, book, span)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := otherOutflow(beforeReport.OtherOutflows, service.OutflowFixedAssets); !ok {
		t.Fatalf("before report has no fixed assets outflow: %+v", beforeReport.OtherOutflows)
	}

	// Report a value 20,000 higher as of two months after the opening.
	asOf := monthStart.AddDate(0, 2, 0).Add(12 * time.Hour)
	res, err := e.accounts.UpdateBalance(ctx, e.uid, home.ID, service.UpdateBalanceInput{Balance: fdec("520000"), AsOf: &asOf})
	if err != nil {
		t.Fatalf("update value: %v", err)
	}
	if res.Recorded == nil || res.Recorded.Kind != model.KindAdjustment || !res.Recorded.Amount.Equal(fdec("20000")) {
		t.Fatalf("recorded = %+v, want adjustment 20000", res.Recorded)
	}
	if !res.Account.Balance.Equal(fdec("520000")) {
		t.Errorf("balance after update = %s, want 520000", res.Account.Balance)
	}
	if res.Account.FixedAsset == nil {
		t.Fatal("updated account has no fixed asset summary")
	}
	if got := res.Account.FixedAsset.ValueHistory; len(got) < 2 || !got[len(got)-1].Value.Equal(fdec("520000")) || got[len(got)-1].Date != asOf.Format(time.DateOnly) {
		t.Errorf("value history after update = %+v", got)
	}

	afterReport, err := e.dash.ReportsSummary(ctx, book, reportQuery)
	if err != nil {
		t.Fatal(err)
	}
	if afterReport.Income != beforeReport.Income || afterReport.Spending != beforeReport.Spending || afterReport.Net != beforeReport.Net {
		t.Errorf("value update changed report flows: before %+v after %+v", beforeReport, afterReport)
	}
	if !sameJSON(afterReport.OtherOutflows, beforeReport.OtherOutflows) {
		t.Errorf("other outflows changed: before %+v after %+v", beforeReport.OtherOutflows, afterReport.OtherOutflows)
	}
	if key, ok := otherOutflow(afterReport.OtherOutflows, service.OutflowFixedAssets); !ok || key != "1000" {
		t.Errorf("fixed assets outflow = %q (%v), want 1000", key, ok)
	}
	afterFlow, err := e.dash.CashFlow(ctx, book, span)
	if err != nil {
		t.Fatal(err)
	}
	if !sameJSON(afterFlow, beforeFlow) {
		t.Errorf("cash flow changed: before %+v after %+v", beforeFlow, afterFlow)
	}
	afterWorth, err := e.dash.NetWorth(ctx, book, span)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterWorth) != len(beforeWorth) {
		t.Fatalf("net worth points %d -> %d", len(beforeWorth), len(afterWorth))
	}
	changedAt := -1
	for i := range afterWorth {
		a, b := fdec(afterWorth[i].Total), fdec(beforeWorth[i].Total)
		diff := a.Sub(b)
		day, _ := time.Parse(time.DateOnly, afterWorth[i].Date)
		if day.Before(monthStart.AddDate(0, 2, 1)) {
			if !diff.IsZero() {
				t.Errorf("point %s before update changed by %s", afterWorth[i].Date, diff)
			}
		} else {
			if changedAt < 0 {
				changedAt = i
			}
			if !diff.Equal(fdec("20000")) {
				t.Errorf("point %s changed by %s, want 20000", afterWorth[i].Date, diff)
			}
		}
	}
	if changedAt < 0 {
		t.Errorf("no net worth point changed from %s: %+v", asOf.Format(time.DateOnly), afterWorth)
	}

	// A value reported for a month before the later report changes the curve
	// from that month up to the later report, while the later report's own
	// value stays what the owner last said.
	again := monthStart.AddDate(0, 1, 0).Add(12 * time.Hour)
	res, err = e.accounts.UpdateBalance(ctx, e.uid, home.ID, service.UpdateBalanceInput{Balance: fdec("510000"), AsOf: &again})
	if err != nil {
		t.Fatal(err)
	}
	if res.Recorded == nil || res.Recorded.Kind != model.KindAdjustment || !res.Recorded.Amount.Equal(fdec("10000")) {
		t.Errorf("backdated update recorded = %+v", res.Recorded)
	}
	if !res.Account.Balance.Equal(fdec("520000")) {
		t.Errorf("backdated update changed current value to %s, want 520000", res.Account.Balance)
	}
	hist := res.Account.FixedAsset.ValueHistory
	if len(hist) != 3 || !hist[1].Value.Equal(fdec("510000")) || !hist[2].Value.Equal(fdec("520000")) {
		t.Errorf("value history after backdated update = %+v", hist)
	}
	res, err = e.accounts.UpdateBalance(ctx, e.uid, home.ID, service.UpdateBalanceInput{Balance: fdec("510000"), AsOf: &again})
	if err != nil {
		t.Fatal(err)
	}
	if res.Recorded != nil {
		t.Errorf("matching value recorded %+v, want nil", res.Recorded)
	}
}

// Review regression: a value reported before the asset's first record makes
// the asset join the history at that earlier day with the value reported then,
// not with the later opening row's difference.
func TestFixedAsset_BackfillBeforeFirstRecordShowsBackfilledValueInJoined(t *testing.T) {
	for _, tc := range []struct {
		name, added, backfilled string
	}{
		{"rose", "500000", "400000"},
		{"fell", "20000", "30000"},
		{"equal", "500000", "500000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newFAEnv(t)
			ctx := context.Background()
			backfillDay := e.today.AddDate(-2, 0, -10)
			monthStart := time.Date(backfillDay.Year(), backfillDay.Month(), 1, 0, 0, 0, 0, time.UTC)
			from := monthStart.AddDate(0, -1, 0)
			to := monthStart.AddDate(0, 2, 0)
			e.checking("Checking", "USD", "10000", from.AddDate(0, -1, 0))
			home := e.asset("Home", "USD", tc.added, e.today)
			asOf := backfillDay.Add(12 * time.Hour)
			if _, err := e.accounts.UpdateBalance(ctx, e.uid, home.ID, service.UpdateBalanceInput{
				Balance: fdec(tc.backfilled), AsOf: &asOf,
			}); err != nil {
				t.Fatalf("backfill value: %v", err)
			}

			points, err := e.dash.NetWorth(ctx, repository.PersonalBook(e.uid), service.Span{From: from, To: to, Every: service.EveryMonth})
			if err != nil {
				t.Fatal(err)
			}
			wantDate := backfillDay.Format(time.DateOnly)
			var found *service.JoinedValue
			for i := range points {
				for j := range points[i].Joined {
					if points[i].Joined[j].AccountID == home.ID && points[i].Joined[j].Date == wantDate {
						found = &points[i].Joined[j]
					}
				}
			}
			if found == nil {
				t.Fatalf("no joined entry for %s on %s in %+v", home.Name, wantDate, points)
			}
			if !fdec(found.Value).Equal(fdec(tc.backfilled)) {
				t.Errorf("joined value = %s, want backfilled %s", found.Value, tc.backfilled)
			}
		})
	}
}

// Changing an asset's account type returns its loans to "asset not added
// here" instead of leaving a pointer to a non-asset behind.
func TestFixedAsset_ChangingAssetTypeClearsLoanLinks(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	on := e.day(-30)
	home := e.asset("Home", "USD", "500000", on)
	mortgage := e.loan("Mortgage", "USD", "-300000", on, false, ptr(home.ID))

	if _, err := e.accounts.Update(ctx, e.uid, home.ID, service.UpdateAccountInput{
		AccountType: ptr("checking"), InstitutionSlug: ptr("fixture"),
	}); err != nil {
		t.Fatalf("change asset type: %v", err)
	}
	loan, err := e.accounts.Get(ctx, e.uid, mortgage.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loan.FixedAssetAccountID != nil || loan.Unsecured {
		t.Errorf("loan after asset type change = link %v unsecured %v, want not-added (nil, false)", loan.FixedAssetAccountID, loan.Unsecured)
	}
	if _, err := e.accounts.Update(ctx, e.uid, mortgage.ID, service.UpdateAccountInput{Name: ptr("Renamed")}); err != nil {
		t.Errorf("saving loan after asset type change: %v", err)
	}
}

// Acceptance 4/5 first part: attaching an already secured loan to a newly
// added asset leaves past months' Fixed assets outflow and Net unchanged.
func TestFixedAsset_AttachingExistingLoanKeepsPastOutflowsAndNet(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	base := e.today.AddDate(0, -5, 0)
	monthStart := time.Date(base.Year(), base.Month(), 1, 0, 0, 0, 0, time.UTC)

	e.checking("Checking", "USD", "10000", monthStart)
	mortgage := e.loan("Mortgage", "USD", "-300000", monthStart, false, nil)
	e.addPrincipal(mortgage, monthStart.AddDate(0, 0, 10), "500", "100")
	e.addPrincipal(mortgage, monthStart.AddDate(0, 1, 10), "400", "80")
	home := e.asset("Home", "USD", "500000", monthStart)

	book := repository.PersonalBook(e.uid)
	reportQuery := service.ReportQuery{From: monthStart, To: monthStart.AddDate(0, 6, 0), Every: service.EveryMonth, GroupBy: service.ReportByCategory}
	span := service.Span{From: monthStart, To: monthStart.AddDate(0, 6, 0), Every: service.EveryMonth}
	beforeReport, err := e.dash.ReportsSummary(ctx, book, reportQuery)
	if err != nil {
		t.Fatal(err)
	}
	beforeWorth, err := e.dash.NetWorth(ctx, book, span)
	if err != nil {
		t.Fatal(err)
	}
	beforeAlloc, err := e.dash.Allocation(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := kindOf(beforeAlloc, model.AllocationKindFixedAssets); !ok || !fdec(v.Value).Equal(fdec("500000")) {
		t.Errorf("before linking Fixed assets = %+v (%v), want 500000 (home)", v, ok)
	}
	if v, ok := kindOf(beforeAlloc, "fiat"); !ok || !fdec(v.Value).Equal(fdec("10000")) {
		t.Errorf("before linking Cash = %+v (%v), want 10000", v, ok)
	}
	if v, ok := kindOf(beforeAlloc, model.AllocationKindDebt); !ok || !fdec(v.Value).Equal(fdec("-299100")) {
		t.Errorf("before linking Debt = %+v (%v), want -299100 (unlinked loan)", v, ok)
	}

	if _, err := e.accounts.Update(ctx, e.uid, mortgage.ID, service.UpdateAccountInput{FixedAssetAccountID: &home.ID}); err != nil {
		t.Fatalf("attach loan: %v", err)
	}
	afterReport, err := e.dash.ReportsSummary(ctx, book, reportQuery)
	if err != nil {
		t.Fatal(err)
	}
	afterWorth, err := e.dash.NetWorth(ctx, book, span)
	if err != nil {
		t.Fatal(err)
	}
	if afterReport.Income != beforeReport.Income || afterReport.Spending != beforeReport.Spending || afterReport.Net != beforeReport.Net {
		t.Errorf("report changed after attaching: before %+v after %+v", beforeReport, afterReport)
	}
	if len(beforeReport.OtherOutflows) != 1 || !sameJSON(shareNames(beforeReport.OtherOutflows[0]), []string{"Other fixed assets=900"}) {
		t.Errorf("before attaching fixed assets shares = %+v, want Other fixed assets=900", beforeReport.OtherOutflows)
	}
	if len(afterReport.OtherOutflows) != 1 {
		t.Fatalf("other outflows after attaching = %+v, want Fixed assets only", afterReport.OtherOutflows)
	}
	if a, b := afterReport.OtherOutflows[0], beforeReport.OtherOutflows[0]; a.Key != b.Key || a.Amount != b.Amount || a.Complete != b.Complete {
		t.Errorf("other outflow total changed after attaching: before %+v after %+v", b, a)
	}
	if got := afterReport.OtherOutflows[0].Shares; len(got) != 1 || got[0].AssetID == nil || *got[0].AssetID != home.ID || got[0].Name != "Home" || got[0].Amount != "900" {
		t.Errorf("after attaching shares = %+v, want Home=900", got)
	}
	for i := range beforeReport.Trend {
		b, a := beforeReport.Trend[i], afterReport.Trend[i]
		if a.From != b.From || a.To != b.To || a.Income != b.Income || a.Spending != b.Spending || a.Net != b.Net || a.IncomeComplete != b.IncomeComplete || a.SpendingComplete != b.SpendingComplete || !sameJSON(a.Parts, b.Parts) {
			t.Errorf("trend month %d changed: before %+v after %+v", i, b, a)
		}
		if len(a.OtherOutflows) != len(b.OtherOutflows) {
			t.Errorf("trend month %d outflows = %+v, want same kinds as %+v", i, a.OtherOutflows, b.OtherOutflows)
			continue
		}
		for j := range b.OtherOutflows {
			if x, y := a.OtherOutflows[j], b.OtherOutflows[j]; x.Key != y.Key || x.Amount != y.Amount || x.Complete != y.Complete {
				t.Errorf("trend month %d outflow total changed: before %+v after %+v", i, y, x)
			}
			shares := a.OtherOutflows[j].Shares
			if y := b.OtherOutflows[j]; y.Key == service.OutflowFixedAssets {
				if len(shares) != 1 || shares[0].AssetID == nil || *shares[0].AssetID != home.ID || shares[0].Name != "Home" || shares[0].Amount != y.Amount {
					t.Errorf("trend month %d shares = %+v, want Home=%s", i, shares, y.Amount)
				}
			}
		}
	}
	if len(afterWorth) != len(beforeWorth) {
		t.Fatalf("net worth points changed length")
	}
	for i := range beforeWorth {
		if afterWorth[i].Total != beforeWorth[i].Total {
			t.Errorf("net worth %s changed: %s -> %s", beforeWorth[i].Date, beforeWorth[i].Total, afterWorth[i].Total)
		}
	}
	afterAlloc, err := e.dash.Allocation(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := kindOf(afterAlloc, model.AllocationKindFixedAssets); !ok || !fdec(v.Value).Equal(fdec("200900")) {
		t.Errorf("after linking Fixed assets = %+v, want 200900 (home less secured loan)", v)
	}
	if v, ok := kindOf(afterAlloc, "fiat"); !ok || !fdec(v.Value).Equal(fdec("10000")) {
		t.Errorf("after linking Cash = %+v (%v), want 10000", v, ok)
	}
	var beforeTotal, afterTotal decimal.Decimal
	for _, v := range beforeAlloc {
		beforeTotal = beforeTotal.Add(fdec(v.Value))
	}
	for _, v := range afterAlloc {
		afterTotal = afterTotal.Add(fdec(v.Value))
	}
	if !beforeTotal.Equal(afterTotal) || !afterTotal.Equal(fdec("210900")) {
		t.Errorf("allocation total before=%s after=%s, want 210900 both", beforeTotal, afterTotal)
	}
}

// Acceptance 5 second part and 6: moving a loan from "No asset" to an asset
// moves its past principal from Debt repayment to Fixed assets, and its amount
// owed leaves Cash for Fixed assets without changing net worth.
func TestFixedAsset_MovingUnsecuredLoanMovesPastPrincipalAndAllocation(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	base := e.today.AddDate(0, -5, 0)
	monthStart := time.Date(base.Year(), base.Month(), 1, 0, 0, 0, 0, time.UTC)

	home := e.asset("Home", "USD", "500000", monthStart)
	e.checking("Checking", "USD", "10000", monthStart)
	student := e.loan("Student Loan", "USD", "-300000", monthStart, true, nil)
	e.addPrincipal(student, monthStart.AddDate(0, 0, 10), "500", "100")
	e.addPrincipal(student, monthStart.AddDate(0, 1, 10), "400", "80")
	other := e.loan("Other Loan", "USD", "-50000", monthStart, true, nil)

	book := repository.PersonalBook(e.uid)
	reportQuery := service.ReportQuery{From: monthStart, To: monthStart.AddDate(0, 6, 0), Every: service.EveryMonth, GroupBy: service.ReportByCategory}
	span := service.Span{From: monthStart, To: monthStart.AddDate(0, 6, 0), Every: service.EveryMonth}

	beforeReport, err := e.dash.ReportsSummary(ctx, book, reportQuery)
	if err != nil {
		t.Fatal(err)
	}
	if debt, ok := otherOutflow(beforeReport.OtherOutflows, service.OutflowDebt); !ok || debt != "900" {
		t.Errorf("before linking debt outflow = %q (%v), want 900", debt, ok)
	}
	if _, ok := otherOutflow(beforeReport.OtherOutflows, service.OutflowFixedAssets); ok {
		t.Errorf("before linking fixed assets outflow present: %+v", beforeReport.OtherOutflows)
	}
	beforeWorth, err := e.dash.NetWorth(ctx, book, span)
	if err != nil {
		t.Fatal(err)
	}
	beforeAlloc, err := e.dash.Allocation(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := kindOf(beforeAlloc, model.AllocationKindFixedAssets); !ok || !fdec(v.Value).Equal(fdec("500000")) {
		t.Errorf("before linking Fixed assets = %+v (%v), want 500000", v, ok)
	}
	if v, ok := kindOf(beforeAlloc, "fiat"); !ok || !fdec(v.Value).Equal(fdec("10000")) {
		t.Errorf("before linking Cash = %+v (%v), want 10000", v, ok)
	}
	if v, ok := kindOf(beforeAlloc, model.AllocationKindDebt); !ok || !fdec(v.Value).Equal(fdec("-349100")) {
		t.Errorf("before linking Debt = %+v (%v), want -349100 (299100 + 50000 loans)", v, ok)
	}

	if _, err := e.accounts.Update(ctx, e.uid, student.ID, service.UpdateAccountInput{FixedAssetAccountID: &home.ID}); err != nil {
		t.Fatalf("move loan: %v", err)
	}
	afterReport, err := e.dash.ReportsSummary(ctx, book, reportQuery)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := otherOutflow(afterReport.OtherOutflows, service.OutflowDebt); ok {
		t.Errorf("debt outflow still present after linking: %+v", afterReport.OtherOutflows)
	}
	if fixed, ok := otherOutflow(afterReport.OtherOutflows, service.OutflowFixedAssets); !ok || fixed != "900" {
		t.Errorf("fixed assets outflow after linking = %q (%v), want 900", fixed, ok)
	}
	if afterReport.Income != beforeReport.Income || afterReport.Spending != beforeReport.Spending || afterReport.Net != beforeReport.Net {
		t.Errorf("moving loan changed report totals: before %+v after %+v", beforeReport, afterReport)
	}
	paidMonths := 0
	for _, row := range afterReport.Trend {
		if len(row.OtherOutflows) == 0 {
			continue
		}
		paidMonths++
		if len(row.OtherOutflows) != 1 || row.OtherOutflows[0].Key != service.OutflowFixedAssets {
			t.Errorf("past trend month %s outflows = %+v, want Fixed assets only", row.From, row.OtherOutflows)
		}
	}
	if paidMonths != 2 {
		t.Errorf("months with principal paid = %d, want 2", paidMonths)
	}
	afterWorth, err := e.dash.NetWorth(ctx, book, span)
	if err != nil {
		t.Fatal(err)
	}
	for i := range beforeWorth {
		if afterWorth[i].Total != beforeWorth[i].Total {
			t.Errorf("net worth %s changed: %s -> %s", beforeWorth[i].Date, beforeWorth[i].Total, afterWorth[i].Total)
		}
	}
	afterAlloc, err := e.dash.Allocation(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := kindOf(afterAlloc, model.AllocationKindFixedAssets); !ok || !fdec(v.Value).Equal(fdec("200900")) {
		t.Errorf("after linking Fixed assets = %+v, want 200900", v)
	}
	if v, ok := kindOf(afterAlloc, "fiat"); !ok || !fdec(v.Value).Equal(fdec("10000")) {
		t.Errorf("after linking Cash = %+v, want 10000", v)
	}
	if v, ok := kindOf(afterAlloc, model.AllocationKindDebt); !ok || !fdec(v.Value).Equal(fdec("-50000")) {
		t.Errorf("after linking Debt = %+v, want -50000 (unattached loan)", v)
	}
	var beforeTotal, afterTotal decimal.Decimal
	for _, v := range beforeAlloc {
		beforeTotal = beforeTotal.Add(fdec(v.Value))
	}
	for _, v := range afterAlloc {
		afterTotal = afterTotal.Add(fdec(v.Value))
	}
	if !beforeTotal.Equal(afterTotal) || !afterTotal.Equal(fdec("160900")) {
		t.Errorf("allocation total before=%s after=%s, want 160900", beforeTotal, afterTotal)
	}
	_ = other
}

// Acceptance 3's no-asset branch the backend owns: clearing the link with an
// explicit null sets unsecured and points to no asset; omitting the field
// keeps the chosen asset even if an older settings page sends unsecured.
func TestFixedAsset_LoanSettingsOldPageAndNoAsset(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	on := e.day(-30)
	home := e.asset("Home", "USD", "500000", on)
	mortgage := e.loan("Mortgage", "USD", "-300000", on, false, ptr(home.ID))

	// Old page save: sends unsecured (false or stale true) without the link
	// field. The link stays and unsecured stays false.
	for _, unsecured := range []bool{false, true} {
		updated, err := e.accounts.Update(ctx, e.uid, mortgage.ID, service.UpdateAccountInput{Unsecured: &unsecured})
		if err != nil {
			t.Fatalf("old page save unsecured=%v: %v", unsecured, err)
		}
		if updated.FixedAssetAccountID == nil || *updated.FixedAssetAccountID != home.ID || updated.Unsecured {
			t.Errorf("old page save unsecured=%v cleared link: %+v", unsecured, updated)
		}
	}

	// New UI "No asset": explicit null plus unsecured true. No asset link.
	u := true
	updated, err := e.accounts.Update(ctx, e.uid, mortgage.ID, service.UpdateAccountInput{ClearFixedAssetAccountID: true, Unsecured: &u})
	if err != nil {
		t.Fatalf("choose no asset: %v", err)
	}
	if updated.FixedAssetAccountID != nil || !updated.Unsecured {
		t.Errorf("no asset result = link %v unsecured %v", updated.FixedAssetAccountID, updated.Unsecured)
	}
	d := e.detail(home.ID)
	if len(d.FixedAsset.Loans) != 0 || !d.FixedAsset.Owed.IsZero() {
		t.Errorf("asset still counts cleared loan: %+v", d.FixedAsset)
	}

	// Linking clears unsecured; combining an explicit link with unsecured true
	// is refused without changing the account.
	if _, err := e.accounts.Update(ctx, e.uid, mortgage.ID, service.UpdateAccountInput{FixedAssetAccountID: &home.ID, Unsecured: &u}); !errors.Is(err, service.ErrUnsecuredWithAsset) {
		t.Errorf("link with unsecured=true error = %v, want ErrUnsecuredWithAsset", err)
	}
	updated, err = e.accounts.Update(ctx, e.uid, mortgage.ID, service.UpdateAccountInput{FixedAssetAccountID: &home.ID})
	if err != nil || updated.Unsecured || updated.FixedAssetAccountID == nil {
		t.Errorf("relink = %+v, %v", updated, err)
	}
}

// Other-entry validation: only loans may point, only at the same owner's
// fixed_asset account, and unsecured cannot carry a link.
func TestFixedAsset_LinkValidation(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	otherUID := seedTestUser(t, e.g)
	on := e.day(-30)
	home := e.asset("Home", "USD", "500000", on)
	checking := e.checking("Checking", "USD", "1000", on)
	foreign, err := e.accounts.Create(ctx, otherUID, service.CreateAccountInput{
		Name: "Their Home", AccountType: "fixed_asset", Currency: "USD", OpeningBalance: fdec("1"), BalanceAsOf: &on,
	})
	if err != nil {
		t.Fatal(err)
	}
	loan := e.loan("Loan", "USD", "-1000", on, false, nil)
	u := true

	if _, err := e.accounts.Update(ctx, e.uid, checking.ID, service.UpdateAccountInput{FixedAssetAccountID: &home.ID}); !errors.Is(err, service.ErrOnlyLoanFixedAsset) {
		t.Errorf("non-loan link error = %v", err)
	}
	if _, err := e.accounts.Update(ctx, e.uid, loan.ID, service.UpdateAccountInput{FixedAssetAccountID: &foreign.ID}); !errors.Is(err, service.ErrInvalidFixedAssetLink) {
		t.Errorf("foreign asset link error = %v", err)
	}
	if _, err := e.accounts.Update(ctx, e.uid, loan.ID, service.UpdateAccountInput{FixedAssetAccountID: &checking.ID}); !errors.Is(err, service.ErrInvalidFixedAssetLink) {
		t.Errorf("non-asset link error = %v", err)
	}
	if _, err := e.accounts.Update(ctx, e.uid, loan.ID, service.UpdateAccountInput{FixedAssetAccountID: &home.ID, Unsecured: &u}); !errors.Is(err, service.ErrUnsecuredWithAsset) {
		t.Errorf("unsecured+link error = %v", err)
	}
	if _, err := e.accounts.Create(ctx, e.uid, service.CreateAccountInput{
		Name: "Bad", AccountType: "checking", InstitutionSlug: "x", Currency: "USD", FixedAssetAccountID: &home.ID,
	}); !errors.Is(err, service.ErrOnlyLoanFixedAsset) {
		t.Errorf("create non-loan link error = %v", err)
	}
	if _, err := e.accounts.Create(ctx, e.uid, service.CreateAccountInput{
		Name: "Bad loan", AccountType: "loan", InstitutionSlug: "x", Currency: "USD", Unsecured: &u, FixedAssetAccountID: &home.ID,
	}); !errors.Is(err, service.ErrUnsecuredWithAsset) {
		t.Errorf("create unsecured link error = %v", err)
	}
	// A fixed asset may leave institution blank.
	created, err := e.accounts.Create(ctx, e.uid, service.CreateAccountInput{
		Name: "Car", AccountType: "fixed_asset", Currency: "USD", OpeningBalance: fdec("20000"), BalanceAsOf: &on,
	})
	if err != nil || created.FixedAssetAccountID != nil {
		t.Errorf("fixed asset with blank institution = %+v, %v", created, err)
	}
}

// Foreign currency: the asset's loans are converted into the asset currency
// with existing FX; a missing rate marks the summary incomplete instead of
// treating the owed amount as zero.
func TestFixedAsset_DifferentCurrenciesAndMissingRate(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	on := e.day(-30)
	euroHome := e.asset("Euro Home", "EUR", "100000", on)
	e.loan("USD Loan", "USD", "-300000", on, false, ptr(euroHome.ID))

	d := e.detail(euroHome.ID)
	f := d.FixedAsset
	if f == nil || f.Complete || len(f.Loans) != 1 || f.Loans[0].BalanceComplete {
		t.Fatalf("missing rate summary should be incomplete: %+v", f)
	}
	if f.OwedPercent != nil {
		t.Errorf("owed percent present without rate: %v", *f.OwedPercent)
	}
	if d.BalanceComplete == false {
		// The asset value itself is in EUR and is priced; only the loan is missing FX.
		t.Errorf("asset balance marked incomplete by loan FX: %+v", d)
	}

	if err := repository.NewPriceRepository(e.g).Insert(ctx, &model.Price{
		AssetID: e.usd, QuoteAssetID: e.eur, Price: fdec("0.9"), AsOf: e.today.Add(-time.Hour), Source: "fa-test",
	}); err != nil {
		t.Fatal(err)
	}
	f = e.detail(euroHome.ID).FixedAsset
	if !f.Complete || len(f.Loans) != 1 || !f.Loans[0].BalanceComplete {
		t.Fatalf("with rate summary = %+v, want complete", f)
	}
	if !f.Loans[0].Balance.Equal(fdec("270000")) || !f.Owed.Equal(fdec("270000")) || !f.Equity.Equal(fdec("-170000")) {
		t.Errorf("converted owed/equity = loan %s owed %s equity %s", f.Loans[0].Balance, f.Owed, f.Equity)
	}
	if f.OwedPercent == nil || !f.OwedPercent.Equal(fdec("270")) {
		t.Errorf("owed percent = %v, want 270", f.OwedPercent)
	}
	if f.Loans[0].Currency != "EUR" {
		t.Errorf("loan shown in %q, want asset currency EUR", f.Loans[0].Currency)
	}

	// Reverse direction: a USD asset with a EUR loan converts at EUR->USD.
	dollarHome := e.asset("Dollar Home", "USD", "100000", on)
	e.loan("EUR Loan", "EUR", "-10000", on, false, ptr(dollarHome.ID))
	f = e.detail(dollarHome.ID).FixedAsset
	if f.Complete || f.OwedPercent != nil {
		t.Fatalf("reverse missing rate summary = %+v", f)
	}
	if err := repository.NewPriceRepository(e.g).Insert(ctx, &model.Price{
		AssetID: e.eur, QuoteAssetID: e.usd, Price: fdec("1.1"), AsOf: e.today.Add(-time.Hour), Source: "fa-test",
	}); err != nil {
		t.Fatal(err)
	}
	f = e.detail(dollarHome.ID).FixedAsset
	if !f.Complete || !f.Owed.Equal(fdec("11000")) || !f.Equity.Equal(fdec("89000")) {
		t.Errorf("reverse conversion = %+v", f)
	}
}

// Deleting a fixed asset returns its loans to "asset not added here", keeps
// whether they are secured, and leaves past flows and net worth unchanged.
func TestFixedAsset_DeleteReturnsLoansToNotAdded(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	base := e.today.AddDate(0, -5, 0)
	monthStart := time.Date(base.Year(), base.Month(), 1, 0, 0, 0, 0, time.UTC)

	home := e.asset("Home", "USD", "500000", monthStart)
	e.checking("Checking", "USD", "10000", monthStart)
	mortgage := e.loan("Mortgage", "USD", "-300000", monthStart, false, ptr(home.ID))
	e.addPrincipal(mortgage, monthStart.AddDate(0, 0, 10), "500", "100")

	book := repository.PersonalBook(e.uid)
	reportQuery := service.ReportQuery{From: monthStart, To: monthStart.AddDate(0, 5, 0), Every: service.EveryMonth, GroupBy: service.ReportByCategory}
	beforeReport, err := e.dash.ReportsSummary(ctx, book, reportQuery)
	if err != nil {
		t.Fatal(err)
	}
	beforeWorth, err := e.dash.NetWorth(ctx, book, service.Span{From: monthStart, To: monthStart.AddDate(0, 5, 0), Every: service.EveryMonth})
	if err != nil {
		t.Fatal(err)
	}

	if err := e.accounts.SoftDelete(ctx, e.uid, home.ID); err != nil {
		t.Fatalf("delete asset: %v", err)
	}
	loan, err := e.accounts.Get(ctx, e.uid, mortgage.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loan.FixedAssetAccountID != nil || loan.Unsecured {
		t.Errorf("loan after asset delete = link %v unsecured %v, want not-added (nil, false)", loan.FixedAssetAccountID, loan.Unsecured)
	}
	if _, err := e.accounts.Get(ctx, e.uid, home.ID); !errors.Is(err, service.ErrAccountNotFound) {
		t.Errorf("deleted asset Get = %v", err)
	}
	afterReport, err := e.dash.ReportsSummary(ctx, book, reportQuery)
	if err != nil {
		t.Fatal(err)
	}
	if afterReport.Income != beforeReport.Income || afterReport.Spending != beforeReport.Spending || afterReport.Net != beforeReport.Net {
		t.Errorf("totals changed after delete: before %+v after %+v", beforeReport, afterReport)
	}
	if len(afterReport.OtherOutflows) != 1 || len(beforeReport.OtherOutflows) != 1 {
		t.Fatalf("other outflows before %+v after %+v, want Fixed assets only", beforeReport.OtherOutflows, afterReport.OtherOutflows)
	}
	if a, b := afterReport.OtherOutflows[0], beforeReport.OtherOutflows[0]; a.Key != b.Key || a.Amount != b.Amount || a.Complete != b.Complete {
		t.Errorf("fixed assets total changed after delete: %+v -> %+v", b, a)
	}
	if got := afterReport.OtherOutflows[0].Shares; len(got) != 1 || got[0].Key != service.OutflowOtherKey || got[0].AssetID != nil || got[0].Name != service.OutflowOtherName || got[0].Amount != "500" {
		t.Errorf("after delete shares = %+v, want Other fixed assets=500", got)
	}
	if got := beforeReport.OtherOutflows[0].Shares; len(got) != 1 || got[0].AssetID == nil || *got[0].AssetID != home.ID || got[0].Name != "Home" || got[0].Amount != "500" {
		t.Errorf("before delete shares = %+v, want Home=500", got)
	}
	afterWorth, err := e.dash.NetWorth(ctx, book, service.Span{From: monthStart, To: monthStart.AddDate(0, 5, 0), Every: service.EveryMonth})
	if err != nil {
		t.Fatal(err)
	}
	// Deleting the asset does not touch any past flow or the loan's secured
	// status; the loan no longer points at the deleted asset.
	for i := range beforeWorth {
		if afterWorth[i].Total != beforeWorth[i].Total {
			t.Errorf("net worth %s changed after delete: %s -> %s", beforeWorth[i].Date, beforeWorth[i].Total, afterWorth[i].Total)
		}
	}
}

// Hidden fixed asset: normal Get/GetResponse treat it as missing, while the
// loan's settings view still shows it points to a hidden asset. A hidden loan
// is left out of the asset's owed total.
func TestFixedAsset_HiddenAssetRules(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	on := e.day(-30)
	home := e.asset("Home", "USD", "500000", on)
	mortgage := e.loan("Mortgage", "USD", "-300000", on, false, ptr(home.ID))

	hidden := false
	if _, err := e.accounts.Update(ctx, e.uid, home.ID, service.UpdateAccountInput{IsActive: &hidden}); err != nil {
		t.Fatalf("hide asset: %v", err)
	}
	if _, err := e.accounts.Get(ctx, e.uid, home.ID); !errors.Is(err, service.ErrAccountNotFound) {
		t.Errorf("hidden asset Get = %v, want ErrAccountNotFound", err)
	}
	if _, err := e.accounts.GetResponse(ctx, e.uid, home.ID); !errors.Is(err, service.ErrAccountNotFound) {
		t.Errorf("hidden asset GetResponse = %v, want ErrAccountNotFound", err)
	}
	view, err := e.loans.View(ctx, e.uid, mortgage.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.FixedAsset == nil || view.FixedAsset.ID != home.ID || view.FixedAsset.Name != "Home" || !view.FixedAsset.Hidden {
		t.Errorf("loan settings hidden backlink = %+v", view.FixedAsset)
	}
	shown, err := repository.NewAccountRepository(e.g).GetWithHidden(ctx, e.uid, home.ID)
	if err != nil || shown.ID != home.ID {
		t.Errorf("GetWithHidden = %+v, %v", shown, err)
	}

	// Hide the loan: the visible asset's page does not count hidden debts.
	back := true
	if _, err := e.accounts.Update(ctx, e.uid, home.ID, service.UpdateAccountInput{IsActive: &back}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.accounts.Update(ctx, e.uid, mortgage.ID, service.UpdateAccountInput{IsActive: &hidden}); err != nil {
		t.Fatal(err)
	}
	f := e.detail(home.ID).FixedAsset
	if len(f.Loans) != 0 || !f.Owed.IsZero() || f.OwedPercent != nil {
		t.Errorf("hidden loan counted in asset detail: %+v", f)
	}
}

// Acceptance 7: a fixed asset is not an investment and takes no part in
// transfer pairing. Import reading and preview are untouched because the type
// is not a portfolio account.
func TestFixedAsset_AbsentFromInvestmentsAndTransferPairing(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	on := e.day(-20)
	checking := e.checking("Checking", "USD", "1000", on)
	home := e.asset("Home", "USD", "500000", on)

	p, err := e.dash.Portfolio(ctx, repository.PersonalBook(e.uid), service.PortfolioQuery{
		Span: service.Span{From: e.day(-30), To: e.day(1)},
	})
	if err != nil {
		t.Fatalf("portfolio: %v", err)
	}
	for _, a := range p.Accounts {
		if a.AccountID == home.ID || a.AccountType == "fixed_asset" {
			t.Errorf("investments listed fixed asset: %+v", a)
		}
	}
	if len(p.Accounts) != 0 {
		t.Errorf("investments accounts = %+v, want none for checking and fixed asset only", p.Accounts)
	}

	// Opposite flows between checking and a fixed asset are not a transfer pair.
	out := e.flow(checking, e.day(-5), "-500")
	e.flow(home, e.day(-4), "500")
	if err := e.g.Model(out).Updates(map[string]any{
		"category_id": categorySlugID(t, e.g, "transfer"), "categorization_method": "manual",
	}).Error; err != nil {
		t.Fatal(err)
	}
	flows, err := repository.OppositeFlows(ctx, e.g, repository.AccountsWithHidden(e.uid))
	if err != nil {
		t.Fatalf("opposite flows: %v", err)
	}
	if len(flows) != 0 {
		t.Errorf("fixed asset paired as a transfer: %+v", flows)
	}
	// Listing unmatched transfers for checking keeps its row: the fixed asset
	// side is never a counterpart.
	unmatched, err := repository.NewTransactionRepository(e.g).
		ListUnmatchedTransfers(ctx, e.uid, checking.ID, e.usd, nil, e.day(1))
	if err != nil {
		t.Fatalf("unmatched transfers: %v", err)
	}
	if len(unmatched) != 1 || unmatched[0].ID != out.ID {
		t.Errorf("unmatched transfers = %+v, want checking row %d", unmatched, out.ID)
	}
}
