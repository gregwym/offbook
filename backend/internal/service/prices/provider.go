// Package prices implements ADR-0014: pluggable price & FX providers that
// keep the `prices` time series current between imports. Providers only
// produce price observations — they never touch positions or transactions
// (quantity is ledger-derived per ADR-0017), and the only thing sent
// upstream is public symbols and calendar windows, never quantities, amounts, or PII.
package prices

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

// Quote is one observed price: AssetID priced in QuoteAssetID at AsOf.
type Quote struct {
	AssetID      int64
	QuoteAssetID int64
	Price        decimal.Decimal
	AsOf         time.Time
}

// Provider fetches current prices from one upstream source. Implementations
// mirror the service/ai provider pattern: small, per-source, registered with
// the orchestrating Service.
type Provider interface {
	// Name identifies the provider and doubles as the prices.source value
	// ('coingecko', 'ecb', …) so every observation stays attributable.
	Name() string
	// Supports reports whether this provider can quote the asset at all.
	// The service uses it to partition held assets across providers.
	Supports(a model.Asset) bool
	// Fetch returns observations for the given (already Supports-filtered)
	// assets, priced in the quote asset. Assets the upstream can't quote —
	// unknown symbol, unsupported quote currency — are silently omitted
	// from the result; the caller reports them as skipped. When the upstream
	// fails partway, the quotes already fetched come back with the error.
	Fetch(ctx context.Context, assets []model.Asset, quote model.Asset) ([]Quote, error)
}

// Providers lists the sources behind both the button and the daily refresh.
// CoinGecko covers crypto, Frankfurter covers currencies and Yahoo covers US
// stocks, ETFs and funds. Alpha Vantage, when its free key is set, covers what
// Yahoo did not return.
func Providers(alphaVantageKey string) []Provider {
	list := []Provider{NewCoinGecko(), NewFrankfurter(), NewYahoo()}
	if alphaVantageKey != "" {
		list = append(list, NewAlphaVantage(alphaVantageKey))
	}
	return list
}

// coinSymbol is the symbol a coin is priced by. ETH2 is Coinbase's old name for
// staked ETH: the same coin, which no market lists under that name.
func coinSymbol(a model.Asset) string {
	symbol := strings.ToUpper(a.Symbol)
	if symbol == "ETH2" {
		return "ETH"
	}
	return symbol
}

// usListing reports whether a stock, ETF or fund trades in the US. Symbols from
// elsewhere carry an exchange after the dot: TSCO.LON, 300135.SHZ. One letter
// there is a US share class, such as BRK.B.
func usListing(asset model.Asset) bool {
	_, suffix, _ := strings.Cut(asset.Symbol, ".")
	return (asset.Kind == model.AssetKindEquity || asset.Kind == model.AssetKindFund) && len(suffix) <= 1
}

// fetchEach asks for one US listing at a time, in USD, and stops at the first
// failure, returning the quotes it already has.
func fetchEach(ctx context.Context, assets []model.Asset, quote model.Asset, pause time.Duration,
	fetchOne func(ctx context.Context, symbol string) (Quote, bool, error)) ([]Quote, error) {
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
			case <-time.After(pause):
			}
		}
		q, ok, err := fetchOne(ctx, asset.Symbol)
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
