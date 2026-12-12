package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// Supported period keys for ?period=
const (
	PeriodCurrentMonth = "current_month"
	PeriodLast30D      = "last_30d"
	PeriodYTD          = "ytd"
)

// MaxDashboardTrendMonths is the largest month window offered by the dashboard.
const MaxDashboardTrendMonths = 36

// ErrInvalidPeriod is returned when the request asks for a period we don't
// implement. New periods belong in resolvePeriod, not in handler switch
// statements.
var ErrInvalidPeriod = errors.New("invalid period")

// DashboardSummary mirrors the API response shape exactly. The handler can
// json-encode this directly. Missing holdings, unconfirmed quantities and
// stale or missing prices make the headline partial.
type DashboardSummary struct {
	FlowComplete     bool         `json:"flow_complete"`
	Period           PeriodWindow `json:"period"`
	NetWorth         string       `json:"net_worth"`
	NetWorthComplete bool         `json:"net_worth_complete"`
	// NetWorthUnpriced names each asset left out of NetWorth (#599), so the
	// UI can say which price or exchange rate is missing; [] when complete.
	// NetWorthCurrency is the quote currency the headline is in (the user's
	// primary currency), for "EUR → USD" wording. Both need the asset repo.
	NetWorthUnpriced []UnpricedAsset                 `json:"net_worth_unpriced"`
	NetWorthCurrency string                          `json:"net_worth_currency,omitempty"`
	Income           string                          `json:"income"`
	Spending         string                          `json:"spending"`
	AccountCount     int64                           `json:"account_count"`
	TransactionCount int64                           `json:"transaction_count"`
	ByCategory       []DashboardCategorySpendingItem `json:"by_category"`
}

