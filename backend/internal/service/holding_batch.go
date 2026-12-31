package service

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// holdingRequest is the data a summary needs to value and cost all of its
// holdings: the assets, prices, ledger entries and bank-reported costs are
// each read once and then shared across holdings (#1294).
type holdingRequest struct {
	val  *valuation.Service
	cost *batchCostSource
}

type reportedCostTotal struct {
	quantity decimal.Decimal
	cost     *decimal.Decimal
}

// batchCostSource answers PositionCost from the request's pre-read entries,
// prices and reported costs.
type batchCostSource struct {
	entries  map[holdingKey][]repository.CostEntry
	byID     map[int64]repository.CostEntry
	prices   *valuation.HistoryPrices
	reported map[holdingKey]reportedCostTotal
}

func (b *batchCostSource) recompute(ctx context.Context, userID, accountID, assetID, primaryAssetID int64) (valuation.RecomputeResult, error) {
	return valuation.RecomputeEntries(ctx, b.entries[holdingKey{accountID, assetID}], b.prices, userID, accountID, assetID, primaryAssetID)
}

func (b *batchCostSource) reportedCost(_ context.Context, accountID, assetID int64, ledgerQty decimal.Decimal) (*decimal.Decimal, error) {
	row, ok := b.reported[holdingKey{accountID, assetID}]
	if !ok || row.cost == nil || !row.quantity.Equal(ledgerQty) {
		return nil, nil
	}
	cost := *row.cost
	return &cost, nil
}

func (s *DashboardService) prepareHoldingRequest(ctx context.Context, book repository.Book, holdings []repository.Holding, currency model.Asset, at time.Time) (*holdingRequest, error) {
	assetIDs := map[int64]bool{}
	for _, h := range holdings {
		assetIDs[h.AssetID] = true
	}
	assets, err := s.repo.Assets(ctx, sortedAssetIDs(assetIDs))
	if err != nil {
		return nil, fmt.Errorf("holdings: assets: %w", err)
	}
	pairs := valuationPairs(assetIDs, assets, currency.ID)
	priceRows, err := repository.PricesForRange(ctx, s.repo.DB(), pairs, at, at)
	if err != nil {
		return nil, fmt.Errorf("holdings: prices: %w", err)
	}
	req := &holdingRequest{val: s.val.WithPreloaded(priceRows, sortedAssets(assets))}
	if book.Shared {
		return req, nil
	}
	cost, err := s.prepareBatchCost(ctx, book.CurrencyOf, holdings, currency.ID)
	if err != nil {
		return nil, err
	}
	req.cost = cost
	return req, nil
}

// hasTaxableGain tells whether the after-tax estimate needs the cost and dates
// of a holding: something other than cash that an investment account has now.
func hasTaxableGain(h repository.Holding) bool {
	return model.IsPortfolioAccountType(h.AccountType) && h.CountedQuantityValue().IsPositive() &&
		model.AllocationKind(h.Kind, h.Symbol) != model.AssetKindFiat
}

// taxedHoldings names those holdings, so their ledger rows are read without the
// rest of the ledger: bank and card rows are most of it and say nothing here.
func taxedHoldings(holdings []repository.Holding) repository.AccountAssets {
	var out repository.AccountAssets
	for _, h := range holdings {
		if hasTaxableGain(h) {
			out.Add(h.AccountID, h.AssetID)
		}
	}
	return out
}

func (s *DashboardService) prepareBatchCost(ctx context.Context, userID int64, holdings []repository.Holding, primaryAssetID int64) (*batchCostSource, error) {
	targets := make(map[holdingKey]int64, len(holdings))
	for _, h := range holdings {
		if hasTaxableGain(h) {
			targets[holdingKey{h.AccountID, h.AssetID}] = primaryAssetID
		}
	}
	return prepareBatchCostTargets(ctx, s.repo.DB(), map[int64]bool{userID: true}, targets)
}

