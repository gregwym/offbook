package prices

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// SourceManual tags price observations the user typed directly through the
// "set price" affordance (#373, ADR-0013 §5 Tier 1) — the always-available
// pricing floor for an asset no provider covers.
const SourceManual = "manual"

// Domain errors for the manual price-entry surface.
var (
	ErrInvalidManualPrice = errors.New("price must be > 0")
	ErrUnknownPriceAsset  = errors.New("asset not found")
	ErrMissingAsOf        = errors.New("as_of is required")
	ErrSameQuoteAsset     = errors.New("asset and quote asset must differ")
)

// RefreshResult is the wire response of a manual refresh. Skipped lists the
// held symbols that got no new price this time; they keep their last known one.
type RefreshResult struct {
	Refreshed         int       `json:"refreshed"`
	Historical        int64     `json:"historical"`
	HistoryIncomplete bool      `json:"history_incomplete"`
	Skipped           []string  `json:"skipped"`
	AsOf              time.Time `json:"as_of"`
}

// Service orchestrates providers: it derives the asset set from the user's
// current holdings, partitions it across registered providers, and appends
// the returned observations to the prices time series. It never reads or
// writes positions/transactions beyond listing held assets.
type Service struct {
	users     repository.UserRepository
	positions repository.PositionRepository
	assets    repository.AssetRepository
	prices    repository.PriceRepository
	providers []Provider
	histories []History
	now       func() time.Time
	logf      func(format string, args ...any)
}

func NewService(
	users repository.UserRepository,
	positions repository.PositionRepository,
	assets repository.AssetRepository,
	prices repository.PriceRepository,
	providers ...Provider,
) *Service {
	return &Service{
		users:     users,
		positions: positions,
		assets:    assets,
		prices:    prices,
		providers: providers,
		now:       time.Now,
		logf:      log.Printf,
	}
}

// SetClock overrides the time source (tests).
func (s *Service) SetClock(fn func() time.Time) { s.now = fn }

// RefreshForUser fetches current prices for every asset the user holds
// (positions ≠ 0), quoted in the user's primary currency, and appends the
// observations to `prices`. It also saves the daily closes the ledger needs. The egress is public symbols and calendar windows, and only
// for this user's holdings — never another tenant's (the position read is
// user-scoped). Held assets no provider can quote are returned in Skipped.
func (s *Service) RefreshForUser(ctx context.Context, userID int64) (*RefreshResult, error) {
	user, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("prices: load user: %w", err)
	}
	return s.refresh(ctx, user.PrimaryCurrencyAssetID, true, asked{}, userID)
}

// refreshAll does the same for several people at once, once per primary
// currency. An asset two of them hold is asked for once, and a provider's daily
// limit goes to the oldest prices of all of them instead of to the first person.
// Without current it only saves missing closes.
func (s *Service) refreshAll(ctx context.Context, userIDs []int64, current bool, done asked) ([]*RefreshResult, error) {
	byCurrency := map[int64][]int64{}
	for _, id := range userIDs {
		user, err := s.users.GetByID(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("prices: load user: %w", err)
		}
		byCurrency[user.PrimaryCurrencyAssetID] = append(byCurrency[user.PrimaryCurrencyAssetID], id)
	}
	var out []*RefreshResult
	for _, currency := range slices.Sorted(maps.Keys(byCurrency)) {
		result, err := s.refresh(ctx, currency, current, done, byCurrency[currency]...)
		if err != nil {
			return out, err
		}
		out = append(out, result)
	}
	return out, nil
}

func (s *Service) refresh(ctx context.Context, currency int64, current bool, done asked, userIDs ...int64) (*RefreshResult, error) {
	allAssets, err := s.assets.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("prices: list assets: %w", err)
	}
	assetByID := make(map[int64]model.Asset, len(allAssets))
	for _, a := range allAssets {
		assetByID[a.ID] = a
	}
	quote, ok := assetByID[currency]
	if !ok {
		return nil, fmt.Errorf("prices: primary currency asset %d not found", currency)
	}

	result := &RefreshResult{Skipped: []string{}, AsOf: s.now().UTC()}
	if current {
		if err := s.refreshCurrent(ctx, assetByID, quote, userIDs, result); err != nil {
			return nil, err
		}
	}
	if len(s.histories) > 0 && quote.Kind == model.AssetKindFiat && quote.Symbol == "USD" {
		if err := s.saveCloses(ctx, userIDs, assetByID, quote.ID, done, result); err != nil {
			return nil, fmt.Errorf("prices: daily closes: %w", err)
		}
	}
	return result, nil
}

