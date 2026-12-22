package router_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	plaid "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

func TestPlaidInvestmentHistory_CombinedAndScheduledSync(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := openTestDB(t)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	hash, err := auth.HashPassword("fixture-investment-pass")
	check(err)
	prefix := fmt.Sprintf("history-%d", time.Now().UnixNano())
	legacyCoinSymbol, freshCoinSymbol := prefix+"-legacy-coin", prefix+"-fresh-coin"
	user := model.User{Email: prefix + "@example.test", PasswordHash: hash, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal}
	check(db.Create(&user).Error)
	t.Cleanup(func() {
		for _, row := range []any{
			&model.Session{}, &model.PlaidSyncError{}, &model.Transaction{},
			&model.AccountBalanceObservation{}, &model.Position{}, &model.Account{}, &model.PlaidItem{},
		} {
			if err := db.Unscoped().Where("user_id = ?", user.ID).Delete(row).Error; err != nil {
				t.Error(err)
			}
		}
		if err := db.Unscoped().Delete(&user).Error; err != nil {
			t.Error(err)
		}
		coins := db.Model(&model.Asset{}).Select("id").Where("symbol IN ?", []string{legacyCoinSymbol, freshCoinSymbol})
		if err := db.Where("asset_id IN (?)", coins).Delete(&model.Price{}).Error; err != nil {
			t.Error(err)
		}
		if err := db.Where("symbol IN ?", []string{legacyCoinSymbol, freshCoinSymbol}).Delete(&model.Asset{}).Error; err != nil {
			t.Error(err)
		}
	})

	itemID, portfolioID, bankID := prefix+"-item", prefix+"-portfolio", prefix+"-bank"
	now := time.Now().UTC()
	day := func(ago int) string { return now.AddDate(0, 0, -ago).Format(time.DateOnly) }
	trade := func(id, kind, subtype, date string, quantity, amount int) map[string]any {
		return map[string]any{
			"investment_transaction_id": prefix + "-" + id, "account_id": portfolioID, "security_id": "fictional-equity",
			"type": kind, "subtype": subtype, "date": date, "quantity": quantity, "price": 10,
			"amount": amount, "name": id, "iso_currency_code": "USD",
		}
	}
	purchase := trade("historic purchase", "buy", "buy", "2023-02-28", 4, 40)
	cashDividend := trade("cash dividend", "cash", "dividend", day(10), 0, -5)
	earlyCancelled := trade("never posted", "buy", "buy", day(90), 2, 20)
	earlyCancel := trade("first cancellation", "cancel", "cancel", day(30), 0, 0)
	earlyCancel["cancel_transaction_id"] = earlyCancelled["investment_transaction_id"]
	lateCancel := trade("later cancellation", "cancel", "cancel", day(1), 0, 0)
	lateCancel["cancel_transaction_id"] = purchase["investment_transaction_id"]
	unknownAccount := trade("outside selection", "cash", "dividend", day(1), 0, -999)
	unknownAccount["account_id"] = prefix + "-not-selected"
	noCurrency := trade("unknown currency", "cash", "dividend", day(1), 0, -88)
	noCurrency["iso_currency_code"] = nil
	noAmount := trade("unknown amount", "cash", "dividend", day(1), 0, -88)
	noAmount["amount"] = nil
	sell := trade("security sale", "sell", "sell", day(9), -1, -10)
	fullySold := trade("previous holding sold", "sell", "sell", day(19), -1, -10)
	fullySold["security_id"] = "fixture-closed-equity"
	emptyPortfolioID := prefix + "-empty"
	withdrawal := trade("withdrawal of prior cash", "transfer", "withdrawal", day(18), 0, 100)
	withdrawal["account_id"] = emptyPortfolioID
	closedSecurity := map[string]any{"security_id": "fixture-closed-equity", "ticker_symbol": "SIMCLOSED", "type": "equity",
		"name": "Synthetic closed equity", "iso_currency_code": "USD"}
	rebuy := trade("restored share", "buy", "buy", day(8), 1, 10)
	interest := trade("cash interest", "cash", "interest", day(7), 0, -2)
	fee := trade("actual fee", "fee", "fee", day(6), 0, 2)
	security := map[string]any{"security_id": "fictional-equity", "ticker_symbol": "SIMINV", "type": "equity", "name": "Fictional equity", "iso_currency_code": "USD"}
	dollars := map[string]any{"security_id": "fictional-cash", "ticker_symbol": "USD", "type": "cash", "name": "USD", "iso_currency_code": "USD", "is_cash_equivalent": true}
	bank := map[string]any{"account_id": bankID, "name": "Fictional credit card", "type": "credit", "subtype": "credit card", "balances": map[string]any{"current": 95, "iso_currency_code": "USD"}}
	portfolio := map[string]any{"account_id": portfolioID, "name": "Fictional investing", "type": "investment", "subtype": "brokerage", "balances": map[string]any{"current": 300, "iso_currency_code": "USD"}}
	emptyPortfolio := map[string]any{"account_id": emptyPortfolioID, "name": "Fictional empty brokerage", "type": "investment",
		"subtype": "brokerage", "balances": map[string]any{"current": 0, "available": 0, "iso_currency_code": "USD"}}
	exchangeID := prefix + "-exchange"
	exchangeBuy := trade("funded crypto purchase", "buy", "buy", day(20), 30, 300)
	exchangeBuy["account_id"], exchangeBuy["security_id"] = exchangeID, "fixture-crypto-0"
	exchangeSale := trade("earlier crypto sold", "sell", "sell", day(19), -1, -10)
	exchangeSale["account_id"], exchangeSale["security_id"] = exchangeID, "fixture-crypto-closed"
	cryptoClosed := map[string]any{"security_id": "fixture-crypto-closed", "ticker_symbol": "SIMFORMERCOIN",
		"type": "cryptocurrency", "name": "Fictional former holding", "iso_currency_code": "USD"}
	var exchangeSecurities, exchangeHoldings []any
	for i := range 7 {
		securityID := fmt.Sprintf("fixture-crypto-%d", i)
		exchangeSecurities = append(exchangeSecurities, map[string]any{"security_id": securityID, "ticker_symbol": fmt.Sprintf("SIMCOIN%d", i),
			"type": "cryptocurrency", "name": "Fictional crypto", "iso_currency_code": "USD"})
		exchangeHoldings = append(exchangeHoldings, map[string]any{"security_id": securityID, "account_id": exchangeID,
			"quantity": i + 1, "institution_price": 10, "institution_value": 10 * (i + 1), "iso_currency_code": "USD"})
	}

	type pageRequest struct {
		Start   string `json:"start_date"`
		End     string `json:"end_date"`
		Options struct {
			Offset int      `json:"offset"`
			IDs    []string `json:"account_ids"`
		} `json:"options"`
	}
	var mu sync.Mutex
	var pages []pageRequest
	var providerRequests int
	phase := "not ready"
	setPhase := func(p string) {
		mu.Lock()
		defer mu.Unlock()
		phase = p
		pages = nil
	}
	requests := func() []pageRequest {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(pages)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		providerRequests++
		w.Header().Set("Content-Type", "application/json")
		item := map[string]any{"item_id": itemID, "products": []string{"transactions", "investments"}, "consented_products": []string{"transactions", "investments"}}
		res := map[string]any{"request_id": "fixture", "item": item, "accounts": []any{portfolio, bank}}
		coinPhase := strings.HasPrefix(phase, "coin ")
		var legacyCoin, freshCoin map[string]any
		if coinPhase {
			cryptoPortfolio := maps.Clone(portfolio)
			balance, legacyType := 380, "cryptocurrency"
			if phase == "coin cash seed" {
				balance, legacyType = 350, "cash"
			}
			cryptoPortfolio["balances"] = map[string]any{"current": balance, "iso_currency_code": "USD"}
			res["accounts"] = []any{cryptoPortfolio, bank}
			legacyCoin = map[string]any{"security_id": "legacy-coin", "ticker_symbol": legacyCoinSymbol,
				"type": legacyType, "name": "Legacy synthetic coin", "iso_currency_code": "USD", "is_cash_equivalent": true}
			freshCoin = map[string]any{"security_id": "fresh-coin", "ticker_symbol": freshCoinSymbol,
				"type": "cryptocurrency", "name": "Fresh synthetic coin", "iso_currency_code": "USD", "is_cash_equivalent": true}
		}
		if phase == "empty portfolio" {
			res["accounts"] = []any{portfolio, bank, emptyPortfolio}
		}
		if strings.HasPrefix(phase, "exchange ") {
			balances := map[string]any{"current": 280, "available": 0, "iso_currency_code": "USD"}
			switch phase {
			case "exchange incomplete":
				balances["current"] = 281
			case "exchange cash available":
				balances["available"] = 1
			case "exchange margin loan":
				balances["margin_loan_amount"] = 10
			case "exchange unknown total":
				balances["current"] = nil
			case "exchange different balance currency":
				if r.URL.Path == "/investments/holdings/get" {
					balances["iso_currency_code"] = "EUR"
				}
			case "exchange negative cash reported":
				balances["current"] = -30
			}
			res["accounts"] = []any{portfolio, bank, emptyPortfolio, map[string]any{"account_id": exchangeID, "name": "Fictional exchange",
				"type": "investment", "subtype": "crypto exchange", "balances": balances}}
		}
		if phase == "brokerage only" || phase == "no grant" {
			res["accounts"] = []any{portfolio}
			item["products"] = []string{"investments"}
			item["consented_products"] = []string{"investments"}
		}
		if phase == "no grant" {
			item["consented_products"] = []string{}
		}
		if phase == "card balance changed" || phase == "later cancel" || phase == "repeat original" {
			cardWithNewBalance := maps.Clone(bank)
			cardWithNewBalance["balances"] = map[string]any{"current": 99, "iso_currency_code": "USD"}
			res["accounts"] = []any{portfolio, cardWithNewBalance}
		}
		switch r.URL.Path {
		case "/item/public_token/exchange":
			res["item_id"], res["access_token"] = itemID, "fixture-access"
		case "/item/get":
			// The mixed Item already has both grants, including an existing bank cursor.
		case "/link/token/create":
			var req struct {
				Products   []string `json:"products"`
				Additional []string `json:"additional_consented_products"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Products != nil || req.Additional != nil {
				t.Error("renewal requested products already granted on the mixed Item")
			}
			res["link_token"], res["expiration"] = "fixture-link", now.Add(time.Hour).Format(time.RFC3339)
		case "/accounts/get":
			switch phase {
			case "not selected":
				res["accounts"] = []any{bank}
			case "available only":
				item["products"] = []string{"transactions"}
				item["available_products"] = []string{"investments"}
				item["consented_products"] = []string{"transactions"}
			case "not consented":
				item["consented_products"] = []string{"transactions"}
			}
		case "/transactions/sync":
			if phase == "brokerage only" || phase == "no grant" {
				t.Error("an investment-only connection called bank transactions")
			}
			res["next_cursor"], res["has_more"] = "fixture-cursor", false
			cardPurchase := map[string]any{"account_id": bankID, "transaction_id": prefix + "-card purchase", "date": day(5),
				"name": "card purchase", "amount": 45, "iso_currency_code": "USD", "pending": false,
				"fixture_exact": json.Number("0.123456789012345678")}
			res["added"] = []any{cardPurchase}
			res["modified"], res["removed"] = []any{}, []any{}
			switch phase {
			case "later cancel", "repeat prior correction as added", "apply prior correction again":
				cardPurchase["fixture_exact"] = json.Number("0.123456789012345679")
				cardPurchase["date"], cardPurchase["amount"] = day(12), 55
				if phase != "repeat prior correction as added" {
					res["added"], res["modified"] = []any{}, []any{cardPurchase}
				}
			case "further card correction":
				cardPurchase["date"], cardPurchase["amount"] = day(11), 60
				res["added"], res["modified"] = []any{}, []any{cardPurchase}
			}
		case "/investments/holdings/get":
			if phase == "no grant" {
				t.Error("holdings were fetched without a current grant")
			}
			res["securities"] = []any{security, dollars}
			res["holdings"] = []any{
				map[string]any{"security_id": "fictional-equity", "account_id": portfolioID, "quantity": 10, "institution_price": 20, "institution_value": 200, "cost_basis": 77, "iso_currency_code": "USD"},
				map[string]any{"security_id": "fictional-cash", "account_id": portfolioID, "quantity": 100, "institution_price": 1, "institution_value": 100, "iso_currency_code": "USD"},
			}
			if phase == "conflicting cash" {
				conflict := maps.Clone(res["holdings"].([]any)[1].(map[string]any))
				conflict["quantity"], conflict["institution_value"] = 101, 101
				res["holdings"] = append(res["holdings"].([]any), conflict)
			}
			if coinPhase {
				res["securities"] = append(res["securities"].([]any), legacyCoin)
				if phase != "coin missing holding" {
					res["holdings"] = append(res["holdings"].([]any),
						map[string]any{"security_id": "legacy-coin", "account_id": portfolioID, "quantity": 5, "institution_price": 10, "institution_value": 50, "iso_currency_code": "USD"})
				}
				if phase != "coin cash seed" {
					res["securities"] = append(res["securities"].([]any), freshCoin)
					res["holdings"] = append(res["holdings"].([]any),
						map[string]any{"security_id": "fresh-coin", "account_id": portfolioID, "quantity": 3, "institution_price": 10, "institution_value": 30, "iso_currency_code": "USD"})
				}
			}
			if strings.HasPrefix(phase, "exchange ") {
				res["securities"] = append(res["securities"].([]any), exchangeSecurities...)
				res["holdings"] = append(res["holdings"].([]any), exchangeHoldings...)
				if phase == "exchange conflicting" || phase == "exchange split" || phase == "exchange reversed" {
					for _, i := range []int{0, 2, 6} {
						split := maps.Clone(exchangeHoldings[i].(map[string]any))
						split["quantity"], split["institution_value"] = i+2, 10*(i+2)
						if phase == "exchange reversed" && i == 0 {
							split["quantity"], split["institution_value"] = 5, 50
						}
						if phase == "exchange conflicting" {
							split["iso_currency_code"] = "EUR"
						}
						res["holdings"] = append(res["holdings"].([]any), split)
					}
				}
				if phase == "exchange reversed" {
					slices.Reverse(res["holdings"].([]any))
				}
				if phase == "exchange negative cash reported" {
					res["holdings"] = append(res["holdings"].([]any), map[string]any{
						"security_id": "fictional-cash", "account_id": exchangeID, "quantity": -310,
						"institution_price": 1, "institution_value": -310, "iso_currency_code": "USD",
					})
				}
			}
			if phase == "no cash snapshot" || phase == "closed position, partial snapshot" {
				res["holdings"] = res["holdings"].([]any)[:1]
			}
			if phase == "missing portfolio snapshot" {
				res["accounts"], res["holdings"] = []any{bank}, []any{}
			}
			if phase == "not selected" {
				res["accounts"], res["holdings"] = []any{bank}, []any{}
			}
		case "/investments/transactions/get":
			var page pageRequest
			if err := json.NewDecoder(r.Body).Decode(&page); err != nil {
				t.Error(err)
			}
			pages = append(pages, page)
			if phase == "not ready" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error_type": "ITEM_ERROR", "error_code": "PRODUCT_NOT_READY", "error_message": "Fixture loading"})
				return
			}
			rows := []any{cashDividend}
			switch phase {
			case "partial fills":
				rows = nil
				for i, fill := range []struct {
					shares   int
					net, fee json.Number
				}{{-1, "-9.90", "0.10"}, {-2, "-19.80", "0.20"}, {-1, "-9.90", "0.10"}} {
					row := trade(fmt.Sprintf("execution-%d", i), "sell", "sell", day(2), fill.shares, 0)
					row["name"], row["amount"], row["fees"] = "Fixture execution", fill.net, fill.fee
					rows = append(rows, row)
				}
			case "coin legacy", "coin corrected", "coin conflict":
				purchase := trade(phase, "buy", "buy", day(5), 1, 10)
				purchase["security_id"] = "legacy-coin"
				rows = append(rows, purchase)
			case "coin missing holding", "coin holding restored":
				purchase := trade("coin late trade", "buy", "buy", day(5), 1, 10)
				purchase["security_id"] = "legacy-coin"
				rows = append(rows, purchase)
			case "full", "missing page", "brokerage only":
				rows = []any{unknownAccount, noCurrency, noAmount, fee, interest, rebuy, sell, cashDividend, earlyCancel}
				for i := 0; i < 241; i++ {
					rows = append(rows, trade(fmt.Sprintf("unknown-%d", i), "unknown", "unknown", day(35), 0, 0))
				}
				rows = append(rows, earlyCancelled, purchase)
			case "later cancel":
				rows = []any{lateCancel, cashDividend, purchase}
			case "closed position, partial snapshot", "closed position, complete snapshot":
				rows = []any{fullySold}
			case "complete snapshot, empty history":
				rows = []any{}
			case "empty portfolio":
				rows = []any{withdrawal}
			case "repeat original", "no cash snapshot", "missing portfolio snapshot":
				rows = []any{cashDividend, earlyCancelled, purchase}
			case "exchange incomplete", "exchange cash available", "exchange margin loan",
				"exchange unknown total", "exchange different balance currency", "exchange complete", "exchange conflicting", "exchange split", "exchange reversed":
				rows = []any{exchangeBuy, exchangeSale}
			}
			next := min(page.Options.Offset+250, len(rows))
			res["total_investment_transactions"] = len(rows)
			res["investment_transactions"] = rows[page.Options.Offset:next]
			if phase == "missing page" && page.Options.Offset > 0 {
				res["investment_transactions"] = []any{}
			}
			res["securities"] = []any{security, closedSecurity}
			if coinPhase {
				if phase == "coin corrected" || phase == "coin conflict" || phase == "coin missing holding" {
					legacyCoin["type"] = "cash"
				}
				res["securities"] = append(res["securities"].([]any), legacyCoin, freshCoin)
			}
			if strings.HasPrefix(phase, "exchange ") {
				res["securities"] = append(append(res["securities"].([]any), exchangeSecurities...), cryptoClosed)
			}
		default:
			t.Errorf("unexpected mock route: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
		if err := json.NewEncoder(w).Encode(res); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(upstream.Close)

	key := make([]byte, 32)
	cfg := config.Config{SessionSecret: "fixture-investment-session", PlaidClientID: "fixture", PlaidSecret: "fixture", PlaidEnv: upstream.URL, PlaidTokenKey: key}
	handler := router.New(cfg, db)
	var cookie *http.Cookie
	request := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, rec.Code, status, rec.Body)
		}
		return rec
	}
	post := func(path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return request(http.MethodPost, path, body, status)
	}
	cookie = post("/auth/signin", fmt.Sprintf(`{"email":%q,"password":"fixture-investment-pass"}`, user.Email), 200).Result().Cookies()[0]
	post("/plaid/link/exchange", `{"public_token":"fixture-public"}`, 201)
	var item model.PlaidItem
	check(db.Where("user_id = ? AND plaid_item_id = ?", user.ID, itemID).First(&item).Error)
	if !item.InvestmentTransactionsEnabled {
		t.Fatal("new exchange did not enable history")
	}

	path := "/plaid/items/" + itemID
	post(path+"/sync", "", 204)
	var account model.Account
	check(db.Where("user_id = ? AND plaid_account_id = ?", user.ID, portfolioID).First(&account).Error)
	positions := func(wantCash, wantShares string) {
		t.Helper()
		var rows []struct {
			Symbol    string
			Quantity  decimal.Decimal
			CostBasis *decimal.Decimal
		}
		check(db.Raw(`SELECT a.symbol, p.quantity, p.cost_basis FROM positions p JOIN assets a ON a.id=p.asset_id
			WHERE p.user_id=? AND p.account_id=?`, user.ID, account.ID).Scan(&rows).Error)
		values := map[string]string{}
		for _, row := range rows {
			values[row.Symbol] = row.Quantity.String()
			if row.Symbol == "SIMINV" && (row.CostBasis == nil || row.CostBasis.String() != "77") {
				t.Fatalf("broker cost basis lost: %+v", row)
			}
		}
		if values["USD"] != wantCash || values["SIMINV"] != wantShares {
			t.Fatalf("positions = %v, want cash=%s shares=%s", values, wantCash, wantShares)
		}
	}
	count := func(predicate string, args ...any) int64 {
		t.Helper()
		var n int64
		check(db.Model(&model.Transaction{}).Where("user_id = ?", user.ID).Where(predicate, args...).Count(&n).Error)
		return n
	}
	positions("100", "10")
	if len(requests()) != 1 || count("plaid_transaction_id = ?", prefix+"-card purchase") != 1 {
		t.Fatal("not-ready investment history blocked card sync or skipped investment request")
	}
	t.Log("not ready: card entry and USD 100 / 10 shares already visible")

	// Shift only the synthetic link date so the earliest sample is 731 days
	// earlier, across leap day. The lower bound remains fixed across retries.
	check(db.Model(&item).Update("created_at", time.Date(2025, 2, 28, 12, 0, 0, 0, time.UTC)).Error)
	setPhase("partial")
	post(path+"/sync", "", 204)
	positions("100", "10")
	if count("plaid_transaction_id = ?", cashDividend["investment_transaction_id"]) != 1 {
		t.Fatal("recent history did not import")
	}
	t.Log("first successful response contains only the dividend; the opening absorbs it once")

	latestCash := func() model.AccountBalanceObservation {
		t.Helper()
		var obs model.AccountBalanceObservation
		check(db.Where("account_id = ? AND asset_id = ? AND source = 'plaid'", account.ID, account.PrimaryQuoteAssetID).
			Order("as_of DESC, id DESC").First(&obs).Error)
		return obs
	}
	cash := latestCash()
	setPhase("conflicting cash")
	post(path+"/sync", "", 204)
	var cashDetail struct{ Data service.AccountResponse }
	check(json.Unmarshal(request(http.MethodGet, fmt.Sprintf("/accounts/%d", account.ID), "", 200).Body.Bytes(), &cashDetail))
	wantCashNotice := "USD: Plaid reported different quantities for the same security. Last verified " + cash.AsOf.UTC().Format("2006-01-02 15:04 UTC") + "."
	if !strings.Contains(cashDetail.Data.HoldingsNotice, wantCashNotice) || latestCash().ID != cash.ID {
		t.Fatalf("cash conflict: got %q, want unchanged observation and %q", cashDetail.Data.HoldingsNotice, wantCashNotice)
	}
	positions("100", "10")

	setPhase("missing page")
	post(path+"/sync", "", 502)
	if count("kind = ?", model.KindTradeLeg) != 0 {
		t.Fatal("a failed pagination batch wrote trade legs")
	}
	positions("100", "10")

	client, err := plaid.NewSDKClient(plaid.Config{ClientID: cfg.PlaidClientID, Secret: cfg.PlaidSecret, Env: cfg.PlaidEnv})
	check(err)
	box, err := crypto.NewSecretBox(key)
	check(err)
	itemRepo := investmentHistoryItemRepo{PlaidItemRepository: repository.NewPlaidItemRepository(db), item: item}
	accountRepo := repository.NewAccountRepository(db)
	svc := plaid.NewService(client, box, itemRepo, accountRepo, repository.NewTransactionRepository(db),
		repository.NewPlaidSyncErrorRepository(db), repository.NewAssetRepository(db), repository.NewPositionRepository(db),
		service.NewPIIService(nil, nil), nil, db)
	setPhase("full")
	run := plaid.NewSyncScheduler(svc, itemRepo, accountRepo).WithPause(0).RunOnce(context.Background())
	if run.Synced != 1 || run.Failed != 0 {
		t.Fatalf("scheduled retry: %+v", run)
	}
	p := requests()
	if len(p) != 2 || p[0].Options.Offset != 0 || p[1].Options.Offset != 250 ||
		p[0].Start != "2023-02-28" || p[1].Start != p[0].Start || p[0].End != p[1].End ||
		!slices.Equal(p[0].Options.IDs, []string{portfolioID}) || !slices.Equal(p[1].Options.IDs, []string{portfolioID}) {
		t.Fatalf("wrong historical window, offsets or selected accounts: %+v", p)
	}
	positions("100", "10")
	index := fmt.Sprintf("/transactions?account_id=%d", account.ID)
	listed := request(http.MethodGet, index, "", 200).Body.String()
	for _, label := range []string{"historic purchase", "cash dividend", "security sale", "cash interest", "actual fee"} {
		if !strings.Contains(listed, label) {
			t.Fatalf("missing %q in personal register: %s", label, listed)
		}
	}
	for _, label := range []string{"outside selection", "never posted", "unknown currency", "unknown amount"} {
		if strings.Contains(listed, label) {
			t.Fatalf("unexpected %q in the personal register", label)
		}
	}
	t.Run("activity pages keep both ledger legs together", func(t *testing.T) {
		page := func(query string) ([]model.Transaction, int64) {
			t.Helper()
			var result struct {
				Data  []model.Transaction
				Total int64
			}
			res := request(http.MethodGet, index+query, "", 200)
			if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			return result.Data, result.Total
		}
		legacy := "&search=security%20sale&limit=1"
		rows, total := page(legacy)
		if len(rows) != 1 || total != 2 {
			t.Fatalf("raw list returned %d rows, total %d", len(rows), total)
		}
		rows, total = page(legacy + "&group_trades=true")
		if total != 1 || len(rows) != 2 || rows[0].TransferPairID == nil || rows[1].TransferPairID == nil ||
			*rows[0].TransferPairID != rows[1].ID || *rows[1].TransferPairID != rows[0].ID || rows[0].AssetID == rows[1].AssetID {
			t.Fatalf("activity list returned %d rows, total %d, want both legs of one sale", len(rows), total)
		}
		if after, total := page(legacy + "&group_trades=true&offset=1"); len(after) != 0 || total != 1 {
			t.Fatalf("next page repeated the sale: %d rows, total %d", len(after), total)
		}
	})
	if spending := request(http.MethodGet, index+"&spending=true", "", 200).Body.String(); strings.Contains(spending, "historic purchase") || strings.Contains(spending, "security sale") {
		t.Fatal("a trade appeared in ordinary spending")
	}
	if count("account_id = ? AND kind = ? AND amount IN ? AND transaction_date = '2023-02-28'", account.ID, model.KindOpeningBalance, []int{135, 6}) != 2 {
		t.Fatal("cash and share openings should absorb the covered late history once")
	}
	var midHistory []struct {
		Symbol   string
		Quantity decimal.Decimal
	}
	check(db.Raw(`SELECT a.symbol, SUM(t.amount) AS quantity FROM transactions t JOIN assets a ON a.id=t.asset_id
		WHERE t.user_id=? AND t.account_id=? AND t.deleted_at IS NULL AND (t.transaction_date <= '2023-03-01' OR t.kind='opening_balance')
		GROUP BY a.symbol ORDER BY a.symbol`, user.ID, account.ID).Scan(&midHistory).Error)
	if len(midHistory) != 2 || midHistory[0].Symbol != "SIMINV" || midHistory[0].Quantity.String() != "10" ||
		midHistory[1].Symbol != "USD" || midHistory[1].Quantity.String() != "95" {
		t.Fatalf("historical holdings after the buy: %+v", midHistory)
	}
	reconciliation := request(http.MethodGet, fmt.Sprintf("/accounts/%d/reconciliation", account.ID), "", 200).Body.String()
	var portfolioReconciliation struct{ Data service.ReconciliationReport }
	check(json.Unmarshal([]byte(reconciliation), &portfolioReconciliation))
	for _, checkpoint := range portfolioReconciliation.Data.Checkpoints {
		if !checkpoint.Difference.IsZero() {
			t.Fatalf("covered late history left a difference: %+v", checkpoint)
		}
	}

	adjustments := count("account_id = ? AND kind = ?", account.ID, model.KindAdjustment)
	duplicate := post(path+"/sync-investment-transactions", "", 200).Body.String()
	for _, counter := range []string{`"paired_inserted":0`, `"cash_inserted":0`, `"cancelled":0`, `"failed":0`} {
		if !strings.Contains(duplicate, counter) {
			t.Fatalf("repeated sync: %s", duplicate)
		}
	}
	if count("account_id = ? AND kind = ?", account.ID, model.KindAdjustment) != adjustments {
		t.Fatal("repeat added reconciliation adjustments")
	}

	get := func(path string, into any) {
		t.Helper()
		check(json.Unmarshal(request(http.MethodGet, path, "", 200).Body.Bytes(), into))
	}
	var card model.Account
	check(db.Where("user_id = ? AND plaid_account_id = ?", user.ID, bankID).First(&card).Error)
	cardSources := fmt.Sprintf("/accounts/%d/plaid-sources", card.ID)
	portfolioSources := fmt.Sprintf("/accounts/%d/plaid-sources", account.ID)
	var cardList, investmentList, unbooked struct {
		Data  []plaidsource.Row `json:"data"`
		Total int               `json:"total"`
	}
	var cardSource, investmentSource struct {
		Data plaidsource.Detail `json:"data"`
	}
	setPhase("card balance changed")
	post(path+"/sync", "", 204)
	get(cardSources, &cardList)
	if cardList.Total != 1 || cardList.Data[0].Outcome != "booked" || cardList.Data[0].TransactionID == nil {
		t.Fatalf("card source was not retained once and linked: %+v", cardList)
	}
	get(fmt.Sprintf("%s/%d", cardSources, cardList.Data[0].ID), &cardSource)
	if !strings.Contains(cardSource.Data.Payload, `"fixture_exact":0.123456789012345678`) || len(cardSource.Data.Entries) != 1 {
		t.Fatalf("card source lost its original fields or entry: %+v", cardSource)
	}
	var cashLeg model.Transaction
	check(db.Where("user_id = ? AND plaid_transaction_id = ?", user.ID, prefix+"-historic purchase:cash").First(&cashLeg).Error)
	get(fmt.Sprintf("%s?transaction_id=%d", portfolioSources, cashLeg.ID), &investmentList)
	if investmentList.Total != 1 {
		t.Fatalf("investment retry should retain one original linked to both legs: %+v", investmentList)
	}
	get(fmt.Sprintf("%s/%d", portfolioSources, investmentList.Data[0].ID), &investmentSource)
	if len(investmentSource.Data.Entries) != 2 ||
		!strings.Contains(investmentSource.Data.Security, "Fictional equity") ||
		!strings.Contains(investmentSource.Data.Payload, `"quantity":4`) {
		t.Fatalf("investment record did not keep its source and both legs: %+v", investmentSource)
	}
	get(fmt.Sprintf("%s?unbooked=true&from=%s&to=%s", portfolioSources, day(1), day(1)), &unbooked)
	if unbooked.Total != 2 || !slices.ContainsFunc(unbooked.Data, func(row plaidsource.Row) bool {
		return row.Reason == "currency_not_account_quote" && row.TransactionID == nil
	}) {
		t.Fatalf("unbooked source or its reason was lost: %+v", unbooked)
	}
	check(db.Unscoped().Where("plaid_item_id = ? AND provider_id = ? AND account_id IS NULL", item.ID, unknownAccount["investment_transaction_id"]).
		Take(&plaidsource.Row{}).Error)
	// Seed saved provider evidence without importing it, as after a fix to
	// a mapper that used to drop this row. A GET must leave every row intact.
	rawRepo := plaidsource.New(db)
	savePreviewInput := func(a model.Account, product, date string, received time.Time, raw map[string]any, matched *int64, security string) {
		t.Helper()
		id, _ := raw["transaction_id"].(string)
		if product == "investment" {
			id, _ = raw["investment_transaction_id"].(string)
		}
		body, err := json.Marshal(raw)
		check(err)
		check(rawRepo.Save(context.Background(), plaidsource.Row{
			UserID: user.ID, PlaidItemID: item.ID, AccountID: &a.ID, ProviderAccountID: *a.PlaidAccountID,
			ProviderID: id, Product: product, Event: map[string]string{"bank": "modified", "investment": "investment"}[product],
			BookedDate: date, PayloadDigest: fmt.Sprintf("fixture-%s-%d", id, received.UnixNano()),
			FirstRequestID: "fixture-preview", FirstSeenAt: received, LastSeenAt: received,
			Outcome: "skipped", Reason: "mapping_failed", TransactionID: matched,
		}, string(body), security))
	}
	cardPayload := map[string]any{"account_id": bankID, "transaction_id": prefix + "-card purchase", "date": day(4),
		"name": "corrected card purchase", "amount": 50, "iso_currency_code": "USD", "pending": false}
	savePreviewInput(card, "bank", day(4), now.Add(time.Hour), cardPayload, cardList.Data[0].TransactionID, "")
	// A relink can return a new provider ID for the same ledger entry.
	cardPayload["transaction_id"], cardPayload["date"], cardPayload["amount"] = prefix+"-relinked card purchase", day(12), 55
	savePreviewInput(card, "bank", day(12), now.Add(2*time.Hour), cardPayload, cardList.Data[0].TransactionID, "")
	previewTrade := trade("unbooked preview", "buy", "buy", day(3), 2, 20)
	rawSecurity, err := json.Marshal(security)
	check(err)
	savePreviewInput(account, "investment", day(3), now.Add(time.Hour), previewTrade, nil, string(rawSecurity))
	snapshot := func() string {
		var value string
		check(db.Raw(`SELECT concat_ws(':',
			(SELECT md5(COALESCE(string_agg(to_jsonb(t)::text, '' ORDER BY t.id), '')) FROM transactions t WHERE t.user_id = @user),
			(SELECT md5(COALESCE(string_agg(to_jsonb(b)::text, '' ORDER BY b.id), '')) FROM account_balance_observations b WHERE b.user_id = @user),
			(SELECT md5(COALESCE(string_agg(to_jsonb(s)::text, '' ORDER BY s.id), '')) FROM plaid_source_rows s WHERE s.user_id = @user),
			(SELECT md5(COALESCE(string_agg(to_jsonb(p)::text, '' ORDER BY p.asset_id, p.account_id), '')) FROM positions p WHERE p.user_id = @user),
			(SELECT COALESCE(cursor, '') FROM plaid_items WHERE id = @item))
		`, map[string]any{"user": user.ID, "item": item.ID}).Scan(&value).Error)
		return value
	}
	previewURL := func(base, from, to string) string {
		return fmt.Sprintf("%s/preview?from=%s&to=%s", base, from, to)
	}
	var preview struct {
		Data plaid.SourcePreview `json:"data"`
	}
	getPreview := func(path string) {
		t.Helper()
		preview.Data = plaid.SourcePreview{}
		get(path, &preview)
	}
	requestCount := func() int {
		mu.Lock()
		defer mu.Unlock()
		return providerRequests
	}
	beforePreview, beforeRequests := snapshot(), requestCount()
	getPreview(previewURL(cardSources, day(5), day(5)))
	if preview.Data.Sources != 0 {
		t.Fatalf("replayed the revised date's superseded authorization: %+v", preview.Data)
	}
	getPreview(previewURL(cardSources, day(4), day(4)))
	if preview.Data.Sources != 0 {
		t.Fatalf("replayed an older provider identity for the same ledger entry: %+v", preview.Data)
	}
	getPreview(previewURL(cardSources, day(12), day(12)))
	if len(preview.Data.Changes) == 0 || preview.Data.Changes[0].Before == nil ||
		preview.Data.Changes[0].Before.Amount.String() != "-45" || preview.Data.Changes[0].Before.Date != day(5) ||
		preview.Data.Changes[0].After.Amount.String() != "-55" || preview.Data.Changes[0].After.Date != day(12) {
		t.Fatalf("card preview did not give the stored and corrected entries: %+v", preview.Data)
	}
	t.Run("preview changes only the source transaction", func(t *testing.T) {
		if len(preview.Data.Changes) != 1 || !slices.ContainsFunc(preview.Data.Balances, func(row plaid.SourceBalancePoint) bool {
			return row.Date == day(5) && row.Before != nil && row.Before.String() == "-95" && row.After != nil && row.After.String() == "-105"
		}) {
			t.Fatalf("preview should preserve the opening and expose the change: %+v", preview.Data)
		}
	})
	getPreview(previewURL(portfolioSources, day(3), day(3)))
	buyURL := previewURL(portfolioSources, day(3), day(3))
	proposal := request(http.MethodGet, buyURL, "", 200)
	if proposal.Header().Get("Cache-Control") != "no-store" ||
		len(preview.Data.Changes) < 2 || preview.Data.Changes[0].Before != nil || preview.Data.Changes[0].After.Amount.String() != "2" ||
		preview.Data.Changes[1].Before != nil || preview.Data.Changes[1].After.Amount.String() != "-20" ||
		!slices.ContainsFunc(preview.Data.Balances, func(row plaid.SourceBalancePoint) bool {
			return row.Symbol == "SIMINV" && row.Difference.String() == "2" &&
				row.Before != nil && row.Before.String() == "10" && row.After != nil && row.After.String() == "12"
		}) {
		t.Fatalf("portfolio preview did not give both legs and the actual ledger change: %+v", preview.Data)
	}
	if snapshot() != beforePreview || requestCount() != beforeRequests {
		t.Fatal("preview mutated the ledger, its source, observations, positions or cursor, or called Plaid")
	}
	check(db.Where("plaid_item_id = ? AND first_request_id = ?", item.ID, "fixture-preview").Delete(&plaidsource.Row{}).Error)

	var intruder = model.User{Email: prefix + "-other@example.test", PasswordHash: hash}
	check(db.Create(&intruder).Error)
	t.Cleanup(func() {
		check(db.Where("user_id = ?", intruder.ID).Delete(&model.Session{}).Error)
		check(db.Unscoped().Delete(&intruder).Error)
	})
	ownerCookie := cookie
	cookie = post("/auth/signin", fmt.Sprintf(`{"email":%q,"password":"fixture-investment-pass"}`, intruder.Email), 200).Result().Cookies()[0]
	request(http.MethodGet, portfolioSources, "", 404)
	request(http.MethodGet, previewURL(portfolioSources, day(3), day(3)), "", 404)
	request(http.MethodGet, fmt.Sprintf("%s/%d", portfolioSources, investmentList.Data[0].ID), "", 404)
	cookie = ownerCookie

	setPhase("later cancel")
	post(path+"/sync", "", 204)
	get(cardSources, &cardList)
	if cardList.Total != 2 || cardList.Data[1].Event != "modified" || cardList.Data[1].TransactionID == nil ||
		cardList.Data[0].TransactionID == nil || *cardList.Data[0].TransactionID != *cardList.Data[1].TransactionID {
		t.Fatalf("card correction should retain both originals for one ledger entry: %+v", cardList)
	}
	get(fmt.Sprintf("%s/%d", cardSources, cardList.Data[1].ID), &cardSource)
	if !strings.Contains(cardSource.Data.Payload, `"fixture_exact":0.123456789012345679`) {
		t.Fatalf("card correction lost exact payload: %+v", cardSource)
	}
	setPhase("repeat original")
	post(path+"/sync", "", 204)
	t.Run("retransmitted original does not undo the card correction", func(t *testing.T) {
		var opening, entry model.Transaction
		check(db.Where("user_id = ? AND account_id = ? AND kind = ?", user.ID, card.ID, model.KindOpeningBalance).First(&opening).Error)
		check(db.First(&entry, *cardList.Data[1].TransactionID).Error)
		if opening.TransactionDate.Format(time.DateOnly) != day(5) || opening.Amount.String() != "-50" || entry.TransactionDate.Format(time.DateOnly) != day(12) || entry.Amount.String() != "-55" || count("account_id=? AND kind=?", card.ID, model.KindAdjustment) != 0 {
			t.Fatalf("ledger changed outside the correction: opening=%+v entry=%+v", opening, entry)
		}
		get(cardSources, &cardList)
		if cardList.Total != 2 || !cardList.Data[0].LastSeenAt.After(cardList.Data[1].LastSeenAt) {
			t.Fatal("the duplicate was not retained as a new sighting of the original")
		}
		getPreview(previewURL(cardSources, day(5), day(5)))
		if preview.Data.Sources != 0 || len(preview.Data.Changes) != 0 {
			t.Errorf("the duplicate displaced the effective correction: %+v", preview.Data)
		}
		getPreview(previewURL(cardSources, day(12), day(12)))
		if preview.Data.Sources != 1 || len(preview.Data.Changes) != 0 {
			t.Errorf("the effective correction was not selected: %+v", preview.Data)
		}
	})
	t.Run("only an applied correction can make a known payload current again", func(t *testing.T) {
		for _, fixture := range []struct {
			phase, effective, superseded string
		}{
			{"further card correction", day(11), day(12)},
			{"repeat prior correction as added", day(11), day(12)},
			{"apply prior correction again", day(12), day(11)},
		} {
			setPhase(fixture.phase)
			post(path+"/sync", "", 204)
			getPreview(previewURL(cardSources, fixture.effective, fixture.effective))
			if preview.Data.Sources != 1 || len(preview.Data.Changes) != 0 {
				t.Errorf("%s: current source disagrees with the ledger: %+v", fixture.phase, preview.Data)
			}
			getPreview(previewURL(cardSources, fixture.superseded, fixture.superseded))
			if preview.Data.Sources != 0 || len(preview.Data.Changes) != 0 {
				t.Errorf("%s: superseded source proposed a change: %+v", fixture.phase, preview.Data)
			}
		}
	})
	t.Run("upgrading legacy sightings cannot undo a booked card correction", func(t *testing.T) {
		setPhase("further card correction")
		post(path+"/sync", "", 204)
		setPhase("repeat prior correction as added")
		post(path+"/sync", "", 204)
		legacy := func() {
			t.Helper()
			// Migration 61 retained the first event, but a repeated added
			// payload cleared the reason and advanced last_seen_at.
			rows := db.Model(&plaidsource.Row{}).Where("user_id = ? AND account_id = ?", user.ID, card.ID)
			check(rows.Update("replay_seen_at", nil).Error)
			check(rows.Where("booked_date = ?", day(12)).Update("reason", "").Error)
		}
		legacy()
		getPreview(previewURL(cardSources, day(12), day(12)))
		if preview.Data.Sources != 0 || len(preview.Data.Changes) != 0 {
			t.Errorf("a legacy retransmission displaced the active correction: %+v", preview.Data)
		}
		getPreview(previewURL(cardSources, day(11), day(11)))
		if preview.Data.Sources != 1 || len(preview.Data.Changes) != 0 || len(preview.Data.Excluded) != 0 {
			t.Errorf("the booked correction should still be visible: %+v", preview.Data)
		}

		setPhase("apply prior correction again")
		post(path+"/sync", "", 204)
		getPreview(previewURL(cardSources, day(12), day(12)))
		if preview.Data.Sources != 1 || len(preview.Data.Changes) != 0 || len(preview.Data.Excluded) != 0 {
			t.Errorf("a new confirmed correction should win: %+v", preview.Data)
		}
		legacy()
		// Legacy metadata is indistinguishable when the payload really did
		// become current again, then was also retransmitted as added.
		getPreview(previewURL(cardSources, day(12), day(11)))
		if len(preview.Data.Changes) != 0 || len(preview.Data.Excluded) != 1 ||
			preview.Data.Excluded[0].Reason != "unverified_revision_order" {
			t.Errorf("ambiguous legacy metadata must not propose a rewrite: %+v", preview.Data)
		}
	})
	if count("plaid_transaction_id IN ?", []string{prefix + "-historic purchase", prefix + "-historic purchase:cash", prefix + "-never posted", prefix + "-never posted:cash"}) != 0 {
		t.Fatal("the later cancellation did not remove both legs or a retry resurrected them")
	}
	// Cancelling the covered purchase reverses its absorption, so the ledger
	// and valuation return to the report's 100 cash / 10 shares.
	positions("100", "10")
	setPhase("no cash snapshot")
	post(path+"/sync", "", 204)
	positions("100", "10")
	setPhase("missing portfolio snapshot")
	post(path+"/sync", "", 502)
	positions("100", "10")
	t.Log("late cancellation removed both legs, reversed its absorption, and kept the report balances through retry")

	setPhase("closed position, partial snapshot")
	post(path+"/sync", "", 204)
	var zeroObserved int64
	check(db.Model(&model.AccountBalanceObservation{}).
		Joins("JOIN assets ON assets.id = account_balance_observations.asset_id").
		Where("account_balance_observations.account_id = ? AND assets.symbol = 'SIMCLOSED'", account.ID).Count(&zeroObserved).Error)
	if zeroObserved != 0 {
		t.Fatal("a partial snapshot was used as evidence of a zero holding")
	}
	setPhase("complete snapshot, empty history")
	post(path+"/sync", "", 204)
	positions("110", "10")
	type positionAndLedger struct {
		Quantity decimal.Decimal
		Ledger   decimal.Decimal
		Opening  decimal.Decimal
	}
	readLedger := func(accountID int64, symbol string) positionAndLedger {
		t.Helper()
		var row positionAndLedger
		check(db.Raw(`SELECT p.quantity, SUM(t.amount) AS ledger,
			COALESCE(SUM(t.amount) FILTER (WHERE t.kind='opening_balance'), 0) AS opening
			FROM positions p JOIN assets a ON a.id=p.asset_id JOIN transactions t ON t.account_id=p.account_id AND t.asset_id=p.asset_id
			WHERE p.account_id=? AND a.symbol=? AND t.deleted_at IS NULL GROUP BY p.quantity`, accountID, symbol).Scan(&row).Error)
		return row
	}
	closed := readLedger(account.ID, "SIMCLOSED")
	closedHistory := count("plaid_transaction_id IN ?", []string{prefix + "-previous holding sold", prefix + "-previous holding sold:cash"})
	if !closed.Quantity.IsZero() || !closed.Ledger.IsZero() || !closed.Opening.Equal(decimal.NewFromInt(1)) || closedHistory != 2 {
		t.Errorf("after a delayed complete snapshot, want a one-share opening and no current holding: %+v history=%d", closed, closedHistory)
	} else {
		t.Log("late complete snapshot with no returned transactions: the existing sell has two legs, one opening share, and zero current shares")
	}
	setPhase("closed position, complete snapshot")
	post(path+"/sync", "", 204)
	replayed := readLedger(account.ID, "SIMCLOSED")
	if !replayed.Quantity.Equal(closed.Quantity) || !replayed.Ledger.Equal(closed.Ledger) || !replayed.Opening.Equal(closed.Opening) {
		t.Errorf("replaying the sale changed its balances: before=%+v after=%+v", closed, replayed)
	}

	setPhase("empty portfolio")
	post(path+"/sync", "", 204)
	post(path+"/sync", "", 204)
	var empty model.Account
	check(db.Where("user_id = ? AND plaid_account_id = ?", user.ID, emptyPortfolioID).First(&empty).Error)
	emptyCash := readLedger(empty.ID, "USD")
	if emptyCash.Quantity.String() != "-100" || emptyCash.Ledger.String() != "-100" || !emptyCash.Opening.IsZero() ||
		count("account_id = ? AND plaid_transaction_id = ?", empty.ID, withdrawal["investment_transaction_id"]) != 1 {
		t.Errorf("missing cash must not imply a zero report: %+v", emptyCash)
	}

	setPhase("exchange incomplete")
	post(path+"/sync", "", 204)
	var exchange model.Account
	check(db.Where("user_id = ? AND plaid_account_id = ?", user.ID, exchangeID).First(&exchange).Error)
	check(db.Model(&user).Update("primary_currency_asset_id", exchange.PrimaryQuoteAssetID).Error)
	exchangeDetail := fmt.Sprintf("/accounts/%d", exchange.ID)
	checkExchangeBalance := func(total, cash, closed string, holdings int, complete bool) {
		t.Helper()
		var detail struct{ Data service.AccountResponse }
		check(json.Unmarshal(request(http.MethodGet, exchangeDetail, "", 200).Body.Bytes(), &detail))
		if detail.Data.Positions == nil {
			t.Fatal("exchange detail returned no holdings")
		}
		if detail.Data.Balance.String() != total || len(*detail.Data.Positions) != holdings || detail.Data.BalanceComplete != complete {
			t.Errorf("exchange balance=%s with %d holdings, complete=%t, want balance=%s with %d holdings, complete=%t",
				detail.Data.Balance, len(*detail.Data.Positions), detail.Data.BalanceComplete, total, holdings, complete)
		}
		for _, p := range *detail.Data.Positions {
			wantUnverified := p.Symbol == "USD" && cash == "-290" || p.Symbol == "SIMFORMERCOIN" && closed == "-1"
			if p.Unconfirmed != wantUnverified {
				t.Errorf("unverified %s = %t, want %t", p.Symbol, p.Unconfirmed, wantUnverified)
			}
		}
		if holdings == 9 && !slices.ContainsFunc(*detail.Data.Positions, func(p service.AccountPosition) bool {
			return p.Symbol == "SIMFORMERCOIN" && p.Unconfirmed && p.Value == nil
		}) {
			t.Error("an unverified sale should remain visible without a value")
		}
		if len(detail.Data.UnpricedAssets) != 0 {
			t.Errorf("unexpected price prompts: %+v", detail.Data.UnpricedAssets)
		}
		var list struct{ Data []service.AccountResponse }
		check(json.Unmarshal(request(http.MethodGet, "/accounts", "", 200).Body.Bytes(), &list))
		idx := slices.IndexFunc(list.Data, func(account service.AccountResponse) bool { return account.ID == exchange.ID })
		if idx < 0 || list.Data[idx].Balance.String() != total || list.Data[idx].BalanceComplete != complete || len(list.Data[idx].UnpricedAssets) != 0 {
			t.Errorf("account list did not report exchange balance %s complete=%t", total, complete)
		}
		var dashboard struct{ Data service.DashboardSummary }
		check(json.Unmarshal(request(http.MethodGet, "/dashboard/summary", "", 200).Body.Bytes(), &dashboard))
		// Ledger includes the $310 brokerage, $100 withdrawal without a
		// cash report, and $105 owed on the linked card.
		wantNetWorth := decimal.RequireFromString(total).Add(decimal.NewFromInt(105)).String()
		if slices.ContainsFunc(dashboard.Data.NetWorthUnpriced, func(a service.UnpricedAsset) bool { return a.Symbol == "SIMFORMERCOIN" }) {
			t.Error("net worth suggested pricing an unverified sale")
		}
		if dashboard.Data.NetWorth != wantNetWorth || dashboard.Data.NetWorthComplete {
			t.Errorf("net worth=%s complete=%t, want %s complete=%t",
				dashboard.Data.NetWorth, dashboard.Data.NetWorthComplete, wantNetWorth, false)
		}
		for symbol, want := range map[string]string{"USD": cash, "SIMFORMERCOIN": closed} {
			row := readLedger(exchange.ID, symbol)
			if row.Quantity.String() != want || row.Ledger.String() != want {
				t.Errorf("exchange %s position and ledger: %+v, want %s", symbol, row, want)
			}
		}
	}
	checkExchangeBalance("-10", "-290", "-1", 9, false)
	for _, phase := range []string{"exchange cash available", "exchange margin loan", "exchange unknown total", "exchange different balance currency"} {
		setPhase(phase)
		post(path+"/sync", "", 204)
		checkExchangeBalance("-10", "-290", "-1", 9, false)
	}
	t.Log("incomplete exchange: 280 USD confirmed subtotal, both historical balances retained in the ledger")
	setPhase("exchange complete")
	post(path+"/sync", "", 204)
	checkExchangeBalance("-10", "-290", "0", 8, false)
	var exchangeReports struct{ Data service.ReconciliationReport }
	check(json.Unmarshal(request(http.MethodGet, exchangeDetail+"/reconciliation", "", 200).Body.Bytes(), &exchangeReports))
	for _, cp := range exchangeReports.Data.Checkpoints {
		if cp.AssetID == exchange.PrimaryQuoteAssetID {
			t.Fatal("absent cash treated as reported zero")
		}
	}
	countExchangeHistory := func() int64 {
		return count("account_id = ? AND source = 'plaid' AND plaid_transaction_id IS NOT NULL", exchange.ID)
	}
	anchors := count("account_id = ? AND source = 'system'", exchange.ID)
	post(path+"/sync", "", 204)
	checkExchangeBalance("-10", "-290", "0", 8, false)
	if countExchangeHistory() != 4 || count("account_id = ? AND source = 'system'", exchange.ID) != anchors {
		t.Error("replay changed the original activity or added another reconciliation entry")
	}
	// One connection, three ambiguous securities and four fresh quantities.
	reportCount := func(symbol string) int64 {
		t.Helper()
		var n int64
		check(db.Model(&model.AccountBalanceObservation{}).Where("account_id = ? AND asset_id IN (?)", exchange.ID,
			db.Model(&model.Asset{}).Select("id").Where("symbol = ?", symbol)).Count(&n).Error)
		return n
	}
	old, fresh := reportCount("SIMCOIN0"), reportCount("SIMCOIN1")
	var lastNotice string
	for i, phase := range []string{"exchange conflicting", "exchange conflicting", "exchange complete"} {
		setPhase(phase)
		post(path+"/sync", "", 204)
		checkExchangeBalance("-10", "-290", "0", 8, false)
		var items struct{ Data []plaid.PlaidItemSummary }
		check(json.Unmarshal(request(http.MethodGet, "/plaid/items", "", 200).Body.Bytes(), &items))
		summary := items.Data[0]
		var detail struct{ Data service.AccountResponse }
		check(json.Unmarshal(request(http.MethodGet, exchangeDetail, "", 200).Body.Bytes(), &detail))
		notice := detail.Data.HoldingsNotice
		var list struct{ Data []service.AccountResponse }
		check(json.Unmarshal(request(http.MethodGet, "/accounts", "", 200).Body.Bytes(), &list))
		if len(list.Data) != 4 || summary.UnresolvedSyncErrors != 0 || summary.LastSyncError != nil ||
			countExchangeHistory() != 4 || count("account_id = ? AND source = 'system'", exchange.ID) != anchors {
			t.Fatalf("%s: changed accounts, transactions or reported an import error", phase)
		}
		for _, a := range list.Data {
			expected := "ok"
			if a.ID == exchange.ID && i < 2 {
				expected = "ok_with_errors"
			}
			if a.LastSyncStatus == nil || *a.LastSyncStatus != expected || a.LastSyncError != nil ||
				(a.ID == exchange.ID && a.HoldingsNotice != notice) || (a.ID != exchange.ID && a.HoldingsNotice != "") {
				t.Fatalf("%s: unexpected notice for %s: %q", phase, a.AccountType, a.HoldingsNotice)
			}
		}
		if i == 2 {
			if notice != "" || summary.HoldingsNotice != "" || summary.LastSyncStatus != "ok" || reportCount("SIMCOIN0") != old+1 {
				t.Fatal("clean snapshot did not restore normal reporting")
			}
			continue
		}
		if summary.HoldingsNotice == "" || strings.Contains(summary.HoldingsNotice, "SIMCOIN") || strings.Contains(strings.ToLower(summary.HoldingsNotice), "retry") ||
			strings.Count(notice, "different quantities") != 3 || strings.Count(notice, "Last verified") != 3 ||
			!strings.Contains(notice, "SIMCOIN0") || !strings.Contains(notice, "SIMCOIN2") || !strings.Contains(notice, "SIMCOIN6") ||
			strings.Contains(notice, "SIMCOIN1") || (i == 1 && notice != lastNotice) {
			t.Fatalf("wrong or unstable notice: %q, %q", summary.HoldingsNotice, notice)
		}
		lastNotice = notice
		if reportCount("SIMCOIN0") != old || reportCount("SIMCOIN1") != fresh+int64(i)+1 {
			t.Fatal("only the unambiguous security should have fresh reports")
		}
	}
	t.Run("split quantities and owner choices change only current holdings", func(t *testing.T) {
		setPhase("exchange split")
		post(path+"/sync", "", 204)
		checkExchangeBalance("130", "-290", "0", 8, false)
		read := func() map[string]service.HoldingSource {
			var view struct{ Data service.AccountResponse }
			check(json.Unmarshal(request(http.MethodGet, exchangeDetail, "", 200).Body.Bytes(), &view))
			sources := map[string]service.HoldingSource{}
			for _, source := range view.Data.HoldingSources {
				sources[source.Symbol] = source
			}
			return sources
		}
		sources := read()
		for symbol, quantity := range map[string]string{"SIMCOIN0": "3", "SIMCOIN2": "7", "SIMCOIN6": "15"} {
			row := sources[symbol]
			var parts []struct{ Quantity string }
			check(json.Unmarshal(row.Parts, &parts))
			if len(parts) != 2 || row.Quantity == nil || row.Quantity.String() != quantity || row.AutomaticID == nil || row.ChosenAssetID != nil {
				t.Fatalf("wrong source details: %+v", row)
			}
		}
		choose := func(detail string, source service.HoldingSource, target int64, status int) {
			body, err := json.Marshal(service.HoldingChoice{ID: source.ID, AsOf: source.AsOf, Previous: source.ChosenAssetID, AssetID: &target})
			check(err)
			request(http.MethodPut, detail+"/holding-choice", string(body), status)
		}
		from := sources["SIMCOIN0"]
		to := *sources["SIMCOIN2"].AutomaticID
		choose(fmt.Sprintf("/accounts/%d", account.ID), from, to, 409)
		choose(exchangeDetail, from, to, 204)
		choose(exchangeDetail, from, to, 409)
		checkExchangeBalance("130", "-290", "0", 7, false)
		saved := read()["SIMCOIN0"]
		reports := repository.NewDashboardRepository(db)
		ctx := context.Background()
		book := repository.PersonalBook(exchange.UserID)
		book.Balances = repository.Accounts(exchange.ID)
		balances, err := service.NewDashboardService(reports, valuation.NewService(
			repository.NewPositionRepository(db), repository.NewPriceRepository(db),
			repository.NewAssetRepository(db), repository.NewAccountRepository(db),
		)).Accounts(ctx, book)
		check(err)
		// 420 in securities, with the combined 10 counted once, and -290 cash.
		if len(balances) != 1 || balances[0].Balance != "130" || balances[0].Complete {
			t.Fatalf("account balance: %+v", balances)
		}
		for name, read := range map[string]func() ([]repository.Holding, error){
			"now": func() ([]repository.Holding, error) { return reports.Holdings(ctx, book.Balances) },
			"trend": func() ([]repository.Holding, error) {
				return reports.HoldingsAt(ctx, book.Balances, time.Now().Add(time.Hour))
			},
		} {
			holdings, err := read()
			check(err)
			if len(holdings) != 7 || !slices.ContainsFunc(holdings, func(h repository.Holding) bool { return h.AssetID == to && h.Quantity.String() == "10" }) {
				t.Fatalf("%s holdings: %+v", name, holdings)
			}
		}
		setPhase("exchange reversed")
		post(path+"/sync", "", 204)
		checkExchangeBalance("160", "-290", "0", 7, false)
		choose(exchangeDetail, saved, 0, 409)
		saved = read()["SIMCOIN0"]
		if saved.ChosenAssetID == nil || *saved.ChosenAssetID != to || saved.TargetID == nil || *saved.TargetID != to {
			t.Fatal("refresh lost manual target")
		}
		// Simulate an older response finishing after the current one.
		check(db.Exec("UPDATE plaid_holding_links SET as_of = ? WHERE account_id = ?", saved.AsOf.Add(time.Hour), exchange.ID).Error)
		setPhase("exchange split")
		post(path+"/sync", "", 204)
		checkExchangeBalance("160", "-290", "0", 7, false)
		check(db.Exec("UPDATE plaid_holding_links SET as_of = ? WHERE account_id = ?", saved.AsOf, exchange.ID).Error)
		choose(exchangeDetail, saved, *sources["SIMCOIN6"].AutomaticID, 204)
		choose(exchangeDetail, read()["SIMCOIN0"], 0, 204)
		checkExchangeBalance("160", "-290", "0", 8, false)
		ledger := readLedger(exchange.ID, "SIMCOIN0")
		if ledger.Quantity.String() != "1" || ledger.Ledger.String() != "1" || countExchangeHistory() != 4 || count("account_id = ? AND source = 'system'", exchange.ID) != anchors {
			t.Fatalf("changed ledger: %+v", ledger)
		}
	})
	setPhase("exchange negative cash reported")
	post(path+"/sync", "", 204)
	checkExchangeBalance("-30", "-310", "0", 8, true)

	for _, phase := range []string{"not selected", "available only", "not consented"} {
		setPhase(phase)
		post(path+"/sync", "", 204)
		post(path+"/sync-investment-transactions", "", 200)
		if len(requests()) != 0 {
			t.Fatalf("investment endpoint was called when %s", phase)
		}
	}
	check(db.Model(&item).Update("investment_transactions_enabled", false).Error)
	setPhase("full")
	const missingInvestmentScope = `"reauthorize_for":["investments"]`
	if got := request(http.MethodGet, "/plaid/items", "", 200).Body.String(); !strings.Contains(got, missingInvestmentScope) {
		t.Fatal("the mixed item with a bank cursor did not offer reauthorization for investments")
	}
	post("/plaid/link/token", fmt.Sprintf(`{"plaid_item_id":%q}`, itemID), 200)
	post(path+"/sync", "", 204)
	if len(requests()) == 0 {
		t.Fatal("the original mixed item did not reuse its existing investment authorization")
	}
	positions("110", "10")
	setPhase("brokerage only")
	check(db.Model(&item).Update("investment_transactions_enabled", false).Error)
	run = plaid.NewSyncScheduler(svc, itemRepo, accountRepo).WithPause(0).RunOnce(context.Background())
	if run.Synced != 1 || run.Failed != 0 || len(requests()) == 0 {
		t.Fatalf("scheduled sync did not reuse the existing grant: %+v", run)
	}
	positions("110", "10")
	setPhase("no grant")
	run = plaid.NewSyncScheduler(svc, itemRepo, accountRepo).WithPause(0).RunOnce(context.Background())
	if run.Skipped != 1 || run.Failed != 0 || len(requests()) != 0 {
		t.Fatalf("sync without a grant did not skip: %+v", run)
	}
	retained, err := itemRepo.GetByID(t.Context(), user.ID, item.ID)
	check(err)
	if retained.LastSyncStatus != "ok" {
		t.Fatalf("skipped sync did not release its claim: %s", retained.LastSyncStatus)
	}

	setPhase("coin cash seed")
	post(path+"/sync", "", 204)
	var legacyCoin model.Asset
	check(db.Where("symbol = ? AND kind = ?", legacyCoinSymbol, model.AssetKindFiat).First(&legacyCoin).Error)
	positionsFor := func(kind, phase string) {
		t.Helper()
		var detail struct {
			Data service.AccountResponse
		}
		check(json.Unmarshal(request(http.MethodGet, fmt.Sprintf("/accounts/%d", account.ID), "", 200).Body.Bytes(), &detail))
		if !detail.Data.Balance.Equal(decimal.NewFromInt(390)) || detail.Data.Positions == nil {
			t.Fatalf("account balance after %s: %s", phase, detail.Data.Balance)
		}
		wantCoin := map[string]string{"coin legacy": "6", "coin corrected": "7", "coin late trade": "8"}[phase]
		var oldCount, newCount int
		for _, position := range *detail.Data.Positions {
			switch position.Symbol {
			case legacyCoinSymbol:
				oldCount++
				if position.AssetID != legacyCoin.ID || position.Kind != kind || position.Quantity.String() != wantCoin || position.Value == nil || position.Value.String() != wantCoin+"0" {
					t.Fatalf("legacy holding after %s: %+v", phase, position)
				}
			case freshCoinSymbol:
				newCount++
				if position.Kind != model.AssetKindCrypto || position.Quantity.String() != "3" || position.Value == nil || position.Value.String() != "30" {
					t.Fatalf("fresh holding after %s: %+v", phase, position)
				}
			}
		}
		if oldCount != 1 || newCount != 1 || count("asset_id = ? AND plaid_transaction_id = ?", legacyCoin.ID, prefix+"-"+phase) != 1 {
			t.Fatalf("expected one position per coin and the trade leg on the original asset after %s", phase)
		}
	}
	placeholder := model.Asset{Symbol: legacyCoinSymbol, Kind: model.AssetKindCrypto}
	check(db.Create(&placeholder).Error)
	quoteConflict := model.Price{AssetID: placeholder.ID, QuoteAssetID: account.PrimaryQuoteAssetID,
		Price: decimal.NewFromInt(15), AsOf: now, Source: "manual"}
	check(db.Create(&quoteConflict).Error)
	setPhase("coin legacy")
	post(path+"/sync", "", 502)
	var retainedLegacy model.Asset
	check(db.First(&retainedLegacy, legacyCoin.ID).Error)
	if retainedLegacy.Kind != model.AssetKindFiat || count("plaid_transaction_id = ?", prefix+"-coin legacy") != 0 {
		t.Fatal("conflicting quote changed the old asset or added a second trade")
	}
	var retainedQuote model.Price
	check(db.First(&retainedQuote, quoteConflict.ID).Error)
	if retainedQuote.AssetID != placeholder.ID || !retainedQuote.Price.Equal(quoteConflict.Price) {
		t.Fatal("the existing crypto quote was modified")
	}
	check(db.Delete(&quoteConflict).Error)
	post(path+"/sync", "", 204)
	positionsFor(model.AssetKindCrypto, "coin legacy")
	var emptyAssets int64
	check(db.Model(&model.Asset{}).Where("id = ?", placeholder.ID).Count(&emptyAssets).Error)
	if emptyAssets != 0 {
		t.Fatal("the unreferenced crypto placeholder was not removed")
	}

	setPhase("coin corrected")
	post(path+"/sync", "", 204)
	post(path+"/sync", "", 204)
	positionsFor(model.AssetKindCrypto, "coin corrected")
	t.Log("a referenced crypto asset blocked correction; after the collision cleared, the original ID, USD 390 account value, and new crypto holding were preserved on replay")

	for _, phase := range []string{"coin missing holding", "coin holding restored"} {
		setPhase(phase)
		post(path+"/sync", "", 204)
		positionsFor(model.AssetKindCrypto, "coin late trade")
	}
	var fiatCoins int64
	check(db.Model(&model.Asset{}).Where("symbol = ? AND kind = ?", legacyCoinSymbol, model.AssetKindFiat).Count(&fiatCoins).Error)
	if fiatCoins != 0 {
		t.Fatal("a late trade recreated the legacy cash asset")
	}
	t.Log("a stale cash label during a partial snapshot used the original asset ID; restoring the holding and replaying the trade kept one position and USD 390")

	duplicateFiat := model.Asset{Symbol: legacyCoinSymbol, Kind: model.AssetKindFiat, Precision: 8}
	check(db.Create(&duplicateFiat).Error)
	check(db.Create(&model.Position{UserID: user.ID, AccountID: account.ID, AssetID: duplicateFiat.ID, Quantity: decimal.NewFromInt(2)}).Error)
	setPhase("coin conflict")
	post(path+"/sync", "", 502)
	if count("plaid_transaction_id = ?", prefix+"-coin conflict") != 0 {
		t.Fatal("a conflicted security's trade wrote a ledger row")
	}
	var unresolved model.Position
	check(db.First(&unresolved, "user_id = ? AND account_id = ? AND asset_id = ?", user.ID, account.ID, duplicateFiat.ID).Error)
	if unresolved.Quantity.String() != "2" {
		t.Fatal("conflict modified the existing fiat holding")
	}
	if got := request(http.MethodGet, "/plaid/items", "", 200).Body.String(); !strings.Contains(got, "investment asset classification conflicts with existing account history") {
		t.Fatal("the linked institution did not report the asset conflict")
	}

	t.Run("partial fills stay distinct across pages and retries", func(t *testing.T) {
		// The broker split one sale into executions 0 and 1. Execution 2
		// belongs to another order. The feed carries no order identifier.
		positions("80", "10")
		setPhase("partial fills")
		for range 2 {
			post(path+"/sync-investment-transactions", "", 200)
			positions("119.6", "6")
		}
		want := map[string]string{prefix + "-execution-0": "1", prefix + "-execution-1": "2", prefix + "-execution-2": "1"}
		var quantity, proceeds, fees decimal.Decimal
		type activityPage struct {
			Data  []model.Transaction
			Total int
		}
		for offset := range 3 {
			var page, global activityPage
			query := fmt.Sprintf("search=Fixture%%20execution&group_trades=true&limit=1&offset=%d", offset)
			get(index+"&"+query, &page)
			if page.Total != 3 || len(page.Data) != 2 {
				t.Fatalf("page %d has %d legs, total %d activities", offset, len(page.Data), page.Total)
			}
			get("/transactions?"+query, &global)
			if global.Total != page.Total || len(global.Data) != 2 ||
				global.Data[0].ID != page.Data[0].ID || global.Data[1].ID != page.Data[1].ID {
				t.Fatalf("global page %d differs from account: %d legs, %d activities", offset, len(global.Data), global.Total)
			}
			shares, cash := page.Data[0], page.Data[1]
			if shares.AssetID == account.PrimaryQuoteAssetID {
				shares, cash = cash, shares
			}
			if shares.TransferPairID == nil || *shares.TransferPairID != cash.ID || cash.TransferPairID == nil ||
				*cash.TransferPairID != shares.ID || cash.AssetID != account.PrimaryQuoteAssetID {
				t.Fatalf("page %d split a trade", offset)
			}
			var sources struct {
				Data  []plaidsource.Row
				Total int
			}
			get(fmt.Sprintf("%s?transaction_id=%d", portfolioSources, shares.ID), &sources)
			if sources.Total != 1 || len(sources.Data) != 1 {
				t.Fatalf("expected one source per execution on page %d", offset)
			}
			source := sources.Data[0]
			if source.CashTransactionID == nil || *source.CashTransactionID != cash.ID || want[source.ProviderID] != shares.Amount.Neg().String() {
				t.Fatalf("wrong or repeated execution on page %d", offset)
			}
			delete(want, source.ProviderID)
			var detail struct{ Data plaidsource.Detail }
			get(fmt.Sprintf("%s/%d", portfolioSources, source.ID), &detail)
			var raw struct{ Price, Fees decimal.Decimal }
			check(json.Unmarshal([]byte(detail.Data.Payload), &raw))
			if !shares.Amount.Neg().Mul(raw.Price).Sub(raw.Fees).Equal(cash.Amount) {
				t.Fatal("net proceeds must include the fee once")
			}
			quantity = quantity.Sub(shares.Amount)
			proceeds = proceeds.Add(cash.Amount)
			fees = fees.Add(raw.Fees)
		}
		if quantity.String() != "4" || proceeds.String() != "39.6" || fees.String() != "0.4" || proceeds.Div(quantity).String() != "9.9" {
			t.Fatalf("sold %s for %s net, fees %s", quantity, proceeds, fees)
		}
	})
}

type investmentHistoryItemRepo struct {
	repository.PlaidItemRepository
	item model.PlaidItem
}

func (r investmentHistoryItemRepo) ListAllActive(context.Context) ([]model.PlaidItem, error) {
	return []model.PlaidItem{r.item}, nil
}
