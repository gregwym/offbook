package prices

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
)

func TestAlphaVantage_Supports(t *testing.T) {
	a := NewAlphaVantage("test-key")
	cases := []struct {
		name  string
		asset model.Asset
		want  bool
	}{
		{"equity", equityAsset(1, "AAPL"), true},
		{"fund", fundAsset(1, "VTSAX"), true},
		{"share class", equityAsset(1, "BRK.B"), true},
		{"Shenzhen listing", equityAsset(1, "300135.SHZ"), false},
		{"London listing", fundAsset(1, "TSCO.LON"), false},
		{"crypto", cryptoAsset(1, "BTC"), false},
		{"fiat", fiatAsset(1, "USD"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := a.Supports(tc.asset); got != tc.want {
				t.Errorf("Supports(%s/%s) = %v, want %v", tc.asset.Symbol, tc.asset.Kind, got, tc.want)
			}
		})
	}
}

// TestAlphaVantage_Fetch_OneCallPerSymbolWithKey: each held symbol gets its
// own GLOBAL_QUOTE call carrying the configured key, paced by WithPause.
func TestAlphaVantage_Fetch_OneCallPerSymbolWithKey(t *testing.T) {
	var symbolsSeen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("function") != "GLOBAL_QUOTE" {
			t.Errorf("function = %q, want GLOBAL_QUOTE", q.Get("function"))
		}
		if q.Get("apikey") != "test-key" {
			t.Errorf("apikey = %q, want test-key", q.Get("apikey"))
		}
		symbol := q.Get("symbol")
		symbolsSeen = append(symbolsSeen, symbol)
		w.Header().Set("Content-Type", "application/json")
		switch symbol {
		case "AAPL":
			fmt.Fprint(w, `{"Global Quote":{"01. symbol":"AAPL","05. price":"185.1400","07. latest trading day":"2026-06-09"}}`)
		case "MSFT":
			fmt.Fprint(w, `{}`) // unknown/empty → skipped, not an error
		}
	}))
	defer srv.Close()

	a := NewAlphaVantage("test-key").WithBaseURL(srv.URL).WithPause(0)
	fixed := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return fixed }

	aapl := equityAsset(1, "AAPL")
	msft := equityAsset(2, "MSFT")
	usd := fiatAsset(9, "USD")
	quotes, err := a.Fetch(context.Background(), []model.Asset{aapl, msft}, usd)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(symbolsSeen) != 2 {
		t.Errorf("symbols requested = %v, want 2 calls", symbolsSeen)
	}
	if len(quotes) != 1 {
		t.Fatalf("got %d quotes, want 1 (MSFT empty quote); got %+v", len(quotes), quotes)
	}
	q := quotes[0]
	if q.AssetID != aapl.ID || q.QuoteAssetID != usd.ID {
		t.Errorf("quote ids = (%d→%d), want (%d→%d)", q.AssetID, q.QuoteAssetID, aapl.ID, usd.ID)
	}
	if q.Price.String() != "185.14" {
		t.Errorf("price = %s, want 185.14", q.Price)
	}
	if want := time.Date(2026, 6, 9, 21, 0, 0, 0, time.UTC); !q.AsOf.Equal(want) {
		t.Errorf("asOf = %v, want the last close %v, not the request time", q.AsOf, want)
	}
}

// TestAlphaVantage_Fetch_StopsAtDailyLimit: once the day's requests are used
// up, the quotes already fetched are kept, no further call is made, and the
// error doesn't repeat the key that the provider's message quotes.
func TestAlphaVantage_Fetch_StopsAtDailyLimit(t *testing.T) {
	for _, field := range []string{"Note", "Information"} {
		calls := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			calls++
			if calls == 1 {
				fmt.Fprint(w, `{"Global Quote":{"05. price":"10","07. latest trading day":"2026-06-09"}}`)
				return
			}
			fmt.Fprintf(w, `{%q:"We have detected your API key as test-key. The limit is 25 requests per day."}`, field)
		}))
		quotes, err := NewAlphaVantage("test-key").WithBaseURL(srv.URL).WithPause(0).
			Fetch(context.Background(), []model.Asset{equityAsset(1, "AAA"), equityAsset(2, "BBB"), equityAsset(3, "CCC")}, fiatAsset(9, "USD"))
		srv.Close()
		if !errors.Is(err, ErrQuotaReached) || strings.Contains(err.Error(), "test-key") {
			t.Errorf("%s: err = %v, want ErrQuotaReached without the key", field, err)
		}
		if len(quotes) != 1 || calls != 2 {
			t.Errorf("%s: %d quotes in %d calls, want 1 in 2", field, len(quotes), calls)
		}
	}
}

// A holding known to trade in another currency is never asked for: the answer
// would be saved as US dollars.
func TestAlphaVantage_Fetch_SkipsOtherCurrencies(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.Query().Get("symbol"))
		fmt.Fprint(w, `{"Global Quote":{"05. price":"10","07. latest trading day":"2026-06-09"}}`)
	}))
	defer srv.Close()
	usd, cny := int64(9), int64(8)
	foreign, domestic := equityAsset(1, "AAA"), equityAsset(2, "BBB")
	foreign.QuoteCurrencyAssetID, domestic.QuoteCurrencyAssetID = &cny, &usd
	quotes, err := NewAlphaVantage("test-key").WithBaseURL(srv.URL).WithPause(0).
		Fetch(context.Background(), []model.Asset{foreign, domestic}, fiatAsset(usd, "USD"))
	if err != nil || len(quotes) != 1 || quotes[0].AssetID != 2 || len(asked) != 1 {
		t.Errorf("quotes = %+v, asked = %v, err = %v; want only BBB", quotes, asked, err)
	}
}

func TestAlphaVantage_Fetch_TransportErrorHidesKey(t *testing.T) {
	_, err := NewAlphaVantage("test-key").WithBaseURL("http://127.0.0.1:1").
		Fetch(context.Background(), []model.Asset{equityAsset(1, "AAA")}, fiatAsset(9, "USD"))
	if err == nil || strings.Contains(err.Error(), "test-key") {
		t.Errorf("err = %v, want a failure that doesn't show the key", err)
	}
}

func TestAlphaVantage_Fetch_NonUSDQuoteReturnsNothing(t *testing.T) {
	a := NewAlphaVantage("test-key").WithBaseURL("http://invalid.invalid") // must not be called
	quotes, err := a.Fetch(context.Background(), []model.Asset{equityAsset(1, "AAPL")}, fiatAsset(2, "EUR"))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(quotes) != 0 {
		t.Errorf("got %d quotes, want 0 (provider only covers USD-quoted US listings)", len(quotes))
	}
}

func TestAlphaVantage_Fetch_ServerErrorPropagates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	a := NewAlphaVantage("test-key").WithBaseURL(srv.URL).WithPause(0)
	_, err := a.Fetch(context.Background(), []model.Asset{equityAsset(1, "AAPL")}, fiatAsset(2, "USD"))
	if err == nil {
		t.Fatal("Fetch: expected error on 500, got nil")
	}
}
