package router_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func TestPlaidRelinkPreservesTheLedger(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		mixed                   bool
		knownIDs                bool
		emptyHistory            bool
		resume                  bool
		rotateBeforeReplacement bool
	}{
		{"known_identity", false, true, false, false, false},
		{"empty_bank_history", false, true, true, false, false},
		{"changed_ids", true, false, false, false, false},
		{"undo_replacement_and_resume_original", true, false, false, true, false},
		{"undo_replacement_after_original_account_id_rotation", true, false, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testPlaidRelink(t, tc.mixed, tc.knownIDs, tc.emptyHistory, tc.resume, tc.rotateBeforeReplacement)
		})
	}
}

func testPlaidRelink(t *testing.T, mixed, knownIDs, emptyHistory, resume, rotateBeforeReplacement bool) {
	t.Helper()
	g := openTestDB(t)
	const password = "synthetic-only-password"
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	user := model.User{Email: fmt.Sprintf("plaid-relink-%d@example.test", time.Now().UnixNano()), PasswordHash: hash, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal}
	if err := g.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := g.Where("user_id = ?", user.ID).Delete(&model.PlaidItem{}).Error; err != nil {
			t.Error(err)
		}
	})

	suffix := fmt.Sprintf("-%d", time.Now().UnixNano())
	oldItem, newItem := "old-item"+suffix, "new-item"+suffix
	var sendLate, sendRetiredChange, changedBalance, rotateOldChecking, rotateCard atomic.Bool
	var emptyBankHistory, changedHoldings, removeOldChecking, removeCurrentChecking, rotateNewChecking atomic.Bool
	var reportPreauthorization, revokePreauthorization atomic.Bool
	var sendOriginalIncrement, hideOriginalCard, showBothOriginalCheckingIDs atomic.Bool
	var archivedRevision, resend atomic.Int32
	var newRequestDays int
	var updateItem string
	today := time.Now().UTC()
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var request struct {
			AccessToken  string `json:"access_token"`
			PublicToken  string `json:"public_token"`
			Cursor       string `json:"cursor"`
			Transactions struct {
				DaysRequested int `json:"days_requested"`
			} `json:"transactions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		item := map[string]any{"item_id": request.AccessToken, "institution_id": "ins_fixture", "institution_name": "Fixture Bank", "products": []string{"transactions"}}
		response := map[string]any{"request_id": "fixture-request"}
		providerAccount := func(s string) string {
			if s == "-checking" && request.AccessToken == oldItem && rotateOldChecking.Load() {
				return oldItem + "-rotated-checking"
			}
			if s == "-checking" && request.AccessToken == newItem && rotateNewChecking.Load() {
				return newItem + "-rotated-checking"
			}
			if s == "-card" && rotateCard.Load() {
				return oldItem + "-rotated-card"
			}
			if knownIDs && s != "-checking" {
				return oldItem + s
			}
			return request.AccessToken + s
		}
		providerTransaction := func(s string) string {
			if knownIDs {
				return oldItem + s
			}
			return request.AccessToken + s
		}
		portfolios := []struct {
			suffix, name, subtype, security, symbol, kind string
			quantity                                      int
		}{
			{"-investment", "Fixture Brokerage", "brokerage", "fixture-equity", "FTEQ", "equity", 10},
			{"-crypto", "Fixture Exchange", "crypto exchange", "fixture-coin", "FTCOIN", "cryptocurrency", 5},
		}
		var securities, portfolioAccounts, holdings, trades []any
		if mixed {
			item["products"] = []string{"transactions", "investments"}
			for _, portfolio := range portfolios {
				accountID := providerAccount(portfolio.suffix)
				quantity := portfolio.quantity
				if request.AccessToken == newItem && portfolio.suffix == "-investment" && changedHoldings.Load() {
					quantity = 1
				}
				portfolioAccounts = append(portfolioAccounts, map[string]any{"account_id": accountID, "name": portfolio.name, "type": "investment", "subtype": portfolio.subtype, "balances": map[string]any{"current": quantity * 10, "iso_currency_code": "USD"}})
				securities = append(securities, map[string]any{"security_id": portfolio.security, "name": portfolio.name, "type": portfolio.kind, "ticker_symbol": portfolio.symbol, "iso_currency_code": "USD", "close_price": 10})
				holdings = append(holdings, map[string]any{"account_id": accountID, "security_id": portfolio.security, "quantity": quantity, "institution_price": 10, "institution_value": quantity * 10, "iso_currency_code": "USD"})
				trades = append(trades, map[string]any{"account_id": accountID, "security_id": portfolio.security, "investment_transaction_id": providerTransaction(portfolio.suffix + "-purchase"), "name": "Fixture trade " + portfolio.name, "type": "buy", "subtype": "buy", "price": 10, "quantity": portfolio.quantity, "amount": portfolio.quantity * 10, "fees": 0, "iso_currency_code": "USD", "date": today.AddDate(0, 0, -7).Format(time.DateOnly)})
			}
		}
		switch r.URL.Path {
		case "/item/public_token/exchange":
			response["access_token"], response["item_id"] = request.PublicToken, request.PublicToken
		case "/item/get":
			response["item"] = item
		case "/institutions/get_by_id":
			response["institution"] = map[string]any{"institution_id": "ins_fixture", "name": "Fixture Bank", "products": []string{"transactions"}}
		case "/accounts/get":
			account := func(suffix, name, mask, kind, subtype string, value int) map[string]any {
				return map[string]any{"account_id": providerAccount(suffix), "name": name, "mask": mask, "type": kind, "subtype": subtype, "balances": map[string]any{"current": value, "iso_currency_code": "USD"}}
			}
			balance := 4095
			if request.AccessToken == newItem && changedBalance.Load() {
				balance = 4105
			}
			checking := account("-checking", "Fixture Checking", "0200", "depository", "checking", balance)
			checking["persistent_account_id"] = "fixture-stable-checking"
			response["item"] = item
			accounts := []any{checking}
			if request.AccessToken == oldItem && showBothOriginalCheckingIDs.Load() {
				previous := account("-checking", "Fixture Checking", "0200", "depository", "checking", balance)
				previous["account_id"] = oldItem + "-checking"
				previous["persistent_account_id"] = "fixture-stable-checking"
				accounts = append(accounts, previous)
			}
			if request.AccessToken != oldItem || !hideOriginalCard.Load() {
				accounts = append(accounts, account("-card", "Fixture Card", "0300", "credit", "credit card", 460))
			}
			response["accounts"] = append(accounts, portfolioAccounts...)
		case "/investments/holdings/get":
			response["item"], response["accounts"], response["holdings"], response["securities"] = item, portfolioAccounts, holdings, securities
		case "/investments/transactions/get":
			response["item"], response["accounts"], response["securities"], response["investment_transactions"], response["total_investment_transactions"] = item, portfolioAccounts, securities, trades, len(trades)
		case "/link/token/create":
			if request.AccessToken == "" {
				newRequestDays = request.Transactions.DaysRequested
			} else {
				updateItem = request.AccessToken
			}
			response["link_token"], response["expiration"] = "fixture-link", today.Add(time.Hour).Format(time.RFC3339)
		case "/transactions/sync":
			transaction := func(account, id, name string, age, value int) map[string]any {
				return map[string]any{"account_id": providerAccount(account), "transaction_id": providerTransaction(id), "name": name, "merchant_name": name, "date": today.AddDate(0, 0, -age).Format(time.DateOnly), "amount": value, "iso_currency_code": "USD", "pending": false}
			}
			rows := []any{}
			if request.Cursor == "" {
				cardCharge := 15
				if resume {
					// A balanced card starts with an explicit zero estimate.
					cardCharge = 460
					if request.AccessToken == newItem {
						rows = append(rows, transaction("-card", "-early-card", "Fixture Archived Card", 210, 7))
					}
				}
				rows = append(rows, transaction("-checking", "-coffee-1", "Fixture Cafe", 20, 5),
					transaction("-checking", "-coffee-2", "Fixture Cafe", 20, 5),
					transaction("-card", "-card-charge", "Fixture Card Purchase", 18, cardCharge))
				if request.AccessToken == newItem {
					rows = append(rows, transaction("-checking", "-historical", "Fixture Older Purchase", 240, 25), transaction("-checking", "-new-charge", "Fixture New Purchase", 1, 4))
				}
			}
			removed := []any{}
			next := request.AccessToken + "-cursor"
			if request.AccessToken == oldItem && sendOriginalIncrement.Load() {
				if request.Cursor != oldItem+"-cursor" {
					t.Errorf("reauthorizing the original item lost its cursor: %q", request.Cursor)
				}
				rows = append(rows, transaction("-checking", "-resumed-charge", "Original connection resumed", 1, 13))
			}
			if reportPreauthorization.Load() {
				pending := transaction("-checking", "-preauth", "Fixture Gas Preauthorization", 4, 40)
				pending["pending"] = true
				rows = append(rows, pending)
			}
			if request.AccessToken == oldItem && revokePreauthorization.Load() {
				removed = append(removed, map[string]any{"transaction_id": providerTransaction("-preauth"), "account_id": providerAccount("-checking")})
			}
			if request.AccessToken == oldItem && removeOldChecking.Load() {
				removed = append(removed, map[string]any{"transaction_id": oldItem + "-coffee-1", "account_id": oldItem + "-checking"})
			}
			if request.AccessToken == newItem && removeCurrentChecking.Load() {
				removed = append(removed, map[string]any{"transaction_id": providerTransaction("-late-charge"), "account_id": providerAccount("-checking")})
			}
			if request.AccessToken == newItem && emptyBankHistory.Load() {
				rows = nil
			}
			if request.AccessToken == oldItem && sendRetiredChange.Load() {
				rows = append(rows, transaction("-checking", "-retired-charge", "Retired charge", 0, 100))
				removed = append(removed, map[string]any{"transaction_id": oldItem + "-coffee-1", "account_id": providerAccount("-checking")})
			}
			if request.AccessToken == newItem && request.Cursor == next && sendLate.Load() {
				rows = append(rows, transaction("-checking", "-late-charge", "Later purchase", 0, 10))
				next += "-next"
			}
			if request.AccessToken == newItem && strings.HasSuffix(request.Cursor, "-next") {
				next = request.Cursor
			}
			modified := []any{}
			if request.AccessToken == newItem && rotateNewChecking.Load() {
				modified = append(modified, transaction("-checking", "-coffee-1", "Fixture Cafe", 20, 5))
			}
			if request.AccessToken == newItem && resume {
				switch archivedRevision.Load() {
				case 1:
					modified = append(modified, transaction("-checking", "-historical", "Fixture Older Purchase", 240, 30))
					if rotateBeforeReplacement {
						modified = append(modified, transaction("-checking", "-uncertain", "Fixture Uncertain Purchase", 239, 40))
						modified = append(modified, transaction("-checking", "-earlier", "Fixture Earlier Revision", 238, 40))
					}
				case 2:
					if rotateBeforeReplacement {
						modified = append(modified, transaction("-checking", "-uncertain", "Fixture Uncertain Purchase", 239, 45))
						modified = append(modified, transaction("-checking", "-earlier", "Fixture Earlier Revision", 238, 45))
					}
				case 3:
					if rotateBeforeReplacement {
						rows = append(rows, transaction("-checking", "-uncertain", "Fixture Uncertain Purchase", 239, 45))
						rows = append(rows, transaction("-checking", "-earlier", "Fixture Earlier Revision", 238, 40))
					}
				}
			}
			if variant := resend.Load(); variant > 0 {
				entry := transaction("-checking", "-replayed", "Fixture Older Purchase", 240, 30)
				entry["transaction_id"] = "independent-source"
				entry["amount"] = json.Number("30.000000000000000001")
				switch variant {
				case replayAdded:
					rows = append(rows, entry)
				case replaySamePage, replayLinkInUpdate:
					entry["transaction_id"] = "posted-replay"
					update := transaction("-checking", "-replayed", "Fixture Older Purchase", 240, 31)
					update["transaction_id"] = "posted-replay"
					if variant == replayLinkInUpdate {
						entry["amount"] = json.Number("31")
						update["pending_transaction_id"] = "independent-source"
					} else {
						entry["pending_transaction_id"] = "independent-source"
					}
					rows = append(rows, entry)
					modified = append(modified, update)
				case replayPending, replayPendingModified, replayPostedOnly:
					entry["transaction_id"] = "posted-replay"
					if variant != replayPostedOnly {
						entry["pending_transaction_id"] = "independent-source"
					}
					if variant == replayPending {
						rows = append(rows, entry)
					} else {
						entry["amount"] = json.Number("31")
						modified = append(modified, entry)
					}
				case replayModified:
					modified = append(modified, entry)
				}
				next = request.Cursor + "-resend"
			}
			response["added"], response["modified"], response["removed"] = rows, modified, removed
			response["next_cursor"], response["has_more"], response["transactions_update_status"] = next, false, "HISTORICAL_UPDATE_COMPLETE"
		default:
			t.Errorf("unexpected provider route %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Error(err)
		}
	}))
	defer fixture.Close()
	gin.SetMode(gin.TestMode)
	cfg := config.Config{SessionSecret: "synthetic-only-session-secret", PlaidClientID: "fixture-id", PlaidSecret: "fixture-secret", PlaidEnv: fixture.URL, PlaidTokenKey: make([]byte, 32)}
	engine := router.New(cfg, g)
	var session *http.Cookie
	var requestContext context.Context
	request := func(method, path, body string, want int) []byte {
		t.Helper()
		for original, rendered := range map[string]string{"old-item": oldItem, "new-item": newItem} {
			path = strings.ReplaceAll(path, original, rendered)
			body = strings.ReplaceAll(body, original, rendered)
		}
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		if requestContext != nil {
			req = req.WithContext(requestContext)
		}
		req.Header.Set("Content-Type", "application/json")
		if session != nil {
			req.AddCookie(session)
		}
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, res.Code, want, res.Body.String())
		}
		if path == "/auth/signin" {
			session = res.Result().Cookies()[0]
		}
		return res.Body.Bytes()
	}
	var acc struct {
		Data  []model.Account `json:"data"`
		Total int             `json:"total"`
	}
	var tx struct {
		Data  []model.Transaction `json:"data"`
		Total int                 `json:"total"`
	}
	var worth struct {
		Data []struct {
			Total string `json:"total"`
		} `json:"data"`
	}
	read := func(search string) {
		t.Helper()
		if err := json.Unmarshal(request("GET", "/transactions?search="+search, "", 200), &tx); err != nil {
			t.Fatal(err)
		}
	}
	systemRows := func() int64 {
		var rows int64
		if err := g.Model(&model.Transaction{}).Where("user_id = ? AND source = 'system'", user.ID).Count(&rows).Error; err != nil {
			t.Fatal(err)
		}
		return rows
	}
	expectedEquity := int64(10)
	check := func(label string, accounts, coffee, card int, net string) {
		t.Helper()
		if err := json.Unmarshal(request("GET", "/accounts", "", 200), &acc); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(request("GET", "/dashboard/net-worth?months=1", "", 200), &worth); err != nil {
			t.Fatal(err)
		}
		if len(worth.Data) != 1 {
			t.Fatalf("expected one net worth point, got %+v", worth)
		}
		read("Fixture+Cafe")
		coffees := tx.Total
		read("Fixture+Card+Purchase")
		cards := tx.Total
		actualNet := worth.Data[0].Total
		t.Logf("%s: visible accounts=%d net worth=%s same-day same-amount coffees=%d same card purchase=%d", label, acc.Total, worth.Data[0].Total, coffees, cards)
		if mixed {
			// The purchases also contribute their -150 cash legs to the ledger.
			accounts += 2
			var summary struct {
				Data struct {
					NetWorth         string `json:"net_worth"`
					NetWorthComplete bool   `json:"net_worth_complete"`
				} `json:"data"`
			}
			if err := json.Unmarshal(request("GET", "/dashboard/summary", "", 200), &summary); err != nil || summary.Data.NetWorthComplete {
				t.Fatalf("expected a provisional total for missing cash: %v, %+v", err, summary.Data)
			}
			actualNet = summary.Data.NetWorth
			quantity := map[string]decimal.Decimal{}
			for _, account := range acc.Data {
				if account.AccountType != "investment" && account.AccountType != "crypto" {
					continue
				}
				var detail struct {
					Data struct {
						Positions []struct {
							Symbol   string
							Quantity decimal.Decimal
						}
					}
				}
				if err := json.Unmarshal(request("GET", fmt.Sprintf("/accounts/%d", account.ID), "", 200), &detail); err != nil {
					t.Fatal(err)
				}
				for _, position := range detail.Data.Positions {
					quantity[position.Symbol] = quantity[position.Symbol].Add(position.Quantity)
				}
			}
			t.Logf("%s: current net worth=%s equity=%s crypto=%s", label, actualNet, quantity["FTEQ"], quantity["FTCOIN"])
			if !quantity["FTEQ"].Equal(decimal.NewFromInt(expectedEquity)) || !quantity["FTCOIN"].Equal(decimal.NewFromInt(5)) {
				t.Fatalf("%s: unexpected holding quantity %+v", label, quantity)
			}
			var trades int64
			if err := g.Model(&model.Transaction{}).Where("user_id = ? AND plaid_transaction_id LIKE ?", user.ID, "%-purchase").Count(&trades).Error; err != nil || trades != 2 {
				t.Fatalf("%s investments: %d equity/crypto trade rows, %v", label, trades, err)
			}
			t.Logf("%s: investment and crypto trades=%d", label, trades)
		}
		if acc.Total != accounts || !decimal.RequireFromString(actualNet).Equal(decimal.RequireFromString(net)) || coffees != coffee || cards != card {
			t.Fatalf("%s did not match the expected ledger result", label)
		}
	}
	request("POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":%q}`, user.Email, password), 200)
	request("POST", "/plaid/link/exchange", `{"public_token":"old-item"}`, 201)
	reportPreauthorization.Store(knownIDs && !emptyHistory)
	request("POST", "/plaid/items/old-item/sync", "", 204)
	if reportPreauthorization.Swap(false) {
		read("Fixture+Gas+Preauthorization")
		if tx.Total != 1 {
			t.Fatal("expected the authorized charge on the original connection")
		}
		// Only the card can open while the checking authorization is pending.
		if got := systemRows(); got != 1 {
			t.Fatalf("before reversal: got %d system entries, want only the card opening", got)
		}
		revokePreauthorization.Store(true)
		request("POST", "/plaid/items/old-item/sync", "", 204)
		revokePreauthorization.Store(false)
		read("Fixture+Gas+Preauthorization")
		if tx.Total != 0 {
			t.Fatal("the original institution removed the authorization")
		}
		if got := systemRows(); got != 1 {
			t.Fatalf("reversal drain used the earlier report: got %d system entries", got)
		}
		request("POST", "/plaid/items/old-item/sync", "", 204)
	}
	// The reversed authorization must leave no extra 40 in the opening.
	originalNet, replacementNet := "3635", "3606"
	if knownIDs && !emptyHistory {
		if got := systemRows(); got != 2 {
			t.Fatalf("after reversal: got %d system entries, want one opening per account", got)
		}
	}
	if mixed {
		replacementNet = originalNet
	}
	check("original", 2, 2, 1, originalNet)
	read("Fixture+Cafe")
	markedID := tx.Data[0].ID
	var categoryID int64
	if err := g.Table("categories").Where("is_system AND slug = ?", "reconciliation").Select("id").Scan(&categoryID).Error; err != nil || categoryID == 0 {
		t.Fatal(err)
	}
	request("PATCH", fmt.Sprintf("/transactions/%d", markedID), fmt.Sprintf(`{"notes":"keep this","category_id":%d,"reviewed":true}`, categoryID), 200)
	request("POST", "/plaid/link/token", `{"plaid_item_id":"old-item"}`, 200)
	if updateItem != oldItem {
		t.Fatal("reauthorization must use the original Item")
	}
	request("POST", "/plaid/items/old-item/sync", "", 204)
	check("reauthorize using the original cursor and IDs", 2, 2, 1, originalNet)
	if knownIDs && !emptyHistory {
		rotateOldChecking.Store(true)
		request("POST", "/plaid/items/old-item/sync", "", 204)
		check("reauthorize when Plaid changes the account ID", 2, 2, 1, originalNet)
		removeOldChecking.Store(true)
		request("POST", "/plaid/items/old-item/sync", "", 204)
		check("reauthorize ignores removals from the retired account ID", 2, 2, 1, originalNet)
		removeOldChecking.Store(false)
		var cardID int64
		for _, account := range acc.Data {
			if account.AccountType == "credit_card" {
				cardID = account.ID
			}
		}
		rotateCard.Store(true)
		request("POST", "/plaid/items/old-item/sync", "", 409)
		var pending struct {
			Data struct{ Account struct{ ID int64 } }
		}
		if err := json.Unmarshal(request("GET", "/plaid/items/old-item/relink", "", 200), &pending); err != nil {
			t.Fatal(err)
		}
		request("POST", "/plaid/items/old-item/relink", fmt.Sprintf(`{"kind":"account","review_id":%d,"match_id":%d}`, pending.Data.Account.ID, cardID), 204)
		request("POST", "/plaid/items/old-item/sync", "", 204)
		check("reauthorize using an explicitly confirmed changed card ID", 2, 2, 1, originalNet)
	}
	if rotateBeforeReplacement {
		rotateOldChecking.Store(true)
		request("POST", "/plaid/items/old-item/sync", "", 204)
		check("original connection rotates a provider account ID before replacement", 2, 2, 1, originalNet)
	}
	request("POST", "/plaid/link/token", `{"product":"transactions"}`, 200)
	request("POST", "/plaid/link/exchange", `{"public_token":"new-item"}`, 201)
	if emptyHistory {
		originalRows := systemRows()
		emptyBankHistory.Store(true)
		changedBalance.Store(true)
		request("POST", "/plaid/items/new-item/sync", "", 502)
		check("empty new history leaves existing bank balance in place", 2, 2, 1, originalNet)
		if rows := systemRows(); rows != originalRows {
			t.Fatalf("pending history changed the count of system entries from %d to %d", originalRows, rows)
		}
		var item model.PlaidItem
		if err := g.Where("user_id = ? AND plaid_item_id = ?", user.ID, newItem).First(&item).Error; err != nil || item.Cursor != nil {
			t.Fatalf("pending history must leave the initial cursor intact: %v, %+v", err, item.Cursor)
		}
		emptyBankHistory.Store(false)
		changedBalance.Store(false)
	}
	syncStatus := 204
	if !knownIDs {
		syncStatus = 409
		changedBalance.Store(true)
	}
	request("POST", "/plaid/items/new-item/sync", "", syncStatus)
	check("relink with both connections live", 2, 2, 1, replacementNet)
	if knownIDs && !emptyHistory {
		read("Fixture+New+Purchase")
		if tx.Total != 1 {
			t.Fatal("a revoked authorization must not block a new charge")
		}
		reportPreauthorization.Store(true)
		request("POST", "/plaid/items/new-item/sync", "", 204)
		reportPreauthorization.Store(false)
		read("Fixture+Gas+Preauthorization")
		if tx.Total != 0 {
			t.Fatal("replayed history revived the revoked authorization")
		}
	}
	if !knownIDs {
		originalSession := session
		other := model.User{Email: "other-" + user.Email, PasswordHash: hash, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal}
		if err := g.Create(&other).Error; err != nil {
			t.Fatal(err)
		}
		session = nil
		request("POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":%q}`, other.Email, password), 200)
		request("GET", "/plaid/items/new-item/relink", "", 404)
		request("POST", "/plaid/items/new-item/relink", `{"kind":"account","review_id":1,"new":true}`, 404)
		request("POST", "/plaid/items/old-item/sync?reauthorized=true", "", 404)
		request("DELETE", "/plaid/items/new-item?undo_replacement=true", "", 404)
		otherSession := session
		session = originalSession
		original := append([]model.Account(nil), acc.Data...)
		recoverArchive := func(a model.Account, target string, report plaidsvc.ArchivedBankPreview) {
			t.Helper()
			selected := plaidsvc.ArchivedBankSelection{AccountID: a.ID, ReplacementID: report.ReplacementID,
				From: today.AddDate(0, 0, -365).Format(time.DateOnly), To: today.AddDate(0, 0, -21).Format(time.DateOnly), Preview: report.Digest}
			var card plaidsvc.ArchivedBankSelection
			for _, candidate := range original {
				if candidate.AccountType == "credit_card" {
					var result struct{ Data plaidsvc.ArchivedBankPreview }
					path := fmt.Sprintf("/accounts/%d/plaid-sources/preview?archived_history=true&from=%s&to=%s", candidate.ID, selected.From, selected.To)
					if err := json.Unmarshal(request("GET", path, "", 200), &result); err != nil || result.Data.Sources != 1 ||
						len(result.Data.Changes) != 1 || result.Data.Changes[0].Before != nil || result.Data.Changes[0].After.Amount.String() != "-7" {
						t.Fatalf("expected only the historical card flow: %v, %+v", err, result.Data)
					}
					card = plaidsvc.ArchivedBankSelection{AccountID: candidate.ID, ReplacementID: result.Data.ReplacementID, From: selected.From, To: selected.To, Preview: result.Data.Digest}
				}
			}
			if card.AccountID == 0 {
				t.Fatal("fixture card missing")
			}
			apply := func(selected ...plaidsvc.ArchivedBankSelection) string {
				body, err := json.Marshal(map[string]any{"accounts": selected})
				if err != nil {
					t.Fatal(err)
				}
				return string(body)
			}
			session = otherSession
			request("POST", "/plaid/items/old-item/archived-history", apply(card, selected), 404)
			session = originalSession
			stale := selected
			stale.Preview += "-changed"
			request("POST", "/plaid/items/old-item/archived-history", apply(card, stale), 409)
			request("POST", "/plaid/items/old-item/archived-history", apply(selected, selected), 409)
			var existing model.Transaction
			if err := g.Where("account_id = ? AND kind = ? AND id <> ?", a.ID, model.KindFlow, markedID).First(&existing).Error; err != nil {
				t.Fatal(err)
			}
			editPath := fmt.Sprintf("/transactions/%d", existing.ID)
			editBody := fmt.Sprintf(`{"transaction_date":%q}`, report.Changes[0].After.Date)
			// Race an ordinary edit against the first insert after preview validation.
			// Start each phase from its actual trigger: preparation may take as long
			// as needed, while the edit gets a bounded window to reach the database
			// and be observed waiting on the recovery transaction before we cancel it.
			result := httptest.NewRecorder()
			type raceRequestResult struct {
				code int
				body string
				at   time.Time
			}
			type insertTrigger struct {
				at  time.Time
				pid int
				err error
			}
			type editAtDatabase struct {
				at  time.Time
				pid int
				err error
			}
			runDateEditRace := func() error {
				const (
					preparationLimit = 15 * time.Second
					observationLimit = 5 * time.Second
					editRequestLimit = 10 * time.Second
					requestExitLimit = 10 * time.Second
					cleanupExitLimit = 10 * time.Second
				)
				sqlDB, err := g.DB()
				if err != nil {
					return fmt.Errorf("date edit race observer connection: %w", err)
				}
				observer, err := sqlDB.Conn(context.Background())
				if err != nil {
					return fmt.Errorf("date edit race observer connection: %w", err)
				}
				defer observer.Close()

				const (
					createCallback = "fixture:date_edit"
					updateCallback = "fixture:date_edit_update"
				)
				insertCh := make(chan insertTrigger, 1)
				editAtDBCh := make(chan editAtDatabase, 1)
				recoverDone := make(chan raceRequestResult, 1)
				editDone := make(chan raceRequestResult, 1)
				releaseInsert := make(chan struct{})
				var released, triggered, editReachedDB atomic.Bool
				release := func() {
					if released.CompareAndSwap(false, true) {
						close(releaseInsert)
					}
				}
				recoverCtx, cancelRecover := context.WithTimeout(context.Background(), 30*time.Second)
				cancelEdit := func() {}
				var recoverStarted, editStarted, recoverJoined, editJoined bool
				var recoverResp, editResp raceRequestResult
				defer func() {
					cancelRecover()
					cancelEdit()
					release()
					cleanupDeadline := time.Now().Add(cleanupExitLimit)
					if recoverStarted && !recoverJoined {
						select {
						case recoverResp = <-recoverDone:
							recoverJoined = true
						case <-time.After(time.Until(cleanupDeadline)):
							t.Errorf("date edit race cleanup: recovery request did not exit")
						}
					}
					if editStarted && !editJoined {
						select {
						case editResp = <-editDone:
							editJoined = true
						case <-time.After(time.Until(cleanupDeadline)):
							t.Errorf("date edit race cleanup: edit request did not exit")
						}
					}
					_ = g.Callback().Update().Remove(updateCallback)
					_ = g.Callback().Create().Remove(createCallback)
				}()

				if err := g.Callback().Create().Before("gorm:create").Register(createCallback, func(stmt *gorm.DB) {
					if stmt.Statement.Table != "transactions" || !triggered.CompareAndSwap(false, true) {
						return
					}
					event := insertTrigger{at: time.Now()}
					query := stmt.Session(&gorm.Session{NewDB: true})
					if err := query.Raw("SELECT pg_backend_pid()").Scan(&event.pid).Error; err != nil {
						event.err = err
					}
					insertCh <- event
					<-releaseInsert
				}); err != nil {
					return fmt.Errorf("date edit race create callback: %w", err)
				}
				if err := g.Callback().Update().Before("gorm:update").Register(updateCallback, func(stmt *gorm.DB) {
					target, ok := stmt.Statement.Dest.(*model.Transaction)
					if !ok || stmt.Statement.Table != "transactions" || target.ID != existing.ID ||
						target.TransactionDate.Format(time.DateOnly) != report.Changes[0].After.Date ||
						!editReachedDB.CompareAndSwap(false, true) {
						return
					}
					event := editAtDatabase{at: time.Now()}
					query := stmt.Session(&gorm.Session{NewDB: true})
					if err := query.Raw("SELECT pg_backend_pid()").Scan(&event.pid).Error; err != nil {
						event.err = err
					}
					editAtDBCh <- event
				}); err != nil {
					return fmt.Errorf("date edit race update callback: %w", err)
				}

				recoverPath := strings.ReplaceAll("/plaid/items/old-item/archived-history", "old-item", oldItem)
				recoverBody := apply(selected, card)
				for original, rendered := range map[string]string{"old-item": oldItem, "new-item": newItem} {
					recoverBody = strings.ReplaceAll(recoverBody, original, rendered)
				}
				recoverReq := httptest.NewRequestWithContext(recoverCtx, "POST", "/api/v1"+recoverPath, strings.NewReader(recoverBody))
				recoverReq.Header.Set("Content-Type", "application/json")
				recoverReq.AddCookie(session)
				raceStart := time.Now()
				recoverStarted = true
				go func() {
					rec := httptest.NewRecorder()
					engine.ServeHTTP(rec, recoverReq)
					recoverDone <- raceRequestResult{code: rec.Code, body: rec.Body.String(), at: time.Now()}
				}()

				prepTimer := time.NewTimer(preparationLimit)
				var trigger insertTrigger
				select {
				case trigger = <-insertCh:
					if !prepTimer.Stop() {
						select {
						case <-prepTimer.C:
						default:
						}
					}
				case recoverResp = <-recoverDone:
					recoverJoined = true
					prepTimer.Stop()
					return fmt.Errorf("date edit race preparation: recovery request exited (%d) before first insert: %s", recoverResp.code, recoverResp.body)
				case <-prepTimer.C:
					return fmt.Errorf("date edit race timeout in preparation: first insert callback did not trigger within %s", preparationLimit)
				}
				preparation := trigger.at.Sub(raceStart)
				if trigger.err != nil {
					return fmt.Errorf("date edit race preparation: recovery backend pid query: %w", trigger.err)
				}
				if trigger.pid == 0 {
					return fmt.Errorf("date edit race preparation: recovery backend pid missing")
				}

				observationDeadline := trigger.at.Add(observationLimit)
				preQueryCtx, cancelPreQuery := context.WithDeadline(context.Background(), observationDeadline)
				var observerPID int
				var recoveryPresent bool
				preQueryErr := observer.QueryRowContext(preQueryCtx, `SELECT pg_backend_pid(), EXISTS (
					SELECT FROM pg_stat_activity WHERE pid = $1
				)`, trigger.pid).Scan(&observerPID, &recoveryPresent)
				preQueryContextErr := preQueryCtx.Err()
				cancelPreQuery()
				if preQueryErr != nil {
					if preQueryContextErr == context.DeadlineExceeded {
						return fmt.Errorf("date edit race timeout in pre-observation: observer query exceeded %s observation window (preparation=%s)", observationLimit, preparation)
					}
					return fmt.Errorf("date edit race pre-observation observer query: %w", preQueryErr)
				}
				if !recoveryPresent {
					return fmt.Errorf("date edit race pre-observation: recovery backend %d is not present in pg_stat_activity", trigger.pid)
				}
				if observerPID == 0 || observerPID == trigger.pid {
					return fmt.Errorf("date edit race pre-observation: observer backend %d must differ from recovery backend %d", observerPID, trigger.pid)
				}
				preObservedAt := time.Now()

				editCtx, stopEdit := context.WithDeadline(context.Background(), trigger.at.Add(editRequestLimit))
				cancelEdit = stopEdit
				edit := httptest.NewRequestWithContext(editCtx, "PATCH", "/api/v1"+editPath, strings.NewReader(editBody))
				edit.Header.Set("Content-Type", "application/json")
				edit.AddCookie(session)
				editStartedAt := time.Now()
				if !preObservedAt.Before(editStartedAt) {
					return fmt.Errorf("date edit race pre-observation: recovery backend %d was observed after the edit request started", trigger.pid)
				}
				editStarted = true
				go func() {
					engine.ServeHTTP(result, edit)
					editDone <- raceRequestResult{code: result.Code, body: result.Body.String(), at: time.Now()}
				}()

				dispatchTimer := time.NewTimer(time.Until(observationDeadline))
				var editReady editAtDatabase
				select {
				case editReady = <-editAtDBCh:
					if !dispatchTimer.Stop() {
						select {
						case <-dispatchTimer.C:
						default:
						}
					}
				case editResp = <-editDone:
					editJoined = true
					dispatchTimer.Stop()
					return fmt.Errorf("date edit committed between preview validation and insert (completed during request scheduling: %d %s)", editResp.code, editResp.body)
				case <-dispatchTimer.C:
					return fmt.Errorf("date edit race timeout in request scheduling: date edit update did not reach the database within %s of the insert trigger (preparation=%s)", observationLimit, preparation)
				}
				if editReady.err != nil {
					return fmt.Errorf("date edit race request scheduling: edit backend pid query: %w", editReady.err)
				}
				if editReady.pid == 0 || editReady.pid == trigger.pid {
					return fmt.Errorf("date edit race request scheduling: unexpected edit backend pid %d for recovery backend %d", editReady.pid, trigger.pid)
				}
				if editReady.pid == observerPID {
					return fmt.Errorf("date edit race request scheduling: observer backend %d must differ from edit backend %d", observerPID, editReady.pid)
				}
				requestScheduling := editReady.at.Sub(trigger.at)

				blocked := false
				for !blocked {
					select {
					case editResp = <-editDone:
						editJoined = true
						return fmt.Errorf("date edit committed between preview validation and insert (completed before lock observation: %d %s)", editResp.code, editResp.body)
					default:
					}
					if !time.Now().Before(observationDeadline) {
						return fmt.Errorf("date edit race timeout in database wait: PostgreSQL did not confirm backend %d waiting on recovery backend %d within %s of the insert trigger (preparation=%s, request_scheduling=%s)",
							editReady.pid, trigger.pid, observationLimit, preparation, requestScheduling)
					}
					queryCtx, cancelQuery := context.WithDeadline(context.Background(), observationDeadline)
					err := observer.QueryRowContext(queryCtx, `SELECT EXISTS (
						SELECT FROM pg_stat_activity
						WHERE pid = $1 AND wait_event_type = 'Lock' AND $2 = ANY(pg_blocking_pids(pid))
					)`, editReady.pid, trigger.pid).Scan(&blocked)
					queryErr := queryCtx.Err()
					cancelQuery()
					if err != nil {
						if queryErr == context.DeadlineExceeded {
							return fmt.Errorf("date edit race timeout in database wait: observer query exceeded %s observation window (preparation=%s, request_scheduling=%s)", observationLimit, preparation, requestScheduling)
						}
						return fmt.Errorf("date edit race database wait observer query: %w", err)
					}
					if blocked {
						break
					}
					select {
					case editResp = <-editDone:
						editJoined = true
						return fmt.Errorf("date edit committed between preview validation and insert (completed before lock observation: %d %s)", editResp.code, editResp.body)
					case <-time.After(2 * time.Millisecond):
					}
				}
				blockedAt := time.Now()
				t.Logf("date edit race observation: observer_backend=%d recovery_backend=%d edit_backend=%d pre_observed_before_patch=%s pre_observed_after_insert=%s waiter_blocked_by_recovery=true",
					observerPID, trigger.pid, editReady.pid, editStartedAt.Sub(preObservedAt), preObservedAt.Sub(trigger.at))
				t.Logf("date edit race phases: preparation=%s request_scheduling=%s database_wait_until_observed=%s total_to_observed_block=%s waiter_backend=%d blocker_backend=%d",
					preparation, requestScheduling, blockedAt.Sub(editReady.at), blockedAt.Sub(trigger.at), editReady.pid, trigger.pid)

				cancelRecover()
				release()
				cancelAt := time.Now()
				exitDeadline := cancelAt.Add(requestExitLimit)
				if !recoverJoined {
					exitTimer := time.NewTimer(time.Until(exitDeadline))
					select {
					case recoverResp = <-recoverDone:
						recoverJoined = true
						exitTimer.Stop()
					case <-exitTimer.C:
						return fmt.Errorf("date edit race timeout in recovery request exit: cancellation did not return the recovery request within %s (preparation=%s, request_scheduling=%s)", requestExitLimit, preparation, requestScheduling)
					}
				}
				if recoverResp.code != 502 {
					return fmt.Errorf("POST %s: got %d want 502: %s", recoverPath, recoverResp.code, recoverResp.body)
				}
				if !editJoined {
					exitTimer := time.NewTimer(time.Until(exitDeadline))
					select {
					case editResp = <-editDone:
						editJoined = true
						exitTimer.Stop()
					case <-exitTimer.C:
						return fmt.Errorf("date edit race timeout in edit request exit: recovery rollback did not complete the date edit within %s (preparation=%s, request_scheduling=%s)", requestExitLimit, preparation, requestScheduling)
					}
				}
				t.Logf("date edit race phases: cancel_to_recovery_exit=%s recovery_status=%d cancel_to_edit_exit=%s",
					recoverResp.at.Sub(cancelAt), recoverResp.code, editResp.at.Sub(cancelAt))
				return nil
			}
			if err := runDateEditRace(); err != nil {
				t.Fatal(err)
			}
			if result.Code != 200 {
				t.Fatalf("edit after rollback: %d %s", result.Code, result.Body)
			}
			var moved model.Transaction
			if err := g.First(&moved, existing.ID).Error; err != nil || moved.TransactionDate.Format(time.DateOnly) != report.Changes[0].After.Date {
				t.Fatalf("edit did not move the protected date: %v", err)
			}
			request("POST", "/plaid/items/old-item/archived-history", apply(card, selected), 409)
			read("Fixture+Archived+Card")
			if tx.Total != 0 {
				t.Fatal("stale second account left the first account partially booked")
			}
			request("PATCH", editPath, fmt.Sprintf(`{"transaction_date":%q}`, existing.TransactionDate.Format(time.DateOnly)), 200)
			if err := g.Model(&model.Transaction{}).Where("id = ?", existing.ID).Update("notes", "edited since preview").Error; err != nil {
				t.Fatal(err)
			}
			request("POST", "/plaid/items/old-item/archived-history", apply(card, selected), 409)
			var refreshed struct{ Data plaidsvc.ArchivedBankPreview }
			if err := json.Unmarshal(request("GET", target, "", 200), &refreshed); err != nil {
				t.Fatal(err)
			}
			selected.Preview = refreshed.Data.Digest
			var beforeOpening model.Transaction
			if err := g.Where("account_id=? AND kind=?", a.ID, model.KindOpeningBalance).First(&beforeOpening).Error; err != nil {
				t.Fatal(err)
			}
			var cardOpening model.Transaction
			if err := g.Where("account_id=? AND kind=?", card.AccountID, model.KindOpeningBalance).First(&cardOpening).Error; err != nil || !cardOpening.Amount.IsZero() {
				t.Fatalf("expected an initial zero opening: %v", err)
			}
			cancelCtx, cancel := context.WithCancel(context.Background())
			sawInsert := false
			callback := g.Callback().Create().After("gorm:create")
			if err := callback.Register("fixture:cancel_archive_recovery", func(stmt *gorm.DB) {
				if stmt.Statement.Table == "transactions" && stmt.RowsAffected > 0 {
					sawInsert = true
					cancel()
				}
			}); err != nil {
				t.Fatal(err)
			}
			requestContext = cancelCtx
			request("POST", "/plaid/items/old-item/archived-history", apply(selected, card), 502)
			requestContext = nil
			cancel()
			if err := g.Callback().Create().Remove("fixture:cancel_archive_recovery"); err != nil || !sawInsert {
				t.Fatalf("did not cancel active recovery: inserted=%t, unregister=%v", sawInsert, err)
			}
			read("Fixture+Older+Purchase")
			if tx.Total != 0 {
				t.Fatal("a failed batch left a partially recovered entry")
			}
			var recovery struct{ Data plaidsvc.ArchivedBankRecovery }
			if err := json.Unmarshal(request("POST", "/plaid/items/old-item/archived-history", apply(card, selected), 200), &recovery); err != nil ||
				recovery.Data.Inserted != 2 || recovery.Data.ReceiptID <= 0 {
				t.Fatalf("recover exactly the previewed entry: %+v, %v", recovery, err)
			}
			request("POST", "/plaid/items/old-item/archived-history", apply(card, selected), 409)
			read("Fixture+Older+Purchase")
			if tx.Total != 1 {
				t.Fatal("recovery did not add the previewed entry once")
			}
			undo := fmt.Sprintf(`{"receipt_id":%d}`, recovery.Data.ReceiptID)
			session = otherSession
			request("POST", "/plaid/items/old-item/archived-history/undo", undo, 404)
			session = originalSession
			var recovered model.Transaction
			if err := g.Where("account_id = ? AND description = ?", a.ID, "Fixture Older Purchase").First(&recovered).Error; err != nil {
				t.Fatal(err)
			}
			recoveryFixtureTimestamp := recovered.UpdatedAt
			if err := g.Model(&recovered).Update("notes", "keep this too").Error; err != nil {
				t.Fatal(err)
			}
			request("POST", "/plaid/items/old-item/archived-history/undo", undo, 409)
			read("Fixture+Older+Purchase")
			if tx.Total != 1 {
				t.Fatal("undo after an edit withdrew the recovered entry")
			}
			read("Fixture+Archived+Card")
			if tx.Total != 1 {
				t.Fatal("a rejected reversal withdrew the other account's entry")
			}
			if err := g.Model(&recovered).UpdateColumns(map[string]any{"updated_at": recoveryFixtureTimestamp, "notes": nil}).Error; err != nil {
				t.Fatal(err)
			}
			request("POST", "/plaid/items/old-item/archived-history/undo", undo, 204)
			read("Fixture+Older+Purchase")
			if tx.Total != 0 {
				t.Fatal("undo did not withdraw the recovered entry")
			}
			if err := g.First(&existing, existing.ID).Error; err != nil || existing.Notes == nil || *existing.Notes != "edited since preview" {
				t.Fatal("the pre-existing edit changed during recovery or reversal")
			}
			var afterOpening model.Transaction
			if g.First(&afterOpening, beforeOpening.ID).Error != nil ||
				!afterOpening.Amount.Equal(beforeOpening.Amount) || !afterOpening.TransactionDate.Equal(beforeOpening.TransactionDate) {
				t.Fatal("reversal failed to restore the original opening")
			}
			read("Fixture+Archived+Card")
			var openings []model.Transaction
			if tx.Total != 0 || g.Where("account_id = ? AND kind = ?", card.AccountID, model.KindOpeningBalance).Find(&openings).Error != nil ||
				len(openings) != 1 || openings[0].ID != cardOpening.ID || !openings[0].Amount.IsZero() ||
				!openings[0].TransactionDate.Equal(cardOpening.TransactionDate) {
				t.Fatal("reversal must withdraw the recovered card transaction and restore the original zero opening")
			}
		}
		var accountMatches, recordedMatches int
		for stage := 0; stage < 2; stage++ {
			for range 10 {
				var pending struct {
					Data *struct {
						Kind    string
						Account struct {
							ID   int64
							Name string
						}
						Transaction struct{ ID int64 }
					}
				}
				if err := json.Unmarshal(request("GET", "/plaid/items/new-item/relink", "", 200), &pending); err != nil {
					t.Fatal(err)
				}
				if pending.Data == nil {
					break
				}
				review := pending.Data
				var body string
				switch review.Kind {
				case "account":
					for _, a := range original {
						if a.Name == review.Account.Name {
							body = fmt.Sprintf(`{"kind":"account","review_id":%d,"match_id":%d}`, review.Account.ID, a.ID)
						}
					}
					accountMatches++
				case "transaction":
					// Fixture IDs identify the real correspondence independently
					// of the identical merchant, date, and amount on both coffees.
					var upstream string
					if err := g.Table("plaid_transaction_links").Where("id = ?", review.Transaction.ID).Select("external_id").Scan(&upstream).Error; err != nil {
						t.Fatal(err)
					}
					var previous model.Transaction
					err := g.Where("user_id = ? AND plaid_transaction_id = ?", user.ID, strings.Replace(upstream, newItem, oldItem, 1)).First(&previous).Error
					if err == nil {
						body = fmt.Sprintf(`{"kind":"transaction","review_id":%d,"match_id":%d}`, review.Transaction.ID, previous.ID)
					} else {
						body = fmt.Sprintf(`{"kind":"transaction","review_id":%d,"new":true}`, review.Transaction.ID)
					}
					recordedMatches++
				default:
					t.Fatalf("unexpected review %s", review.Kind)
				}
				request("POST", "/plaid/items/new-item/relink", body, 204)
			}
			if stage == 0 {
				changedHoldings.Store(true)
				originalRows := systemRows()
				request("POST", "/plaid/items/new-item/sync", "", 409)
				check("uncertain history held out of the ledger", 2, 2, 1, "3635")
				request("POST", "/plaid/items/new-item/sync-holdings", "", 502)
				check("holdings-only sync also defers the pending snapshots", 2, 2, 1, "3635")
				if rows := systemRows(); rows != originalRows {
					t.Fatalf("pending holdings changed the count of system entries from %d to %d", originalRows, rows)
				}
				if resume {
					for _, revision := range []int32{1, 2, 3, 0} {
						archivedRevision.Store(revision)
						request("POST", "/plaid/items/new-item/sync-transactions", "", 409)
					}
					for _, a := range acc.Data {
						if a.PlaidItemID == nil || *a.PlaidItemID != newItem {
							t.Fatal("the pending replacement must have attached to the ledger accounts")
						}
					}
					request("DELETE", "/plaid/items/new-item", "", 409)
					request("DELETE", "/plaid/items/old-item", "", 409)
					if rotateBeforeReplacement {
						// An older release could already have disconnected the original.
						// Its retired binding still protects the pending replacement.
						old := g.Unscoped().Model(&model.PlaidItem{}).Where("user_id = ? AND plaid_item_id = ?", user.ID, oldItem)
						if err := old.Update("deleted_at", time.Now()).Error; err != nil {
							t.Fatal(err)
						}
						request("DELETE", "/plaid/items/new-item?undo_replacement=true", "", 409)
						request("DELETE", "/plaid/items/new-item", "", 409)
						if !strings.Contains(string(request("GET", "/plaid/items", "", 200)), `"replacement_pending":true`) {
							t.Fatal("disconnecting the original must not hide the replacement's pending state")
						}
						if err := old.Update("deleted_at", today.Add(-time.Hour)).Error; err != nil {
							t.Fatal(err)
						}
						if strings.Contains(string(request("GET", "/plaid/items", "", 200)), `"replacement_pending":true`) {
							t.Fatal("an original disconnected before replacement is older history")
						}
						if err := old.Update("deleted_at", nil).Error; err != nil {
							t.Fatal(err)
						}
					}
					if rotateBeforeReplacement {
						showBothOriginalCheckingIDs.Store(true)
						request("DELETE", "/plaid/items/new-item?undo_replacement=true", "", 409)
						showBothOriginalCheckingIDs.Store(false)

						// A prior card binding whose history was never verified
						// rules out undo but leaves the pending replacement attached.
						priorCard := g.Table("plaid_account_links").Where("user_id = ? AND external_id = ? AND retired", user.ID, oldItem+"-card")
						if err := priorCard.Update("relinked_at", today).Error; err != nil {
							t.Fatal(err)
						}
						request("DELETE", "/plaid/items/new-item", "", 409)
						request("DELETE", "/plaid/items/new-item?undo_replacement=true", "", 409)
						if err := priorCard.Update("relinked_at", nil).Error; err != nil {
							t.Fatal(err)
						}
					}
					hideOriginalCard.Store(true)
					request("DELETE", "/plaid/items/new-item?undo_replacement=true", "", 409)
					hideOriginalCard.Store(false)
					rotateOldChecking.Store(true)
					request("POST", "/plaid/items/old-item/sync?reauthorized=true", "", 204)
					check("only a successful undo can switch the connection", 2, 2, 1, "3635")
					for _, a := range acc.Data {
						if a.PlaidItemID == nil || *a.PlaidItemID != newItem {
							t.Fatal("ordinary sync must not reclaim the account bindings")
						}
					}
					request("POST", "/plaid/link/token", `{"plaid_item_id":"old-item"}`, 200)
					if updateItem != oldItem {
						t.Fatal("recovery must reauthorize the original upstream Item")
					}
					request("DELETE", "/plaid/items/new-item?undo_replacement=true", "", 200)
					request("DELETE", "/plaid/items/new-item?undo_replacement=true", "", 404)
					check("undo preserves ledger and balance before normal sync", 2, 2, 1, "3635")
					if !rotateBeforeReplacement {
						// Simulate a replacement disabled in an older version.
						if err := g.Table("plaid_source_rows").Where("user_id = ? AND reason = ?", user.ID, "archived_history_ready").
							Update("reason", "account_or_history_review").Error; err != nil {
							t.Fatal(err)
						}
					}
					for _, a := range original {
						if a.AccountType != "checking" {
							continue
						}
						target := fmt.Sprintf("/accounts/%d/plaid-sources/preview?archived_history=true&from=%s&to=%s",
							a.ID, today.AddDate(0, 0, -365).Format(time.DateOnly), today.AddDate(0, 0, -21).Format(time.DateOnly))
						var preview struct{ Data plaidsvc.ArchivedBankPreview }
						if err := json.Unmarshal(request("GET", target, "", 200), &preview); err != nil {
							t.Fatal(err)
						}
						if preview.Data.Sources != 1 || preview.Data.ReplacementID == 0 || len(preview.Data.Changes) != 1 || len(preview.Data.Balances) == 0 {
							t.Fatalf("expected one archived purchase without any opening change: %+v", preview.Data)
						}
						if rotateBeforeReplacement && preview.Data.Ambiguous != 2 {
							t.Fatalf("expected two ambiguous purchases after retries of opposite revisions: %+v", preview.Data)
						}
						if rotateBeforeReplacement {
							// Simulate an older build overwriting the first correction on retry.
							changed := g.Exec(`UPDATE plaid_source_rows SET event = 'added', replay_seen_at = last_seen_at
								WHERE account_id = ? AND provider_id LIKE '%-earlier' AND event = 'modified' AND last_seen_at > first_seen_at`, a.ID)
							if changed.Error != nil || changed.RowsAffected != 1 {
								t.Fatalf("expected one repeated correction: %v, %d rows", changed.Error, changed.RowsAffected)
							}
							var legacy struct{ Data plaidsvc.ArchivedBankPreview }
							if err := json.Unmarshal(request("GET", target, "", 200), &legacy); err != nil || legacy.Data.Sources != 1 || legacy.Data.Ambiguous != 2 {
								t.Fatalf("legacy retry selected an uncertain revision: %+v, %v", legacy.Data, err)
							}
						}
						change := preview.Data.Changes[0]
						if change.SourceID == 0 || change.After == nil || change.After.Description != "Fixture Older Purchase" ||
							change.After.Amount.String() != "-30" || change.Before != nil {
							t.Fatalf("unexpected archived purchase: %+v", change)
						}
						if !rotateBeforeReplacement {
							checkRecoveryPreview(t, g, user.ID, a.ID, change.SourceID, change.After.Date, func(db *gorm.DB, variant int32, failedID int64) {
								api := router.New(cfg, db)
								resend.Store(variant)
								defer resend.Store(0)
								path, want := "/api/v1/plaid/items/"+oldItem+"/sync", http.StatusNoContent
								if variant == 0 {
									path, want = fmt.Sprintf("/api/v1/plaid/errors/%d/retry", failedID), http.StatusUnprocessableEntity
								}
								req := httptest.NewRequest("POST", path, nil)
								req.AddCookie(session)
								res := httptest.NewRecorder()
								api.ServeHTTP(res, req)
								if res.Code != want || (variant == 0 && !strings.Contains(res.Body.String(), "PLAID_SYNC_ERROR_REPLAY")) {
									t.Errorf("resend HTTP %d want %d", res.Code, want)
								}
							})
						}
						point := preview.Data.Balances[len(preview.Data.Balances)-1]
						if point.Difference.String() != "-30" {
							t.Fatalf("preview hid the change to the covered balance: %+v", point)
						}
						read("Fixture+Older+Purchase")
						if tx.Total != 0 {
							t.Fatal("read-only archived preview wrote a ledger entry")
						}
						if !rotateBeforeReplacement {
							recoverArchive(a, target, preview.Data)
						}
					}
					sendOriginalIncrement.Store(true)
					for range 2 {
						request("POST", "/plaid/items/old-item/sync", "", 204)
					}
					sendOriginalIncrement.Store(false)
					resumedNet := "3622" // new $13 purchase
					if rotateBeforeReplacement {
						resumedNet = "3585"
					} // $30 and $7 archived purchases
					check("resume the original connection", 2, 2, 1, resumedNet)
					for _, a := range acc.Data {
						if a.PlaidItemID == nil || *a.PlaidItemID != oldItem {
							t.Fatal("undo did not restore the original account bindings")
						}
					}
					read("Fixture+Older+Purchase")
					wantReplayed := 0
					if rotateBeforeReplacement {
						wantReplayed = 1
					}
					if tx.Total != wantReplayed {
						t.Fatalf("ordinary sync replayed %d pending rows, expected %d", tx.Total, wantReplayed)
					}
					read("Fixture+Archived+Card")
					if tx.Total != wantReplayed {
						t.Fatalf("ordinary sync replayed %d card entries, expected %d", tx.Total, wantReplayed)
					}
					read("Original+connection+resumed")
					if tx.Total != 1 {
						t.Fatalf("expected the original incremental transaction once, got %d", tx.Total)
					}
					request("POST", "/plaid/items/new-item/sync", "", 404)
					check("disconnect the pending replacement", 2, 2, 1, resumedNet)
					var saved model.Transaction
					if err := g.First(&saved, markedID).Error; err != nil || saved.Notes == nil || *saved.Notes != "keep this" || saved.CategoryID == nil || *saved.CategoryID != categoryID {
						t.Fatalf("reauthorization did not preserve the original ledger edit: %v", err)
					}
					return
				}
			}
		}
		if accountMatches != 3 || recordedMatches != 7 {
			t.Fatalf("unexpected review totals: accounts=%d records=%d", accountMatches, recordedMatches)
		}
		request("POST", "/plaid/items/new-item/sync", "", 204)
		check("verified investment history releases the held snapshot", 2, 2, 1, "3606")
		changedHoldings.Store(false)
		rotateNewChecking.Store(true)
		request("POST", "/plaid/link/token", `{"plaid_item_id":"new-item"}`, 200)
		if updateItem != newItem {
			t.Fatal("reauthorizing the replacement connection must use its existing Item")
		}
		request("POST", "/plaid/items/new-item/sync", "", 204)
		check("reauthorizing after matching transactions reuses their recorded IDs", 2, 2, 1, "3606")
	}
	finalNet := replacementNet
	if !knownIDs {
		finalNet = "3606"
	}
	request("POST", "/plaid/items/old-item/sync?reauthorized=true", "", 204)
	request("DELETE", "/plaid/items/new-item?undo_replacement=true", "", 409)
	check("reauthorization leaves a fully synced replacement attached", 2, 2, 1, finalNet)
	for _, a := range acc.Data {
		if a.PlaidItemID == nil || *a.PlaidItemID != newItem {
			t.Fatal("reauthorization must not replace a connection that already imported history")
		}
	}
	sendRetiredChange.Store(true)
	request("POST", "/plaid/items/old-item/sync-accounts", "", 200)
	request("POST", "/plaid/items/old-item/sync-transactions", "", 200)
	sendLate.Store(true)
	client, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "fixture-id", Secret: "fixture-secret", Env: fixture.URL})
	if err != nil {
		t.Fatal(err)
	}
	box, err := crypto.NewSecretBox(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	items := relinkTestItems{repository.NewPlaidItemRepository(g), user.ID}
	accounts := repository.NewAccountRepository(g)
	assets := repository.NewAssetRepository(g)
	positions := repository.NewPositionRepository(g)
	pii := service.NewPIIService(repository.NewPIIRepository(g), service.NewAccountService(g, accounts, assets, positions))
	sync := plaidsvc.NewService(client, box, items, accounts, repository.NewTransactionRepository(g), repository.NewPlaidSyncErrorRepository(g), assets, positions, pii, nil, g)
	scheduler := plaidsvc.NewSyncScheduler(sync, items, accounts).WithPause(0)
	for range 2 {
		if result := scheduler.RunOnce(context.Background()); result.Failed != 0 || result.Synced < 1 {
			t.Fatalf("scheduled relink retry failed: %+v", result)
		}
	}
	finalNet = decimal.RequireFromString(finalNet).Sub(decimal.NewFromInt(10)).String()
	check("retry both connections", 2, 2, 1, finalNet)
	read("Retired+charge")
	if tx.Total != 0 {
		t.Fatal("the superseded source still wrote to the ledger")
	}
	read("Later+purchase")
	if tx.Total != 1 {
		t.Fatal("expected one transaction from a subsequent sync")
	}
	if knownIDs {
		finalNet = replacementNet
		removeCurrentChecking.Store(true)
		request("POST", "/plaid/items/new-item/sync", "", 204)
		read("Later+purchase")
		if tx.Total != 0 {
			t.Fatal("the current linked account must still be able to remove its own transaction")
		}
	}
	request("DELETE", "/plaid/items/old-item", "", 204)
	check("disconnect old connection only", 2, 2, 1, finalNet)
	read("Fixture+Older+Purchase")
	if tx.Total != 1 {
		t.Fatal("expected one older purchase")
	}
	read("Fixture+New+Purchase")
	if tx.Total != 1 {
		t.Fatal("expected one new purchase")
	}
	var saved model.Transaction
	if err := g.First(&saved, markedID).Error; err != nil || saved.Notes == nil || *saved.Notes != "keep this" || saved.CategoryID == nil || *saved.CategoryID != categoryID || saved.ReviewedAt == nil {
		t.Fatalf("original classification and note were not retained: %v", err)
	}
	if newRequestDays != 730 {
		t.Errorf("new Link requested %d days, want 730", newRequestDays)
	}
}

type relinkTestItems struct {
	repository.PlaidItemRepository
	userID int64
}

func (r relinkTestItems) ListAllActive(ctx context.Context) ([]model.PlaidItem, error) {
	return r.ListByUser(ctx, r.userID)
}
