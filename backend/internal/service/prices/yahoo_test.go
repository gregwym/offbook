package prices

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
)

// yahooServer answers each symbol with the given chart meta, or with a status.
func yahooServer(t *testing.T, answers map[string]string) (*Yahoo, *[]string) {
	t.Helper()
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		symbol := strings.TrimPrefix(r.URL.Path, "/v8/finance/chart/")
		asked = append(asked, symbol)
		switch meta := answers[symbol]; meta {
		case "":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"chart":{"result":null,"error":{"code":"Not Found"}}}`)
		case "limited":
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, "Too Many Requests")
		default:
			fmt.Fprintf(w, `{"chart":{"result":[{"meta":{%s}}],"error":null}}`, meta)
		}
	}))
	t.Cleanup(srv.Close)
	return NewYahoo().WithBaseURL(srv.URL).WithPause(0), &asked
}

func TestYahoo_Fetch(t *testing.T) {
	y, asked := yahooServer(t, map[string]string{
		"BRK-B":  `"currency":"USD","regularMarketPrice":585.42,"regularMarketTime":1798059600`,
		"ABROAD": `"currency":"CAD","regularMarketPrice":10,"regularMarketTime":1798059600`,
		"FXAIX":  `"currency":"USD","regularMarketPrice":256.17,"regularMarketTime":1798074161`,
	})
	usd := fiatAsset(9, "USD")
	quotes, err := y.Fetch(context.Background(), []model.Asset{
		equityAsset(1, "BRK.B"), equityAsset(2, "GONE"), equityAsset(3, "ABROAD"), fundAsset(4, "FXAIX"),
	}, usd)
	if err != nil || !slices.Equal(*asked, []string{"BRK-B", "GONE", "ABROAD", "FXAIX"}) {
		t.Fatalf("asked %v, err = %v", *asked, err)
	}
	if len(quotes) != 2 || quotes[0].AssetID != 1 || quotes[1].AssetID != 4 {
		t.Fatalf("quotes = %+v, want BRK.B and FXAIX", quotes)
	}
	if q := quotes[0]; q.Price.String() != "585.42" || q.QuoteAssetID != usd.ID || !q.AsOf.Equal(time.Date(2026, 12, 23, 21, 0, 0, 0, time.UTC)) {
		t.Errorf("got %+v, want 585.42 at the close", q)
	}
}

// What Yahoo already returned is kept when it starts refusing; the caller
// offers the rest to Alpha Vantage.
func TestYahoo_Fetch_StopsWhenLimited(t *testing.T) {
	y, asked := yahooServer(t, map[string]string{
		"AAA": `"currency":"USD","regularMarketPrice":10,"regularMarketTime":1798059600`, "BBB": "limited",
	})
	quotes, err := y.Fetch(context.Background(), []model.Asset{equityAsset(1, "AAA"), equityAsset(2, "BBB"), equityAsset(3, "CCC")}, fiatAsset(9, "USD"))
	if err == nil || len(quotes) != 1 || len(*asked) != 2 {
		t.Errorf("%d quotes, asked %v, err = %v; want 1 quote and a stop at BBB", len(quotes), *asked, err)
	}
}

// Yahoo is asked before Alpha Vantage, which works only with its key.
func TestProviders_Order(t *testing.T) {
	for key, want := range map[string][]string{
		"": {"coingecko", "frankfurter", "yahoo"}, "k": {"coingecko", "frankfurter", "yahoo", "alphavantage"},
	} {
		var got []string
		for _, p := range Providers(key) {
			got = append(got, p.Name())
		}
		if !slices.Equal(got, want) {
			t.Errorf("Providers(%q) = %v, want %v", key, got, want)
		}
	}
}

// Yahoo restates past closes after a split. The ledger keeps the shares held at
// the time, so each close is turned back into the price paid that day.
func TestYahoo_Closes(t *testing.T) {
	at := func(month, d int) int64 {
		return time.Date(2024, time.Month(month), d, 14, 30, 0, 0, time.UTC).Unix()
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("period1") != "1717200000" || q.Get("events") != "split" || r.URL.Path != "/v8/finance/chart/NVDA" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprintf(w, `{"chart":{"result":[{"meta":{"currency":"USD"},"timestamp":[%d,%d,%d,%d],
			"events":{"splits":{"x":{"date":%d,"numerator":10.0,"denominator":1.0}}},
			"indicators":{"quote":[{"close":[120.88800048828125,121.79000091552734,null,120.91000366210938]}]}}],"error":null}}`,
			at(6, 7), at(6, 10), at(6, 11), at(6, 12), at(6, 10))
	}))
	t.Cleanup(srv.Close)
	y := NewYahoo().WithBaseURL(srv.URL).WithPause(0)
	closes, splits, err := y.Closes(t.Context(), equityAsset(1, "NVDA"), time.Unix(1717200000, 0), time.Unix(at(7, 1), 0))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range closes {
		got = append(got, c.Day.Format(time.DateOnly)+" "+c.Price.String())
	}
	if want := []string{"2024-06-07 1208.88", "2024-06-10 121.79", "2024-06-12 120.91"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if len(splits) != 1 || !splits[0].Day.Equal(time.Date(2024, 6, 10, 0, 0, 0, 0, time.UTC)) || splits[0].UnitsAfter.String() != "10" || splits[0].UnitsBefore.String() != "1" {
		t.Errorf("splits %v, want 10 for 1 on June 10", splits)
	}
	if closes, _, err := y.Closes(t.Context(), equityAsset(1, "GONE"), time.Unix(1717200000, 0), time.Unix(at(7, 1), 0)); err != nil || closes != nil {
		t.Errorf("unknown symbol: %v, %v", closes, err)
	}
}
