package valuation

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// ForSeriesBetween returns a service with the same rules that reads each price
// series and asset once, for valuing many days from `from` up to `until`: each
// pair reads only the closes from `from` through `until`, plus the one close
// before `from` that carries forward, instead of the whole price history
// (#1294). It is not safe for concurrent use, and it doesn't see prices added
// after its first read.
func (s *Service) ForSeriesBetween(from, until time.Time) *Service {
	series := *s
	series.prices = &boundedPrices{PriceRepository: s.prices, from: from, until: until, pairs: map[[2]int64][]model.Price{}}
	series.assets = &seriesAssets{AssetRepository: s.assets, byID: map[int64]*model.Asset{}}
	return &series
}

type boundedPrices struct {
	repository.PriceRepository
	from, until time.Time
	pairs       map[[2]int64][]model.Price
}

func (r *boundedPrices) LatestPriceAt(ctx context.Context, assetID, quoteAssetID int64, asOf time.Time) (*model.Price, error) {
	if asOf.After(r.until) {
		return r.PriceRepository.LatestPriceAt(ctx, assetID, quoteAssetID, asOf)
	}
	pair := [2]int64{assetID, quoteAssetID}
	prices, read := r.pairs[pair]
	if !read {
		var err error
		prices, err = r.ListHistory(ctx, assetID, quoteAssetID, r.from, r.until.Add(time.Microsecond))
		if err != nil {
			return nil, err
		}
		prior, err := r.PriceRepository.LatestPriceAt(ctx, assetID, quoteAssetID, r.from.Add(-time.Nanosecond))
		if err == nil {
			prices = append([]model.Price{*prior}, prices...)
		} else if !errors.Is(err, repository.ErrNotFound) {
			return nil, err
		}
		r.pairs[pair] = prices
	}
	later := sort.Search(len(prices), func(i int) bool { return prices[i].AsOf.After(asOf) })
	if later == 0 {
		return nil, repository.ErrNotFound
	}
	return &prices[later-1], nil
}

type seriesAssets struct {
	repository.AssetRepository
	byID map[int64]*model.Asset
}

func (r *seriesAssets) GetByID(ctx context.Context, id int64) (*model.Asset, error) {
	if asset, ok := r.byID[id]; ok {
		return asset, nil
	}
	asset, err := r.AssetRepository.GetByID(ctx, id)
	if err == nil {
		r.byID[id] = asset
	}
	return asset, err
}

// PricePair names one market pair in preloaded price maps.
type PricePair struct {
	AssetID, QuoteAssetID int64
}

// WithPreloaded returns a service with the same valuation rules that reads
// prices and assets already fetched for this request (#1294). Price rows may
// repeat; each pair is sorted as ListHistory returns it (as_of ASC, id DESC),
// so a lookup on an equal timestamp keeps the same row as ForSeries.
func (s *Service) WithPreloaded(prices []model.Price, assets []model.Asset) *Service {
	byPair := map[PricePair][]model.Price{}
	for _, p := range prices {
		key := PricePair{p.AssetID, p.QuoteAssetID}
		byPair[key] = append(byPair[key], p)
	}
	for key, rows := range byPair {
		sort.SliceStable(rows, func(i, j int) bool {
			if !rows[i].AsOf.Equal(rows[j].AsOf) {
				return rows[i].AsOf.Before(rows[j].AsOf)
			}
			return rows[i].ID > rows[j].ID
		})
		byPair[key] = rows
	}
	byID := make(map[int64]*model.Asset, len(assets))
	for i := range assets {
		byID[assets[i].ID] = &assets[i]
	}
	out := *s
	out.prices = &preloadedPrices{PriceRepository: s.prices, byPair: byPair}
	out.assets = &preloadedAssets{AssetRepository: s.assets, byID: byID}
	return &out
}

type preloadedPrices struct {
	repository.PriceRepository
	byPair map[PricePair][]model.Price
}

func (r *preloadedPrices) LatestPriceAt(_ context.Context, assetID, quoteAssetID int64, asOf time.Time) (*model.Price, error) {
	prices := r.byPair[PricePair{assetID, quoteAssetID}]
	later := sort.Search(len(prices), func(i int) bool { return prices[i].AsOf.After(asOf) })
	if later == 0 {
		return nil, repository.ErrNotFound
	}
	return &prices[later-1], nil
}

type preloadedAssets struct {
	repository.AssetRepository
	byID map[int64]*model.Asset
}

func (r *preloadedAssets) GetByID(_ context.Context, id int64) (*model.Asset, error) {
	asset, ok := r.byID[id]
	if !ok {
		return nil, repository.ErrNotFound
	}
	return asset, nil
}

// HistoryPrices answers cost-basis HistoryThrough lookups from price rows
// already read for the request's trade dates. Rows are kept in id ASC order
// on equal timestamps, as HistoryThrough returns them.
type HistoryPrices struct {
	byPair map[PricePair][]model.Price
}

// NewHistoryPrices groups pre-read price rows for HistoryPrices.
func NewHistoryPrices(rows []model.Price) *HistoryPrices {
	out := &HistoryPrices{byPair: map[PricePair][]model.Price{}}
	seen := map[int64]bool{}
	for _, p := range rows {
		if seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		key := PricePair{p.AssetID, p.QuoteAssetID}
		out.byPair[key] = append(out.byPair[key], p)
	}
	for key, series := range out.byPair {
		sort.SliceStable(series, func(i, j int) bool {
			if !series[i].AsOf.Equal(series[j].AsOf) {
				return series[i].AsOf.Before(series[j].AsOf)
			}
			return series[i].ID < series[j].ID
		})
		out.byPair[key] = series
	}
	return out
}

// HistoryThrough returns the pre-read prices of one pair, oldest first.
func (h *HistoryPrices) HistoryThrough(_ context.Context, assetID, quoteAssetID int64, _ time.Time) ([]model.Price, error) {
	return h.byPair[PricePair{assetID, quoteAssetID}], nil
}
