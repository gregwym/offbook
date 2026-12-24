package router_test

import (
	"encoding/json"
	"fmt"
	"io"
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
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/prices"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

type priceTransport func(*http.Request) (*http.Response, error)

func (f priceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRefreshHistoricalCrypto(t *testing.T) {
	db := openTestDB(t).Begin()
	defer db.Rollback()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(db.Error)
	// Market data is global. Isolate this fixture from quotes left by other tests.
	check(db.Exec("CREATE TEMP TABLE prices (LIKE public.prices INCLUDING ALL) ON COMMIT DROP").Error)
	usd := testutil.LookupUSDAssetID(t, db)
	password := "test-price-history"
	hash, err := auth.HashPassword(password)
	check(err)
	user := model.User{Email: "history@example.test", PasswordHash: hash, PrimaryCurrencyAssetID: usd}
	check(db.Create(&user).Error)
	acct := model.Account{UserID: user.ID, Name: "History", InstitutionSlug: "fixture", AccountType: "investment", Currency: "USD", PrimaryQuoteAssetID: usd, IsActive: true}
	check(db.Create(&acct).Error)
	// A day counts as closed at 09:00 UTC the next day.
	today := time.Now().UTC().Add(-9 * time.Hour).Truncate(24 * time.Hour)
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	start := month.AddDate(0, -24, 0)
	last := month.Add(-time.Second)
	asset := func(symbol, kind, name string) int64 {
		a := model.Asset{Symbol: symbol, Kind: kind, DisplayName: &name, Precision: 8}
		check(db.Where("symbol = ? AND kind = ?", symbol, kind).FirstOrCreate(&a).Error)
		return a.ID
	}
	btc := asset("BTC", "crypto", "Bitcoin")
	ada := asset("ADA", "fiat", "Cardano")
	usdc := asset("USDC", "crypto", "USD Coin")
	entry := func(id int64, qty int64, day time.Time) {
		row := model.Transaction{UserID: user.ID, AccountID: acct.ID, AssetID: id, Amount: decimal.NewFromInt(qty), TransactionDate: day, Source: "manual"}
		if id == ada {
			row.Kind = model.KindTradeLeg
			row.Source = "plaid"
		}
		check(db.Create(&row).Error)
		if id == ada {
			testutil.SeedBankRecord(t, db, &row, "history")
		}
	}
	entry(btc, 2, start)
	entry(ada, -1, start)
	entry(usdc, 3, start)
	entry(usd, -100, start)
	entry(btc, -2, month) // No current BTC. History must still be priced.
	calls := 0
	unavailable := true
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	http.DefaultTransport = priceTransport(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		from, e1 := time.Parse(time.DateOnly, q.Get("start"))
		until, e2 := time.Parse(time.DateOnly, q.Get("end"))
		if r.Method != "GET" || r.URL.Scheme != "https" || r.URL.Host != "api.exchange.coinbase.com" || len(q) != 3 || q.Get("granularity") != "86400" || e1 != nil || e2 != nil || !from.Before(until) || until.After(today) || until.Sub(from) > 300*24*time.Hour || r.Header.Get("Authorization") != "" || r.Body != nil {
			t.Fatalf("unexpected request: %v", r)
		}
		calls++
		price := 10
		switch r.URL.Path {
		case "/products/ADA-USD/candles":
			price = 2
			if !last.Before(from) && last.Before(until) {
				// A manual quote arrives after the gap scan but before the response.
				check(db.Create(&model.Price{AssetID: ada, QuoteAssetID: usd, Price: decimal.NewFromInt(3), AsOf: last.Add(-time.Hour), Source: "manual"}).Error)
			}
		case "/products/BTC-USD/candles":
			if unavailable && !last.Before(from) && last.Before(until) {
				return &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader(""))}, nil
			}
		default:
			t.Fatalf("unexpected pair %s", r.URL.Path)
		}
		rows := [][]int64{{today.Unix(), 1, 100, 1, 99, 1}}
		for day := from; day.Before(until); day = day.AddDate(0, 0, 1) {
			rows = append(rows, []int64{day.Unix(), 1, 10, 3, int64(price), 10})
		}
		b, err := json.Marshal(rows)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b)))}, err
	})
	app := router.New(config.Config{SessionSecret: "history-fixture"}, db)
	var session *http.Cookie
	request := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if session != nil {
			req.AddCookie(session)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		return w
	}
	session = request("POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":%q}`, user.Email, password)).Result().Cookies()[0]
	trend := func() []service.NetWorthPoint {
		var res struct{ Data []service.NetWorthPoint }
		check(json.Unmarshal(request("GET", "/dashboard/net-worth?months=36", "").Body.Bytes(), &res))
		if len(res.Data) != 25 {
			t.Fatalf("points: %d", len(res.Data))
		}
		return res.Data[:24]
	}
	for _, p := range trend() {
		if p.Complete || p.Total != "-100" {
			t.Fatalf("before: %+v", p)
		}
	}
	check(db.Create(&model.Price{AssetID: usdc, QuoteAssetID: usd, Price: decimal.RequireFromString("0.99"), AsOf: last.Add(-time.Hour), Source: "manual"}).Error)
	refresh := func() prices.RefreshResult {
		var res struct{ Data prices.RefreshResult }
		check(json.Unmarshal(request("POST", "/prices/refresh", "").Body.Bytes(), &res))
		return res.Data
	}
	if r := refresh(); !r.HistoryIncomplete || r.Historical == 0 {
		t.Fatalf("partial history: %+v", r)
	}
	var n int64
	check(db.Model(&model.Price{}).Where("asset_id=? AND as_of=?", ada, last.Add(-24*time.Hour)).Count(&n).Error)
	if n != 1 {
		t.Fatal("missing independent ADA close after refresh")
	}
	unavailable = false
	svc := prices.NewService(repository.NewUserRepository(db), repository.NewPositionRepository(db), repository.NewAssetRepository(db), repository.NewPriceRepository(db)).WithHistory(prices.Histories()...)
	settings := repository.NewUserSettingsRepository(db)
	scheduler := prices.NewScheduler(svc, settings.ListAutoRefreshUserIDs)
	check(db.Exec("CREATE TEMP TABLE user_settings (LIKE public.user_settings INCLUDING ALL) ON COMMIT DROP").Error)
	check(settings.Update(t.Context(), user.ID, map[string]any{"auto_price_refresh": false}))
	previous := calls
	scheduler.RunOnce(t.Context())
	if previous != calls {
		t.Fatal("scheduled history without consent")
	}
	check(settings.Update(t.Context(), user.ID, map[string]any{"auto_price_refresh": true}))
	scheduler.RunOnce(t.Context())
	for i, p := range trend() {
		want := "-79"
		if i == 23 {
			want = "-80.03"
		}
		if !p.Complete || p.Total != want {
			t.Fatalf("after: %+v want %s", p, want)
		}
	}
	before := calls
	if r := refresh(); r.HistoryIncomplete || r.Historical != 0 {
		t.Fatalf("repeat: %+v", r)
	}
	if calls != before || calls == 0 {
		t.Fatalf("requests %d -> %d", before, calls)
	}
	check(db.Model(&model.Price{}).Where("as_of>=?", today).Count(&n).Error)
	if n != 0 {
		t.Fatal("incomplete day written")
	}
	check(db.Model(&model.Price{}).Where("asset_id=? AND price=1 AND source='coinbase_usdc_par'", usdc).Count(&n).Error)
	if want := int64(today.Sub(start.AddDate(0, -1, 0))/(24*time.Hour)) - 1; n != want {
		t.Fatalf("missing daily USDC estimates: %d", n)
	}
}
