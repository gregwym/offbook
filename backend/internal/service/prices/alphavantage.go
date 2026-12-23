package prices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

// alphaVantageBaseURL is the public API root. Overridable for tests.
const alphaVantageBaseURL = "https://www.alphavantage.co"

// marketClose is a UTC hour at or after the US close all year round.
const marketClose = 21 * time.Hour

// ErrQuotaReached means Alpha Vantage stopped answering: the day's free
// requests are used up, or the key was refused. Its message quotes the key, so
// it is never passed on.
var ErrQuotaReached = errors.New("alphavantage: daily request limit reached or key refused")

// AlphaVantage quotes US-listed stocks, ETFs and funds (ADR-0014). The free
// key allows 25 symbols a day, one per call; the caller passes the oldest
// prices first, so a larger portfolio rotates across days.
type AlphaVantage struct {
	baseURL string
	apiKey  string
	client  *http.Client
	now     func() time.Time
	pause   time.Duration
}

func NewAlphaVantage(apiKey string) *AlphaVantage {
	return &AlphaVantage{
		baseURL: alphaVantageBaseURL,
		apiKey:  apiKey,
		client:  &http.Client{Timeout: 15 * time.Second},
		now:     time.Now,
		pause:   1500 * time.Millisecond, // the free key allows one call a second
	}
}

// WithBaseURL points the provider at a different API root (tests).
func (a *AlphaVantage) WithBaseURL(u string) *AlphaVantage {
	a.baseURL = u
	return a
}

// WithPause overrides the pause between symbols (tests).
func (a *AlphaVantage) WithPause(d time.Duration) *AlphaVantage {
	a.pause = d
	return a
}

func (a *AlphaVantage) Name() string { return "alphavantage" }

// Supports leaves out listings outside the US. The answer names no currency,
// and Alpha Vantage marks them with an exchange after the dot: TSCO.LON,
// 300135.SHZ. One letter there is a US share class, such as BRK.B.
func (a *AlphaVantage) Supports(asset model.Asset) bool {
	_, suffix, _ := strings.Cut(asset.Symbol, ".")
	return (asset.Kind == model.AssetKindEquity || asset.Kind == model.AssetKindFund) && len(suffix) <= 1
}

// Fetch asks for one symbol at a time and stops at the first failure, returning
// the quotes it already has.
func (a *AlphaVantage) Fetch(ctx context.Context, assets []model.Asset, quote model.Asset) ([]Quote, error) {
	// US listings are quoted in USD.
	if quote.Kind != model.AssetKindFiat || !strings.EqualFold(quote.Symbol, "USD") {
		return nil, nil
	}
	assets = slices.DeleteFunc(slices.Clone(assets), func(asset model.Asset) bool {
		return asset.QuoteCurrencyAssetID != nil && *asset.QuoteCurrencyAssetID != quote.ID
	})
	out := make([]Quote, 0, len(assets))
	for i, asset := range assets {
		if i > 0 {
			select {
			case <-ctx.Done():
				return out, ctx.Err()
			case <-time.After(a.pause):
			}
		}
		q, ok, err := a.fetchOne(ctx, asset.Symbol)
		if err != nil {
			return out, err
		}
		if ok {
			q.AssetID, q.QuoteAssetID = asset.ID, quote.ID
			out = append(out, q)
		}
	}
	return out, nil
}

// fetchOne returns ok=false for a symbol Alpha Vantage doesn't know.
func (a *AlphaVantage) fetchOne(ctx context.Context, symbol string) (Quote, bool, error) {
	query := url.Values{"function": {"GLOBAL_QUOTE"}, "symbol": {strings.ToUpper(symbol)}, "apikey": {a.apiKey}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+"/query?"+query.Encode(), nil)
	if err != nil {
		return Quote{}, false, errors.New("alphavantage: build request")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		// url.Error prints the URL, which carries the key.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return Quote{}, false, fmt.Errorf("alphavantage: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Quote{}, false, fmt.Errorf("alphavantage: unexpected status %d for %s", resp.StatusCode, symbol)
	}

	var body struct {
		Quote       map[string]string `json:"Global Quote"` // every field is a string
		Note        string            `json:"Note"`
		Information string            `json:"Information"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return Quote{}, false, fmt.Errorf("alphavantage: decode response: %w", err)
	}
	if body.Note != "" || body.Information != "" {
		return Quote{}, false, ErrQuotaReached
	}
	raw := body.Quote["05. price"]
	if raw == "" {
		return Quote{}, false, nil
	}
	price, err := decimal.NewFromString(raw)
	if err != nil {
		return Quote{}, false, fmt.Errorf("alphavantage: bad price %q for %s: %w", raw, symbol, err)
	}
	traded, err := time.Parse(time.DateOnly, body.Quote["07. latest trading day"])
	if err != nil {
		return Quote{}, false, fmt.Errorf("alphavantage: bad trading day for %s: %w", symbol, err)
	}
	asOf := traded.Add(marketClose)
	if now := a.now().UTC(); asOf.After(now) {
		asOf = now // still trading
	}
	return Quote{Price: price, AsOf: asOf}, true, nil
}