// PeriodWindow uses "from" inclusive, "to" exclusive (documented in the
// handler). Both are TIMESTAMPTZ-friendly RFC3339.
type PeriodWindow struct {
	Key  string    `json:"key"`
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// DashboardCategorySpendingItem is one row of the by-category breakdown.
type DashboardCategorySpendingItem struct {
	Complete   bool   `json:"complete"`
	CategoryID *int64 `json:"category_id"`
	Name       string `json:"name"`
	Amount     string `json:"amount"`
}

// SpendByCategoryItem is one row of the spend-by-category chart payload.
// Amount is a positive decimal string (outflow sign flipped).
type SpendByCategoryItem struct {
	Complete   bool   `json:"complete"`
	CategoryID *int64 `json:"category_id"`
	Name       string `json:"name"`
	Color      string `json:"color,omitempty"`
	Amount     string `json:"amount"`
}

// CashFlowMonth mirrors repository.CashFlowMonth for the API. Month is
// the first-of-month timestamp (UTC), formatted as YYYY-MM-DD on the
// wire.
type CashFlowMonth struct {
	Complete bool   `json:"complete"`
	Month    string `json:"month"`
	Inflow   string `json:"inflow"`
	Outflow  string `json:"outflow"`
	Net      string `json:"net"`
}

// NetWorthPoint is a month-end valuation. Only the current month also
// reflects a pending first snapshot.
type NetWorthPoint struct {
	Date     string `json:"date"`
	Total    string `json:"total"`
	Complete bool   `json:"complete"`
	// ByKind is the same month-end value split by asset kind (#374 drill-in).
	// Present only when an asset repo is wired; the kind values sum to Total.
	ByKind []NetWorthKindValue `json:"by_kind,omitempty"`
}

// NetWorthKindValue is one asset-kind slice of a NetWorthPoint. Complete is
// false when a position of this kind had no usable price at that date.
type NetWorthKindValue struct {
	Kind     string `json:"kind"`
	Value    string `json:"value"`
	Complete bool   `json:"complete"`
}

// DashboardService composes the summary from the dashboard repo.
type DashboardService struct {
	repo   repository.DashboardRepository
	txns   repository.TransactionRepository
	users  repository.UserRepository
	val    *valuation.Service
	assets repository.AssetRepository // optional; enables NetWorth by_kind
	now    func() time.Time           // injected so tests can fix the clock
}

// WithAssetRepo enables the per-asset-kind split on NetWorth points.
func (s *DashboardService) WithAssetRepo(a repository.AssetRepository) *DashboardService {
	s.assets = a
	return s
}

func NewDashboardService(
	repo repository.DashboardRepository,
	txns repository.TransactionRepository,
	users repository.UserRepository,
	val *valuation.Service,
) *DashboardService {
	return &DashboardService{repo: repo, txns: txns, users: users, val: val, now: time.Now}
}

// SetClock overrides the time source. Tests use this; production callers
// should not.
func (s *DashboardService) SetClock(fn func() time.Time) {
	s.now = fn
}

func (s *DashboardService) Summarize(ctx context.Context, userID int64, period string) (*DashboardSummary, error) {
	from, to, err := resolvePeriod(period, s.now())
	if err != nil {
		return nil, err
	}
	agg, err := s.repo.Summarize(ctx, userID, from, to)
	if err != nil {
		return nil, err
	}

	// Headline net worth goes through the single valuation derivation
	// (#282/#344) with the same stale window as the per-account balances,
	// so the headline and the accounts list never disagree silently. An
	// unpriced or stale position drops out of the sum and flips the flag.
	user, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	pending, err := s.repo.HasPendingHoldings(ctx, userID)
	if err != nil {
		return nil, err
	}
	allocPositions, err := s.repo.ListPositionsForAllocation(ctx, userID)
	if err != nil {
		return nil, err
	}
	positions := make([]model.Position, 0, len(allocPositions))
	for _, p := range allocPositions {
		positions = append(positions, model.Position{
			AssetID: p.AssetID, Quantity: p.Quantity, BalanceUnconfirmed: p.BalanceUnconfirmed,
		})
	}
	netWorth, err := s.val.ValuePositions(ctx, positions, s.now().UTC(), user.PrimaryCurrencyAssetID)
	if err != nil {
		return nil, err
	}

	unpriced, currency, err := s.describeUnpriced(ctx, netWorth.Unpriced, user.PrimaryCurrencyAssetID)
	if err != nil {
		return nil, err
	}

	items := make([]DashboardCategorySpendingItem, 0, len(agg.ByCategory))
	for _, row := range agg.ByCategory {
		items = append(items, DashboardCategorySpendingItem{
			Complete:   row.Complete,
			CategoryID: row.CategoryID,
			Name:       row.Name,
			Amount:     row.Amount.String(),
		})
	}

	return &DashboardSummary{
		FlowComplete:     agg.FlowComplete,
		Period:           PeriodWindow{Key: period, From: from, To: to},
		NetWorth:         netWorth.Value.String(),
		NetWorthComplete: netWorth.Complete() && !pending,
		NetWorthUnpriced: unpriced,
		NetWorthCurrency: currency,
		Income:           agg.Income.String(),
		Spending:         agg.Spending.String(),
		AccountCount:     agg.AccountCount,
		TransactionCount: agg.TransactionCount,
		ByCategory:       items,
	}, nil
}

// describeUnpriced resolves the headline's unpriced asset ids to symbol and
// kind, once each in first-seen order, plus the quote currency's symbol
// (#599). Without an asset repo it returns an empty list and no currency.
func (s *DashboardService) describeUnpriced(ctx context.Context, ids []int64, quoteAssetID int64) ([]UnpricedAsset, string, error) {
	out := []UnpricedAsset{}
	if s.assets == nil {
		return out, "", nil
	}
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		a, err := s.assets.GetByID(ctx, id)
		if err != nil {
			return nil, "", fmt.Errorf("dashboard: load unpriced asset %d: %w", id, err)
		}
		out = append(out, UnpricedAsset{AssetID: a.ID, Symbol: a.Symbol, Kind: a.Kind})
	}
	quote, err := s.assets.GetByID(ctx, quoteAssetID)
	if err != nil {
		return nil, "", fmt.Errorf("dashboard: load quote currency %d: %w", quoteAssetID, err)
	}
	return out, quote.Symbol, nil
}

