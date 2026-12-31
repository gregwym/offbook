package valuation

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// closeLookback is how many days before an entry a market close still prices
// shares received as income or bought through a payroll plan. Seven days
// covers long weekends without reaching into an unrelated older quote.
const closeLookback = 7

// RecomputeResult is what Recompute returns for one (account × asset)
// after walking the full trade history. Quantity always reflects the
// sum of `transactions.amount` for the (account, asset) pair —
// canonical, never approximated. CostBasis is denominated in the
// user's primary currency.
//
// HasCostBasis is false when some of the units held have no known cost, or
// when a trade has no exchange rate for its date. Callers then treat the
// position's cost as unknown.
type RecomputeResult struct {
	Quantity     decimal.Decimal
	CostBasis    decimal.Decimal
	HasCostBasis bool
	// UnknownInflows lists the single-sided inflow rows whose cost is unknown
	// and can be filled by the owner (#1261), oldest first.
	UnknownInflows []int64
}

type actionKind int

const (
	actionBuy actionKind = iota
	actionOutflow
	actionSplitIn
	actionSplitOut
	actionUnknownIn
	actionNewLot
)

// costAction is one classified ledger row: its kind plus the cost it brings.
type costAction struct {
	repository.CostEntry
	kind actionKind
	// cashCost is the paired cash leg in primary currency (actionBuy).
	cashCost decimal.Decimal
	// lotCost is the total cost of the units received today (actionNewLot).
	lotCost decimal.Decimal
	// noRate marks a buy whose cash leg has no FX rate for its date.
	noRate bool
}

// Recompute walks every non-deleted transaction for (userID, accountID,
// assetID) and re-derives quantity + average-cost basis from scratch. Reads
// only; never writes.
//
// The cost of an inflow is the first one available (ADR-0013 §4):
//   - the paired cash leg, converted to primary at the trade date;
//   - the total cost the owner filled on this row (single-sided inflows);
//   - a stock split adds units and leaves the total cost unchanged;
//   - shares received under Income (vesting, rewards, share dividends) and
//     single-sided Investment Buys (employee purchases) at the day's close,
//     or the latest close within seven days before it;
//   - otherwise the holding's cost is unknown until all of it is gone.
//
// Units received and taken out on the same day pass through each other:
// the day's outflow consumes the day's newly received costed units first, so
// their cost comes and goes together whatever the row order.
func Recompute(
	ctx context.Context,
	txRepo repository.TransactionRepository,
	prices repository.PriceRepository,
	userID, accountID, assetID, primaryAssetID int64,
) (RecomputeResult, error) {
	if assetID == primaryAssetID {
		// Cash position in the primary currency — cost basis is the
		// running quantity itself, but no cost-basis concept applies.
		qty, err := sumQty(ctx, txRepo, userID, accountID, assetID)
		if err != nil {
			return RecomputeResult{}, err
		}
		return RecomputeResult{Quantity: qty}, nil
	}

	entries, err := txRepo.ListForCostBasis(ctx, userID, accountID, assetID)
	if err != nil {
		return RecomputeResult{}, fmt.Errorf("cost basis: list txns: %w", err)
	}
	return recomputeEntries(ctx, entries, prices, primaryAssetID)
}

// RecomputeEntries runs the same cost walk as Recompute on entries and prices
// that were already read for the request. A batch caller reads every holding's
// entries and the closes its rows need once, then reuses this rule unchanged
// (#1294).
func RecomputeEntries(
	ctx context.Context,
	entries []repository.CostEntry,
	prices PriceLookup,
	userID, accountID, assetID, primaryAssetID int64,
) (RecomputeResult, error) {
	if assetID == primaryAssetID {
		qty := decimal.Zero
		for _, e := range entries {
			qty = qty.Add(e.Amount)
		}
		return RecomputeResult{Quantity: qty}, nil
	}
	return recomputeEntries(ctx, entries, prices, primaryAssetID)
}

