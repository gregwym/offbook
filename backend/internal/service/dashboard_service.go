package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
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
var ErrInvalidPeriod = inputError("period must be current_month, last_30d or ytd")

// DashboardSummary mirrors the API response shape exactly. The handler can
// json-encode this directly. Missing holdings, unconfirmed quantities and
// missing prices make the headline partial.
type DashboardSummary struct {
	FlowComplete     bool         `json:"flow_complete"`
	Period           PeriodWindow `json:"period"`
	NetWorth         string       `json:"net_worth"`
	NetWorthComplete bool         `json:"net_worth_complete"`
	// NetWorthUnpriced suggests prices and exchange rates for confirmed quantities.
	// NetWorthCurrency is the currency the headline is in.
	NetWorthUnpriced []UnpricedAsset `json:"net_worth_unpriced"`
	NetWorthCurrency string          `json:"net_worth_currency"`
	// NetWorthPricesFrom is the date of the oldest price in the headline.
	NetWorthPricesFrom *time.Time                      `json:"net_worth_prices_from,omitempty"`
	Income             string                          `json:"income"`
	Spending           string                          `json:"spending"`
	AccountCount       int64                           `json:"account_count"`
	TransactionCount   int64                           `json:"transaction_count"`
	ByCategory         []DashboardCategorySpendingItem `json:"by_category"`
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
// reflects a pending first snapshot. ByKind splits the same value by asset
// kind; its values sum to Total.
type NetWorthPoint struct {
	Date     string      `json:"date"`
	Total    string      `json:"total"`
	Complete bool        `json:"complete"`
	ByKind   []KindValue `json:"by_kind"`
}

// KindValue is what a book holds of one asset kind. Complete is false when a
// quantity is unconfirmed or has no price, so Value is a partial sum (#282).
type KindValue struct {
	Kind     string `json:"kind"`
	Value    string `json:"value"`
	Complete bool   `json:"complete"`
}

// DashboardService builds the reports of a Book, personal or household.
type DashboardService struct {
	repo *repository.DashboardRepository
	val  *valuation.Service
	now  func() time.Time // injected so tests can fix the clock
}

func NewDashboardService(repo *repository.DashboardRepository, val *valuation.Service) *DashboardService {
	return &DashboardService{repo: repo, val: val, now: time.Now}
}

// SetClock overrides the time source. Tests use this; production callers
// should not.
func (s *DashboardService) SetClock(fn func() time.Time) {
	s.now = fn
}

func (s *DashboardService) Summarize(ctx context.Context, book repository.Book, period string) (*DashboardSummary, error) {
	from, to, err := resolvePeriod(period, s.now())
	if err != nil {
		return nil, err
	}
	agg, err := s.repo.Summarize(ctx, book, from, to)
	if err != nil {
		return nil, err
	}
	currency, err := s.repo.Currency(ctx, book)
	if err != nil {
		return nil, err
	}
	pending, err := s.repo.HasPendingHoldings(ctx, book.Balances)
	if err != nil {
		return nil, err
	}
	holdings, err := s.repo.Holdings(ctx, book.Balances)
	if err != nil {
		return nil, err
	}
	worth, err := s.value(ctx, book, holdings, s.now(), currency)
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
		FlowComplete:       agg.FlowComplete,
		Period:             PeriodWindow{Key: period, From: from, To: to},
		NetWorth:           worth.total.String(),
		NetWorthComplete:   worth.complete && !pending,
		NetWorthUnpriced:   worth.unpriced,
		NetWorthCurrency:   currency.Symbol,
		NetWorthPricesFrom: worth.oldestPrice,
		Income:             agg.Income.String(),
		Spending:           agg.Spending.String(),
		AccountCount:       agg.AccountCount,
		TransactionCount:   agg.TransactionCount,
		ByCategory:         items,
	}, nil
}

// worth is a set of holdings valued in one currency.
type worth struct {
	total       decimal.Decimal
	complete    bool
	oldestPrice *time.Time
	byKind      []KindValue
	unpriced    []UnpricedAsset
}

