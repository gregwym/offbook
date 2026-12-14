package plaid_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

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
	svc, acctSvc := brokerageServices(t, g, userID, server.URL)
	items := repository.NewPlaidItemRepository(g)
	accounts := repository.NewAccountRepository(g)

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

	val := valuation.NewService(repository.NewPositionRepository(g), repository.NewPriceRepository(g), repository.NewAssetRepository(g), accounts)
	dashboard := service.NewDashboardService(repository.NewDashboardRepository(g), repository.NewTransactionRepository(g), repository.NewUserRepository(g), val)
	checkOverview := func(complete bool) {
		t.Helper()
		summary, err := dashboard.Summarize(ctx, userID, service.PeriodCurrentMonth)
		if err != nil || summary.NetWorth != "0" || summary.NetWorthComplete != complete || len(summary.NetWorthUnpriced) != 0 {
			t.Fatalf("expected zero subtotal with complete=%t, got %+v, %v", complete, summary, err)
		}
	}
	checkOverview(false)
	// A successful bank drain on the same connection is not a holdings snapshot.
	if err := items.UpdateCursor(ctx, userID, item.ID, "bank", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	checkOverview(false)

	for _, reported := range []map[string]any{
		{"current": 2100, "iso_currency_code": "USD"},
		{"current": 0, "available": 2100, "iso_currency_code": "USD"},
	} {
		balances.Store(reported)
		if err := svc.SyncItem(ctx, userID, "review"); err == nil {
			t.Fatalf("empty holdings accepted with balances %v", reported)
		}
	}

	balances.Store(map[string]any{"current": 0, "iso_currency_code": "EUR"})
	if _, err := svc.SyncHoldings(ctx, userID, "review"); err != nil {
		t.Fatal(err)
	}
	checkOverview(false)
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

	checkOverview(true)
	if _, err := svc.SyncHoldings(ctx, userID, "review"); err != nil {
		t.Fatal(err)
	}
	current, err := repository.NewPositionRepository(g).ListByAccountID(ctx, userID, local.ID)
	if err != nil || len(current) != 1 || current[0].AssetID != local.PrimaryQuoteAssetID || !current[0].Quantity.IsZero() {
		t.Fatalf("expected one zero ledger projection after retry: %v, %v", current, err)
	}
	for _, table := range []string{"transactions", "account_balance_observations"} {
		var count int64
		if err := g.Table(table).Where("account_id = ?", local.ID).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("empty portfolio produced %d %s rows: %v", count, table, err)
		}
	}
	positions, err := repository.NewDashboardRepository(g).ListPositionsForAllocation(ctx, userID)
	if err != nil || len(positions) != 0 {
		t.Fatalf("empty portfolio added an allocation: %v, %v", positions, err)
	}

	accountsFail.Store(true)
	before := holdingsCalls.Load()
	beforeInvestments := investmentCalls.Load()
	run := plaidsvc.NewSyncScheduler(svc, items, accounts).WithPause(0).RunOnce(ctx)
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

	view, err = acctSvc.GetResponse(ctx, userID, local.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.LastSyncedAt == nil || view.LastSyncStatus == nil || *view.LastSyncStatus != "error" ||
		view.HoldingsPending || !view.BalanceComplete || !view.Balance.IsZero() {
		t.Errorf("failed discovery should preserve confirmed zero and show the sync error: %+v", view)
	}
	checkOverview(true)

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

func brokerageServices(t *testing.T, g *gorm.DB, userID int64, endpoint string) (*plaidsvc.Service, *service.AccountService) {
	t.Helper()
	ctx := context.Background()
	client, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "test", Secret: "test", Env: endpoint})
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
	return svc, acctSvc
}

func TestBrokerageClosedHolding(t *testing.T) {
	for _, mode := range []string{"combined", "holdings only"} {
		for _, closing := range []string{"cash only", "reported zero"} {
			t.Run(mode+"/"+closing, func(t *testing.T) { checkBrokerageClosedHolding(t, mode, closing) })
		}
	}
}

