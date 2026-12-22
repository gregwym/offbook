// Package valuation centralizes the "positions × prices" math that
// powers every monetary read after ADR-0013. Per the ADR, quantities
// are facts and balances are derived — never stored on accounts. This
// package is the single place that walks the (asset, quote_asset, as_of)
// graph.
package valuation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// ErrNoPrice means a hop in the chain has never been priced. A price of any
// age still counts: the holding keeps its last known value and the caller
// shows the date, so a feed outage can never erase it from net worth.
var ErrNoPrice = errors.New("valuation: no price recorded")

// MissingExchangeRate identifies the second hop only after the native price
// was found. Callers can suggest the rate without disclosing the holding.
type MissingExchangeRate struct {
	From, To int64
}

func (e *MissingExchangeRate) Error() string {
	return fmt.Sprintf("%v: native quote %d → user quote %d", ErrNoPrice, e.From, e.To)
}

func (e *MissingExchangeRate) Unwrap() error { return ErrNoPrice }

var ErrUnconfirmedBalance = errors.New("valuation: no confirmed balance")

// Service computes monetary values from positions × prices. It does
// one-hop FX through the asset's native quote currency when no direct
// (asset → user quote) price exists — e.g. AAPL is quoted in USD; to
// price it in EUR we walk AAPL→USD then USD→EUR.
type Service struct {
	positions repository.PositionRepository
	prices    repository.PriceRepository
	assets    repository.AssetRepository
	accounts  repository.AccountRepository
}

// NewService wires the repositories the helper reads from. None are
// optional — every method reads at least positions and prices.
func NewService(
	positions repository.PositionRepository,
	prices repository.PriceRepository,
	assets repository.AssetRepository,
	accounts repository.AccountRepository,
) *Service {
	return &Service{
		positions: positions,
		prices:    prices,
		assets:    assets,
		accounts:  accounts,
	}
}

// Priced is one position's value and the day its price is from. AsOf is nil
// when no price was needed (the asset is the quote currency, or none is held).
type Priced struct {
	Value decimal.Decimal
	AsOf  *time.Time
}

// Value prices pos.Quantity in quoteAssetID at asOf, using the latest
// observation at or before asOf:
//
//  1. The quote asset itself needs no price.
//  2. A direct price (asset → quote) wins.
//  3. Otherwise walk through the asset's native quote currency
//     (AAPL → USD → EUR). The older of the two dates is reported.
//
// An unconfirmed balance or a missing price cannot contribute to a total.
func (s *Service) Value(ctx context.Context, pos model.Position, asOf time.Time, quoteAssetID int64) (Priced, error) {
	if pos.BalanceUnconfirmed {
		return Priced{}, ErrUnconfirmedBalance
	}
	if pos.Quantity.IsZero() || pos.AssetID == quoteAssetID {
		return Priced{Value: pos.Quantity}, nil
	}
	direct, err := s.latest(ctx, pos.AssetID, quoteAssetID, asOf)
	if err != nil {
		return Priced{}, err
	}
	if direct != nil {
		return Priced{Value: pos.Quantity.Mul(direct.Price), AsOf: &direct.AsOf}, nil
	}

	asset, err := s.assets.GetByID(ctx, pos.AssetID)
	if err != nil {
		return Priced{}, fmt.Errorf("valuation: load asset %d: %w", pos.AssetID, err)
	}
	native := asset.QuoteCurrencyAssetID
	if native == nil || *native == pos.AssetID || *native == quoteAssetID {
		return Priced{}, fmt.Errorf("%w: asset %d → quote %d", ErrNoPrice, pos.AssetID, quoteAssetID)
	}
	price, err := s.latest(ctx, pos.AssetID, *native, asOf)
	if err != nil {
		return Priced{}, err
	}
	if price == nil {
		return Priced{}, fmt.Errorf("%w: asset %d → native quote %d", ErrNoPrice, pos.AssetID, *native)
	}
	rate, err := s.latest(ctx, *native, quoteAssetID, asOf)
	if err != nil {
		return Priced{}, err
	}
	if rate == nil {
		return Priced{}, &MissingExchangeRate{From: *native, To: quoteAssetID}
	}
	return Priced{
		Value: pos.Quantity.Mul(price.Price).Mul(rate.Price),
		AsOf:  Older(&price.AsOf, &rate.AsOf),
	}, nil
}

// Older returns the earlier of two dates; nil means "no price needed".
func Older(a, b *time.Time) *time.Time {
	if a == nil || (b != nil && b.Before(*a)) {
		return b
	}
	return a
}

// SetValuation separates the priced subtotal from missing quantity and
// price evidence. Callers use Complete to distinguish a partial total
// from a genuine zero balance (#282).
type SetValuation struct {
	// Value is the sum of every position with a price, in the quote asset.
	Value decimal.Decimal
	// OldestPrice is the date of the oldest price in Value; nil when none was used.
	OldestPrice *time.Time
	// Unpriced lists missing prices only for confirmed quantities.
	Unpriced              []int64
	HasUnconfirmedBalance bool
}

// Complete reports whether all quantities are confirmed and priced.
func (v SetValuation) Complete() bool { return len(v.Unpriced) == 0 && !v.HasUnconfirmedBalance }

// ValuePositions values an arbitrary set of positions in quoteAssetID at asOf
// and reports which ones could not be priced. This is the single derivation
// behind net worth, allocation, and trend (#282): callers assemble the
// position set — current rows for "now", or synthetic rows carrying the
// historical fold quantity for a past asOf — and differ only in that set and
// the quote currency.
//
// Positions that never had a price are left out. Unconfirmed quantities contribute their ledger value and make the result incomplete.
// Other errors abort.
func (s *Service) ValuePositions(ctx context.Context, positions []model.Position, asOf time.Time, quoteAssetID int64) (SetValuation, error) {
	return s.valuePositions(ctx, positions, asOf, quoteAssetID, nil)
}