// value is the one place reports turn holdings into money (#282): the
// headline, its split by kind and every point of the trend. A holding without
// a price is left out of the total, and an unconfirmed quantity counts at its
// ledger value; both mark their kind, and so the total, incomplete.
func (s *DashboardService) value(ctx context.Context, book repository.Book, holdings []repository.Holding, at time.Time, currency model.Asset) (worth, error) {
	out := worth{complete: true, byKind: []KindValue{}, unpriced: []UnpricedAsset{}}
	kinds := map[string]decimal.Decimal{}
	partial := map[string]bool{}
	named := map[int64]bool{}
	for _, h := range holdings {
		kind := model.AllocationKind(h.Kind, h.Symbol)
		v, err := s.val.Value(ctx, model.Position{AssetID: h.AssetID, Quantity: h.Quantity}, at.UTC(), currency.ID)
		if err != nil && !errors.Is(err, valuation.ErrNoPrice) {
			return worth{}, fmt.Errorf("value asset %d: %w", h.AssetID, err)
		}
		if err != nil || h.BalanceUnconfirmed {
			out.complete, partial[kind] = false, true
		}
		if err != nil && !h.BalanceUnconfirmed {
			missing, visible := missingPrice(book, h, err)
			if visible && !named[missing.AssetID] {
				named[missing.AssetID] = true
				missing.Quote, missing.QuoteAssetID = currency.Symbol, currency.ID
				out.unpriced = append(out.unpriced, missing)
			}
		}
		kinds[kind] = kinds[kind].Add(v.Value)
		out.total = out.total.Add(v.Value)
		out.oldestPrice = valuation.Older(out.oldestPrice, v.AsOf)
	}
	for _, kind := range slices.Sorted(maps.Keys(kinds)) {
		out.byKind = append(out.byKind, KindValue{Kind: kind, Value: kinds[kind].String(), Complete: !partial[kind]})
	}
	slices.SortStableFunc(out.unpriced, func(a, b UnpricedAsset) int { return strings.Compare(a.Symbol, b.Symbol) })
	return out, nil
}

// missingPrice names what the user can enter to complete a total. When only
// the exchange rate of the account's own currency is missing, that currency is
// named: the holding itself has a price. A holding of an account that shares
// only its balance is not named at all.
func missingPrice(book repository.Book, h repository.Holding, err error) (UnpricedAsset, bool) {
	rate, missingRate := errors.AsType[*valuation.MissingExchangeRate](err)
	if h.AccountCurrency != "" && (h.AssetID == h.AccountCurrencyID || (missingRate && rate.From == h.AccountCurrencyID)) {
		return UnpricedAsset{AssetID: h.AccountCurrencyID, Symbol: h.AccountCurrency, Kind: model.AssetKindFiat}, true
	}
	return UnpricedAsset{AssetID: h.AssetID, Symbol: h.Symbol, Kind: h.Kind}, book.NamesHoldings(h.AccountID)
}

