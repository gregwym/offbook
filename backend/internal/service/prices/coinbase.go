package prices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

// WithCoinbaseHistory enables completed USD days for the same range as Insights.
func (s *Service) WithCoinbaseHistory(months int) *Service {
	s.historyMonths = months
	return s
}

// coinbaseAsset reports whether Coinbase can be asked about the asset: any
// coin under its ticker, including one an older bank record filed as a
// currency under the coin's name. A real currency is named by its own code.
func coinbaseAsset(a model.Asset, plaidSecurity bool) bool {
	if strings.ContainsFunc(a.Symbol, func(r rune) bool { return !unicode.IsUpper(r) && !unicode.IsDigit(r) }) {
		return false
	}
	return a.Kind == model.AssetKindCrypto ||
		(a.Kind == model.AssetKindFiat && plaidSecurity && a.DisplayName != nil && *a.DisplayName != a.Symbol)
}

const day = time.Hour * 24

// errNotListed means Coinbase does not trade the coin, so it has no history.
var errNotListed = errors.New("not listed on Coinbase")

func (s *Service) backfillUSD(ctx context.Context, userID int64, assets map[int64]model.Asset, usd int64, result *RefreshResult) error {
	today := result.AsOf.Truncate(day)
	first := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1-s.historyMonths, 0)
	history, err := s.positions.HistoricalAssets(ctx, userID, first, today)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, position := range history {
		a := assets[position.AssetID]
		if !coinbaseAsset(a, position.PlaidSecurity) {
			continue
		}
		existing, err := s.prices.ListHistory(ctx, a.ID, usd, first, today)
		if err != nil {
			return err
		}
		covered := map[time.Time]bool{}
		for _, p := range existing {
			if p.Price.IsPositive() {
				covered[p.AsOf.UTC().Truncate(day)] = true
			}
		}
		// Coinbase permits 300 buckets and may include both endpoints. Use
		// public calendar windows, never the user's transaction dates.
		for end := today; end.After(first); end = end.Add(-299 * day) {
			start := end.Add(-299 * day)
			if start.Before(first) {
				start = first
			}
			missing := 0
			for d := start; d.Before(end); d = d.Add(day) {
				if !covered[d] {
					missing++
				}
			}
			if missing == 0 {
				continue
			}
			from := start
			if missing == 1 && end.Equal(today) && !covered[today.Add(-day)] {
				from = today.Add(-day)
			}
			rows, err := coinbaseCloses(ctx, client, a, usd, from, end, covered)
			if errors.Is(err, errNotListed) {
				break
			}
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				s.logf("prices: Coinbase %s: %v", a.Symbol, err)
				result.HistoryIncomplete = true
				break
			}
			if len(rows) < missing {
				result.HistoryIncomplete = true
			}
			if len(rows) == 0 {
				continue
			}
			n, err := s.prices.InsertMissing(ctx, rows)
			if err != nil {
				return err
			}
			result.Historical += n
		}
	}
	return nil
}

func coinbaseCloses(ctx context.Context, client *http.Client, a model.Asset, usd int64, start, end time.Time, covered map[time.Time]bool) ([]model.Price, error) {
	var rows []model.Price
	add := func(d time.Time, p decimal.Decimal, source string) {
		if d.Before(start) || !d.Before(end) || covered[d] || !p.IsPositive() {
			return
		}
		covered[d] = true
		rows = append(rows, model.Price{AssetID: a.ID, QuoteAssetID: usd, AsOf: d.Add(day - time.Second), Price: p, Source: source})
	}
	if a.Symbol == "USDC" {
		for d := start; d.Before(end); d = d.Add(day) {
			add(d, decimal.NewFromInt(1), "coinbase_usdc_par")
		}
		return rows, nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(time.Second / 10): // Public Exchange quota per IP.
	}
	url := fmt.Sprintf("https://api.exchange.coinbase.com/products/%s-USD/candles?start=%s&end=%s&granularity=86400", a.Symbol, start.Format(time.DateOnly), end.Format(time.DateOnly))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errNotListed
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var candles [][]json.Number
	if err := json.NewDecoder(resp.Body).Decode(&candles); err != nil {
		return nil, err
	}
	for _, c := range candles {
		if len(c) < 5 {
			continue
		}
		ts, err := c[0].Int64()
		if err != nil || ts%86400 != 0 {
			continue
		}
		p, err := decimal.NewFromString(c[4].String())
		if err != nil {
			continue
		}
		add(time.Unix(ts, 0).UTC(), p, "coinbase")
	}
	return rows, nil
}