func recomputeEntries(ctx context.Context, entries []repository.CostEntry, prices PriceLookup, primaryAssetID int64) (RecomputeResult, error) {
	if len(entries) == 0 {
		return RecomputeResult{}, nil
	}
	through := atEndOfDay(entries[len(entries)-1].TransactionDate)
	pc := &priceCache{prices: prices, through: through, series: map[priceKey][]model.Price{}}

	qty := decimal.Zero
	cb := decimal.Zero
	hasCB := false
	unknown := false // some held units came without a cost
	var unknownIDs []int64
	noRate := false

	for i := 0; i < len(entries); {
		day := entries[i].TransactionDate.UTC().Format(time.DateOnly)
		j := i
		for j < len(entries) && entries[j].TransactionDate.UTC().Format(time.DateOnly) == day {
			j++
		}
		if qty.IsZero() {
			cb, hasCB, unknown, unknownIDs = decimal.Zero, false, false, nil
		}
		actions := make([]costAction, 0, j-i)
		for _, e := range entries[i:j] {
			if e.Amount.IsZero() {
				continue
			}
			a, err := classifyCostAction(ctx, e, pc, primaryAssetID)
			if err != nil {
				return RecomputeResult{}, err
			}
			if a.kind == actionBuy && a.noRate {
				noRate = true
				a.kind = actionUnknownIn
			}
			actions = append(actions, a)
		}
		i = j

		// The day's costed receipts can leave the same day whatever the row
		// order: outflows consume those units before any older holding.
		// Everything else stays in ledger order, so a buy or split affects
		// only the sells that follow it.
		newRemQty, newRemCost := decimal.Zero, decimal.Zero
		for _, a := range actions {
			if a.kind == actionNewLot {
				newRemQty = newRemQty.Add(a.Amount)
				newRemCost = newRemCost.Add(a.lotCost)
			}
		}
		for _, a := range actions {
			switch a.kind {
			case actionOutflow:
				out := a.Amount.Abs()
				if newRemQty.IsPositive() {
					take := minDecimal(out, newRemQty)
					removed := newRemCost.Mul(take).Div(newRemQty)
					newRemCost = newRemCost.Sub(removed)
					newRemQty = newRemQty.Sub(take)
					out = out.Sub(take)
				}
				if out.IsPositive() {
					if qty.IsPositive() && hasCB {
						removed := cb.Div(qty).Mul(out)
						cb = cb.Sub(removed)
						if cb.IsNegative() {
							cb = decimal.Zero
						}
					}
					qty = qty.Sub(out)
				}
			case actionNewLot:
				// Counted in the day's receipt pool and joined below if left.
			case actionBuy:
				cb = cb.Add(a.cashCost)
				qty = qty.Add(a.Amount)
				hasCB = true
			case actionSplitIn:
				// A split adds units and no money: the total cost stands.
				qty = qty.Add(a.Amount)
			case actionSplitOut:
				out := a.Amount.Abs()
				if qty.IsPositive() && hasCB {
					removed := cb.Div(qty).Mul(out)
					cb = cb.Sub(removed)
					if cb.IsNegative() {
						cb = decimal.Zero
					}
				}
				qty = qty.Sub(out)
			case actionUnknownIn:
				qty = qty.Add(a.Amount)
				unknown = true
				if !a.noRate {
					unknownIDs = append(unknownIDs, a.ID)
				}
			}
		}
		if qty.IsZero() {
			cb = decimal.Zero
			if !newRemQty.IsPositive() {
				hasCB, unknown, unknownIDs = false, false, nil
			}
		}
		if newRemQty.IsPositive() {
			qty = qty.Add(newRemQty)
			cb = cb.Add(newRemCost)
			hasCB = true
		}
		if qty.IsZero() {
			cb = decimal.Zero
		}
	}

	if noRate || (unknown && !qty.IsZero()) {
		return RecomputeResult{Quantity: qty, UnknownInflows: unknownIDs}, nil
	}
	// Quantity bottomed out — reset basis. Otherwise rounding noise can
	// leave a few satoshi of basis sitting on a closed position.
	if qty.IsZero() {
		cb = decimal.Zero
	}
	return RecomputeResult{Quantity: qty, CostBasis: cb, HasCostBasis: hasCB}, nil
}

func classifyCostAction(ctx context.Context, e repository.CostEntry, pc *priceCache, primaryAssetID int64) (costAction, error) {
	a := costAction{CostEntry: e}
	if e.TransferPairID != nil && e.PairAssetID != nil && e.PairAccountID != nil &&
		*e.PairAccountID == e.AccountID && *e.PairAssetID != e.AssetID && e.PairAmount != nil {
		// Paired with a cash row in the same account: its magnitude is the cost
		// on a buy and the proceeds ignored on a sell.
		if e.Amount.IsPositive() {
			if *e.PairAssetID == primaryAssetID {
				a.kind, a.cashCost = actionBuy, e.PairAmount.Abs()
				return a, nil
			}
			rate, _, ok, err := pc.latest(ctx, *e.PairAssetID, primaryAssetID, atEndOfDay(e.TransactionDate))
			if err != nil {
				return a, err
			}
			if !ok {
				a.kind, a.noRate = actionBuy, true
				return a, nil
			}
			a.kind, a.cashCost = actionBuy, e.PairAmount.Abs().Mul(rate)
			return a, nil
		}
		a.kind = actionOutflow
		return a, nil
	}
	// Unpaired row (or a pair without a cash leg, such as a share swap).
	if e.Amount.IsNegative() {
		if isSplitEntry(a) {
			a.kind = actionSplitOut
		} else {
			a.kind = actionOutflow
		}
		return a, nil
	}
	if e.TotalCost != nil {
		a.kind, a.lotCost = actionNewLot, *e.TotalCost
		return a, nil
	}
	if isSplitEntry(a) {
		a.kind = actionSplitIn
		return a, nil
	}
	if isIncomeEntry(a) || isInvestmentBuyEntry(a) {
		price, asOf, ok, err := pc.latest(ctx, e.AssetID, primaryAssetID, atEndOfDay(e.TransactionDate))
		if err != nil {
			return a, err
		}
		if ok && withinCloseWindow(e.TransactionDate, asOf) {
			a.kind, a.lotCost = actionNewLot, e.Amount.Mul(price)
			return a, nil
		}
	}
	a.kind = actionUnknownIn
	return a, nil
}