// SpendByCategory returns the pie-chart payload for [from, to). Defaults
// to the current month if either bound is zero.
func (s *DashboardService) SpendByCategory(ctx context.Context, book repository.Book, from, to time.Time) ([]SpendByCategoryItem, error) {
	if from.IsZero() || to.IsZero() {
		f, t, _ := resolvePeriod(PeriodCurrentMonth, s.now())
		from, to = f, t
	}
	rows, err := s.repo.SpendByCategory(ctx, book, from, to)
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

// CashFlow returns in, out and net for the `months` months (12 by default)
// ending with the one containing `through`. A zero `through` means now; the
// month-end review steps back to an earlier month (#609).
func (s *DashboardService) CashFlow(ctx context.Context, book repository.Book, through time.Time, months int) ([]CashFlowMonth, error) {
	if through.IsZero() {
		through = s.now()
	}
	if months <= 0 {
		months = 12
	}
	rows, err := s.repo.CashFlowByMonth(ctx, book, through, months)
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

// NetWorth returns the trailing `months` months of month-end net worth, 12 by
// default. Each point values what the ledger held on that day at that day's
// prices (#282), so the last one agrees with the headline.
func (s *DashboardService) NetWorth(ctx context.Context, book repository.Book, months int) ([]NetWorthPoint, error) {
	currency, err := s.repo.Currency(ctx, book)
	if err != nil {
		return nil, err
	}
	pending, err := s.repo.HasPendingHoldings(ctx, book.Balances)
	if err != nil {
		return nil, err
	}
	monthEnds := valuation.MonthEndGrid(s.now(), months)
	out := make([]NetWorthPoint, 0, len(monthEnds))
	for i, at := range monthEnds {
		holdings, err := s.repo.HoldingsAt(ctx, book.Balances, at)
		if err != nil {
			return nil, err
		}
		// Before the first holding the history is unknown, not zero (#618).
		// A later empty month is a known zero.
		if len(holdings) == 0 && len(out) == 0 {
			continue
		}
		worth, err := s.value(ctx, book, holdings, at, currency)
		if err != nil {
			return nil, err
		}
		out = append(out, NetWorthPoint{
			Date:     at.Format("2006-01-02"),
			Total:    worth.total.String(),
			Complete: worth.complete && (!pending || i < len(monthEnds)-1),
			ByKind:   worth.byKind,
		})
	}
	return out, nil
}

// Allocation returns today's holdings by asset kind (fiat, equity, fund,
// crypto, …), valued like the net-worth headline.
func (s *DashboardService) Allocation(ctx context.Context, book repository.Book) ([]KindValue, error) {
	currency, err := s.repo.Currency(ctx, book)
	if err != nil {
		return nil, err
	}
	holdings, err := s.repo.Holdings(ctx, book.Balances)
	if err != nil {
		return nil, err
	}
	worth, err := s.value(ctx, book, holdings, s.now(), currency)
	return worth.byKind, err
}

// AccountBalance is one account of a book, valued in its own currency.
type AccountBalance struct {
	AccountID        int64      `json:"account_id"`
	Name             string     `json:"name"`
	AccountType      string     `json:"account_type"`
	Currency         string     `json:"currency"`
	Balance          string     `json:"balance"`
	Complete         bool       `json:"complete"`
	PricesFrom       *time.Time `json:"prices_from,omitempty"`
	BalanceCheckedOn *string    `json:"balance_checked_on,omitempty"`
	OwnerUserID      int64      `json:"owner_user_id"`
	Visibility       string     `json:"visibility"`
}

// Accounts lists the book's accounts with what they are worth now.
func (s *DashboardService) Accounts(ctx context.Context, book repository.Book) ([]AccountBalance, error) {
	accounts, err := s.repo.Accounts(ctx, book.Balances)
	if err != nil {
		return nil, err
	}
	holdings, err := s.repo.Holdings(ctx, book.Balances)
	if err != nil {
		return nil, err
	}
	held := map[int64][]repository.Holding{}
	for _, h := range holdings {
		held[h.AccountID] = append(held[h.AccountID], h)
	}
	out := make([]AccountBalance, 0, len(accounts))
	for _, a := range accounts {
		worth, err := s.value(ctx, book, held[a.ID], s.now(), model.Asset{ID: a.CurrencyID, Symbol: a.Currency})
		if err != nil {
			return nil, err
		}
		visibility := model.VisibilityBalanceOnly
		if book.NamesHoldings(a.ID) {
			visibility = model.VisibilityBalanceAndTxns
		}
		out = append(out, AccountBalance{
			AccountID: a.ID, Name: a.Name, AccountType: a.AccountType, Currency: a.Currency,
			Balance: worth.total.String(), Complete: worth.complete && !a.HoldingsPending, PricesFrom: worth.oldestPrice,
			BalanceCheckedOn: a.BalanceCheckedOn, OwnerUserID: a.OwnerUserID, Visibility: visibility,
		})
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
func (s *DashboardService) Trades(ctx context.Context, book repository.Book, from, to time.Time) (*TradeSummary, error) {
	if from.IsZero() {
		from = s.now().AddDate(0, -3, 0)
	}
	if to.IsZero() {
		to = s.now().AddDate(0, 0, 1)
	}
	rows, err := s.repo.TradeSummaryByKind(ctx, book, from, to)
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

// CategoryTrend compares each category's spending in the month containing
// `through` with the `months`-1 months before it (6 months by default). A zero
// `through` means now; the month-end review steps back to an earlier month
// (#611). Categories that never had spending in the window are omitted; the
// others are zero-filled. Largest spending first.
func (s *DashboardService) CategoryTrend(ctx context.Context, book repository.Book, through time.Time, months int) ([]CategoryTrendItem, error) {
	if through.IsZero() {
		through = s.now()
	}
	if months <= 0 {
		months = 6
	}
	rows, err := s.repo.CategoryTrend(ctx, book, through, months)
	if err != nil {
		return nil, err
	}
	// The trailing average spans only months on or after the book's first
	// flow row (#692): a month before the user had any data is unknown,
	// not zero spending, and counting it would inflate every delta.
	earliest, err := s.repo.EarliestFlowDate(ctx, book)
	if err != nil {
		return nil, fmt.Errorf("earliest flow date: %w", err)
	}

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
	partial, elapsed, daysInMonth := MonthProgress(through, s.now())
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
	return items, nil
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
func (s *DashboardService) TopMerchants(ctx context.Context, book repository.Book, from, to time.Time, limit int) ([]MerchantSpendItem, error) {
	if from.IsZero() || to.IsZero() {
		f, t, _ := resolvePeriod(PeriodCurrentMonth, s.now())
		from, to = f, t
	}
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.repo.TopMerchants(ctx, book, from, to, limit)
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
// most recent charge.
func (s *DashboardService) Recurring(ctx context.Context, book repository.Book) ([]RecurringItem, error) {
	rows, err := s.repo.RecurringCandidates(ctx, book)
	if err != nil {
		return nil, err
	}
	horizon, err := s.repo.LatestTransactionDate(ctx, book)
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