// SpendByCategory returns the pie-chart payload for [from, to). Defaults
// to the current month if either bound is zero.
func (s *DashboardService) SpendByCategory(ctx context.Context, userID int64, from, to time.Time) ([]SpendByCategoryItem, error) {
	if from.IsZero() || to.IsZero() {
		f, t, _ := resolvePeriod(PeriodCurrentMonth, s.now())
		from, to = f, t
	}
	rows, err := s.repo.SpendByCategory(ctx, userID, from, to)
	if err != nil {
		return nil, err
	}
	out := make([]SpendByCategoryItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, SpendByCategoryItem{
			Complete:   r.Complete,
			CategoryID: r.CategoryID,
			Name:       r.Name,
			Color:      r.Color,
			Amount:     r.Amount.String(),
		})
	}
	return out, nil
}

// CashFlow returns the trailing `months` months of in/out/net. Defaults
// to 12.
func (s *DashboardService) CashFlow(ctx context.Context, userID int64, months int) ([]CashFlowMonth, error) {
	return s.CashFlowThrough(ctx, userID, s.now(), months)
}

// CashFlowThrough is CashFlow with the window ending at the month containing
// `through` instead of the current one — the month-end review steps back to
// an arbitrary earlier month (#609).
func (s *DashboardService) CashFlowThrough(ctx context.Context, userID int64, through time.Time, months int) ([]CashFlowMonth, error) {
	if months <= 0 {
		months = 12
	}
	rows, err := s.repo.CashFlowByMonth(ctx, userID, through, months)
	if err != nil {
		return nil, err
	}
	out := make([]CashFlowMonth, 0, len(rows))
	for _, r := range rows {
		out = append(out, CashFlowMonth{
			Complete: r.Complete,
			Month:    r.Month.Format("2006-01-02"),
			Inflow:   r.Inflow.String(),
			Outflow:  r.Outflow.String(),
			Net:      r.Net.String(),
		})
	}
	return out, nil
}

// NetWorth returns the trailing `months` months of month-end net worth,
// computed by the unified valuation derivation (#282): at each month-end the
// quantity held per asset is the transaction fold up to that date, priced at
// that date's rate in the user's primary currency. This replaces the old
// back-derivation, which subtracted raw transaction amounts across differing
// assets (shares vs dollars) from a constant present-day total. Defaults to 12.
func (s *DashboardService) NetWorth(ctx context.Context, userID int64, months int) ([]NetWorthPoint, error) {
	if months <= 0 {
		months = 12
	}
	user, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}

	asOfs := valuation.MonthEndGrid(s.now(), months)
	// Any-age prices are acceptable for a historical trend; the freshness
	// gate exists to flag a stale *current* price, not to blank out history.
	val := s.val.WithStaleWindow(0)
	kindOf := map[int64]string{}
	// byKind[asOf] collects the per-kind valuations for the drill-in.
	byKind := map[time.Time][]NetWorthKindValue{}
	// held[asOf] records whether the fold had any position at that month-end;
	// month-ends before the first one are unknown history, not a $0 (#618).
	held := map[time.Time]bool{}
	series, err := val.Series(ctx, asOfs, user.PrimaryCurrencyAssetID,
		func(ctx context.Context, asOf time.Time) ([]model.Position, error) {
			positions, err := s.txns.FoldByUserAsOf(ctx, userID, asOf)
			held[asOf] = len(positions) > 0
			if err != nil || s.assets == nil {
				return positions, err
			}
			groups := map[string][]model.Position{}
			var kinds []string
			for _, p := range positions {
				k, ok := kindOf[p.AssetID]
				if !ok {
					a, err := s.assets.GetByID(ctx, p.AssetID)
					if err != nil {
						return nil, err
					}
					k = model.AllocationKind(a.Kind, a.Symbol)
					kindOf[p.AssetID] = k
				}
				if _, seen := groups[k]; !seen {
					kinds = append(kinds, k)
				}
				groups[k] = append(groups[k], p)
			}
			sort.Strings(kinds)
			for _, k := range kinds {
				v, err := val.ValuePositions(ctx, groups[k], asOf, user.PrimaryCurrencyAssetID)
				if err != nil {
					return nil, err
				}
				byKind[asOf] = append(byKind[asOf], NetWorthKindValue{Kind: k, Value: v.Value.String(), Complete: v.Complete()})
			}
			return positions, nil
		})
	if err != nil {
		return nil, err
	}

	pending, err := s.repo.HasPendingHoldings(ctx, userID)
	if err != nil {
		return nil, err
	}
	if pending && len(series) > 0 {
		series[len(series)-1].HasUnconfirmedBalance = true
	}
	out := make([]NetWorthPoint, 0, len(series))
	for _, p := range valuation.TrimUnknownStart(series, held) {
		out = append(out, NetWorthPoint{
			Date:     p.AsOf.Format("2006-01-02"),
			Total:    p.Value.String(),
			Complete: p.Complete(),
			ByKind:   byKind[p.AsOf],
		})
	}
	return out, nil
}