func minDecimal(a, b decimal.Decimal) decimal.Decimal {
	if a.LessThan(b) {
		return a
	}
	return b
}

func isSplitEntry(e costAction) bool {
	return e.CategorySlug == model.StockSplitsCategorySlug || e.CategoryParentSlug == model.StockSplitsCategorySlug
}

func isIncomeEntry(e costAction) bool {
	return e.CategorySlug == model.IncomeCategorySlug || e.CategoryParentSlug == model.IncomeCategorySlug
}

func isInvestmentBuyEntry(e costAction) bool {
	return e.CategorySlug == model.InvestmentBuysCategorySlug || e.CategoryParentSlug == model.InvestmentBuysCategorySlug
}

// CloseWithinWindow reports whether a close dated asOf is on the entry's day
// or at most seven days before it, the window the cost rules use.
func CloseWithinWindow(entryDay, asOf time.Time) bool { return withinCloseWindow(entryDay, asOf) }

// withinCloseWindow reports whether a close dated asOf is on the entry's day or
// at most closeLookback days before it.
func withinCloseWindow(entryDay, asOf time.Time) bool {
	d := utcMidnight(entryDay).Sub(utcMidnight(asOf))
	days := int(d.Hours() / 24)
	return days >= 0 && days <= closeLookback
}

func utcMidnight(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

type priceKey struct{ asset, quote int64 }

// PriceLookup is the read priceCache needs: the closes of one market pair up
// to an instant, oldest first. PriceRepository and the batch HistoryPrices both
// satisfy it.
type PriceLookup interface {
	HistoryThrough(ctx context.Context, assetID, quoteAssetID int64, asOf time.Time) ([]model.Price, error)
}

// priceCache answers latest-price-at lookups from one query per market pair,
// so walking a long history never asks per row.
type priceCache struct {
	prices  PriceLookup
	through time.Time
	series  map[priceKey][]model.Price
}

// latest returns the most recent price of asset in quote at or before asOf,
// and the instant it was observed. ok is false when none exists.
func (c *priceCache) latest(ctx context.Context, asset, quote int64, asOf time.Time) (decimal.Decimal, time.Time, bool, error) {
	k := priceKey{asset, quote}
	series, loaded := c.series[k]
	if !loaded {
		end := c.through
		if asOf.After(end) {
			end = asOf
		}
		rows, err := c.prices.HistoryThrough(ctx, asset, quote, end)
		if err != nil {
			return decimal.Zero, time.Time{}, false, fmt.Errorf("cost basis: prices: %w", err)
		}
		series = rows
		c.series[k] = series
	}
	// Last observation at or before asOf; ties keep the later inserted row.
	idx := sort.Search(len(series), func(i int) bool { return series[i].AsOf.After(asOf) }) - 1
	if idx < 0 {
		return decimal.Zero, time.Time{}, false, nil
	}
	return series[idx].Price, series[idx].AsOf, true, nil
}

// sumQty totals `transactions.amount` for the (user, account, asset)
// trio — the canonical quantity for a position. Used in the fast path
// when the asset equals the user's primary currency (cost basis is
// trivially "quantity" and we don't need the full walk).
func sumQty(ctx context.Context, txRepo repository.TransactionRepository, userID, accountID, assetID int64) (decimal.Decimal, error) {
	rows, err := txRepo.ListByAccountAndAsset(ctx, userID, accountID, assetID)
	if err != nil {
		return decimal.Zero, fmt.Errorf("cost basis: list txns: %w", err)
	}
	total := decimal.Zero
	for _, r := range rows {
		total = total.Add(r.Amount)
	}
	return total, nil
}

// atEndOfDay returns the supplied date with time set to 23:59:59 UTC.
// Price lookups use the most-recent price at-or-before this instant, so
// a trade dated 2026-05-15 picks up any FX observation written during
// that same calendar day (e.g. ECB's daily fix).
func atEndOfDay(d time.Time) time.Time {
	return time.Date(d.Year(), d.Month(), d.Day(), 23, 59, 59, 0, time.UTC)
}

// EndOfDay is the instant a cost entry dated on d looks a close up at.
func EndOfDay(d time.Time) time.Time { return atEndOfDay(d) }
