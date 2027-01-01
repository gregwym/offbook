package prices

import (
	"context"
	"fmt"
	"log"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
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
	shared    func(ctx context.Context, userIDs []int64) ([]int64, error)
	settle    func(ctx context.Context) error
	asked     asked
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

// NewLiveService asks the real sources.
func NewLiveService(db *gorm.DB, alphaVantageKey string) *Service {
	return NewService(
		repository.NewUserRepository(db),
		repository.NewPositionRepository(db),
		repository.NewAssetRepository(db),
		repository.NewPriceRepository(db),
		Providers(alphaVantageKey)...,
	).WithHistory(Histories()...).WithHousehold(repository.NewHouseholdRepository(db).SharedWith).
		WithSplits(func(ctx context.Context) error { return service.SettleAllSplits(ctx, db) })
}

// WithHousehold also prices what counts in the reports of a person's household,
// so a member whose own prices are not refreshed leaves no gap in the reports
// of one whose prices are. shared lists those accounts for several people.
func (s *Service) WithHousehold(shared func(ctx context.Context, userIDs []int64) ([]int64, error)) *Service {
	s.shared = shared
	return s
}

// WithSplits runs settle after a refresh that saved splits. A split is the same
// for everyone who holds the stock, also for those whose prices are not
// refreshed.
func (s *Service) WithSplits(settle func(ctx context.Context) error) *Service {
	s.settle = settle
	return s
}

// SetClock overrides the time source (tests).
func (s *Service) SetClock(fn func() time.Time) { s.now = fn }

// RefreshForUser fetches current prices for every asset the user holds
// (positions ≠ 0), quoted in the user's primary currency, and appends the
// observations to `prices`. It also saves the daily closes the ledger needs,
// and does both for what counts in the reports of the user's household. The
// egress is public symbols and calendar windows, never whose they are. Held assets no provider can quote are returned in Skipped.
func (s *Service) RefreshForUser(ctx context.Context, userID int64) (*RefreshResult, error) {
	user, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("prices: load user: %w", err)
	}
	return s.refresh(ctx, user.PrimaryCurrencyAssetID, true, userID)
}

// refreshAll does the same for several people at once, once per primary
// currency. An asset two of them hold is asked for once, and a provider's daily
// limit goes to the oldest prices of all of them instead of to the first person.
// Without current it only saves closes.
func (s *Service) refreshAll(ctx context.Context, userIDs []int64, current bool) ([]*RefreshResult, error) {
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
		result, err := s.refresh(ctx, currency, current, byCurrency[currency]...)
		if err != nil {
			return out, err
		}
		out = append(out, result)
	}
	return out, nil
}

func (s *Service) refresh(ctx context.Context, currency int64, current bool, userIDs ...int64) (*RefreshResult, error) {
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

	var shown, all []repository.AccountSet
	for _, id := range userIDs {
		shown, all = append(shown, repository.ShownAccounts(id)), append(all, repository.AccountsWithHidden(id))
	}
	if s.shared != nil {
		accounts, err := s.shared(ctx, userIDs)
		if err != nil {
			return nil, fmt.Errorf("prices: household: %w", err)
		}
		if len(accounts) > 0 {
			all = append(all, repository.Accounts(accounts...))
		}
	}
	// Hidden accounts get their prices too, so that they are up to date when
	// they are shown again, and so do those the household shares. They come
	// second and stay out of the answer.
	result, unseen := &RefreshResult{Skipped: []string{}, AsOf: s.now().UTC()}, &RefreshResult{}
	round := newRound()
	for _, pass := range []struct {
		accounts []repository.AccountSet
		result   *RefreshResult
	}{{shown, result}, {all, unseen}} {
		if current {
			if err := s.refreshCurrent(ctx, assetByID, quote, pass.accounts, round, pass.result); err != nil {
				return nil, err
			}
		}
		if len(s.histories) > 0 && quote.Kind == model.AssetKindFiat && quote.Symbol == "USD" {
			if err := s.saveCloses(ctx, pass.accounts, assetByID, quote.ID, round, pass.result); err != nil {
				return nil, fmt.Errorf("prices: daily closes: %w", err)
			}
		}
	}
	if round.splits && s.settle != nil {
		if err := s.settle(ctx); err != nil {
			return nil, fmt.Errorf("prices: splits: %w", err)
		}
	}
	return result, nil
}

// round is what one refresh already asked for, whatever the answer.
type round struct {
	splits  bool // some were saved
	current map[int64]bool
	closes  map[int64]span
	refused map[string]bool
}

func newRound() *round {
	return &round{current: map[int64]bool{}, closes: map[int64]span{}, refused: map[string]bool{}}
}

// refreshCurrent asks the providers for the present price of what is held.
func (s *Service) refreshCurrent(ctx context.Context, assetByID map[int64]model.Asset, quote model.Asset, accounts []repository.AccountSet, round *round, result *RefreshResult) error {
	var held []model.Asset
	for _, set := range accounts {
		positions, err := s.positions.ListIn(ctx, set)
		if err != nil {
			return fmt.Errorf("prices: list positions: %w", err)
		}
		for _, p := range positions {
			if p.Quantity.IsZero() || p.AssetID == quote.ID || round.current[p.AssetID] {
				continue
			}
			round.current[p.AssetID] = true
			a, ok := assetByID[p.AssetID]
			if !ok {
				continue
			}
			held = append(held, a)
		}
	}
	// Oldest price first: a provider with a daily limit then rotates through
	// the whole portfolio instead of repeating its first symbols.
	latest, err := s.prices.LatestDates(ctx, slices.Collect(maps.Keys(round.current)))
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