// refreshCurrent asks the providers for the present price of what is held.
func (s *Service) refreshCurrent(ctx context.Context, assetByID map[int64]model.Asset, quote model.Asset, userIDs []int64, result *RefreshResult) error {
	seen := map[int64]bool{}
	var held []model.Asset
	for _, userID := range userIDs {
		positions, err := s.positions.ListByUserID(ctx, userID)
		if err != nil {
			return fmt.Errorf("prices: list positions: %w", err)
		}
		for _, p := range positions {
			if p.Quantity.IsZero() || p.AssetID == quote.ID || seen[p.AssetID] {
				continue
			}
			seen[p.AssetID] = true
			a, ok := assetByID[p.AssetID]
			if !ok {
				continue
			}
			held = append(held, a)
		}
	}
	// Oldest price first: a provider with a daily limit then rotates through
	// the whole portfolio instead of repeating its first symbols.
	latest, err := s.prices.LatestDates(ctx, slices.Collect(maps.Keys(seen)))
	if err != nil {
		return fmt.Errorf("prices: latest dates: %w", err)
	}
	slices.SortStableFunc(held, func(a, b model.Asset) int { return latest[a.ID].Compare(latest[b.ID]) })

	remaining := held
	for _, provider := range s.providers {
		supported := make([]model.Asset, 0, len(remaining))
		next := make([]model.Asset, 0, len(remaining))
		for _, a := range remaining {
			if provider.Supports(a) {
				supported = append(supported, a)
			} else {
				next = append(next, a)
			}
		}
		remaining = next
		if len(supported) == 0 {
			continue
		}
		// A failing or exhausted feed must not take down the rest of the
		// refresh (#372): keep what it returned and offer the others to the
		// next provider. Uncovered assets keep their last known price.
		quotes, err := provider.Fetch(ctx, supported, quote)
		if err != nil {
			s.logf("prices: provider %s: %v", provider.Name(), err)
		}
		quoted := map[int64]bool{}
		for _, q := range quotes {
			if err := s.prices.Insert(ctx, &model.Price{
				AssetID:      q.AssetID,
				QuoteAssetID: q.QuoteAssetID,
				AsOf:         q.AsOf,
				Price:        q.Price,
				Source:       provider.Name(),
			}); err != nil {
				return fmt.Errorf("prices: insert %s observation: %w", provider.Name(), err)
			}
			quoted[q.AssetID] = true
			result.Refreshed++
		}
		// Supported but not returned (unknown to upstream, unquotable
		// currency) → back into the pool so a later provider may cover it,
		// or it lands in Skipped.
		for _, a := range supported {
			if !quoted[a.ID] {
				remaining = append(remaining, a)
			}
		}
	}

	for _, a := range remaining {
		result.Skipped = append(result.Skipped, strings.ToUpper(a.Symbol))
	}
	sort.Strings(result.Skipped)
	return nil
}

// SetManualPriceInput is the validated payload for POST /assets/:id/prices.
// QuoteAssetID is optional — nil defaults to the user's primary currency
// asset, covering the common case (price an equity/crypto in my own
// currency) without forcing the caller to look up the id first.
type SetManualPriceInput struct {
	AssetID      int64
	QuoteAssetID *int64
	Price        decimal.Decimal
	AsOf         time.Time
}

// SetManualPrice appends a user-entered price observation with
// source='manual'. It participates in valuation
// exactly like provider observations — precedence across sources is
// recency only (valuation.lookupRate takes the latest as_of regardless of
// source), so a manual entry is a gap-filler, not a guaranteed override: a
// newer provider price for the same asset still supersedes it.
func (s *Service) SetManualPrice(ctx context.Context, userID int64, in SetManualPriceInput) (*model.Price, error) {
	if !in.Price.IsPositive() {
		return nil, ErrInvalidManualPrice
	}
	if in.AsOf.IsZero() {
		return nil, ErrMissingAsOf
	}

	asset, err := s.assets.GetByID(ctx, in.AssetID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrUnknownPriceAsset
		}
		return nil, fmt.Errorf("prices: load asset: %w", err)
	}

	quoteAssetID := in.QuoteAssetID
	if quoteAssetID == nil {
		user, err := s.users.GetByID(ctx, userID)
		if err != nil {
			return nil, fmt.Errorf("prices: load user: %w", err)
		}
		id := user.PrimaryCurrencyAssetID
		quoteAssetID = &id
	}
	if *quoteAssetID == asset.ID {
		return nil, ErrSameQuoteAsset
	}
	if _, err := s.assets.GetByID(ctx, *quoteAssetID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrUnknownPriceAsset
		}
		return nil, fmt.Errorf("prices: load quote asset: %w", err)
	}

	p := &model.Price{
		AssetID:      asset.ID,
		QuoteAssetID: *quoteAssetID,
		AsOf:         in.AsOf,
		Price:        in.Price,
		Source:       SourceManual,
	}
	if err := s.prices.Insert(ctx, p); err != nil {
		return nil, fmt.Errorf("prices: insert manual price: %w", err)
	}
	return p, nil
}
