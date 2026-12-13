package router_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/shopspring/decimal"
)

func TestPlaidCardConsentOnExistingConnection(t *testing.T) {
	for _, scenario := range []cardHistoryScenario{
		{name: "earlier consumption keeps old adjustment", historicalDay: -65, morningBalance: -15, originalAdjustment: -5},
		{name: "same-day consumption keeps old adjustment", historicalDay: -55, morningBalance: -15, originalAdjustment: -5},
		{name: "earlier consumption leaves a difference", historicalDay: -65, morningBalance: -10},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			testPlaidCardConsentOnExistingConnection(t, scenario)
		})
	}
}

type cardHistoryScenario struct {
	name               string
	historicalDay      int
	morningBalance     int64
	originalAdjustment int64
}

func testPlaidCardConsentOnExistingConnection(t *testing.T, scenario cardHistoryScenario) {
	db := openTestDB(t)
	const itemID, cardID, manualCardID = "consent-item", "consent-card", "manual-consent-card"
	const password = "synthetic-login-password"
	const redirect = "https://example.test/plaid/oauth-return"
	today := time.Now().UTC()
	historicalDate := today.AddDate(0, 0, scenario.historicalDay).Format("2006-01-02")
	earlierDate := today.AddDate(0, 0, -90).Format("2006-01-02")
	firstObservation := today.AddDate(0, 0, -75)
	historyObservation := today.AddDate(0, 0, -55).Truncate(24 * time.Hour).Add(10 * time.Hour)
	laterObservation := historyObservation.Add(7 * time.Hour)
	eveningBalance := scenario.morningBalance - 4
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	var users []model.User
	for range 2 {
		user := model.User{
			Email:        fmt.Sprintf("card-consent-%d@example.test", time.Now().UnixNano()),
			PasswordHash: hash, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
		}
		if err := db.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
		users = append(users, user)
	}
	t.Cleanup(func() {
		for _, user := range users {
			for _, row := range []any{&model.Session{}, &model.PlaidSyncError{}, &model.Transaction{}, &model.AccountBalanceObservation{},
				&model.Position{}, &model.Account{}, &model.PlaidItem{}} {
				if err := db.Unscoped().Where("user_id = ?", user.ID).Delete(row).Error; err != nil {
					t.Error(err)
				}
			}
			if err := db.Unscoped().Delete(&user).Error; err != nil {
				t.Error(err)
			}
		}
	})

	var exchanges, linkCalls, syncCalls, holdingsCalls, investmentCalls atomic.Int32
	var consented, omitAddedProducts, loginRequired, itemGetRequiresLogin, bothScopesMissing atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		out := map[string]any{"request_id": "synthetic-request"}
		balance := -eveningBalance
		if syncCalls.Load() >= 3 {
			balance += 4
		}
		card := map[string]any{"account_id": cardID, "name": "Synthetic Credit Card", "type": "credit", "subtype": "credit card",
			"balances": map[string]any{"current": balance, "iso_currency_code": "USD"}}
		manualCard := map[string]any{"account_id": manualCardID, "name": "Manually Anchored Credit Card", "type": "credit", "subtype": "credit card",
			"balances": map[string]any{"current": 20, "iso_currency_code": "USD"}}
		if !consented.Load() {
			// The fixture starts with old checkpoints before access is granted.
			for _, a := range []map[string]any{card, manualCard} {
				a["balances"].(map[string]any)["current"] = nil
			}
		}
		brokerage := map[string]any{"account_id": "consent-brokerage", "name": "Synthetic Brokerage", "type": "investment", "subtype": "brokerage",
			"balances": map[string]any{"current": 4, "iso_currency_code": "USD"}}
		products := []string{"investments"}
		if syncCalls.Load() != 0 {
			products = append(products, "transactions")
		}
		item := map[string]any{"item_id": itemID, "products": products, "available_products": []string{"transactions"}}
		if omitAddedProducts.Load() {
			delete(item, "products")
		}
		if consented.Load() {
			item["consented_products"] = []string{"transactions", "investments"}
		} else if bothScopesMissing.Load() {
			item["consented_products"] = []string{}
		}
		switch r.URL.Path {
		case "/item/public_token/exchange":
			exchanges.Add(1)
			out["item_id"], out["access_token"] = itemID, "consent-access"
		case "/item/get":
			if itemGetRequiresLogin.Load() {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error_type": "ITEM_ERROR", "error_code": "ITEM_LOGIN_REQUIRED", "error_message": "fixture session expired"})
				return
			}
			out["item"] = item
			if loginRequired.Load() {
				item["error"] = map[string]string{"error_type": "ITEM_ERROR", "error_code": "ITEM_LOGIN_REQUIRED"}
			}
		case "/accounts/get":
			if loginRequired.Load() {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error_type": "ITEM_ERROR", "error_code": "ITEM_LOGIN_REQUIRED", "error_message": "fixture session expired"})
				return
			}
			out["accounts"], out["item"] = []any{card, manualCard, brokerage}, item
		case "/investments/holdings/get":
			out["accounts"], out["item"] = []any{card, manualCard, brokerage}, item
			holdingsCalls.Add(1)
			out["holdings"] = []any{map[string]any{"account_id": "consent-brokerage", "security_id": "consent-security",
				"quantity": 1, "institution_price": 4, "institution_value": 4, "iso_currency_code": "USD"}}
			out["securities"] = []any{map[string]any{"security_id": "consent-security", "ticker_symbol": "CONSENTSTOCK",
				"type": "equity", "name": "Synthetic Holding", "close_price": 4, "iso_currency_code": "USD"}}
		case "/investments/transactions/get":
			investmentCalls.Add(1)
			out["investment_transactions"], out["securities"], out["accounts"], out["total_investment_transactions"] = []any{}, []any{}, []any{brokerage}, 0
		case "/link/token/create":
			call := linkCalls.Add(1)
			var req struct {
				AccessToken        string   `json:"access_token"`
				RedirectURI        string   `json:"redirect_uri"`
				Products           []string `json:"products"`
				AdditionalProducts []string `json:"additional_consented_products"`
			}
			var want []string
			switch call {
			case 1:
				want = []string{"transactions"}
			case 2:
				want = []string{"transactions", "investments"}
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.AccessToken != "consent-access" ||
				req.RedirectURI != redirect || req.Products != nil || !slices.Equal(req.AdditionalProducts, want) {
				t.Errorf("Link request %d selected the wrong mode or additional product", call)
			}
			out["link_token"], out["expiration"] = "link-sandbox-synthetic", "2026-12-12T05:12:00Z"
		case "/transactions/sync":
			call := syncCalls.Add(1)
			var req struct {
				AccessToken string `json:"access_token"`
				Cursor      string `json:"cursor"`
				Options     struct {
					DaysRequested int `json:"days_requested"`
				} `json:"options"`
			}
			wantCursor := ""
			if call >= 3 {
				wantCursor = "history-cursor"
			}
			if call >= 4 {
				wantCursor = "next-history-cursor"
			}
			if call >= 5 {
				wantCursor = "increment-cursor"
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !consented.Load() ||
				req.AccessToken != "consent-access" || req.Cursor != wantCursor {
				t.Errorf("Transactions sync %d used unexpected consent, item or cursor", call)
			}
			wantDays := 90 // The SDK default on existing bank syncs.
			if call == 1 {
				wantDays = 730
			}
			if req.Options.DaysRequested != wantDays {
				t.Errorf("Transactions sync %d days requested = %d, want %d", call, req.Options.DaysRequested, wantDays)
			}
			var added []any
			out["next_cursor"] = "increment-cursor"
			switch call {
			case 1:
				out["next_cursor"] = ""
			case 2, 3, 4, 5:
				date, cursor, id, amount := historicalDate, "history-cursor", "historical", 5
				if call == 3 || call == 5 {
					date, cursor, id, amount = earlierDate, "next-history-cursor", "earlier", 3
				}
				if call == 5 {
					cursor = "increment-cursor"
				}
				if call == 4 {
					date, cursor, id, amount = today.Format("2006-01-02"), "increment-cursor", "incremental", 4
				}
				added = []any{map[string]any{"account_id": cardID, "transaction_id": id, "name": "Consent fixture " + id,
					"amount": amount, "iso_currency_code": "USD", "date": date}}
				if call == 2 {
					added = append(added, map[string]any{"account_id": manualCardID, "transaction_id": "manual-historical",
						"name": "Manual fixture historical", "amount": 3, "iso_currency_code": "USD", "date": historicalDate})
				}
				out["next_cursor"] = cursor
			}
			if added == nil {
				added = []any{}
			}
			out["accounts"], out["added"], out["removed"], out["modified"] = []any{card, manualCard}, added, []any{}, []any{}
			out["has_more"], out["transactions_update_status"] = false, "HISTORICAL_UPDATE_COMPLETE"
			switch call {
			case 1:
				out["transactions_update_status"] = "NOT_READY"
			case 2:
				out["transactions_update_status"] = "INITIAL_UPDATE_COMPLETE"
			}
		default:
			t.Errorf("unexpected Plaid route %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
		if err := json.NewEncoder(w).Encode(out); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(upstream.Close)
	cfg := config.Config{SessionSecret: "test-session-secret", PlaidClientID: "synthetic-client",
		PlaidSecret: "synthetic-secret", PlaidEnv: upstream.URL, PlaidTokenKey: make([]byte, 32), PlaidRedirectURIOverride: redirect}
	engine := router.New(cfg, db)
	var session *http.Cookie
	request := func(method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if session != nil {
			req.AddCookie(session)
		}
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, req)
		if res.Code != want {
			t.Errorf("%s %s: %d, expected %d", method, path, res.Code, want)
		}
		if path == "/auth/signin" && res.Code == http.StatusOK {
			session = res.Result().Cookies()[0]
		}
		return res.Body.String()
	}
	signIn := func(index int) {
		t.Helper()
		request(http.MethodPost, "/auth/signin", fmt.Sprintf(`{"email":%q,"password":%q}`, users[index].Email, password), 200)
	}
	const normal = "/plaid/items/" + itemID + "/sync"
	const update = `{"plaid_item_id":"consent-item"}`
	signIn(0)
	original := request(http.MethodPost, "/plaid/link/exchange", `{"public_token":"link-sandbox-synthetic"}`, 201)
	if err := db.Model(&model.PlaidItem{}).Where("user_id = ? AND plaid_item_id = ?", users[0].ID, itemID).
		Update("investment_transactions_enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, normal, "", 204)
	if !strings.Contains(request(http.MethodGet, "/plaid/items", "", 200), `"reauthorize_for":["transactions"]`) {
		t.Error("Linked Institutions did not offer access for the original unsynced card")
	}
	accounts := repository.NewAccountRepository(db)
	cardBefore, err := accounts.FindByPlaidAccountID(t.Context(), users[0].ID, cardID)
	if err != nil {
		t.Fatal(err)
	}

	manuallyAnchored, err := accounts.FindByPlaidAccountID(t.Context(), users[0].ID, manualCardID)
	if err != nil {
		t.Fatal(err)
	}
	txRepo := repository.NewTransactionRepository(db)
	obsRepo := repository.NewBalanceObservationRepository(db)
	manualOpening, err := service.ReconcilePosition(t.Context(), txRepo, obsRepo,
		users[0].ID, manuallyAnchored.ID, manuallyAnchored.PrimaryQuoteAssetID, decimal.NewFromInt(-20), today, "manual")
	if err != nil || manualOpening == nil {
		t.Fatalf("seed manual opening balance: %v", err)
	}
	recordBalance := func(day time.Time, balance int64) int64 {
		t.Helper()
		row, err := service.ReconcilePosition(t.Context(), txRepo, obsRepo,
			users[0].ID, cardBefore.ID, cardBefore.PrimaryQuoteAssetID, decimal.NewFromInt(balance), day, "plaid")
		if err != nil {
			t.Fatalf("seed Plaid balance %d: %v", balance, err)
		}
		if row == nil {
			// Seed the original automatic adjustments as a legacy fixture.
			fold, err := txRepo.FoldQuantity(t.Context(), users[0].ID, cardBefore.ID, cardBefore.PrimaryQuoteAssetID)
			if err != nil {
				t.Fatal(err)
			}
			delta := decimal.NewFromInt(balance).Sub(fold)
			if delta.IsZero() {
				return 0
			}
			var obs model.AccountBalanceObservation
			if err := db.Where("account_id=?", cardBefore.ID).Last(&obs).Error; err != nil {
				t.Fatal(err)
			}
			row = &model.Transaction{UserID: users[0].ID, AccountID: cardBefore.ID, AssetID: cardBefore.PrimaryQuoteAssetID, Kind: model.KindAdjustment, Source: "system", Amount: delta, TransactionDate: day, CausedByObservationID: &obs.ID}
			if err := txRepo.Create(t.Context(), row); err != nil {
				t.Fatal(err)
			}
		}
		return row.ID
	}
	openingID := recordBalance(firstObservation, -10)
	historicalAdjustmentID := recordBalance(historyObservation, scenario.morningBalance)
	genuineAdjustmentID := recordBalance(laterObservation, eveningBalance)

	signIn(1)
	request(http.MethodPost, "/plaid/link/token", update, 404)
	request(http.MethodPost, normal, "", 404)

	client, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: cfg.PlaidClientID, Secret: cfg.PlaidSecret, Env: cfg.PlaidEnv})
	if err != nil {
		t.Fatal(err)
	}
	box, err := crypto.NewSecretBox(cfg.PlaidTokenKey)
	if err != nil {
		t.Fatal(err)
	}
	items := repository.NewPlaidItemRepository(db)
	assets, positions := repository.NewAssetRepository(db), repository.NewPositionRepository(db)
	pii := service.NewPIIService(repository.NewPIIRepository(db), service.NewAccountService(db, accounts, assets, positions))
	svc := plaidsvc.NewService(client, box, items, accounts, repository.NewTransactionRepository(db),
		repository.NewPlaidSyncErrorRepository(db), assets, positions, pii, nil, db)
	scheduler := plaidsvc.NewSyncScheduler(svc, items, accounts).WithJitter(0).WithPause(0)
	readItem := func() *model.PlaidItem {
		t.Helper()
		item, err := items.GetByPlaidItemID(t.Context(), users[0].ID, itemID)
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	signIn(0)
	omitAddedProducts.Store(true)
	request(http.MethodPost, normal, "", 204)
	omitAddedProducts.Store(false)
	if syncCalls.Load() != 0 {
		t.Error("Transactions was called with availability only")
	}

	beforeExpiry := readItem()
	loginRequired.Store(true)
	request(http.MethodPost, normal, "", 502)
	if got := readItem().LastSyncStatus; got != "reauth_required" {
		t.Fatalf("expired connection status = %q", got)
	}
	request(http.MethodPost, "/plaid/link/token", update, 200)
	bothScopesMissing.Store(true)
	request(http.MethodPost, "/plaid/link/token", update, 200)
	bothScopesMissing.Store(false)
	itemGetRequiresLogin.Store(true)
	request(http.MethodPost, "/plaid/link/token", update, 200)
	itemGetRequiresLogin.Store(false)
	loginRequired.Store(false)
	bothScopesMissing.Store(true)
	holdingsBefore, investmentsBefore := holdingsCalls.Load(), investmentCalls.Load()
	request(http.MethodPost, normal, "", 204)
	if syncCalls.Load() != 0 || holdingsCalls.Load() != holdingsBefore || investmentCalls.Load() != investmentsBefore {
		t.Fatal("a product was read before Plaid reported its grant")
	}
	afterRenewal := readItem()
	if afterRenewal.LastSyncedAt == nil || beforeExpiry.LastSyncedAt == nil || !afterRenewal.LastSyncedAt.Equal(*beforeExpiry.LastSyncedAt) {
		t.Fatalf("account access alone changed the last product sync time: before %v, after %v", beforeExpiry.LastSyncedAt, afterRenewal.LastSyncedAt)
	}

	consented.Store(true)
	bothScopesMissing.Store(false)
	run := scheduler.RunOnce(t.Context())
	if run.Synced != 1 || run.Skipped != 0 || run.Failed != 0 || syncCalls.Load() != 1 ||
		holdingsCalls.Load() != holdingsBefore+1 || investmentCalls.Load() != investmentsBefore+1 {
		t.Fatalf("the scheduler did not resume both products after renewal: %+v (status after Link = %s)", run, afterRenewal.LastSyncStatus)
	}
	if afterRenewal.LastSyncStatus != "ok" || afterRenewal.LastSyncError != nil {
		t.Fatalf("successful account read did not clear expired login: %s, error still set = %t", afterRenewal.LastSyncStatus, afterRenewal.LastSyncError != nil)
	}
	request(http.MethodPost, "/plaid/link/token", update, 200)
	assertBalances := func(wantOpening, wantCurrent, morningAdjustment int64) {
		t.Helper()
		anchors, err := txRepo.ListReconciling(t.Context(), users[0].ID, cardBefore.ID)
		expected := map[int64]int64{openingID: wantOpening, genuineAdjustmentID: -4}
		if morningAdjustment != 0 {
			expected[historicalAdjustmentID] = morningAdjustment
		}
		if err != nil || len(anchors) != len(expected) || anchors[0].Kind != model.KindOpeningBalance {
			t.Errorf("unexpected reconciliation rows: %v, %v", anchors, err)
		}
		for _, row := range anchors {
			want, ok := expected[row.ID]
			if !ok || !row.Amount.Equal(decimal.NewFromInt(want)) {
				t.Errorf("reconciliation row %d = %s, want %v", row.ID, row.Amount, expected)
			}
			if row.ID == genuineAdjustmentID && !row.TransactionDate.Equal(laterObservation.Truncate(24*time.Hour)) {
				t.Errorf("the real later adjustment moved to %s", row.TransactionDate)
			}
		}
		fold, err := txRepo.FoldQuantity(t.Context(), users[0].ID, cardBefore.ID, cardBefore.PrimaryQuoteAssetID)
		if err != nil || !fold.Equal(decimal.NewFromInt(wantCurrent)) {
			t.Errorf("current ledger=%s, want %d, error=%v", fold, wantCurrent, err)
		}
		positions, err := repository.NewPositionRepository(db).ListByAccountID(t.Context(), users[0].ID, cardBefore.ID)
		if err != nil || len(positions) != 1 || !positions[0].Quantity.Equal(decimal.NewFromInt(wantCurrent)) {
			t.Errorf("the reported position did not agree with the ledger: %v, %v", positions, err)
		}
	}
	assertHistory := func(day time.Time, want int64) {
		t.Helper()
		got, err := txRepo.FoldQuantityThrough(t.Context(), users[0].ID, cardBefore.ID, cardBefore.PrimaryQuoteAssetID, day)
		if err != nil || !got.Equal(decimal.NewFromInt(want)) {
			t.Errorf("ledger through %s = %s, want %d, error=%v", day.Format(time.DateOnly), got, want, err)
		}
	}
	assertSameDayCheckpoints := func(earlyDelta int64) {
		t.Helper()
		var response struct {
			Data service.ReconciliationReport `json:"data"`
		}
		body := request(http.MethodGet, fmt.Sprintf("/accounts/%d/reconciliation", cardBefore.ID), "", 200)
		if err := json.Unmarshal([]byte(body), &response); err != nil {
			t.Fatal(err)
		}
		var checked int
		for _, checkpoint := range response.Data.Checkpoints {
			switch {
			case checkpoint.AsOf.Equal(historyObservation):
				checked++
				if !checkpoint.ObservedQuantity.Equal(decimal.NewFromInt(scenario.morningBalance)) ||
					(earlyDelta != 0 && !checkpoint.Delta.Equal(decimal.NewFromInt(earlyDelta))) || (earlyDelta == 0 && !checkpoint.Delta.Equal(checkpoint.Difference)) ||
					(earlyDelta == 0 && checkpoint.TransactionID != nil) {
					t.Errorf("morning observation or legacy adjustment changed: %+v", checkpoint)
				}
				if earlyDelta != 0 {
					if checkpoint.TransactionID == nil {
						t.Error("morning adjustment has no transaction")
					} else if historicalAdjustmentID == 0 {
						historicalAdjustmentID = *checkpoint.TransactionID
					} else if *checkpoint.TransactionID != historicalAdjustmentID {
						t.Error("the morning adjustment changed identity")
					}
				}
			case checkpoint.AsOf.Equal(laterObservation):
				checked++
				if !checkpoint.ObservedQuantity.Equal(decimal.NewFromInt(eveningBalance)) ||
					!checkpoint.Delta.Equal(decimal.NewFromInt(-4)) ||
					checkpoint.TransactionID == nil || *checkpoint.TransactionID != genuineAdjustmentID {
					t.Errorf("evening checkpoint prior=%s, delta=%s; want %d, -4 with the original adjustment",
						checkpoint.PriorFold, checkpoint.Delta, scenario.morningBalance)
				}
			}
		}
		if checked != 2 {
			t.Fatalf("reconciliation returned %d of the 2 same-day checkpoints", checked)
		}
	}
	assertBalances(-10, eveningBalance, scenario.originalAdjustment)
	assertSameDayCheckpoints(scenario.originalAdjustment)
	assertHistory(today.AddDate(0, 0, -60), -10)
	assertHistory(laterObservation, eveningBalance)
	afterFirst := request(http.MethodGet, "/transactions?search=Consent+fixture", "", 200)
	if !strings.Contains(afterFirst, `"total":0`) {
		t.Error("history appeared before Plaid made it available")
	}

	scheduler.RunOnce(t.Context())
	if got := request(http.MethodGet, "/transactions?search=Consent+fixture", "", 200); !strings.Contains(got, `"total":1`) {
		t.Error("the scheduler did not import the historical row")
	}
	assertSameDayCheckpoints(scenario.originalAdjustment)
	assertBalances(-10, eveningBalance-5, scenario.originalAdjustment)
	{
		reconciliation := service.NewReconciliationService(txRepo, obsRepo, accounts, 0.30)
		summaries, err := reconciliation.AttentionSummaries(t.Context(), users[0].ID)
		if err != nil || summaries[cardBefore.ID].Count != 0 {
			t.Errorf("live card difference must not alert after backfill: %v, %v", summaries, err)
		}
		report, err := reconciliation.Report(t.Context(), users[0].ID, cardBefore.ID)
		if err != nil || report.StatementStatus != "unverified" || report.NeedsAttention || len(report.Checkpoints) == 0 {
			t.Fatalf("expected unverified card history after backfill: %+v, %v", report, err)
		}
		if cp := report.Checkpoints[0]; cp.Difference.IsZero() || cp.Latest || cp.CanConfirm {
			t.Errorf("keep the live gap visible in history only: %+v", cp)
		}
	}
	assertHistory(firstObservation, -10)
	balanceBetweenObservations := int64(-10)
	if scenario.historicalDay <= -60 {
		balanceBetweenObservations = -15
	}
	assertHistory(today.AddDate(0, 0, -60), balanceBetweenObservations)
	assertHistory(laterObservation, eveningBalance-5)
	scheduler.RunOnce(t.Context())
	assertBalances(-10, eveningBalance-8, scenario.originalAdjustment)
	assertHistory(today.AddDate(0, 0, -80), -13)
	assertHistory(firstObservation, -13)
	assertHistory(laterObservation, eveningBalance-8)
	scheduler.RunOnce(t.Context())
	assertBalances(-10, eveningBalance-12, scenario.originalAdjustment)
	assertSameDayCheckpoints(scenario.originalAdjustment)
	scheduler.RunOnce(t.Context())
	assertBalances(-10, eveningBalance-12, scenario.originalAdjustment)
	assertHistory(laterObservation, eveningBalance-8)
	if syncCalls.Load() != 5 || exchanges.Load() != 1 || linkCalls.Load() != 4 {
		t.Errorf("unexpected upstream counts: syncs=%d exchanges=%d links=%d", syncCalls.Load(), exchanges.Load(), linkCalls.Load())
	}
	if holdingsCalls.Load() == 0 {
		t.Error("the card permission changed the existing holdings path")
	}
	if got := request(http.MethodGet, "/transactions?search=Consent+fixture", "", 200); !strings.Contains(got, `"total":3`) {
		t.Error("incremental transaction was missing or duplicated")
	}
	after := request(http.MethodGet, "/plaid/items", "", 200)
	if !strings.Contains(original, itemID) || !strings.Contains(after, itemID) ||
		!strings.Contains(after, `"total":1`) || strings.Contains(after, `"reauthorize_for":["transactions"]`) {
		t.Error("original Item was replaced or still asks for Transactions after sync")
	}
	manualRows, err := txRepo.ListReconciling(t.Context(), users[0].ID, manuallyAnchored.ID)
	if err != nil || len(manualRows) != 1 || manualRows[0].ID != manualOpening.ID ||
		!manualRows[0].Amount.Equal(decimal.NewFromInt(-20)) {
		t.Errorf("recalculation changed the existing manual opening: %v, %v", manualRows, err)
	}
	cardAfter, err := accounts.FindByPlaidAccountID(t.Context(), users[0].ID, cardID)
	if err != nil || cardBefore.ID != cardAfter.ID {
		t.Errorf("original card changed: %v", err)
	}
}
