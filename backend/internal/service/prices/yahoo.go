package prices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

const yahooBaseURL = "https://query1.finance.yahoo.com"

// Yahoo quotes US-listed stocks, ETFs and funds without a key (ADR-0014). The
// endpoint is the one Yahoo's own site reads, not a published API, so it may
// limit or change without notice; AlphaVantage then covers what is left.
type Yahoo struct {
	baseURL string
	client  *http.Client
	pause   time.Duration
}

func NewYahoo() *Yahoo {
	return &Yahoo{baseURL: yahooBaseURL, client: &http.Client{Timeout: 15 * time.Second}, pause: 300 * time.Millisecond}
}

// WithBaseURL points the provider at a different API root (tests).
func (y *Yahoo) WithBaseURL(u string) *Yahoo {
	y.baseURL = u
	return y
}

// WithPause overrides the pause between symbols (tests).
func (y *Yahoo) WithPause(d time.Duration) *Yahoo {
	y.pause = d
	return y
}

func (y *Yahoo) Name() string { return "yahoo" }

func (y *Yahoo) Supports(asset model.Asset) bool { return usListing(asset) }

func (y *Yahoo) Fetch(ctx context.Context, assets []model.Asset, quote model.Asset) ([]Quote, error) {
	return fetchEach(ctx, assets, quote, y.pause, y.fetchOne)
}

// fetchOne returns ok=false for a symbol Yahoo doesn't know or doesn't quote
// in USD.
func (y *Yahoo) fetchOne(ctx context.Context, symbol string) (Quote, bool, error) {
	// Yahoo writes share classes with a dash: BRK-B.
	symbol = strings.ReplaceAll(strings.ToUpper(symbol), ".", "-")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		y.baseURL+"/v8/finance/chart/"+url.PathEscape(symbol)+"?range=1d&interval=1d", nil)
	if err != nil {
		return Quote{}, false, fmt.Errorf("yahoo: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "finance-client/1.0")
	resp, err := y.client.Do(req)
	if err != nil {
		return Quote{}, false, fmt.Errorf("yahoo: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return Quote{}, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return Quote{}, false, fmt.Errorf("yahoo: unexpected status %d for %s", resp.StatusCode, symbol)
	}

	var body struct {
		Chart struct {
			Result []struct {
				Meta struct {
					Currency string          `json:"currency"`
					Price    decimal.Decimal `json:"regularMarketPrice"`
					Time     int64           `json:"regularMarketTime"`
				} `json:"meta"`
			} `json:"result"`
		} `json:"chart"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return Quote{}, false, fmt.Errorf("yahoo: decode response: %w", err)
	}
	if len(body.Chart.Result) == 0 {
		return Quote{}, false, errors.New("yahoo: response without a result")
	}
	m := body.Chart.Result[0].Meta
	if m.Currency != "USD" || !m.Price.IsPositive() || m.Time <= 0 {
		return Quote{}, false, nil
	}
	return Quote{Price: m.Price, AsOf: time.Unix(m.Time, 0).UTC()}, true, nil
}
