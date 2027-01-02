package household_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func householdFixedCategory(t *testing.T, a *app) int64 {
	t.Helper()
	var id int64
	if err := a.db.Raw(`SELECT id FROM categories WHERE slug = 'fixed-assets' AND deleted_at IS NULL`).Scan(&id).Error; err != nil || id == 0 {
		t.Fatalf("fixed-assets category: id=%d err=%v", id, err)
	}
	return id
}

func householdOutflow(rows []service.OtherOutflow, key string) (service.OtherOutflow, bool) {
	for _, row := range rows {
		if row.Key == key {
			return row, true
		}
	}
	return service.OtherOutflow{}, false
}

func shareAmounts(row service.OtherOutflow) map[string]string {
	out := map[string]string{}
	for _, s := range row.Shares {
		out[s.Key] = s.Amount
	}
	return out
}

// A member sees their own fixed assets and payments by name. In the household
// view a payment on a shared account whose asset is private counts under Other
// fixed assets without naming the asset; a shared asset is named. A reports-only
// shared account adds its amount to the total but none of its rows are listed.
func TestHouseholdAssetPayments_MemberViewPrivateAssetAndReportsOnly(t *testing.T) {
	a, db := newApp(t), testutil.OpenTestDB(t)
	owner, partner := seedUser(t, db, "pay-owner"), seedUser(t, db, "pay-partner")
	a.family(t, owner, partner)
	usd := testutil.LookupUSDAssetID(t, db)
	fixedCat := householdFixedCategory(t, a)

	secret := householdAccount(t, a, owner, "SECRET Home", "fixed_asset", nil, "500000")
	sharedCar := householdAccount(t, a, owner, "Shared Car", "fixed_asset", nil, "20000")
	joint := householdAccount(t, a, owner, "Joint Checking", "checking", nil, "10000")
	reportsOnly := householdAccount(t, a, owner, "Summary Savings", "checking", nil, "10000")
	partnerCar := householdAccount(t, a, partner, "Partner Car", "fixed_asset", nil, "15000")
	partnerChecking := householdAccount(t, a, partner, "Partner Checking", "checking", nil, "10000")
	a.share(t, sharedCar, model.VisibilityFullRead)
	a.share(t, joint, model.VisibilityFullRead)
	a.share(t, reportsOnly, model.VisibilityReportsOnly)

	pay := func(acct *model.Account, asset *model.Account, amount, day, merchant string) {
		t.Helper()
		on, err := time.Parse(time.DateOnly, day)
		if err != nil {
			t.Fatal(err)
		}
		create(t, db, &model.Transaction{
			UserID: acct.UserID, AccountID: acct.ID, AssetID: usd, Kind: model.KindFlow, Source: "manual",
			Amount: decimal.RequireFromString(amount), TransactionDate: on, CategoryID: &fixedCat,
			FixedAssetAccountID: &asset.ID, MerchantName: &merchant,
		})
	}
	pay(joint, secret, "-5000", "2026-12-10", "Private Builder")
	pay(joint, sharedCar, "-3000", "2026-12-11", "Shared Dealer")
	pay(reportsOnly, secret, "-7000", "2026-12-12", "Hidden Builder")
	pay(partnerChecking, partnerCar, "-2000", "2026-12-13", "Partner Dealer")

	rangeQ := "from=2026-12-01&to=2027-01-01&interval=month"
	// The partner sees only their own asset and payment in their personal book.
	var personal service.ReportSummary
	personalBody := a.get(t, partner, "/reports/summary?"+rangeQ, &personal)
	if strings.Contains(personalBody, "SECRET Home") || strings.Contains(personalBody, "Shared Car") {
		t.Errorf("partner personal summary leaks owner asset: %s", personalBody)
	}
	personalFixed, ok := householdOutflow(personal.OtherOutflows, service.OutflowFixedAssets)
	if !ok || personalFixed.Amount != "2000" {
		t.Fatalf("partner personal fixed assets = %+v (%v), want 2000", personalFixed, ok)
	}
	if got := shareAmounts(personalFixed)["fixed_assets:asset:"+fmt.Sprint(partnerCar.ID)]; got != "2000" {
		t.Errorf("partner personal shares = %v, want Partner Car=2000", shareAmounts(personalFixed))
	}
	// The owner's own book shows every one of their assets by name and all
	// their payment rows, including the reports-only account.
	var own service.ReportSummary
	ownerBody := a.get(t, owner, "/reports/summary?"+rangeQ, &own)
	if !strings.Contains(ownerBody, "SECRET Home") || !strings.Contains(ownerBody, "Shared Car") {
		t.Errorf("owner personal summary misses own asset names: %s", ownerBody)
	}
	ownFixed, ok := householdOutflow(own.OtherOutflows, service.OutflowFixedAssets)
	if !ok || ownFixed.Amount != "15000" {
		t.Fatalf("owner personal fixed assets = %+v (%v), want 15000", ownFixed, ok)
	}
	if got := shareAmounts(ownFixed)["fixed_assets:asset:"+fmt.Sprint(secret.ID)]; got != "12000" {
		t.Errorf("owner personal SECRET Home share = %q, want 12000 (%v)", got, shareAmounts(ownFixed))
	}
	var ownDetail service.ReportDetails
	readJSON(t, a, owner, "/reports/transactions?direction=principal&group_key=fixed_assets&from=2026-12-01&to=2027-01-01", &ownDetail)
	if ownDetail.Total != 3 || ownDetail.AmountTotal != "15000" {
		t.Errorf("owner personal fixed assets detail = total %d amount %s, want 3/15000", ownDetail.Total, ownDetail.AmountTotal)
	}

	// The partner's household view counts the shared accounts' payments. The
	// private asset's name is replaced by Other fixed assets.
	var household service.ReportSummary
	body := a.get(t, partner, "/reports/summary?scope=household&"+rangeQ, &household)
	for _, forbidden := range []string{"SECRET Home", "Summary Savings", "Hidden Builder", "Partner Car"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("household summary leaks %q: %s", forbidden, body)
		}
	}
	if !strings.Contains(body, "Shared Car") || !strings.Contains(body, "Other fixed assets") {
		t.Errorf("household summary should name the shared asset and group the private one: %s", body)
	}
	fixed, ok := householdOutflow(household.OtherOutflows, service.OutflowFixedAssets)
	if !ok || fixed.Amount != "15000" || !fixed.Complete {
		t.Fatalf("household fixed assets = %+v (%v), want 15000 complete (5000+3000+7000)", fixed, ok)
	}
	shares := shareAmounts(fixed)
	if shares["fixed_assets:asset:"+fmt.Sprint(sharedCar.ID)] != "3000" || shares["fixed_assets:other"] != "12000" {
		t.Errorf("household shares = %v, want Shared Car=3000 and Other fixed assets=12000", shares)
	}
	for _, s := range fixed.Shares {
		if s.Key == "fixed_assets:other" && s.Name != "Other fixed assets" {
			t.Errorf("other share name = %q", s.Name)
		}
	}
	if household.Net != "-15000" || household.Spending != "0" || household.Income != "0" {
		t.Errorf("household summary net/spending/income = %s/%s/%s, want -15000/0/0", household.Net, household.Spending, household.Income)
	}

	// Insights Cash Flow matches the Reports household total and hides names.
	var steps []service.CashFlowStep
	cashBody := a.get(t, partner, "/dashboard/cash-flow?scope=household&from=2026-12-01&to=2027-01-01&interval=month", &steps)
	if strings.Contains(cashBody, "SECRET Home") || strings.Contains(cashBody, "Summary Savings") {
		t.Errorf("household cash flow leaks private information: %s", cashBody)
	}
	if len(steps) != 1 || steps[0].Net != "-15000" {
		t.Fatalf("household cash flow = %+v, want net -15000", steps)
	}
	cfFixed, ok := householdOutflow(steps[0].OtherOutflows, service.OutflowFixedAssets)
	if !ok || cfFixed.Amount != "15000" || shareAmounts(cfFixed)["fixed_assets:other"] != "12000" {
		t.Errorf("household cash flow fixed assets = %+v", cfFixed)
	}

	// Detail lists only the two Full read rows; the reports-only amount is
	// reported separately and its merchant/account are not shown.
	var detail service.ReportDetails
	detailBody := readJSON(t, a, partner, "/reports/transactions?scope=household&direction=principal&group_key=fixed_assets&from=2026-12-01&to=2027-01-01", &detail)
	for _, forbidden := range []string{"SECRET Home", "Summary Savings", "Hidden Builder"} {
		if strings.Contains(detailBody, forbidden) {
			t.Errorf("household detail leaks %q: %s", forbidden, detailBody)
		}
	}
	if detail.Total != 2 || len(detail.Data) != 2 || detail.AmountTotal != "15000" ||
		detail.ReportsOnlyAmount == nil || *detail.ReportsOnlyAmount != "7000" {
		t.Errorf("household fixed assets detail = total %d rows %d amount %s reports-only %v, want 2/2/15000/7000",
			detail.Total, len(detail.Data), detail.AmountTotal, detail.ReportsOnlyAmount)
	}
}
