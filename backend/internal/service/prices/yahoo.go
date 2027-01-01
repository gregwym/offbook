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
	c, err := y.chart(ctx, symbol, "range=1d")
	if c == nil || !c.Meta.Price.IsPositive() || c.Meta.Time <= 0 {
		return Quote{}, false, err
	}
	return Quote{Price: c.Meta.Price, AsOf: time.Unix(c.Meta.Time, 0).UTC()}, true, nil
}

// Closes returns prices as they were traded. Yahoo restates every past close
// after a split, while the ledger keeps the shares held at the time.
func (y *Yahoo) Closes(ctx context.Context, a model.Asset, from, until time.Time) ([]Close, []Split, error) {
	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case <-time.After(y.pause):
	}
	// The range ends now, not at until: a later split restated these closes too.
	c, err := y.chart(ctx, a.Symbol, fmt.Sprintf("period1=%d&period2=%d&events=split", from.Unix(), time.Now().Unix()))
	if c == nil || len(c.Indicators.Quote) == 0 {
		return nil, nil, err
	}
	closes := c.Indicators.Quote[0].Close
	if len(closes) != len(c.Timestamp) {
		return nil, nil, errors.New("yahoo: closes and days do not match")
	}
	var splits []Split
	for _, split := range c.Events.Splits {
		if split.Numerator.IsPositive() && split.Denominator.IsPositive() {
			splits = append(splits, Split{Day: time.Unix(split.Date, 0).UTC().Truncate(day), UnitsAfter: split.Numerator, UnitsBefore: split.Denominator})
		}
	}
	out := make([]Close, 0, len(closes))
	for i, at := range c.Timestamp {
		if closes[i] == nil {
			continue
		}
		price := *closes[i]
		for _, split := range c.Events.Splits {
			if split.Date > at && split.Numerator.IsPositive() && split.Denominator.IsPositive() {
				price = price.Mul(split.Numerator).Div(split.Denominator)
			}
		}
		// Yahoo sends 32-bit floats: 141.44000244140625. US prices are in cents,
		// below a dollar in hundredths of a cent.
		places := int32(2)
		if price.LessThan(decimal.NewFromInt(1)) {
			places = 4
		}
		out = append(out, Close{Day: time.Unix(at, 0).UTC().Truncate(day), Price: price.Round(places)})
	}
	return out, splits, nil
}

type yahooChart struct {
	Meta struct {
		Currency string          `json:"currency"`
		Price    decimal.Decimal `json:"regularMarketPrice"`
		Time     int64           `json:"regularMarketTime"`
	} `json:"meta"`
	Timestamp []int64 `json:"timestamp"`
	Events    struct {
		Splits map[string]struct {
			Date        int64           `json:"date"`
			Numerator   decimal.Decimal `json:"numerator"`
			Denominator decimal.Decimal `json:"denominator"`
		} `json:"splits"`
	} `json:"events"`
	Indicators struct {
		Quote []struct {
			Close []*decimal.Decimal `json:"close"`
		} `json:"quote"`
	} `json:"indicators"`
}

// chart returns nil for a symbol Yahoo doesn't know or doesn't quote in USD.
func (y *Yahoo) chart(ctx context.Context, symbol, query string) (*yahooChart, error) {
	// Yahoo writes share classes with a dash: BRK-B.
	symbol = strings.ReplaceAll(strings.ToUpper(symbol), ".", "-")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		y.baseURL+"/v8/finance/chart/"+url.PathEscape(symbol)+"?interval=1d&"+query, nil)
	if err != nil {
		return nil, fmt.Errorf("yahoo: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "finance-client/1.0")
	resp, err := y.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("yahoo: %w: %w", ErrRefused, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, fmt.Errorf("yahoo: %w: too many requests", ErrRefused)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("yahoo: unexpected status %d for %s", resp.StatusCode, symbol)
	}
	var body struct {
		Chart struct {
			Result []yahooChart `json:"result"`
		} `json:"chart"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("yahoo: decode response: %w", err)
	}
	if len(body.Chart.Result) == 0 {
		return nil, errors.New("yahoo: response without a result")
	}
	if c := &body.Chart.Result[0]; c.Meta.Currency == "USD" {
		return c, nil
	}
	return nil, nil
}