// ValuePositionsWithDetails returns each position's value in input order.
// An unpriced position is nil and is left out of the total.
func (s *Service) ValuePositionsWithDetails(ctx context.Context, positions []model.Position, asOf time.Time, quoteAssetID int64) (SetValuation, []*Priced, error) {
	values := make([]*Priced, len(positions))
	total, err := s.valuePositions(ctx, positions, asOf, quoteAssetID, values)
	return total, values, err
}

func (s *Service) valuePositions(ctx context.Context, positions []model.Position, asOf time.Time, quoteAssetID int64, values []*Priced) (SetValuation, error) {
	out := SetValuation{Value: decimal.Zero}
	for i, p := range positions {
		// Include the ledger value even when a broker omitted its report.
		unconfirmed := p.BalanceUnconfirmed
		if unconfirmed {
			out.HasUnconfirmedBalance = true
			p.BalanceUnconfirmed = false
		}
		v, err := s.Value(ctx, p, asOf, quoteAssetID)
		if errors.Is(err, ErrNoPrice) {
			if !unconfirmed {
				out.Unpriced = append(out.Unpriced, p.AssetID)
			}
			continue
		}
		if err != nil {
			return SetValuation{}, err
		}
		if values != nil {
			values[i] = &v
		}
		out.Value = out.Value.Add(v.Value)
		out.OldestPrice = Older(out.OldestPrice, v.AsOf)
	}
	return out, nil
}

// MonthEndGrid returns the last instant of each of the trailing `months`
// calendar months ending in now's month, oldest first. Each boundary is the
// month's final nanosecond in UTC, so a price/transaction dated anywhere that
// day is included. Shared by personal and household trends so the same account
// set yields the same asOf grid (#282). months <= 0 defaults to 12.
func MonthEndGrid(now time.Time, months int) []time.Time {
	if months <= 0 {
		months = 12
	}
	now = now.UTC()
	startMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -months+1, 0)
	out := make([]time.Time, 0, months)
	for i := 0; i < months; i++ {
		firstOfNext := startMonth.AddDate(0, i+1, 0)
		out = append(out, firstOfNext.Add(-time.Nanosecond))
	}
	return out
}

// TrimUnknownStart drops the leading points whose instant held no position
// (held[asOf] false): before the first ledger row or balance observation the
// set's history is unknown, and plotting it as a confident $0 reads as a jump
// from zero (#618). A later empty month (an account drawn to nothing) is a
// known zero and stays.
func TrimUnknownStart(series []SeriesPoint, held map[time.Time]bool) []SeriesPoint {
	for i, p := range series {
		if held[p.AsOf] {
			return series[i:]
		}
	}
	return nil
}

// SeriesPoint is one timestamped entry of a valuation series.
type SeriesPoint struct {
	AsOf time.Time
	SetValuation
}

// Series values a position set at each asOf and returns the aligned series.
// positionsAt supplies the set for a given instant — current rows for "now",
// or synthetic rows carrying the historical fold quantity for a past instant.
// This is the single trend derivation behind both personal and household net
// worth (#282): callers differ only in the positionsAt closure (which encodes
// scope + tenancy) and the quote currency, so the same account set yields the
// same series, and the point for today equals today's headline.
func (s *Service) Series(
	ctx context.Context,
	asOfs []time.Time,
	quoteAssetID int64,
	positionsAt func(context.Context, time.Time) ([]model.Position, error),
) ([]SeriesPoint, error) {
	out := make([]SeriesPoint, 0, len(asOfs))
	for _, asOf := range asOfs {
		positions, err := positionsAt(ctx, asOf)
		if err != nil {
			return nil, err
		}
		val, err := s.ValuePositions(ctx, positions, asOf, quoteAssetID)
		if err != nil {
			return nil, err
		}
		out = append(out, SeriesPoint{AsOf: asOf, SetValuation: val})
	}
	return out, nil
}

// AccountBalance returns the sum of the account's positions valued at
// asOf in the account's primary_quote_asset_id. A position that never had a
// price contributes 0.
//
// The returned IDs identify confirmed positions that need prices.
// Use ValuePositions for coverage including unconfirmed quantities.
// The caller is responsible for tenancy (passing the right userID).
func (s *Service) AccountBalance(ctx context.Context, userID, accountID int64, asOf time.Time) (decimal.Decimal, []int64, error) {
	acct, err := s.accounts.GetByID(ctx, userID, accountID)
	if err != nil {
		return decimal.Zero, nil, fmt.Errorf("valuation: load account %d: %w", accountID, err)
	}
	positions, err := s.positions.ListByAccountID(ctx, userID, accountID)
	if err != nil {
		return decimal.Zero, nil, fmt.Errorf("valuation: list positions for account %d: %w", accountID, err)
	}
	val, err := s.ValuePositions(ctx, positions, asOf, acct.PrimaryQuoteAssetID)
	if err != nil {
		return decimal.Zero, nil, err
	}
	return val.Value, val.Unpriced, nil
}

// latest returns the most recent price for (assetID → quoteAssetID) at or
// before asOf, or nil when none was ever recorded.
func (s *Service) latest(ctx context.Context, assetID, quoteAssetID int64, asOf time.Time) (*model.Price, error) {
	p, err := s.prices.LatestPriceAt(ctx, assetID, quoteAssetID, asOf)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("valuation: price lookup %d → %d at %s: %w", assetID, quoteAssetID, asOf.Format(time.RFC3339), err)
	}
	// Prices are dated in UTC; keep that calendar date when it is shown.
	p.AsOf = p.AsOf.UTC()
	return p, nil
}
