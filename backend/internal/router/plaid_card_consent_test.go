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
	db := openTestDB(t)
	const itemID, cardID, manualCardID = "consent-item", "consent-card", "manual-consent-card"
	const password = "synthetic-login-password"
	const redirect = "https://example.test/plaid/oauth-return"
	today := time.Now().UTC()
	historicalDate := today.AddDate(0, 0, -65).Format("2006-01-02")
	earlierDate := today.AddDate(0, 0, -90).Format("2006-01-02")
	firstObservation := today.AddDate(0, 0, -75)
	historyObservation := today.AddDate(0, 0, -55).Truncate(24 * time.Hour).Add(10 * time.Hour)
	laterObservation := historyObservation.Add(7 * time.Hour)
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

	var exchanges, linkCalls, syncCalls, holdingsCalls atomic.Int32
	var consented, omitAddedProducts atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		out := map[string]any{"request_id": "synthetic-request"}
		balance := 19
		if syncCalls.Load() >= 3 {
			balance = 23
		}
		card := map[string]any{"account_id": cardID, "name": "Synthetic Credit Card", "type": "credit", "subtype": "credit card",
			"balances": map[string]any{"current": balance, "iso_currency_code": "USD"}}
		manualCard := map[string]any{"account_id": manualCardID, "name": "Manually Anchored Credit Card", "type": "credit", "subtype": "credit card",
			"balances": map[string]any{"current": 20, "iso_currency_code": "USD"}}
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
			item["consented_products"] = []string{"transactions"}
		}
		switch r.URL.Path {
		case "/item/public_token/exchange":
			exchanges.Add(1)
			out["item_id"], out["access_token"] = itemID, "consent-access"
		case "/accounts/get":
			out["accounts"], out["item"] = []any{card, manualCard, brokerage}, item
		case "/investments/holdings/get":
			out["accounts"], out["item"] = []any{card, manualCard, brokerage}, item
			holdingsCalls.Add(1)
			out["holdings"] = []any{map[string]any{"account_id": "consent-brokerage", "security_id": "consent-security",
				"quantity": 1, "institution_price": 4, "institution_value": 4, "iso_currency_code": "USD"}}
			out["securities"] = []any{map[string]any{"security_id": "consent-security", "ticker_symbol": "CONSENTSTOCK",
				"type": "equity", "name": "Synthetic Holding", "close_price": 4, "iso_currency_code": "USD"}}
		case "/link/token/create":
			call := linkCalls.Add(1)
			var req struct {
				AccessToken        string   `json:"access_token"`
				RedirectURI        string   `json:"redirect_uri"`
				Products           []string `json:"products"`
				AdditionalProducts []string `json:"additional_consented_products"`
			}
			var want []string
			if call == 2 {
				want = []string{"transactions"}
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
	const callback = normal + "?require_card_transactions=true"
	const update = `{"plaid_item_id":"consent-item","add_card_transactions":true}`
	signIn(0)
	original := request(http.MethodPost, "/plaid/link/exchange", `{"public_token":"link-sandbox-synthetic"}`, 201)
	if err := db.Model(&model.PlaidItem{}).Where("user_id = ? AND plaid_item_id = ?", users[0].ID, itemID).
		Update("investment_transactions_enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	request(http.MethodPost, normal, "", 204)
	if !strings.Contains(request(http.MethodGet, "/plaid/items", "", 200), `"can_request_card_transactions":true`) {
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
		if err != nil || row == nil {
			t.Fatalf("seed Plaid balance %d: %v", balance, err)
		}
		return row.ID
	}
	openingID := recordBalance(firstObservation, -10)
	historicalAdjustmentID := recordBalance(historyObservation, -15)
	genuineAdjustmentID := recordBalance(laterObservation, -19)

	signIn(1)
	request(http.MethodPost, "/plaid/link/token", update, 404)
	request(http.MethodPost, callback, "", 404)

	signIn(0)
	request(http.MethodPost, "/plaid/link/token", `{"plaid_item_id":"consent-item"}`, 200)
	request(http.MethodPost, "/plaid/link/token", update, 200)
	request(http.MethodPost, callback, "", 422)
	request(http.MethodPost, normal, "", 204)
	omitAddedProducts.Store(true)
	request(http.MethodPost, normal, "", 204)
	omitAddedProducts.Store(false)
	if syncCalls.Load() != 0 {
		t.Error("Transactions was called with availability only")
	}

	consented.Store(true)
	request(http.MethodPost, normal, "", 204)
	if syncCalls.Load() != 0 {
		t.Error("ordinary Sync initialized a product before the explicit card callback")
	}
	request(http.MethodPost, callback, "", 204)
	if syncCalls.Load() != 1 {
		t.Error("the completed Link did not initialize Transactions")
	}
	assertBalances := func(wantOpening, wantCurrent int64, historyStillMissing bool) {
		t.Helper()
		anchors, err := txRepo.ListReconciling(t.Context(), users[0].ID, cardBefore.ID)
		expected := map[int64]int64{openingID: wantOpening, genuineAdjustmentID: -4}
		if historyStillMissing {
			expected[historicalAdjustmentID] = -5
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
	assertSameDayCheckpoints := func(earlyPrior, earlyDelta int64) {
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
				if !checkpoint.PriorFold.Equal(decimal.NewFromInt(earlyPrior)) ||
					!checkpoint.Delta.Equal(decimal.NewFromInt(earlyDelta)) ||
					(earlyDelta == 0 && checkpoint.TransactionID != nil) {
					t.Errorf("morning checkpoint prior=%s, delta=%s, adjustment=%v; want %d, %d",
						checkpoint.PriorFold, checkpoint.Delta, checkpoint.TransactionID != nil, earlyPrior, earlyDelta)
				}
			case checkpoint.AsOf.Equal(laterObservation):
				checked++
				if !checkpoint.PriorFold.Equal(decimal.NewFromInt(-15)) ||
					!checkpoint.Delta.Equal(decimal.NewFromInt(-4)) ||
					checkpoint.TransactionID == nil || *checkpoint.TransactionID != genuineAdjustmentID {
					t.Errorf("evening checkpoint prior=%s, delta=%s; want -15, -4 with the original adjustment",
						checkpoint.PriorFold, checkpoint.Delta)
				}
			}
		}
		if checked != 2 {
			t.Fatalf("reconciliation returned %d of the 2 same-day checkpoints", checked)
		}
	}
	assertBalances(-10, -19, true)
	assertSameDayCheckpoints(-10, -5)
	assertHistory(today.AddDate(0, 0, -60), -10)
	assertHistory(laterObservation, -19)
	afterFirst := request(http.MethodGet, "/transactions?search=Consent+fixture", "", 200)
	if !strings.Contains(afterFirst, `"total":0`) {
		t.Error("history appeared before Plaid made it available")
	}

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
	scheduler.RunOnce(t.Context())
	if got := request(http.MethodGet, "/transactions?search=Consent+fixture", "", 200); !strings.Contains(got, `"total":1`) {
		t.Error("the scheduler did not import the historical row")
	}
	assertBalances(-10, -19, false)
	assertSameDayCheckpoints(-15, 0)
	assertHistory(firstObservation, -10)
	assertHistory(today.AddDate(0, 0, -60), -15)
	assertHistory(laterObservation, -19)
	scheduler.RunOnce(t.Context())
	assertBalances(-7, -19, false)
	assertHistory(today.AddDate(0, 0, -80), -10)
	assertHistory(firstObservation, -10)
	assertHistory(laterObservation, -19)
	scheduler.RunOnce(t.Context())
	assertBalances(-7, -23, false)
	assertSameDayCheckpoints(-15, 0)
	scheduler.RunOnce(t.Context())
	assertBalances(-7, -23, false)
	assertHistory(laterObservation, -19)
	if syncCalls.Load() != 5 || exchanges.Load() != 1 || linkCalls.Load() != 2 {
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
		!strings.Contains(after, `"total":1`) || strings.Contains(after, `"can_request_card_transactions":true`) {
		t.Error("original Item was replaced or still asks for Transactions after sync")
	}
	manualRows, err := txRepo.ListReconciling(t.Context(), users[0].ID, manuallyAnchored.ID)
	if err != nil || len(manualRows) != 2 || manualRows[0].ID != manualOpening.ID ||
		!manualRows[0].Amount.Equal(decimal.NewFromInt(-20)) || manualRows[1].Kind != model.KindAdjustment {
		t.Errorf("recalculation changed the existing manual opening: %v, %v", manualRows, err)
	}
	cardAfter, err := accounts.FindByPlaidAccountID(t.Context(), users[0].ID, cardID)
	if err != nil || cardBefore.ID != cardAfter.ID {
		t.Errorf("original card changed: %v", err)
	}
}
