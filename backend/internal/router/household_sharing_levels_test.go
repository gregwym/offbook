package router_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestHouseholdSharingLevels_MemberCannotWrite refuses every account and
// transaction write a household member aims at the owner's records: the API
// answers outside 2xx and the account, transaction and share stay unchanged.
func TestHouseholdSharingLevels_MemberCannotWrite(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	token := fmt.Sprintf("sharelevels-%d", time.Now().UnixNano())
	assets := repository.NewAssetRepository(db)
	cash, err := assets.EnsureBySymbolKind(ctx, "USD", model.AssetKindFiat, "USD")
	check(err)
	hash, err := testutil.PasswordHash("synthetic-sharing-test-password")
	check(err)
	owner := model.User{Email: token + "@example.test", PasswordHash: hash, PrimaryCurrencyAssetID: cash.ID}
	member := model.User{Email: token + "-member@example.test", PasswordHash: hash, PrimaryCurrencyAssetID: cash.ID}
	check(db.Create(&owner).Error)
	check(db.Create(&member).Error)
	home := model.Household{Name: token}
	check(db.Create(&home).Error)
	account := model.Account{UserID: owner.ID, Name: "Owner Shared", InstitutionSlug: "synthetic", AccountType: "checking", PrimaryQuoteAssetID: cash.ID, IsActive: true}
	check(db.Create(&account).Error)
	desc := "Owner entry"
	txn := model.Transaction{UserID: owner.ID, AccountID: account.ID, AssetID: cash.ID, Kind: model.KindFlow,
		Amount: decimal.NewFromInt(-25), TransactionDate: time.Now().UTC(), Source: "manual", Description: &desc}
	check(db.Create(&txn).Error)
	check(db.Create(&model.HouseholdMember{HouseholdID: home.ID, UserID: owner.ID, Role: model.RoleOwner, JoinedAt: time.Now()}).Error)
	check(db.Create(&model.HouseholdMember{HouseholdID: home.ID, UserID: member.ID, Role: model.RoleContributor, JoinedAt: time.Now()}).Error)
	check(db.Create(&model.AccountShare{HouseholdID: home.ID, AccountID: account.ID, Visibility: model.VisibilityReportsOnly}).Error)
	t.Cleanup(func() {
		for _, row := range []any{&model.AccountShare{}, &model.HouseholdMember{}} {
			_ = db.Unscoped().Where("household_id = ?", home.ID).Delete(row).Error
		}
		for _, row := range []any{&model.Session{}, &model.Transaction{}, &model.Account{}} {
			_ = db.Unscoped().Where("user_id IN ?", []int64{owner.ID, member.ID}).Delete(row).Error
		}
		_ = db.Unscoped().Delete(&home).Error
		_ = db.Unscoped().Delete(&owner).Error
		_ = db.Unscoped().Delete(&member).Error
	})

	api := router.New(config.Config{SessionSecret: "sharing-levels-router-test"}, db)
	do := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		api.ServeHTTP(res, req)
		return res
	}
	signin := func(email string) *http.Cookie {
		t.Helper()
		res := do("POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":"synthetic-sharing-test-password"}`, email), nil)
		if res.Code != http.StatusOK {
			t.Fatalf("sign in: %d %s", res.Code, res.Body)
		}
		return res.Result().Cookies()[0]
	}
	memberCookie := signin(member.Email)

	accountPath := fmt.Sprintf("/accounts/%d", account.ID)
	txnPath := fmt.Sprintf("/transactions/%d", txn.ID)
	writes := []struct{ method, path, body string }{
		{"PATCH", accountPath, `{"name":"Changed by member"}`},
		{"DELETE", accountPath, ""},
		{"PATCH", accountPath + "/identity", `{"institution_name":"x"}`},
		{"POST", accountPath + "/balance", `{"balance":"999"}`},
		{"PUT", accountPath + "/holding-choice", `{}`},
		{"POST", "/transactions", fmt.Sprintf(`{"account_id":%d,"amount":"-5","transaction_date":"2026-12-01","source":"manual"}`, account.ID)},
		{"PATCH", txnPath, `{"notes":"changed by member","amount":"-999"}`},
		{"DELETE", txnPath, ""},
		{"PUT", txnPath + "/splits", `{"splits":[{"amount":"-5"}]}`},
		{"POST", "/transactions/bulk-edit", fmt.Sprintf(`{"ids":[%d],"account_id":%d}`, txn.ID, account.ID)},
		{"PUT", accountPath + "/shares", fmt.Sprintf(`{"household_id":%d,"visibility":"full_read"}`, home.ID)},
	}
	for _, w := range writes {
		res := do(w.method, w.path, w.body, memberCookie)
		if res.Code >= 200 && res.Code < 300 {
			t.Errorf("member %s %s succeeded: %d %s", w.method, w.path, res.Code, res.Body)
		}
	}

	var gotAccount model.Account
	check(db.First(&gotAccount, account.ID).Error)
	if gotAccount.Name != "Owner Shared" || !gotAccount.IsActive || gotAccount.UserID != owner.ID {
		t.Errorf("account changed by member: %+v", gotAccount)
	}
	var gotTxn model.Transaction
	check(db.First(&gotTxn, txn.ID).Error)
	if gotTxn.Amount.String() != "-25" || gotTxn.Notes != nil || gotTxn.UserID != owner.ID {
		t.Errorf("transaction changed by member: %+v", gotTxn)
	}
	var txnCount int64
	check(db.Model(&model.Transaction{}).Where("account_id = ?", account.ID).Count(&txnCount).Error)
	if txnCount != 1 {
		t.Errorf("transactions on owner account = %d, want 1", txnCount)
	}
	var shares []model.AccountShare
	check(db.Where("account_id = ?", account.ID).Find(&shares).Error)
	if len(shares) != 1 || shares[0].Visibility != model.VisibilityReportsOnly {
		t.Errorf("shares changed by member: %+v", shares)
	}
}