// AssetClassAllocation is one row of the personal allocation rollup — the
// total value of the user's positions whose asset kind matches, in the
// user's primary currency. Wire-identical to the household aggregator's
// allocation row so the Insights band renders both scopes from one shape.
// Complete is false when at least one position of this kind had no fresh
// price, so Value is a partial sum (#282).
type AssetClassAllocation struct {
	Kind     string `json:"kind"`
	Value    string `json:"value"`
	Complete bool   `json:"complete"`
}

// Allocation returns the user's positions rolled up by asset kind
// (fiat / equity / fund / crypto / …), valued at now in the user's primary
// currency via the single valuation derivation (#282, #341) — the personal
// analogue of the household aggregator's Allocation. An unpriced position
// marks its kind incomplete instead of contributing a silent $0.
func (s *DashboardService) Allocation(ctx context.Context, userID int64) ([]AssetClassAllocation, error) {
	user, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	positions, err := s.repo.ListPositionsForAllocation(ctx, userID)
	if err != nil {
		return nil, err
	}

	now := s.now().UTC()
	type bucket struct {
		value    decimal.Decimal
		complete bool
		order    int
	}
	buckets := map[string]*bucket{}
	order := 0
	ensure := func(kind string) *bucket {
		b, ok := buckets[kind]
		if !ok {
			b = &bucket{value: decimal.Zero, complete: true, order: order}
			order++
			buckets[kind] = b
		}
		return b
	}
	for _, p := range positions {
		b := ensure(model.AllocationKind(p.Kind, p.Symbol))
		if p.BalanceUnconfirmed {
			b.complete = false
		}
		v, err := s.val.Value(ctx, model.Position{
			AssetID: p.AssetID, Quantity: p.Quantity,
		}, now, user.PrimaryCurrencyAssetID)
		if errors.Is(err, valuation.ErrStalePrice) || errors.Is(err, valuation.ErrUnconfirmedBalance) {
			b.complete = false
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("value position (asset=%d): %w", p.AssetID, err)
		}
		b.value = b.value.Add(v)
	}

	out := make([]AssetClassAllocation, len(buckets))
	for kind, b := range buckets {
		out[b.order] = AssetClassAllocation{Kind: kind, Value: b.value.String(), Complete: b.complete}
	}
	return out, nil
}

// TradeSummary is the AI-context view of a user's trade activity over
// a window. Per-asset detail intentionally rolls up to asset kind so
// the LLM sees the shape of the portfolio's activity without per-row
// quantities or tickers — keeps the prompt budget small and shields
// fingerprintable precision from the provider.
type TradeSummary struct {
	From      time.Time           `json:"from"`
	To        time.Time           `json:"to"`
	TotalLegs int64               `json:"total_legs"`
	ByKind    []TradeKindSnapshot `json:"by_kind"`
}

// TradeKindSnapshot is one row of TradeSummary.
type TradeKindSnapshot struct {
	Kind       string `json:"kind"`
	LegCount   int64  `json:"leg_count"`
	GrossValue string `json:"gross_value"`
}

// Trades returns the trade-activity rollup over [from, to). Used by
// the AI context builder; produces aggregates only — no raw rows, no
// tickers, no per-trade quantities.
func (s *DashboardService) Trades(ctx context.Context, userID int64, from, to time.Time) (*TradeSummary, error) {
	if from.IsZero() {
		from = s.now().AddDate(0, -3, 0)
	}
	if to.IsZero() {
		to = s.now().AddDate(0, 0, 1)
	}
	rows, err := s.repo.TradeSummaryByKind(ctx, userID, from, to)
	if err != nil {
		return nil, err
	}
	out := &TradeSummary{From: from, To: to}
	for _, r := range rows {
		out.TotalLegs += r.LegCount
		out.ByKind = append(out.ByKind, TradeKindSnapshot{
			Kind:       r.Kind,
			LegCount:   r.LegCount,
			GrossValue: r.GrossValue.String(),
		})
	}
	return out, nil
}

