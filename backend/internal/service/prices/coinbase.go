package prices

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

// Coinbase gives the daily USD closes of coins, without a key. A coin it does
// not list has none.
type Coinbase struct{ client *http.Client }

func NewCoinbase() *Coinbase {
	return &Coinbase{&http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (c *Coinbase) Name() string { return "coinbase" }

func (c *Coinbase) EveryDay() bool { return true }

func (c *Coinbase) Supports(a model.Asset) bool {
	return a.Kind == model.AssetKindCrypto &&
		!strings.ContainsFunc(a.Symbol, func(r rune) bool { return !unicode.IsUpper(r) && !unicode.IsDigit(r) })
}

func (c *Coinbase) Closes(ctx context.Context, a model.Asset, from, until time.Time) ([]Close, error) {
	var out []Close
	if a.Symbol == "USDC" {
		// A local estimate: USDC is redeemed at par, so nothing is asked.
		for d := from; d.Before(until); d = d.Add(day) {
			out = append(out, Close{Day: d, Price: decimal.NewFromInt(1), Source: "coinbase_usdc_par"})
		}
		return out, nil
	}
	// One answer holds 300 days and may include both ends.
	for start := from; start.Before(until); start = start.Add(299 * day) {
		end := start.Add(299 * day)
		if end.After(until) {
			end = until
		}
		closes, listed, err := c.fetch(ctx, a.Symbol, start, end)
		out = append(out, closes...)
		if err != nil || !listed {
			return out, err
		}
	}
	return out, nil
}

// fetch returns the closes in [start, end), or listed=false for a coin Coinbase
// does not trade.
func (c *Coinbase) fetch(ctx context.Context, symbol string, start, end time.Time) (closes []Close, listed bool, err error) {
	select {
	case <-ctx.Done():
		return nil, false, ctx.Err()
	case <-time.After(time.Second / 10): // Public Exchange quota per IP.
	}
	url := fmt.Sprintf("https://api.exchange.coinbase.com/products/%s-USD/candles?start=%s&end=%s&granularity=86400", symbol, start.Format(time.DateOnly), end.Format(time.DateOnly))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, false, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var candles [][]json.Number
	if err := json.NewDecoder(resp.Body).Decode(&candles); err != nil {
		return nil, false, err
	}
	for _, candle := range candles {
		if len(candle) < 5 {
			continue
		}
		ts, err := candle[0].Int64()
		if err != nil || ts%86400 != 0 {
			continue
		}
		price, err := decimal.NewFromString(candle[4].String())
		if err != nil {
			continue
		}
		closes = append(closes, Close{Day: time.Unix(ts, 0).UTC(), Price: price})
	}
	slices.SortFunc(closes, func(a, b Close) int { return a.Day.Compare(b.Day) })
	return closes, true, nil
}
