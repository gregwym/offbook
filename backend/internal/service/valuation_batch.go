package service

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// preloadValuation returns a valuation service whose prices and assets were
// read once for all assetIDs in every quoteID between from and to. It reads
// the assets and every pair value lookups may ask for in two statements, so a
// report's SQL does not depend on how many holdings it has (#1297).
func preloadValuation(ctx context.Context, db *gorm.DB, val *valuation.Service, assetIDs, quoteIDs map[int64]bool, from, to time.Time) (*valuation.Service, map[int64]model.Asset, error) {
	assets, err := repository.AssetsByIDs(ctx, db, sortedAssetIDs(assetIDs))
	if err != nil {
		return nil, nil, fmt.Errorf("valuation: assets: %w", err)
	}
	pairs := valuationPairsFor(assetIDs, assets, sortedAssetIDs(quoteIDs))
	priceRows, err := repository.PricesForRange(ctx, db, pairs, from, to)
	if err != nil {
		return nil, nil, fmt.Errorf("valuation: prices: %w", err)
	}
	return val.WithPreloaded(priceRows, sortedAssets(assets)), assets, nil
}

// PreloadValuation is preloadValuation for callers outside this package, such
// as the MCP views (#1297).
func PreloadValuation(ctx context.Context, db *gorm.DB, val *valuation.Service, assetIDs, quoteIDs []int64, from, to time.Time) (*valuation.Service, error) {
	assets, quotes := map[int64]bool{}, map[int64]bool{}
	for _, id := range assetIDs {
		assets[id] = true
	}
	for _, id := range quoteIDs {
		quotes[id] = true
	}
	out, _, err := preloadValuation(ctx, db, val, assets, quotes, from, to)
	return out, err
}