// prepareBatchCostTargets reads the cost-basis entries, closing prices and
// bank-reported costs once for every holding in targets, each in its own
// primary currency. userIDs are the people whose ledgers the holdings belong
// to, so a household report stays one read too (#1297). The ledger rows are
// narrowed to targets, like #1299 does for the after-tax estimate.
func prepareBatchCostTargets(ctx context.Context, db *gorm.DB, userIDs map[int64]bool, targets map[holdingKey]int64) (*batchCostSource, error) {
	out := &batchCostSource{
		entries:  map[holdingKey][]repository.CostEntry{},
		byID:     map[int64]repository.CostEntry{},
		reported: map[holdingKey]reportedCostTotal{},
	}
	if len(targets) == 0 {
		return out, nil
	}
	users := sortedAssetIDs(userIDs)
	var holdings repository.AccountAssets
	for key := range targets {
		holdings.Add(key.account, key.asset)
	}
	all, err := repository.ListForCostBasisOfUsers(ctx, db, users, holdings)
	if err != nil {
		return nil, fmt.Errorf("holdings: cost entries: %w", err)
	}
	queries := map[repository.PriceAtQuery]bool{}
	for _, e := range all {
		key := holdingKey{e.AccountID, e.AssetID}
		primaryAssetID, ok := targets[key]
		if !ok {
			continue
		}
		out.entries[key] = append(out.entries[key], e)
		out.byID[e.ID] = e
		asOf := valuation.EndOfDay(e.TransactionDate)
		addQuery := func(assetID int64) {
			if assetID == primaryAssetID {
				return
			}
			queries[repository.PriceAtQuery{PricePair: repository.PricePair{AssetID: assetID, QuoteAssetID: primaryAssetID}, AsOf: asOf}] = true
		}
		addQuery(e.AssetID)
		if e.PairAssetID != nil {
			addQuery(*e.PairAssetID)
		}
	}
	priceQueries := make([]repository.PriceAtQuery, 0, len(queries))
	for q := range queries {
		priceQueries = append(priceQueries, q)
	}
	sort.Slice(priceQueries, func(i, j int) bool {
		a, b := priceQueries[i], priceQueries[j]
		if a.AssetID != b.AssetID {
			return a.AssetID < b.AssetID
		}
		if a.QuoteAssetID != b.QuoteAssetID {
			return a.QuoteAssetID < b.QuoteAssetID
		}
		return a.AsOf.Before(b.AsOf)
	})
	priceRows, err := repository.PricesAt(ctx, db, priceQueries, true)
	if err != nil {
		return nil, fmt.Errorf("holdings: cost prices: %w", err)
	}
	out.prices = valuation.NewHistoryPrices(priceRows)
	reported, err := repository.ListReportedCostsForUsers(ctx, db, users)
	if err != nil {
		return nil, fmt.Errorf("holdings: reported costs: %w", err)
	}
	for _, row := range reported {
		out.reported[holdingKey{row.AccountID, row.AssetID}] = reportedCostTotal{quantity: row.Quantity, cost: row.Cost}
	}
	return out, nil
}

func sortedAssetIDs(ids map[int64]bool) []int64 {
	out := make([]int64, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func sortedAssets(assets map[int64]model.Asset) []model.Asset {
	out := make([]model.Asset, 0, len(assets))
	for _, a := range assets {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// valuationPairs lists every market pair value lookups for assetIDs in one
// quote currency can ask for: the direct pair, plus the native quote and its
// rate when the asset is quoted in another currency.
func valuationPairs(assetIDs map[int64]bool, assets map[int64]model.Asset, quoteID int64) []repository.PricePair {
	return valuationPairsFor(assetIDs, assets, []int64{quoteID})
}

// valuationPairsFor lists every market pair value lookups for assetIDs in any
// of quoteIDs can ask for (#1297).
func valuationPairsFor(assetIDs map[int64]bool, assets map[int64]model.Asset, quoteIDs []int64) []repository.PricePair {
	seen := map[repository.PricePair]bool{}
	add := func(asset, quote int64) {
		if asset != 0 && asset != quote {
			seen[repository.PricePair{AssetID: asset, QuoteAssetID: quote}] = true
		}
	}
	for id := range assetIDs {
		for _, quoteID := range quoteIDs {
			add(id, quoteID)
			asset, ok := assets[id]
			if !ok || asset.QuoteCurrencyAssetID == nil {
				continue
			}
			native := *asset.QuoteCurrencyAssetID
			if native != id && native != quoteID {
				add(id, native)
				add(native, quoteID)
			}
		}
	}
	out := make([]repository.PricePair, 0, len(seen))
	for pair := range seen {
		out = append(out, pair)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AssetID != out[j].AssetID {
			return out[i].AssetID < out[j].AssetID
		}
		return out[i].QuoteAssetID < out[j].QuoteAssetID
	})
	return out
}
