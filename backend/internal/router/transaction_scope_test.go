package router_test

import (
	"context"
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
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

func TestTransactionList_AccountAssetScope(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	token := fmt.Sprintf("scope-%d", time.Now().UnixNano())
	assets := repository.NewAssetRepository(db)
	cash, err := assets.EnsureBySymbolKind(ctx, "USD", model.AssetKindFiat, "USD")
	check(err)
	stock, err := assets.EnsureBySymbolKind(ctx, token, model.AssetKindEquity, "Sample shares")
	check(err)
	coin, err := assets.EnsureBySymbolKind(ctx, token, model.AssetKindCrypto, "Sample token")
	check(err)
	hash, err := auth.HashPassword("synthetic-history-test-password")
	check(err)
	owner := model.User{Email: token + "@example.test", PasswordHash: hash, PrimaryCurrencyAssetID: cash.ID}
	member := model.User{Email: token + "-member@example.test", PasswordHash: hash, PrimaryCurrencyAssetID: cash.ID}
	check(db.Create(&owner).Error)
	check(db.Create(&member).Error)
	household := model.Household{Name: token}
	check(db.Create(&household).Error)
	t.Cleanup(func() {
		for _, row := range []any{&model.AccountShare{}, &model.HouseholdMember{}} {
			if err := db.Unscoped().Where("household_id = ?", household.ID).Delete(row).Error; err != nil {
				t.Error(err)
			}
		}
		for _, row := range []any{&model.Session{}, &model.Transaction{}, &model.Account{}} {
			if err := db.Unscoped().Where("user_id IN ?", []int64{owner.ID, member.ID}).Delete(row).Error; err != nil {
				t.Error(err)
			}
		}
		check(db.Unscoped().Delete(&household).Error)
		check(db.Unscoped().Delete(&owner).Error)
		check(db.Unscoped().Delete(&member).Error)
		check(db.Unscoped().Delete(stock).Error)
		check(db.Unscoped().Delete(coin).Error)
	})

	newAccount := func(name string) model.Account {
		account := model.Account{UserID: owner.ID, Name: name, InstitutionSlug: "synthetic", AccountType: "investment", PrimaryQuoteAssetID: cash.ID}
		check(db.Create(&account).Error)
		return account
	}
	portfolio, other := newAccount("First portfolio"), newAccount("Second portfolio")
	check(db.Create(&model.HouseholdMember{HouseholdID: household.ID, UserID: owner.ID, Role: model.RoleOwner, JoinedAt: time.Now()}).Error)
	check(db.Create(&model.HouseholdMember{HouseholdID: household.ID, UserID: member.ID, Role: model.RoleViewOnly, JoinedAt: time.Now()}).Error)
	check(db.Create(&model.AccountShare{HouseholdID: household.ID, AccountID: portfolio.ID, Visibility: model.VisibilityBalanceOnly}).Error)

	repo := repository.NewTransactionRepository(db)
	trade := func(accountID, assetID int64, desc string, daysAgo int) (*model.Transaction, *model.Transaction) {
		day := time.Now().UTC().AddDate(0, 0, -daysAgo)
		a := &model.Transaction{UserID: owner.ID, AccountID: accountID, AssetID: assetID, Kind: model.KindTradeLeg, Amount: decimal.NewFromInt(4), Source: "plaid", TransactionDate: day, Description: &desc}
		b := &model.Transaction{UserID: owner.ID, AccountID: accountID, AssetID: cash.ID, Kind: model.KindTradeLeg, Amount: decimal.NewFromInt(-50), Source: "plaid", TransactionDate: day, Description: &desc}
		check(repo.CreateTradePair(ctx, a, b))
		return a, b
	}
	first, firstCash := trade(portfolio.ID, stock.ID, "First share trade", 1)
	second, _ := trade(portfolio.ID, stock.ID, "Second share trade", 2)
	coinLeg, _ := trade(portfolio.ID, coin.ID, "Same symbol token trade", 1)
	trade(other.ID, stock.ID, "Other account share trade", 1)
	cashMemo := "Unpaired cash movement"
	check(repo.Create(ctx, &model.Transaction{UserID: owner.ID, AccountID: portfolio.ID, AssetID: cash.ID, Kind: model.KindFlow, Amount: decimal.NewFromInt(20), TransactionDate: time.Now(), Source: "manual", Description: &cashMemo}))

	api := router.New(config.Config{SessionSecret: "isolated-transaction-scope-test"}, db)
	request := func(method, path, body string, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		api.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, want, res.Body)
		}
		return res
	}
	signin := func(user model.User) *http.Cookie {
		return request("POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":"synthetic-history-test-password"}`, user.Email), nil, 200).Result().Cookies()[0]
	}
	ownerSession, memberSession := signin(owner), signin(member)
	query := func(assetID int64) string {
		return fmt.Sprintf("/transactions?account_id=%d&asset_id=%d", portfolio.ID, assetID)
	}
	list := func(path string, session *http.Cookie, wantTotal int) []model.Transaction {
		t.Helper()
		res := request("GET", path, "", session, 200)
		var result struct {
			Data  []model.Transaction
			Total int
		}
		check(json.Unmarshal(res.Body.Bytes(), &result))
		if result.Total != wantTotal {
			t.Fatalf("%s: got total %d, want %d", path, result.Total, wantTotal)
		}
		return result.Data
	}

	rows := list(query(stock.ID)+"&limit=1", ownerSession, 2)
	if len(rows) != 1 || rows[0].ID != first.ID || rows[0].TransferPair == nil || rows[0].TransferPair.ID != firstCash.ID {
		t.Fatalf("first page should show one share trade with its cash leg: %+v", rows)
	}
	rows = list(query(stock.ID)+"&limit=1&offset=1", ownerSession, 2)
	if len(rows) != 1 || rows[0].ID != second.ID {
		t.Fatalf("second page should show the earlier share trade: %+v", rows)
	}
	rows = list(query(coin.ID), ownerSession, 1)
	if len(rows) != 1 || rows[0].ID != coinLeg.ID {
		t.Fatalf("matching symbol should still resolve the exact token id: %+v", rows)
	}
	rows = list(query(cash.ID)+"&search=First+share", ownerSession, 1)
	if len(rows) != 1 || rows[0].ID != firstCash.ID || rows[0].TransferPair == nil || rows[0].TransferPair.ID != first.ID {
		t.Fatalf("cash view should show the cash leg with its related security: %+v", rows)
	}
	list(query(coin.ID)+"&search=Unpaired", ownerSession, 0)
	list(query(cash.ID)+"&search=Unpaired", ownerSession, 1)
	if rows := list(query(stock.ID), memberSession, 0); len(rows) != 0 {
		t.Fatal("balance-only share exposed transaction rows")
	}
	request("GET", fmt.Sprintf("/accounts/%d", portfolio.ID), "", memberSession, 404)
	request("PATCH", fmt.Sprintf("/transactions/%d", first.ID), `{"notes":"not mine"}`, memberSession, 404)
	request("GET", "/transactions?asset_id=1", "", ownerSession, 400)
	request("GET", fmt.Sprintf("/transactions?account_id=%d&asset_id=", portfolio.ID), "", ownerSession, 400)
}
