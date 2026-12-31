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

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestHouseholdSharedBalanceDate_TransactionOnlySync(t *testing.T) {
	ctx := context.Background()
	a := newApp(t)
	db := a.db
	owner := seedUser(t, db, "review739-owner")
	reader := seedUser(t, db, "review739-reader")
	a.family(t, owner, reader)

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
		hold(t, db, account, usd, "200")
		a.share(t, account, model.VisibilityReportsOnly)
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

	var transactionRequests atomic.Int32
	// What the bank says each account holds. Nothing at first.
	reported := map[string]any{}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/accounts/get" {
			accounts := []map[string]any{}
			for _, id := range []string{checkedPlaidID, uncheckedPlaidID} {
				accounts = append(accounts, map[string]any{"account_id": id, "name": id, "type": "depository", "subtype": "checking",
					"balances": map[string]any{"current": reported[id], "iso_currency_code": "USD"}})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"accounts": accounts, "request_id": "synthetic-provider",
				"item": map[string]any{"item_id": itemID, "products": []string{"transactions"}, "consented_products": []string{"transactions"}}})
			return
		}
		if r.URL.Path != "/transactions/sync" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		transactionRequests.Add(1)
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
		repository.NewPlaidSyncErrorRepository(db), assets, positions, db)

	handler.NewPlaidHandler(svc, "sandbox").Register(a.api)

	type summary struct {
		ID        int64  `json:"account_id"`
		Balance   string `json:"balance"`
		CheckedOn string `json:"balance_checked_on"`
	}
	read := func() map[int64]summary {
		t.Helper()
		var data []summary
		a.get(t, reader, "/dashboard/accounts?scope=household", &data)
		rows := make(map[int64]summary)
		for _, row := range data {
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
	a.send(t, owner, http.MethodPost, "/plaid/items/"+itemID+"/sync", "")
	if transactionRequests.Load() != 1 {
		t.Fatalf("asked for transactions %d times", transactionRequests.Load())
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

	// A balance the bank does report sets the date, also when it is zero.
	reported[checkedPlaidID], reported[uncheckedPlaidID] = 190.01, 0
	a.send(t, owner, http.MethodPost, "/plaid/items/"+itemID+"/sync", "")
	today := time.Now().Format(time.DateOnly)
	want[checked.ID] = summary{checked.ID, "190.01", today}
	want[unchecked.ID] = summary{unchecked.ID, "0", today}
	if after := read(); !reflect.DeepEqual(after, want) {
		t.Fatalf("after a reported balance: got %+v, want %+v", after, want)
	}
	// Later refreshes without a balance leave that date alone.
	const reportDay = "2026-12-02"
	if err := db.Model(&model.AccountBalanceObservation{}).Where("user_id = ? AND source = 'plaid'", owner).
		Update("as_of", time.Date(2026, 12, 2, 12, 0, 0, 0, time.Local)).Error; err != nil {
		t.Fatal(err)
	}
	clear(reported)
	a.send(t, owner, http.MethodPost, "/plaid/items/"+itemID+"/sync", "")
	want[checked.ID] = summary{checked.ID, "190.01", reportDay}
	want[unchecked.ID] = summary{unchecked.ID, "0", reportDay}
	if after := read(); !reflect.DeepEqual(after, want) {
		t.Fatalf("after a refresh without balances: got %+v, want %+v", after, want)
	}
	a.share(t, checked, model.VisibilityPrivate)
	delete(want, checked.ID)
	if after := read(); !reflect.DeepEqual(after, want) {
		t.Fatalf("after removing share: got %+v, want %+v", after, want)
	}
}
