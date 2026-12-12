package household_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestHouseholdSharedBalanceDate_TransactionOnlySync(t *testing.T) {
	ctx := context.Background()
	agg, db := newAggregator(t)
	owner := seedUser(t, db, "review739-owner")
	reader := seedUser(t, db, "review739-reader")
	family := seedHouseholdRow(t, db, owner, "Review shared balances", 30)
	addMember(t, db, family.ID, owner, model.RoleOwner, nil)
	addMember(t, db, family.ID, reader, model.RoleContributor, nil)

	usd := testutil.LookupUSDAssetID(t, db)
	const itemID = "review-only-transactions"
	const checkedPlaidID = "review-checked"
	const uncheckedPlaidID = "review-unchecked"
	checked := seedAccount(t, db, owner, "Previously checked")
	unchecked := seedAccount(t, db, owner, "Never checked")
	for _, row := range []struct {
		account *model.Account
		plaidID string
	}{{checked, checkedPlaidID}, {unchecked, uncheckedPlaidID}} {
		account := row.account
		if err := db.Model(account).Updates(map[string]any{
			"account_type": "checking", "plaid_item_id": itemID,
			"plaid_account_id": row.plaidID, "primary_quote_asset_id": usd,
		}).Error; err != nil {
			t.Fatal(err)
		}
		// Both shared positions were backed by real entries before sync.
		seed := model.Transaction{UserID: owner, AccountID: account.ID, AssetID: usd, Amount: decimal.NewFromInt(200), Kind: model.KindFlow, Source: "manual", TransactionDate: time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)}
		if err := db.Create(&seed).Error; err != nil {
			t.Fatal(err)
		}
		upsertPosition(t, db, owner, account.ID, usd, "200")
		setShare(t, db, account.ID, family.ID, model.VisibilityBalanceOnly)
	}
	t.Cleanup(func() {
		for _, record := range []any{&model.Transaction{}, &model.AccountBalanceObservation{}, &model.PlaidItem{}} {
			if err := db.Unscoped().Where("user_id = ?", owner).Delete(record).Error; err != nil {
				t.Errorf("fixture cleanup: %v", err)
			}
		}
	})
	const previousDay = "2026-11-03"
	prior := &model.AccountBalanceObservation{
		UserID: owner, AccountID: checked.ID, AssetID: usd,
		AsOf: time.Date(2026, 11, 3, 18, 0, 0, 0, time.UTC), Source: "manual",
		ObservedQuantity: decimal.NewFromInt(200),
	}
	if err := db.Create(prior).Error; err != nil {
		t.Fatal(err)
	}

	var transactionRequests, balanceRequests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/transactions/sync" {
			balanceRequests.Add(1)
			t.Errorf("unexpected provider request: %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		transactionRequests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"added": []map[string]any{{
				"transaction_id": "review-debit", "account_id": checkedPlaidID, "amount": 9.99,
				"iso_currency_code": "USD", "name": "Synthetic debit",
				"date": "2026-12-01", "pending": false,
			}},
			"modified": []any{}, "removed": []any{}, "has_more": false,
			"next_cursor": "review-current", "request_id": "synthetic-provider",
		})
	}))
	t.Cleanup(provider.Close)
	client, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "mock", Secret: "mock", Env: provider.URL})
	if err != nil {
		t.Fatal(err)
	}
	box, err := crypto.NewSecretBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := box.Encrypt([]byte("synthetic-token"))
	if err != nil {
		t.Fatal(err)
	}
	items := repository.NewPlaidItemRepository(db)
	item := &model.PlaidItem{UserID: owner, PlaidItemID: itemID, Status: "active", AccessTokenEnc: encrypted}
	if err := items.Create(ctx, item); err != nil {
		t.Fatal(err)
	}
	accounts := repository.NewAccountRepository(db)
	positions := repository.NewPositionRepository(db)
	assets := repository.NewAssetRepository(db)
	txs := repository.NewTransactionRepository(db)
	svc := plaidsvc.NewService(client, box, items, accounts, txs,
		repository.NewPlaidSyncErrorRepository(db), assets, positions, nil, nil, db)

	router := gin.New()
	api := router.Group("/api/v1")
	handler.NewPlaidHandler(svc, "sandbox").Register(api)
	handler.NewHouseholdAggregatorHandler(agg, repository.NewHouseholdMemberRepository(db)).Register(api)

	request := func(user int64, method, path string) *httptest.ResponseRecorder {
		t.Helper()
		res := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		router.ServeHTTP(res, req.WithContext(auth.WithUser(ctx, user)))
		if res.Code != http.StatusOK {
			t.Fatalf("%s %s: HTTP %d %s", method, path, res.Code, res.Body.String())
		}
		return res
	}
	type summary struct {
		ID        int64  `json:"account_id"`
		Balance   string `json:"balance"`
		CheckedOn string `json:"balance_checked_on"`
	}
	read := func() map[int64]summary {
		t.Helper()
		res := request(reader, http.MethodGet, "/api/v1/h/insights/accounts")
		var result struct{ Data []summary }
		if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		rows := make(map[int64]summary)
		for _, row := range result.Data {
			rows[row.ID] = row
		}
		return rows
	}
	want := map[int64]summary{
		checked.ID:   {checked.ID, "200", previousDay},
		unchecked.ID: {unchecked.ID, "200", ""},
	}
	if before := read(); !reflect.DeepEqual(before, want) {
		t.Fatalf("before sync: got %+v, want %+v", before, want)
	}
	synced := request(owner, http.MethodPost, "/api/v1/plaid/items/"+itemID+"/sync-transactions")
	var result struct{ Data struct{ Inserted int } }
	if err := json.Unmarshal(synced.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Data.Inserted != 1 || transactionRequests.Load() != 1 || balanceRequests.Load() != 0 {
		t.Fatalf("inserted %d, provider requests: %d transactions, %d other", result.Data.Inserted, transactionRequests.Load(), balanceRequests.Load())
	}
	// The debit affects only its own account. Neither report date advances.
	want[checked.ID] = summary{checked.ID, "190.01", previousDay}
	if after := read(); !reflect.DeepEqual(after, want) {
		t.Fatalf("after transaction-only sync: got %+v, want %+v", after, want)
	}
	for _, acct := range []*model.Account{checked, unchecked} {
		fold, err := txs.FoldQuantity(ctx, owner, acct.ID, usd)
		if err != nil || !fold.Equal(decimal.RequireFromString(want[acct.ID].Balance)) {
			t.Fatalf("reconciled account %d: %s, err %v", acct.ID, fold, err)
		}
	}
	if err := db.Where("account_id = ? AND household_id = ?", checked.ID, family.ID).Delete(&model.AccountShare{}).Error; err != nil {
		t.Fatal(err)
	}
	delete(want, checked.ID)
	if after := read(); !reflect.DeepEqual(after, want) {
		t.Fatalf("after removing share: got %+v, want %+v", after, want)
	}
}
