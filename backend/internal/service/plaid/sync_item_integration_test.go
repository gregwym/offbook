package plaid_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

func TestBrokerageSyncReportsMissingHoldingsAndRecovery(t *testing.T) {
	g := openPlaidTestDB(t)
	ctx := context.Background()
	userID := seedPlaidTestUser(t, g)
	var bankCalls, holdingsCalls, investmentCalls atomic.Int64
	var balances atomic.Value
	var accountsFail, loginRequired atomic.Bool
	balances.Store(map[string]any{"current": nil, "available": 2100, "iso_currency_code": "USD"})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		failure := func(code string) {
			status := http.StatusBadRequest
			if code == "INTERNAL_SERVER_ERROR" {
				status = http.StatusInternalServerError
			}
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"error_type": "ITEM_ERROR", "error_code": code, "error_message": "synthetic failure", "request_id": "test"})
		}
		account := map[string]any{"account_id": "review-broker", "name": "Brokerage", "type": "investment", "subtype": "brokerage", "balances": balances.Load()}
		linkedAccounts := []any{account}
		products := []string{"investments"}
		if loginRequired.Load() {
			products = append(products, "transactions")
			linkedAccounts = append(linkedAccounts, map[string]any{
				"account_id": "review-checking", "name": "Checking", "type": "depository", "subtype": "checking",
				"balances": map[string]any{"current": 0, "iso_currency_code": "USD"},
			})
		}
		switch r.URL.Path {
		case "/accounts/get":
			if accountsFail.Load() {
				failure("INTERNAL_SERVER_ERROR")
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"accounts": linkedAccounts, "item": map[string]any{"item_id": "review", "products": products}, "request_id": "test"})
		case "/investments/holdings/get":
			holdingsCalls.Add(1)
			if loginRequired.Load() {
				failure("ITEM_LOGIN_REQUIRED")
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"accounts": []any{account}, "holdings": []any{}, "securities": []any{}, "item": map[string]any{"item_id": "review"}, "request_id": "test"})
		case "/investments/transactions/get":
			investmentCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accounts": []any{account}, "investment_transactions": []any{}, "securities": []any{},
				"total_investment_transactions": 0, "request_id": "test",
			})
		case "/transactions/sync":
			bankCalls.Add(1)
			failure("INTERNAL_SERVER_ERROR")
		default:
			t.Errorf("unexpected provider request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	client, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "test", Secret: "test", Env: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	box, err := crypto.NewSecretBox(newTestKey())
	if err != nil {
		t.Fatal(err)
	}
	token, err := box.Encrypt([]byte("synthetic"))
	if err != nil {
		t.Fatal(err)
	}
	items := repository.NewPlaidItemRepository(g)
	accounts := repository.NewAccountRepository(g)
	assets := repository.NewAssetRepository(g)
	positions := repository.NewPositionRepository(g)
	acctSvc := service.NewAccountService(g, accounts, assets, positions).WithPlaidItemRepo(items).WithValuation(valuation.NewService(positions, repository.NewPriceRepository(g), assets, accounts))
	svc := plaidsvc.NewService(client, box, items, accounts, repository.NewTransactionRepository(g), repository.NewPlaidSyncErrorRepository(g), assets, positions, service.NewPIIService(repository.NewPIIRepository(g), acctSvc), nil, g)
	if err := items.Create(ctx, &model.PlaidItem{UserID: userID, PlaidItemID: "review", AccessTokenEnc: token, Status: "active"}); err != nil {
		t.Fatal(err)
	}

	if err := svc.SyncItem(ctx, userID, "review"); err == nil {
		t.Fatal("unknown portfolio total and $2,100 available without holdings reported success")
	}
	item, err := items.GetByPlaidItemID(ctx, userID, "review")
	if err != nil {
		t.Fatal(err)
	}
	if item.LastSyncedAt != nil || item.LastSyncStatus != "error" {
		t.Fatalf("first sync status=%s as of %v", item.LastSyncStatus, item.LastSyncedAt)
	}
	local, err := accounts.FindByPlaidAccountID(ctx, userID, "review-broker")
	if err != nil {
		t.Fatal(err)
	}
	view, err := acctSvc.GetResponse(ctx, userID, local.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.BalanceComplete || !view.HoldingsPending {
		t.Fatalf("missing holdings presented as complete: %+v", view)
	}

	for _, reported := range []map[string]any{
		{"current": 2100, "iso_currency_code": "USD"},
		{"current": 0, "available": 2100, "iso_currency_code": "USD"},
	} {
		balances.Store(reported)
		if err := svc.SyncItem(ctx, userID, "review"); err == nil {
			t.Fatalf("empty holdings accepted with balances %v", reported)
		}
	}

	balances.Store(map[string]any{"current": 0, "iso_currency_code": "USD"})
	if err := svc.SyncItem(ctx, userID, "review"); err != nil {
		t.Fatal(err)
	}
	view, err = acctSvc.GetResponse(ctx, userID, local.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !view.BalanceComplete || view.HoldingsPending || !view.Balance.IsZero() {
		t.Fatal("confirmed empty portfolio should show a complete zero")
	}

	accountsFail.Store(true)
	before := holdingsCalls.Load()
	beforeInvestments := investmentCalls.Load()
	run := plaidsvc.NewSyncScheduler(svc, items, accounts).WithJitter(0).WithPause(0).RunOnce(ctx)
	if run.AccountsFailed != 1 || run.Failed != 1 || bankCalls.Load() != 0 || holdingsCalls.Load() != before ||
		investmentCalls.Load() != beforeInvestments {
		t.Fatalf("product calls after failed discovery: bank=%d holdings=%d investments=%d, result=%+v",
			bankCalls.Load(), holdingsCalls.Load()-before, investmentCalls.Load()-beforeInvestments, run)
	}
	item, err = items.GetByPlaidItemID(ctx, userID, "review")
	if err != nil {
		t.Fatal(err)
	}
	if item.LastSyncError == nil || *item.LastSyncError != "INTERNAL_SERVER_ERROR" {
		t.Fatalf("lost discovery failure: %+v", item.LastSyncError)
	}

	accountsFail.Store(false)
	loginRequired.Store(true)
	if err := svc.SyncItem(ctx, userID, "review"); err == nil {
		t.Fatal("expected failed combined sync")
	}
	item, err = items.GetByPlaidItemID(ctx, userID, "review")
	if err != nil {
		t.Fatal(err)
	}
	if bankCalls.Load() != 1 || item.LastSyncStatus != "reauth_required" || investmentCalls.Load() != beforeInvestments {
		t.Fatalf("bank calls=%d, final status=%s, investment calls=%d", bankCalls.Load(), item.LastSyncStatus, investmentCalls.Load()-beforeInvestments)
	}
}