// CategoryTrendMonth is one month of a category's spend series. Amount is
// a positive decimal string (outflow sign flipped), zero-filled for months
// with no spend in that category.
type CategoryTrendMonth struct {
	Month  string `json:"month"` // YYYY-MM-DD (first of month)
	Amount string `json:"amount"`
}

// CategoryTrendItem is one category's month-over-month spend series plus
// the this-month vs. trailing-average comparison (#367). ThisMonth is the
// most recent month in Months; TrailingAverage is the mean of the earlier
// months in the window that fall on or after the book's first flow row
// (#692) — 0, with TrailingMonths 0, when there is no such month.
type CategoryTrendItem struct {
	Complete        bool                 `json:"complete"`
	CategoryID      *int64               `json:"category_id"`
	Name            string               `json:"name"`
	Months          []CategoryTrendMonth `json:"months"`
	ThisMonth       string               `json:"this_month"`
	TrailingAverage string               `json:"trailing_average"`
	// TrailingMonths is how many months TrailingAverage averages (#692):
	// the window's earlier months on or after the book's first flow row.
	// 0 means there is no earlier month to compare with.
	TrailingMonths int `json:"trailing_months"`
	// PartialMonth is true when ThisMonth is the month still in progress
	// (#695): ThisMonth is month-to-date, so it is compared with
	// ExpectedByNow, the trailing average pro-rated to ElapsedDays of
	// DaysInMonth, not with the full-month average. For a completed month
	// ExpectedByNow equals TrailingAverage.
	PartialMonth  bool   `json:"partial_month"`
	ExpectedByNow string `json:"expected_by_now"`
	ElapsedDays   int    `json:"elapsed_days,omitempty"`
	DaysInMonth   int    `json:"days_in_month,omitempty"`
}

// CategoryTrend returns the month-over-month spending trend per category
// for the trailing `months` calendar months (default 6). Categories with
// zero spend across the whole window are omitted; categories that appear
// are zero-filled for any month without activity so the series never has
// gaps. Ordered by this-month spend DESC.
func (s *DashboardService) CategoryTrend(ctx context.Context, userID int64, months int) ([]CategoryTrendItem, error) {
	return s.CategoryTrendThrough(ctx, userID, s.now(), months)
}

// CategoryTrendThrough is CategoryTrend with the window ending at the month
// containing `through` instead of the current one, so ThisMonth is that
// month and TrailingAverage the months before it — the month-end review
// steps back to an earlier month (#611).
func (s *DashboardService) CategoryTrendThrough(ctx context.Context, userID int64, through time.Time, months int) ([]CategoryTrendItem, error) {
	if months <= 0 {
		months = 6
	}
	rows, err := s.repo.CategoryTrend(ctx, userID, through, months)
	if err != nil {
		return nil, err
	}

	// The trailing average spans only months on or after the book's first
	// flow row (#692): a month before the user had any data is unknown,
	// not zero spending, and counting it would inflate every delta.
	earliest, err := s.repo.EarliestFlowDate(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("earliest flow date: %w", err)
	}
	return BuildCategoryTrend(rows, earliest, through, s.now(), months), nil
}

