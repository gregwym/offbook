package household_test

import (
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func householdAccount(t *testing.T, a *app, userID int64, name, kind string, link *int64, balance string) *model.Account {
	t.Helper()
	acct := seedAccount(t, a.db, userID, name)
	updates := map[string]any{"account_type": kind}
	if kind == "loan" && link != nil {
		updates["unsecured"] = false
	}
	if err := a.db.Model(acct).Updates(updates).Error; err != nil {
		t.Fatal(err)
	}
	if link != nil {
		if err := a.db.Model(acct).Update("fixed_asset_account_id", *link).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := a.db.First(acct, acct.ID).Error; err != nil {
		t.Fatal(err)
	}
	hold(t, a.db, acct, testutil.LookupUSDAssetID(t, a.db), balance)
	return acct
}

func allocationLookup(t *testing.T, a *app, userID int64, kind string) (string, bool) {
	t.Helper()
	var rows []service.KindValue
	a.get(t, userID, "/dashboard/allocation?scope=household", &rows)
	for _, row := range rows {
		if row.Kind == kind {
			return row.Value, true
		}
	}
	return "", false
}

func allocationValue(t *testing.T, a *app, userID int64, kind string) string {
	t.Helper()
	value, ok := allocationLookup(t, a, userID, kind)
	if !ok {
		t.Fatalf("no %s allocation", kind)
	}
	return value
}

// A shared loan pointing at a private asset counts only the loan in the
// household's numbers, as Debt; the private asset is not visible and the loan
// does not reduce it (#1357).
func TestHouseholdFixedAssets_SharedLoanPrivateAsset(t *testing.T) {
	a, db := newApp(t), testutil.OpenTestDB(t)
	owner, partner := seedUser(t, db, "asset-owner"), seedUser(t, db, "asset-partner")
	a.family(t, owner, partner)
	usd := testutil.LookupUSDAssetID(t, db)

	home := householdAccount(t, a, owner, "SECRET Home", "fixed_asset", nil, "500000")
	loan := householdAccount(t, a, owner, "Shared Mortgage", "loan", &home.ID, "-300000")
	checking := householdAccount(t, a, owner, "Joint Checking", "checking", nil, "10000")
	a.share(t, loan, model.VisibilityFullRead)
	a.share(t, checking, model.VisibilityFullRead)

	for _, path := range reportPaths {
		var ignored any
		body := a.get(t, partner, shared(path), &ignored)
		for _, forbidden := range []string{"SECRET Home", "500000"} {
			if strings.Contains(body, forbidden) {
				t.Errorf("%s exposes private asset %q: %s", path, forbidden, body)
			}
		}
	}
	for _, reader := range []int64{owner, partner} {
		var summary service.DashboardSummary
		a.get(t, reader, "/dashboard/summary?scope=household", &summary)
		if summary.NetWorth != "-290000" || summary.AccountCount != 2 {
			t.Errorf("summary for %d = net worth %s accounts %d, want -290000/2", reader, summary.NetWorth, summary.AccountCount)
		}
		if got := allocationValue(t, a, reader, model.AllocationKindDebt); got != "-300000" {
			t.Errorf("Debt allocation for %d = %s, want -300000 (shared loan only)", reader, got)
		}
		if got, ok := allocationLookup(t, a, reader, model.AllocationKindFixedAssets); ok {
			t.Errorf("Fixed assets allocation for %d = %s, want absent (private asset)", reader, got)
		}
		if got := allocationValue(t, a, reader, "fiat"); got != "10000" {
			t.Errorf("Cash allocation for %d = %s, want 10000", reader, got)
		}
		var accounts []service.AccountBalance
		a.get(t, reader, "/dashboard/accounts?scope=household", &accounts)
		for _, acct := range accounts {
			if acct.Name == "SECRET Home" || acct.Balance == "500000" {
				t.Errorf("household accounts for %d include private asset: %+v", reader, acct)
			}
		}
	}
	_ = usd
}

// A shared asset whose loan is private shows only the asset. Neither the
// loan's name nor its balance is visible, and household totals count only
// the asset.
func TestHouseholdFixedAssets_SharedAssetPrivateLoan(t *testing.T) {
	a, db := newApp(t), testutil.OpenTestDB(t)
	owner, partner := seedUser(t, db, "asset-owner2"), seedUser(t, db, "asset-partner2")
	a.family(t, owner, partner)

	home := householdAccount(t, a, owner, "Home", "fixed_asset", nil, "500000")
	householdAccount(t, a, owner, "SECRET Mortgage", "loan", &home.ID, "-300000")
	checking := householdAccount(t, a, owner, "Joint Checking", "checking", nil, "10000")
	a.share(t, home, model.VisibilityFullRead)
	a.share(t, checking, model.VisibilityFullRead)

	for _, path := range reportPaths {
		var ignored any
		body := a.get(t, partner, shared(path), &ignored)
		for _, forbidden := range []string{"SECRET Mortgage", "-300000", "300000"} {
			if strings.Contains(body, forbidden) {
				t.Errorf("%s exposes private loan %q: %s", path, forbidden, body)
			}
		}
	}
	for _, reader := range []int64{owner, partner} {
		var summary service.DashboardSummary
		a.get(t, reader, "/dashboard/summary?scope=household", &summary)
		if summary.NetWorth != "510000" || summary.AccountCount != 2 {
			t.Errorf("summary for %d = net worth %s accounts %d, want 510000/2", reader, summary.NetWorth, summary.AccountCount)
		}
		if got := allocationValue(t, a, reader, model.AllocationKindFixedAssets); got != "500000" {
			t.Errorf("Fixed assets allocation for %d = %s, want 500000 (shared asset only)", reader, got)
		}
		if got := allocationValue(t, a, reader, "fiat"); got != "10000" {
			t.Errorf("Cash allocation for %d = %s, want 10000", reader, got)
		}
		if got, ok := allocationLookup(t, a, reader, model.AllocationKindDebt); ok {
			t.Errorf("Debt allocation for %d = %s, want absent (private loan)", reader, got)
		}
	}
}

// Shared asset and shared loan linked to it stay together in Fixed assets;
// Cash is only the shared checking account.
func TestHouseholdFixedAssets_SharedAssetAndLoan(t *testing.T) {
	a, db := newApp(t), testutil.OpenTestDB(t)
	owner, partner := seedUser(t, db, "asset-owner3"), seedUser(t, db, "asset-partner3")
	a.family(t, owner, partner)

	home := householdAccount(t, a, owner, "Home", "fixed_asset", nil, "500000")
	loan := householdAccount(t, a, owner, "Shared Mortgage", "loan", &home.ID, "-300000")
	checking := householdAccount(t, a, owner, "Joint Checking", "checking", nil, "10000")
	a.share(t, home, model.VisibilityFullRead)
	a.share(t, loan, model.VisibilityFullRead)
	a.share(t, checking, model.VisibilityFullRead)

	for _, reader := range []int64{owner, partner} {
		if got := allocationValue(t, a, reader, model.AllocationKindFixedAssets); got != "200000" {
			t.Errorf("Fixed assets allocation for %d = %s, want 200000", reader, got)
		}
		if got := allocationValue(t, a, reader, "fiat"); got != "10000" {
			t.Errorf("Cash allocation for %d = %s, want 10000", reader, got)
		}
		if got, ok := allocationLookup(t, a, reader, model.AllocationKindDebt); ok {
			t.Errorf("Debt allocation for %d = %s, want absent", reader, got)
		}
	}
}
