package prices

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
)

func TestCoinbase_Supports(t *testing.T) {
	for _, test := range []struct {
		symbol, kind string
		want         bool
	}{
		{"BTC", model.AssetKindCrypto, true},
		{"CUR:USD", model.AssetKindCrypto, false},
		{"ADA", model.AssetKindEquity, false},
		{"USD", model.AssetKindFiat, false},
	} {
		if got := NewCoinbase().Supports(model.Asset{Symbol: test.symbol, Kind: test.kind}); got != test.want {
			t.Errorf("%s %s: %v", test.kind, test.symbol, got)
		}
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCoinbase_Closes_ETH2IsPricedAsETH(t *testing.T) {
	c := NewCoinbase()
	c.client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/products/ETH-USD/candles" {
			return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`[[1738281600,1,2,3,3300.25,9]]`))}, nil
	})
	from := time.Date(2025, 1, 31, 0, 0, 0, 0, time.UTC)
	closes, err := c.Closes(context.Background(), cryptoAsset(13, "ETH2"), from, from.AddDate(0, 0, 1))
	if err != nil || len(closes) != 1 || !closes[0].Day.Equal(from) || closes[0].Price.String() != "3300.25" {
		t.Fatalf("closes = %+v, err = %v; want the ETH close", closes, err)
	}
}