func checkBrokerageClosedHolding(t *testing.T, mode, closing string) {
	t.Helper()
	g := openPlaidTestDB(t)
	ctx := context.Background()
	userID := seedPlaidTestUser(t, g)
	var phase atomic.Value
	phase.Store("zero total mismatch")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		step := phase.Load().(string)
		total := 100
		if step == "initial" || step == "partial" || step == "zero total mismatch" {
			total = 190
		}
		const id = "closed-broker"
		account := map[string]any{"account_id": id, "name": "Broker", "type": "investment", "subtype": "brokerage",
			"balances": map[string]any{"current": total, "iso_currency_code": "USD"}}
		response := map[string]any{"accounts": []any{account}, "item": map[string]any{"item_id": "review", "products": []string{"investments"}}, "request_id": "test"}
		switch r.URL.Path {
		case "/accounts/get":
		case "/investments/transactions/get":
			response["investment_transactions"], response["total_investment_transactions"], response["securities"] = []any{}, 0, []any{}
		case "/investments/holdings/get":
			response["securities"] = []any{
				map[string]any{"security_id": "cash", "ticker_symbol": "USD", "type": "cash", "iso_currency_code": "USD"},
				map[string]any{"security_id": "stock", "ticker_symbol": "SIMNINE", "type": "equity", "iso_currency_code": "USD"},
			}
			cash := map[string]any{"account_id": id, "security_id": "cash", "quantity": 100, "institution_price": 1, "institution_value": 100, "iso_currency_code": "USD"}
			stock := map[string]any{"account_id": id, "security_id": "stock", "quantity": 9, "institution_price": 10, "institution_value": 90, "iso_currency_code": "USD"}
			response["holdings"] = []any{cash}
			switch step {
			case "initial":
				response["holdings"] = []any{cash, stock}
			case "omitted":
				response["accounts"], response["holdings"] = []any{}, []any{}
			case "ambiguous":
				cash["institution_value"] = nil
			case "duplicate":
				response["accounts"] = []any{account, account}
			case "currency":
				cash["iso_currency_code"] = "EUR"
			case "zero missing value", "zero total mismatch", "reported zero":
				stock["quantity"], stock["institution_value"] = 0, 0
				if step == "zero missing value" {
					stock["institution_value"] = nil
				}
				response["holdings"] = []any{cash, stock}
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	t.Cleanup(server.Close)
	svc, _ := brokerageServices(t, g, userID, server.URL)
	if err := svc.SyncItem(ctx, userID, "review"); err != nil {
		t.Fatal(err)
	}
	// A first zero on a partial report must not anchor the next real opening.
	var zeros int64
	if err := g.Model(&model.AccountBalanceObservation{}).Where("user_id = ? AND observed_quantity = 0", userID).Count(&zeros).Error; err != nil || zeros != 0 {
		t.Fatalf("partial first report anchored %d zero observations: %v", zeros, err)
	}
	phase.Store("initial")
	if err := svc.SyncItem(ctx, userID, "review"); err != nil {
		t.Fatal(err)
	}
	var initial model.AccountBalanceObservation
	if err := g.Where("user_id = ? AND observed_quantity = 9", userID).First(&initial).Error; err != nil {
		t.Fatal(err)
	}
	obs := repository.NewBalanceObservationRepository(g)
	assets := repository.NewAssetRepository(g)
	coin, err := assets.EnsureBySymbolKind(ctx, "SIMTRANSFER", model.AssetKindCrypto, "Transfer only")
	if err != nil {
		t.Fatal(err)
	}
	id := "transfer-only"
	movement := model.Transaction{UserID: userID, AccountID: initial.AccountID, AssetID: coin.ID, Amount: decimal.NewFromInt(-2),
		Source: "plaid", PlaidTransactionID: &id, Kind: model.KindFlow, IsTransfer: true, TransactionDate: time.Now().UTC()}
	if err := g.Create(&movement).Error; err != nil {
		t.Fatal(err)
	}
	if err := repository.NewPositionRepository(g).Upsert(ctx, &model.Position{UserID: userID, AccountID: initial.AccountID, AssetID: coin.ID, Quantity: movement.Amount}); err != nil {
		t.Fatal(err)
	}
	if mode == "holdings only" {
		if err := g.Model(&model.PlaidItem{}).Where("user_id = ?", userID).Update("investment_transactions_enabled", false).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range []string{"omitted", "partial", "ambiguous", "currency", "duplicate", "zero missing value", "zero total mismatch", "complete", "repeat"} {
		t.Run(step, func(t *testing.T) {
			complete := step == "complete" || step == "repeat"
			if complete {
				phase.Store(closing)
			} else {
				phase.Store(step)
			}
			var err error
			if mode == "holdings only" {
				_, err = svc.SyncHoldings(ctx, userID, "review")
			} else {
				err = svc.SyncItem(ctx, userID, "review")
			}
			failed := step == "duplicate" || (step == "omitted" && mode == "combined")
			if (err != nil) != failed {
				t.Errorf("complete=%v sync error=%v", complete, err)
			}
			item, err := repository.NewPlaidItemRepository(g).GetByPlaidItemID(ctx, userID, "review")
			if err != nil {
				t.Fatal(err)
			}
			wantStatus := "ok_with_errors"
			if complete {
				wantStatus = "ok"
			} else if failed {
				wantStatus = "error"
			}
			if item.LastSyncStatus != wantStatus || (!complete && item.LastSyncError == nil) {
				t.Errorf("sync status=%s want %s", item.LastSyncStatus, wantStatus)
			}
			rows, err := obs.ListByAccountAsset(ctx, userID, initial.AccountID, initial.AssetID)
			if err != nil || len(rows) == 0 || rows[0].ObservedQuantity.IsZero() != complete {
				t.Errorf("observations: %+v, %v", rows, err)
			}
			diff, err := obs.LatestDifferences(ctx, userID)
			if err != nil || (complete && (len(diff) != 1 || diff[0].AssetID != initial.AssetID || diff[0].Delta.String() != "-9")) || (!complete && len(diff) != 0) {
				t.Errorf("differences: %+v, %v", diff, err)
			}
			unconfirmed, err := obs.ListByAccountAsset(ctx, userID, initial.AccountID, coin.ID)
			if err != nil || len(unconfirmed) != 0 {
				t.Fatalf("transfer alone generated a report: %+v %v", unconfirmed, err)
			}
			var ledger []model.Transaction
			if err := g.Where("user_id = ? AND asset_id = ?", userID, initial.AssetID).Find(&ledger).Error; err != nil || len(ledger) != 1 || ledger[0].Kind != model.KindOpeningBalance || ledger[0].Amount.String() != "9" || ledger[0].CausedByObservationID == nil || *ledger[0].CausedByObservationID != initial.ID {
				t.Fatalf("ledger changed: %+v, %v", ledger, err)
			}
		})
	}

	recon := service.NewReconciliationService(repository.NewTransactionRepository(g), obs, repository.NewAccountRepository(g), 0)
	report, err := recon.Report(ctx, userID, initial.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	for _, cp := range report.Checkpoints {
		if cp.Latest && cp.AssetID == initial.AssetID && cp.ObservedQuantity.IsZero() && cp.Ledger.String() == "9" &&
			cp.Difference.String() == "-9" && cp.CanConfirm && cp.TransactionID == nil && report.NeedsAttention {
			return
		}
	}
	t.Fatal("expected an owner-confirmable difference for the nine shares")
}

func TestSyncItem_InvestmentConsent(t *testing.T) {
	for _, tc := range []struct {
		name               string
		portfolio, consent bool
	}{
		{"card only", false, true},
		{"mixed with consent", true, true},
		{"mixed without consent", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := openPlaidTestDB(t)
			userID := seedPlaidTestUser(t, g)
			accounts := []any{map[string]any{
				"account_id": "card", "name": "Card", "type": "credit", "subtype": "credit card",
				"balances": map[string]any{"current": 0, "iso_currency_code": "USD"},
			}}
			if tc.portfolio {
				accounts = append(accounts, map[string]any{
					"account_id": "broker", "name": "Broker", "type": "investment", "subtype": "brokerage",
					"balances": map[string]any{"current": 0, "iso_currency_code": "USD"},
				})
			}
			consent := []string{"transactions", "liabilities"}
			if tc.consent {
				consent = append(consent, "investments")
			}
			var bank, holdings, trades atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				out := map[string]any{"accounts": accounts, "request_id": "test", "item": map[string]any{
					"item_id": "review", "products": []string{"transactions"}, "billed_products": []string{"transactions"}, "consented_products": consent,
				}}
				switch r.URL.Path {
				case "/accounts/get":
				case "/transactions/sync":
					bank.Add(1)
					out["added"], out["modified"], out["removed"] = []any{}, []any{}, []any{}
					out["next_cursor"], out["has_more"] = "done", false
				case "/investments/holdings/get":
					holdings.Add(1)
					out["holdings"], out["securities"] = []any{}, []any{}
				case "/investments/transactions/get":
					trades.Add(1)
					out["investment_transactions"], out["securities"], out["total_investment_transactions"] = []any{map[string]any{
						"investment_transaction_id": "broker-transfer", "account_id": "broker", "amount": -20, "name": "Cash movement",
						"date": time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly), "iso_currency_code": "USD",
						"type": "transfer", "subtype": "transfer", "price": 0, "quantity": 0, "fees": 0,
					}}, []any{}, 1
				default:
					t.Errorf("unexpected provider request: %s", r.URL.Path)
				}
				_ = json.NewEncoder(w).Encode(out)
			}))
			t.Cleanup(server.Close)
			svc, _ := brokerageServices(t, g, userID, server.URL)
			if err := svc.SyncItem(t.Context(), userID, "review"); err != nil {
				t.Fatal(err)
			}
			check := func(n int32) {
				t.Helper()
				var want int32
				if tc.portfolio && tc.consent {
					want = n
				}
				if bank.Load() != n || holdings.Load() != want || trades.Load() != want {
					t.Errorf("after %d syncs: bank=%d holdings=%d trades=%d, want %d investment calls each", n, bank.Load(), holdings.Load(), trades.Load(), want)
				}
			}
			check(1)
			scheduler := plaidsvc.NewSyncScheduler(svc, repository.NewPlaidItemRepository(g), repository.NewAccountRepository(g))
			if run := scheduler.WithPause(0).RunOnce(t.Context()); run.Failed != 0 || run.Synced < 1 {
				t.Fatalf("scheduled sync: %+v", run)
			}
			check(2)
			if tc.portfolio && tc.consent {
				var rows []model.Transaction
				err := g.Where("user_id=? AND plaid_transaction_id=? AND txn_in_transfer_category(category_id)", userID, "broker-transfer").Find(&rows).Error
				if err != nil || len(rows) != 1 || rows[0].ReviewedAt == nil || rows[0].Amount.String() != "20" {
					t.Fatalf("transfer after resync: %+v %v", rows, err)
				}
			}
		})
	}
}
