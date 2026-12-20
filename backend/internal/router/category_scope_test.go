package router_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestCategoryScopeLifecycle covers the instance-wide shared catalog:
// two households and an unhoused account see one catalog, leaving/rejoining a
// household changes nothing, an admin edit is immediately global, ordinary
// members cannot forge maintenance requests, family budgets can use a shared
// custom category, and category visibility never widens ledger reads.
func TestCategoryScopeLifecycle(t *testing.T) {
	db := openTestDB(t).Begin()
	t.Cleanup(func() { db.Rollback() })
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	password := "synthetic-shared-category-pass"
	hash, err := auth.HashPassword(password)
	check(err)
	usd := testutil.LookupUSDAssetID(t, db)
	stamp := time.Now().UnixNano()
	mkUser := func(label string, admin bool) model.User {
		u := model.User{
			Email:        fmt.Sprintf("scope-%s-%d@example.test", label, stamp),
			PasswordHash: hash, IsAdmin: admin,
			PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
		}
		check(db.Create(&u).Error)
		return u
	}
	admin := mkUser("admin", true)
	alice := mkUser("alice", false)
	bob := mkUser("bob", false)
	carol := mkUser("carol", false)

	mkHousehold := func(name string, owner model.User) model.Household {
		hh := model.Household{Name: fmt.Sprintf("%s-%d", name, stamp)}
		check(db.Create(&hh).Error)
		check(db.Create(&model.HouseholdMember{HouseholdID: hh.ID, UserID: owner.ID, Role: model.RoleOwner, JoinedAt: time.Now()}).Error)
		return hh
	}
	houseA := mkHousehold("scope-house-a", alice)
	houseB := mkHousehold("scope-house-b", bob)

	app := router.New(config.Config{SessionSecret: "synthetic-category-scope-session"}, db)
	request := func(method, path, body string, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		app.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, res.Code, want, res.Body)
		}
		return res
	}
	login := func(u model.User) *http.Cookie {
		w := request("POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":%q}`, u.Email, password), nil, http.StatusOK)
		return w.Result().Cookies()[0]
	}
	adminCookie, aliceCookie, bobCookie, carolCookie := login(admin), login(alice), login(bob), login(carol)
	decode := func(rec *httptest.ResponseRecorder, out any) {
		t.Helper()
		raw := struct {
			Data json.RawMessage `json:"data"`
		}{}
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatalf("decode envelope %s: %v", rec.Body, err)
		}
		if err := json.Unmarshal(raw.Data, out); err != nil {
			t.Fatalf("decode data %s: %v", raw.Data, err)
		}
	}

	// /me exposes the current server-side administrator flag.
	for _, tc := range []struct {
		cookie *http.Cookie
		admin  bool
	}{{adminCookie, true}, {aliceCookie, false}, {carolCookie, false}} {
		var me struct {
			IsAdmin bool `json:"is_admin"`
		}
		rec := request("GET", "/me", "", tc.cookie, http.StatusOK)
		decode(rec, &me)
		if me.IsAdmin != tc.admin {
			t.Fatalf("/me is_admin=%v want %v: %s", me.IsAdmin, tc.admin, rec.Body)
		}
	}

	// Admin creates a shared parent and child once.
	var parent, child struct {
		ID       int64  `json:"id"`
		UserID   *int64 `json:"user_id"`
		ParentID *int64 `json:"parent_id"`
		Name     string `json:"name"`
		Slug     string `json:"slug"`
	}
	decode(request("POST", "/categories", `{"name":"Shared Host"}`, adminCookie, http.StatusCreated), &parent)
	decode(request("POST", "/categories", fmt.Sprintf(`{"name":"Shared Child","parent_id":%d}`, parent.ID), adminCookie, http.StatusCreated), &child)
	if parent.ID == 0 || child.ParentID == nil || *child.ParentID != parent.ID {
		t.Fatalf("created parent=%+v child=%+v", parent, child)
	}

	listNames := func(cookie *http.Cookie) map[int64]string {
		t.Helper()
		rec := request("GET", "/categories", "", cookie, http.StatusOK)
		var out struct {
			Data []struct {
				ID       int64  `json:"id"`
				Name     string `json:"name"`
				ParentID *int64 `json:"parent_id"`
			} `json:"data"`
		}
		check(json.Unmarshal(rec.Body.Bytes(), &out))
		got := map[int64]string{}
		for _, c := range out.Data {
			got[c.ID] = c.Name
		}
		return got
	}
	// Every account, in either household or with no household, sees the same catalog.
	for _, cookie := range []*http.Cookie{aliceCookie, bobCookie, carolCookie} {
		got := listNames(cookie)
		if got[parent.ID] != "Shared Host" || got[child.ID] != "Shared Child" {
			t.Fatalf("shared catalog missing admin-created categories: %v", got)
		}
	}

	// Leaving and rejoining a household (or moving between households) does
	// not change category visibility or require migration.
	check(db.Model(&model.HouseholdMember{}).Where("household_id = ? AND user_id = ?", houseA.ID, alice.ID).
		Update("left_at", time.Now().Add(-time.Hour)).Error)
	if got := listNames(aliceCookie); got[parent.ID] != "Shared Host" {
		t.Fatalf("catalog changed after leaving household: %v", got)
	}
	check(db.Model(&model.HouseholdMember{}).Where("household_id = ? AND user_id = ?", houseA.ID, alice.ID).
		Update("left_at", nil).Error)
	if got := listNames(aliceCookie); got[child.ID] != "Shared Child" {
		t.Fatalf("catalog changed after rejoining household: %v", got)
	}

	// An admin rename/move is immediately visible to all accounts with the same ID.
	decode(request("PATCH", fmt.Sprintf("/categories/%d", parent.ID), `{"name":"Shared Host Renamed"}`, adminCookie, http.StatusOK), &parent)
	var moved struct {
		ID       int64  `json:"id"`
		ParentID *int64 `json:"parent_id"`
		Name     string `json:"name"`
	}
	decode(request("PATCH", fmt.Sprintf("/categories/%d", child.ID), `{"parent_id":null}`, adminCookie, http.StatusOK), &moved)
	if moved.ParentID != nil || moved.Name != "Shared Child" || moved.ID != child.ID {
		t.Fatalf("move response=%+v", moved)
	}
	for _, cookie := range []*http.Cookie{aliceCookie, bobCookie, carolCookie} {
		got := listNames(cookie)
		if got[parent.ID] != "Shared Host Renamed" || got[child.ID] != "Shared Child" {
			t.Fatalf("renamed/moved catalog not global: %v", got)
		}
	}

	// Ordinary members cannot forge maintenance requests through any write verb.
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/categories", `{"name":"Forged Category"}`},
		{"PATCH", fmt.Sprintf("/categories/%d", parent.ID), `{"name":"Forged Rename"}`},
		{"PATCH", fmt.Sprintf("/categories/%d", child.ID), fmt.Sprintf(`{"parent_id":%d}`, parent.ID)},
		{"DELETE", fmt.Sprintf("/categories/%d?replace_with=none", child.ID), ""},
	} {
		rec := request(tc.method, tc.path, tc.body, aliceCookie, http.StatusForbidden)
		if !strings.Contains(rec.Body.String(), "CATEGORY_ADMIN_REQUIRED") {
			t.Fatalf("forged %s %s body=%s", tc.method, tc.path, rec.Body)
		}
	}
	request("GET", fmt.Sprintf("/categories/%d/usage", parent.ID), "", aliceCookie, http.StatusForbidden)
	// The forged requests changed nothing.
	if got := listNames(carolCookie); got[parent.ID] != "Shared Host Renamed" || got[child.ID] != "Shared Child" {
		t.Fatalf("forged writes changed catalog: %v", got)
	}

	// A household budget can select the shared custom category.
	sharedBudget := request("POST", fmt.Sprintf("/households/%d/shared-budgets", houseA.ID),
		fmt.Sprintf(`{"category_id":%d,"period":"monthly","amount":"250"}`, child.ID), aliceCookie, http.StatusCreated)
	if !strings.Contains(sharedBudget.Body.String(), fmt.Sprintf(`"category_id":%d`, child.ID)) {
		t.Fatalf("shared budget did not keep shared category: %s", sharedBudget.Body)
	}

	// Shared category visibility never widens ledger reads: each account sees
	// only its own transactions for the same category.
	mkAccount := func(u model.User, name string) model.Account {
		a := model.Account{UserID: u.ID, Name: name, InstitutionSlug: "fixture", AccountType: "checking",
			PrimaryQuoteAssetID: usd, IsActive: true}
		check(db.Create(&a).Error)
		return a
	}
	aliceAcct, bobAcct := mkAccount(alice, "Alice Checking"), mkAccount(bob, "Bob Checking")
	mkTxn := func(u model.User, a model.Account, desc string) model.Transaction {
		row := model.Transaction{
			UserID: u.ID, AccountID: a.ID, AssetID: usd, CategoryID: &child.ID,
			Amount: decimal.NewFromInt(-42), Description: new(desc), Source: "manual",
			TransactionDate: time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC),
		}
		check(db.Create(&row).Error)
		return row
	}
	mkTxn(alice, aliceAcct, "Alice private merchant")
	mkTxn(bob, bobAcct, "Bob private merchant")
	transactions := func(cookie *http.Cookie) []model.Transaction {
		t.Helper()
		rec := request("GET", fmt.Sprintf("/transactions?category_id=%d", child.ID), "", cookie, http.StatusOK)
		var out struct {
			Data []model.Transaction `json:"data"`
		}
		check(json.Unmarshal(rec.Body.Bytes(), &out))
		return out.Data
	}
	aliceRows, bobRows := transactions(aliceCookie), transactions(bobCookie)
	if len(aliceRows) != 1 || aliceRows[0].UserID != alice.ID || len(bobRows) != 1 || bobRows[0].UserID != bob.ID {
		t.Fatalf("transaction scope leaked: alice=%+v bob=%+v", aliceRows, bobRows)
	}
	// Admin impact view reports counts only, never another owner's ledger rows.
	var usage struct {
		Transactions int64 `json:"transactions"`
	}
	decode(request("GET", fmt.Sprintf("/categories/%d/usage", child.ID), "", adminCookie, http.StatusOK), &usage)
	if usage.Transactions != 2 {
		t.Fatalf("global usage transactions=%d want 2", usage.Transactions)
	}
	// Both unrelated households remain distinct, and their shared category
	// catalog still matches; shared taxonomy never joins their ledgers.
	if houseB.ID == houseA.ID {
		t.Fatal("households collided")
	}
	// Role categories keep their accounting role after rename and cannot be deleted.
	var transfer struct {
		ID   int64  `json:"id"`
		Slug string `json:"slug"`
	}
	var allCats struct {
		Data []model.Category `json:"data"`
	}
	check(json.Unmarshal(request("GET", "/categories", "", adminCookie, http.StatusOK).Body.Bytes(), &allCats))
	for _, c := range allCats.Data {
		if c.Slug == "transfer" {
			transfer.ID, transfer.Slug = c.ID, c.Slug
		}
	}
	if transfer.ID == 0 {
		t.Fatal("seeded transfer category missing")
	}
	decode(request("PATCH", fmt.Sprintf("/categories/%d", transfer.ID), `{"name":"Transfers"}`, adminCookie, http.StatusOK), &transfer)
	if transfer.Slug != "transfer" || transfer.ID == 0 {
		t.Fatalf("renamed role=%+v", transfer)
	}
	request("DELETE", fmt.Sprintf("/categories/%d?replace_with=none", transfer.ID), "", adminCookie, http.StatusConflict)
	decode(request("PATCH", fmt.Sprintf("/categories/%d", transfer.ID), `{"name":"Transfer"}`, adminCookie, http.StatusOK), &transfer)
}