// BuildCategoryTrend compares the selected month's priced spending with the
// same category's earlier months. Both personal and household Insights use it.
func BuildCategoryTrend(rows []repository.CategoryMonthAmount, earliest *time.Time, through, today time.Time, months int) []CategoryTrendItem {
	now := through.UTC()
	end := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, 0)
	start := end.AddDate(0, -months, 0)
	firstMonth := end // no flow rows: no earlier month counts
	if earliest != nil {
		firstMonth = time.Date(earliest.Year(), earliest.Month(), 1, 0, 0, 0, 0, time.UTC)
	}

	// catKey groups by category value, not pointer identity — each SQL row
	// scan allocates a fresh *int64 even for the same category id, so using
	// r.CategoryID directly as (part of) a map key would split one category
	// into as many buckets as it has rows across the window.
	type catKey struct {
		hasID bool
		id    int64
		name  string
	}
	byCat := map[catKey]map[time.Time]decimal.Decimal{}
	missingRate := map[catKey]bool{}
	var order []catKey
	for _, r := range rows {
		k := catKey{name: r.Name}
		if r.CategoryID != nil {
			k.hasID = true
			k.id = *r.CategoryID
		}
		if _, ok := byCat[k]; !ok {
			byCat[k] = map[time.Time]decimal.Decimal{}
			order = append(order, k)
		}
		byCat[k][r.Month.UTC()] = r.Amount
		if !r.Complete {
			missingRate[k] = true
		}
	}

	// The month in progress is month-to-date; its comparison is pro-rated
	// to the days elapsed so early in a month nothing reads as a drop (#695).
	partial, elapsed, daysInMonth := MonthProgress(through, today)
	items := make([]CategoryTrendItem, 0, len(order))
	for _, k := range order {
		monthAmts := byCat[k]
		monthsOut := make([]CategoryTrendMonth, 0, months)
		trailingSum := decimal.Zero
		trailingCount := 0
		thisMonth := decimal.Zero
		for i := 0; i < months; i++ {
			m := start.AddDate(0, i, 0)
			amt, ok := monthAmts[m]
			if !ok {
				amt = decimal.Zero
			}
			monthsOut = append(monthsOut, CategoryTrendMonth{Month: m.Format("2006-01-02"), Amount: amt.String()})
			if i == months-1 {
				thisMonth = amt
			} else if !m.Before(firstMonth) {
				trailingSum = trailingSum.Add(amt)
				trailingCount++
			}
		}
		trailingAvg := decimal.Zero
		if trailingCount > 0 {
			trailingAvg = trailingSum.Div(decimal.NewFromInt(int64(trailingCount)))
		}
		var categoryID *int64
		if k.hasID {
			id := k.id
			categoryID = &id
		}
		items = append(items, CategoryTrendItem{
			Complete:        !missingRate[k],
			CategoryID:      categoryID,
			Name:            k.name,
			Months:          monthsOut,
			ThisMonth:       thisMonth.String(),
			TrailingAverage: trailingAvg.String(),
			TrailingMonths:  trailingCount,
			PartialMonth:    partial,
			ExpectedByNow:   ProrateToDate(trailingAvg, elapsed, daysInMonth).String(),
			ElapsedDays:     elapsed,
			DaysInMonth:     daysInMonth,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, _ := decimal.NewFromString(items[i].ThisMonth)
		b, _ := decimal.NewFromString(items[j].ThisMonth)
		return a.GreaterThan(b)
	})
	return items
}

// MerchantSpendItem is one row of the top-merchants view (#367). Amount is
// a positive decimal string (outflow sign flipped).
type MerchantSpendItem struct {
	Complete bool   `json:"complete"`
	Merchant string `json:"merchant"`
	Amount   string `json:"amount"`
	Count    int64  `json:"count"`
}

// TopMerchants returns the top-spending merchants for [from, to), capped
// at `limit` (default 10). Defaults to the current calendar month if
// either bound is zero, same convention as SpendByCategory.
func (s *DashboardService) TopMerchants(ctx context.Context, userID int64, from, to time.Time, limit int) ([]MerchantSpendItem, error) {
	if from.IsZero() || to.IsZero() {
		f, t, _ := resolvePeriod(PeriodCurrentMonth, s.now())
		from, to = f, t
	}
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.repo.TopMerchants(ctx, userID, from, to, limit)
	if err != nil {
		return nil, err
	}
	out := make([]MerchantSpendItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, MerchantSpendItem{Complete: r.Complete, Merchant: r.Merchant, Amount: r.Amount.String(), Count: r.Count})
	}
	return out, nil
}

