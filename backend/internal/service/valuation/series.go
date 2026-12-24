package valuation

import (
	"context"
	"sort"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// ForSeries returns a service with the same rules that reads each price series
// and asset once, for valuing many days up to until. It is not safe for
// concurrent use, and it doesn't see prices added after its first read.
func (s *Service) ForSeries(until time.Time) *Service {
	series := *s
	series.prices = &seriesPrices{PriceRepository: s.prices, until: until, pairs: map[[2]int64][]model.Price{}}
	series.assets = &seriesAssets{AssetRepository: s.assets, byID: map[int64]*model.Asset{}}
	return &series
}

type seriesPrices struct {
	repository.PriceRepository
	until time.Time
	pairs map[[2]int64][]model.Price
}

func (r *seriesPrices) LatestPriceAt(ctx context.Context, assetID, quoteAssetID int64, asOf time.Time) (*model.Price, error) {
	if asOf.After(r.until) {
		return r.PriceRepository.LatestPriceAt(ctx, assetID, quoteAssetID, asOf)
	}
	pair := [2]int64{assetID, quoteAssetID}
	prices, read := r.pairs[pair]
	if !read {
		var err error
		prices, err = r.ListHistory(ctx, assetID, quoteAssetID, time.Time{}, r.until.Add(time.Microsecond))
		if err != nil {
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