// Recurring-detection tuning (#368, #653). Windows are non-overlapping
// day-gap ranges so a gap maps to exactly one cadence. Detection looks only
// at a merchant's current run — the newest consecutive charges whose gaps
// ALL fall in one window and whose amounts ALL sit within tolerance of the
// run's average — so older history (a price change, a skipped month)
// neither disqualifies nor distorts today's subscription.
const (
	recurringMinOccurrences     = 3
	recurringAmountTolerancePct = 0.15 // ±15% of the run's average |amount|
	// A charge is lapsed once the book's newest transaction is more than
	// this many cadences past its last charge (#653): one expected charge
	// missed by at least half a cycle.
	recurringLapsedCycles = 1.5
)

// RecurringItem.Status values (#653).
const (
	RecurringStatusActive = "active"
	RecurringStatusLapsed = "lapsed"
)

// perYear is the cadence's nominal charges per year, so the monthly cost
// is exact decimal arithmetic (amount × perYear / 12): a monthly 15.49
// costs 15.49/mo, not a day-count approximation of it (#653).
type recurringCadenceWindow struct {
	name    string
	minDays float64
	maxDays float64
	perYear int64
}

var recurringCadenceWindows = []recurringCadenceWindow{
	{name: "weekly", minDays: 6, maxDays: 8, perYear: 52},
	{name: "monthly", minDays: 27, maxDays: 33, perYear: 12},
	{name: "annual", minDays: 350, maxDays: 380, perYear: 1},
}

// RecurringItem is one detected recurring charge (#368): same normalized
// merchant, a regular cadence, and a consistent amount across at least
// recurringMinOccurrences consecutive occurrences. A read-only lens over
// real flow rows — never a stored entity, never invented data (M10
// invariant). LastAmount and MonthlyEquivalent are positive decimal strings
// (outflow sign flipped) describing the current run. Status is "lapsed"
// when the charge stopped arriving (#653); a lapsed charge is not part of
// what the user pays each month.
type RecurringItem struct {
	Merchant          string `json:"merchant"`
	Cadence           string `json:"cadence"` // "weekly" | "monthly" | "annual"
	Occurrences       int    `json:"occurrences"`
	LastAmount        string `json:"last_amount"`
	LastDate          string `json:"last_date"`          // YYYY-MM-DD
	NextExpectedDate  string `json:"next_expected_date"` // YYYY-MM-DD
	MonthlyEquivalent string `json:"monthly_equivalent"`
	Status            string `json:"status"` // "active" | "lapsed"
}

// Recurring returns the deterministic recurring-charge detection (#368):
// active charges first by monthly-equivalent cost DESC, then lapsed ones by
// most recent charge. Personal scope only — household needs its own
// aggregator design (out of scope for #368, see issue notes).
func (s *DashboardService) Recurring(ctx context.Context, userID int64) ([]RecurringItem, error) {
	rows, err := s.repo.RecurringCandidates(ctx, userID)
	if err != nil {
		return nil, err
	}
	horizon, err := s.repo.LatestTransactionDate(ctx, userID)
	if err != nil {
		return nil, err
	}

	byMerchant := map[string][]repository.RecurringTxnRow{}
	var order []string
	for _, row := range rows {
		key := strings.ToUpper(strings.TrimSpace(row.Merchant))
		if _, ok := byMerchant[key]; !ok {
			order = append(order, key)
		}
		byMerchant[key] = append(byMerchant[key], row)
	}

	items := make([]RecurringItem, 0)
	for _, key := range order {
		item, ok := detectRecurringGroup(byMerchant[key], horizon)
		if !ok {
			continue
		}
		items = append(items, item)
	}

	sort.SliceStable(items, func(i, j int) bool {
		ai, aj := items[i].Status == RecurringStatusActive, items[j].Status == RecurringStatusActive
		if ai != aj {
			return ai
		}
		if !ai {
			return items[i].LastDate > items[j].LastDate
		}
		a, _ := decimal.NewFromString(items[i].MonthlyEquivalent)
		b, _ := decimal.NewFromString(items[j].MonthlyEquivalent)
		return a.GreaterThan(b)
	})
	return items, nil
}

// detectRecurringGroup runs the deterministic cadence + amount-tolerance
// check over one merchant's chronological occurrences (the repo query
// orders each merchant's rows by date ascending). The newest gap picks the
// cadence; the run then extends backwards while each earlier gap fits that
// window and every amount in the run stays within tolerance of the run's
// average. Returns ok=false when the current run is shorter than
// recurringMinOccurrences. horizon is the book's newest transaction date
// (nil only for an empty book) and decides active vs. lapsed.
func detectRecurringGroup(group []repository.RecurringTxnRow, horizon *time.Time) (RecurringItem, bool) {
	n := len(group)
	if n < recurringMinOccurrences {
		return RecurringItem{}, false
	}
	gapDays := func(i int) float64 { return group[i+1].Date.Sub(group[i].Date).Hours() / 24 }

	window, ok := matchCadenceWindow(gapDays(n - 2))
	if !ok {
		return RecurringItem{}, false
	}

	start := n - 1
	sumAbs := group[n-1].Amount.Abs()
	for i := n - 2; i >= 0; i-- {
		if g := gapDays(i); g < window.minDays || g > window.maxDays {
			break
		}
		candSum := sumAbs.Add(group[i].Amount.Abs())
		if !withinTolerance(group[i:], candSum.Div(decimal.NewFromInt(int64(n-i)))) {
			break
		}
		start, sumAbs = i, candSum
	}
	run := group[start:]
	if len(run) < recurringMinOccurrences {
		return RecurringItem{}, false
	}
	avgAbs := sumAbs.Div(decimal.NewFromInt(int64(len(run))))
	if avgAbs.IsZero() {
		return RecurringItem{}, false
	}

	last := run[len(run)-1]
	avgGap := last.Date.Sub(run[0].Date).Hours() / 24 / float64(len(run)-1)
	nextExpected := last.Date.AddDate(0, 0, int(math.Round(avgGap)))

	status := RecurringStatusActive
	if horizon != nil && horizon.Sub(last.Date).Hours()/24 > recurringLapsedCycles*avgGap {
		status = RecurringStatusLapsed
	}

	return RecurringItem{
		Merchant:          last.Merchant,
		Cadence:           window.name,
		Occurrences:       len(run),
		LastAmount:        last.Amount.Abs().String(),
		LastDate:          last.Date.Format("2006-01-02"),
		NextExpectedDate:  nextExpected.Format("2006-01-02"),
		MonthlyEquivalent: avgAbs.Mul(decimal.NewFromInt(window.perYear)).Div(decimal.NewFromInt(12)).String(),
		Status:            status,
	}, true
}

// withinTolerance reports whether every |amount| in rows sits within
// recurringAmountTolerancePct of avgAbs.
func withinTolerance(rows []repository.RecurringTxnRow, avgAbs decimal.Decimal) bool {
	tolerance := avgAbs.Mul(decimal.NewFromFloat(recurringAmountTolerancePct))
	for _, row := range rows {
		if row.Amount.Abs().Sub(avgAbs).Abs().GreaterThan(tolerance) {
			return false
		}
	}
	return true
}

func matchCadenceWindow(avgGap float64) (recurringCadenceWindow, bool) {
	for _, w := range recurringCadenceWindows {
		if avgGap >= w.minDays && avgGap <= w.maxDays {
			return w, true
		}
	}
	return recurringCadenceWindow{}, false
}

// resolvePeriod returns the [from, to) window for the named period.
// All boundaries are computed in the local time zone of `now` — the dashboard
// is a user-facing view, not an audit log, so DST handling tracks the user's
// expectation that "this month" ends at local midnight.
func resolvePeriod(key string, now time.Time) (time.Time, time.Time, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		key = PeriodCurrentMonth
	}
	switch key {
	case PeriodCurrentMonth:
		from := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		to := from.AddDate(0, 1, 0)
		return from, to, nil
	case PeriodLast30D:
		// Window the *day* — start at midnight 30 days ago, end at midnight tomorrow.
		// This keeps "last 30 days" stable regardless of when in the day the user loads.
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		from := today.AddDate(0, 0, -30)
		to := today.AddDate(0, 0, 1)
		return from, to, nil
	case PeriodYTD:
		from := time.Date(now.Year(), time.January, 1, 0, 0, 0, 0, now.Location())
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		to := today.AddDate(0, 0, 1)
		return from, to, nil
	default:
		return time.Time{}, time.Time{}, ErrInvalidPeriod
	}
}
