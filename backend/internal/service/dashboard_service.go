package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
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
	NetWorthPricesFrom *time.Time `json:"net_worth_prices_from,omitempty"`
	Income             string     `json:"income"`
	Spending           string     `json:"spending"`
	// OtherOutflows is cash that left without being spending: money into
	// fixed assets and debt repaid. Net subtracts it (#1243).
	OtherOutflows []OtherOutflow `json:"other_outflows,omitempty"`
	Net           string         `json:"net"`
	// HistoryFrom is the day of the first entry in the ledger, and FlowsFrom that
	// of the first income or spending. Both cover every account whose numbers
	// count in the book (Balances); a date carries no merchant or line detail.
	HistoryFrom      *string                         `json:"history_from"`
	FlowsFrom        *string                         `json:"flows_from"`
	AccountCount     int64                           `json:"account_count"`
	TransactionCount int64                           `json:"transaction_count"`
	ByCategory       []DashboardCategorySpendingItem `json:"by_category"`
	// PrincipalPaid is the net of loan payment rows in the period: the
	// principal paid, beside spending rather than inside it (#1247).
	PrincipalPaid         *string `json:"principal_paid,omitempty"`
	PrincipalPaidComplete *bool   `json:"principal_paid_complete,omitempty"`
	// AfterTax is the after-tax net worth estimate for a personal book now
	// (#1261). It is absent for a household book.
	AfterTax *AfterTaxSummary `json:"after_tax,omitempty"`
}

// PrincipalPaidSummary is the principal paid of a date range as the
// dashboard API returns it. PrincipalPaid is nil when the range has none.
type PrincipalPaidSummary struct {
	PrincipalPaid *string `json:"principal_paid,omitempty"`
	Complete      bool    `json:"complete"`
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

// CashFlowStep is the money in and out of the days [From, To), both
// YYYY-MM-DD. OtherOutflows is cash paid out that is not spending; Net
// subtracts it too.
type CashFlowStep struct {
	Complete      bool           `json:"complete"`
	From          string         `json:"from"`
	To            string         `json:"to"`
	Inflow        string         `json:"inflow"`
	Outflow       string         `json:"outflow"`
	OtherOutflows []OtherOutflow `json:"other_outflows"`
	Net           string         `json:"net"`
}

// NetWorthPoint is the valuation at the end of a day. Only the latest one also
// reflects a pending first snapshot. ByKind splits the same value by asset
// kind; its values sum to Total.
type NetWorthPoint struct {
	Date     string      `json:"date"`
	Total    string      `json:"total"`
	Complete bool        `json:"complete"`
	ByKind   []KindValue `json:"by_kind"`
	// Joined is what the ledger starts to know about after the point before.
	// A change over days that include it counts balances that were there
	// already as newly counted ones, so reports flag partial history.
	Joined []JoinedValue `json:"joined,omitempty"`
}

// JoinedValue is what an account already held of one asset kind on the day its
// history starts, at the prices of the day before, or at its first price.
type JoinedValue struct {
	AccountID int64  `json:"account_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Date      string `json:"date,omitempty"`
	Kind      string `json:"kind,omitempty"`
	// Value is left out for a holding that never had a price. Its opening is
	// unknown then, but complete totals on both sides can still be compared.
	Value string `json:"value,omitempty"`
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

// Summarize reports one period. onlyCash keeps investment-account and
// non-cash rows out of the transaction count for limited keys without
// Investments.
func (s *DashboardService) Summarize(ctx context.Context, book repository.Book, period string, onlyCash ...bool) (*DashboardSummary, error) {
	ctx = repository.WithLedgerDays(ctx)
	from, to, err := resolvePeriod(period, s.now())
	if err != nil {
		return nil, err
	}
	agg, err := s.repo.Summarize(ctx, book, from, to, onlyCash...)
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
	at := s.now()
	req, err := s.prepareHoldingRequest(ctx, book, holdings, currency, at)
	if err != nil {
		return nil, err
	}
	worth, err := s.valueWith(ctx, req.val, holdings, at, currency)
	if err != nil {
		return nil, err
	}

	history, err := s.repo.EarliestEntryDate(ctx, book)
	if err != nil {
		return nil, err
	}
	flows, err := s.repo.EarliestFlowDate(ctx, book)
	if err != nil {
		return nil, err
	}

	items := make([]DashboardCategorySpendingItem, 0, len(agg.ByCategory))
	for _, row := range agg.ByCategory {
		if row.Amount.IsZero() && row.Complete {
			continue
		}
		items = append(items, DashboardCategorySpendingItem{
			Complete:   row.Complete,
			CategoryID: row.CategoryID,
			Name:       row.Name,
			Amount:     row.Amount.String(),
		})
	}
	principal, err := s.repo.PrincipalPaid(ctx, book, from, to, repository.LoanFilter{})
	if err != nil {
		return nil, err
	}
	other, err := s.otherOutflows(ctx, book, from, to, nil)
	if err != nil {
		return nil, err
	}
	var principalPaid *string
	var principalComplete *bool
	if principal.Present {
		v, c := principal.Amount.String(), principal.Complete
		principalPaid, principalComplete = &v, &c
	}

	summary := &DashboardSummary{
		FlowComplete:          agg.FlowComplete,
		Period:                PeriodWindow{Key: period, From: from, To: to},
		NetWorth:              worth.total.String(),
		NetWorthComplete:      worth.complete && !pending,
		NetWorthUnpriced:      worth.unpriced,
		NetWorthCurrency:      currency.Symbol,
		NetWorthPricesFrom:    worth.oldestPrice,
		Income:                agg.Income.String(),
		Spending:              agg.Spending.String(),
		OtherOutflows:         other.list(),
		Net:                   agg.Income.Sub(agg.Spending).Sub(other.total).String(),
		HistoryFrom:           dateOrNil(history),
		FlowsFrom:             dateOrNil(flows),
		AccountCount:          agg.AccountCount,
		TransactionCount:      agg.TransactionCount,
		ByCategory:            items,
		PrincipalPaid:         principalPaid,
		PrincipalPaidComplete: principalComplete,
	}
	if !book.Shared {
		summary.AfterTax, err = s.afterTax(ctx, book, worth.total, holdings, currency, at, req)
		if err != nil {
			return nil, err
		}
	}
	return summary, nil
}

func dateOrNil(at *time.Time) *string {
	if at == nil {
		return nil
	}
	return new(at.Format(time.DateOnly))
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
func (s *DashboardService) value(ctx context.Context, holdings []repository.Holding, at time.Time, currency model.Asset) (worth, error) {
	assetIDs := map[int64]bool{}
	for _, h := range holdings {
		assetIDs[h.AssetID] = true
	}
	val, _, err := preloadValuation(ctx, s.repo.DB(), s.val, assetIDs, map[int64]bool{currency.ID: true}, at.UTC(), at.UTC())
	if err != nil {
		return worth{}, err
	}
	return s.valueWith(ctx, val, holdings, at, currency)
}

func (s *DashboardService) valueWith(ctx context.Context, val *valuation.Service, holdings []repository.Holding, at time.Time, currency model.Asset) (worth, error) {
	out := worth{complete: true, byKind: []KindValue{}, unpriced: []UnpricedAsset{}}
	kinds := map[string]decimal.Decimal{}
	partial := map[string]bool{}
	named := map[int64]bool{}
	for _, h := range holdings {
		kind := allocationKind(h.Kind, h.Symbol, h.AccountType, h.FixedAsset)
		v, err := val.Value(ctx, model.Position{AssetID: h.AssetID, Quantity: h.CountedQuantityValue()}, at.UTC(), currency.ID)
		if err != nil && !errors.Is(err, valuation.ErrNoPrice) {
			return worth{}, fmt.Errorf("value asset %d: %w", h.AssetID, err)
		}
		if err != nil || h.BalanceUnconfirmed || h.VestingPartial() {
			out.complete, partial[kind] = false, true
		}
		if err != nil && !h.BalanceUnconfirmed {
			missing := missingPrice(h, err)
			if !named[missing.AssetID] {
				named[missing.AssetID] = true
				missing.Quote = currency.Symbol
				out.unpriced = append(out.unpriced, missing)
			}
		}
		kinds[kind] = kinds[kind].Add(v.Value)
		out.total = out.total.Add(v.Value)
		out.oldestPrice = valuation.Older(out.oldestPrice, v.AsOf)
	}
	keys := slices.Sorted(maps.Keys(kinds))
	if slices.Contains(keys, model.AllocationKindDebt) {
		keys = slices.DeleteFunc(keys, func(k string) bool { return k == model.AllocationKindDebt })
		keys = append(keys, model.AllocationKindDebt)
	}
	for _, kind := range keys {
		out.byKind = append(out.byKind, KindValue{Kind: kind, Value: kinds[kind].String(), Complete: !partial[kind]})
	}
	slices.SortStableFunc(out.unpriced, func(a, b UnpricedAsset) int { return strings.Compare(a.Symbol, b.Symbol) })
	return out, nil
}

// allocationKind is the one place a holding gets its asset class (#1243, #1357).
// Fixed asset accounts and loans linked to one stay in Fixed assets. Every
// other liability account is Debt, even when its balance is positive from an
// overpayment. Everything else follows its asset kind, where stablecoins count
// as cash.
func allocationKind(kind, symbol, accountType string, fixedAsset bool) string {
	if fixedAsset {
		return model.AllocationKindFixedAssets
	}
	if model.IsLiabilityAccountType(accountType) {
		return model.AllocationKindDebt
	}
	return model.AllocationKind(kind, symbol)
}

// missingPrice names what keeps a total from being complete. When only
// the exchange rate of the account's own currency is missing, that currency is
// named: the holding itself has a price.
func missingPrice(h repository.Holding, err error) UnpricedAsset {
	rate, missingRate := errors.AsType[*valuation.MissingExchangeRate](err)
	if h.AccountCurrency != "" && (h.AssetID == h.AccountCurrencyID || (missingRate && rate.From == h.AccountCurrencyID)) {
		return UnpricedAsset{AssetID: h.AccountCurrencyID, Symbol: h.AccountCurrency, Kind: model.AssetKindFiat}
	}
	return UnpricedAsset{AssetID: h.AssetID, Symbol: h.Symbol, Kind: h.Kind}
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

// PrincipalPaid returns the principal paid by loan payment rows in [from,
// to). Defaults to the current month when either bound is zero. It is the
// same figure Reports and Insights show.
func (s *DashboardService) PrincipalPaid(ctx context.Context, book repository.Book, from, to time.Time) (*PrincipalPaidSummary, error) {
	if from.IsZero() || to.IsZero() {
		f, t, _ := resolvePeriod(PeriodCurrentMonth, s.now())
		from, to = f, t
	}
	res, err := s.repo.PrincipalPaid(ctx, book, utcDay(from), utcDay(to), repository.LoanFilter{})
	if err != nil {
		return nil, err
	}
	out := &PrincipalPaidSummary{Complete: res.Complete}
	if res.Present {
		amount := res.Amount.String()
		out.PrincipalPaid = &amount
	}
	return out, nil
}

// CashFlow returns in, out and net for each step of the span. A step without
// any is zero.
func (s *DashboardService) CashFlow(ctx context.Context, book repository.Book, span Span) ([]CashFlowStep, error) {
	steps, err := span.steps()
	if err != nil {
		return nil, err
	}
	days, err := s.repo.CashFlowByDay(ctx, book, steps[0].from, steps[len(steps)-1].to)
	if err != nil {
		return nil, err
	}
	loans, err := s.repo.OutflowDays(ctx, book, steps[0].from, steps[len(steps)-1].to, repository.OutflowFilter{})
	if err != nil {
		return nil, err
	}
	out := make([]CashFlowStep, 0, len(steps))
	for _, step := range steps {
		var other outflowAcc
		for len(loans) > 0 && loans[0].Day.Before(step.to) {
			other.add(loans[0])
			loans = loans[1:]
		}
		complete, inflow, outflow := true, decimal.Zero, decimal.Zero
		for len(days) > 0 && days[0].Day.Before(step.to) {
			complete = complete && days[0].Complete
			inflow, outflow = inflow.Add(days[0].Inflow), outflow.Add(days[0].Outflow)
			days = days[1:]
		}
		out = append(out, CashFlowStep{
			Complete:      complete && !other.partial,
			OtherOutflows: other.list(),
			From:          step.from.Format(time.DateOnly),
			To:            step.to.Format(time.DateOnly),
			Inflow:        inflow.String(),
			Outflow:       outflow.String(),
			Net:           inflow.Sub(outflow).Sub(other.total).String(),
		})
	}
	return out, nil
}

// NetWorth returns what the span started from, at the end of the day before it,
// and net worth at the end of each step, or today for the step in progress.
// Each point values what the ledger held on that day at that day's prices
// (#282), so today's agrees with the headline.
func (s *DashboardService) NetWorth(ctx context.Context, book repository.Book, span Span) ([]NetWorthPoint, error) {
	ctx = repository.WithLedgerDays(ctx)
	now := s.now()
	tomorrow := utcDay(now).AddDate(0, 0, 1)
	steps, err := span.steps()
	if err != nil {
		return nil, err
	}
	instants := []time.Time{steps[0].from.Add(-time.Nanosecond)}
	for _, step := range steps {
		if !step.from.Before(tomorrow) {
			break // Nothing is known about days to come.
		}
		if step.to.After(tomorrow) {
			step.to = tomorrow
		}
		instants = append(instants, step.to.Add(-time.Nanosecond))
	}
	currency, err := s.repo.Currency(ctx, book)
	if err != nil {
		return nil, err
	}
	pending, err := s.repo.HasPendingHoldings(ctx, book.Balances)
	if err != nil {
		return nil, err
	}
	holdings, err := s.repo.HoldingsOn(ctx, book.Balances, instants)
	if err != nil {
		return nil, err
	}
	openings, err := s.repo.Openings(ctx, book.Balances, instants[len(instants)-1])
	if err != nil {
		return nil, err
	}
	assetIDs := map[int64]bool{}
	for _, day := range holdings {
		for _, h := range day {
			assetIDs[h.AssetID] = true
		}
	}
	for _, o := range openings {
		assetIDs[o.AssetID] = true
	}
	assets, err := s.repo.Assets(ctx, sortedAssetIDs(assetIDs))
	if err != nil {
		return nil, err
	}
	priceRows, err := repository.PricesForRange(ctx, s.repo.DB(), valuationPairs(assetIDs, assets, currency.ID), instants[0], instants[len(instants)-1])
	if err != nil {
		return nil, fmt.Errorf("net worth: prices: %w", err)
	}
	trend := *s
	trend.val = s.val.WithPreloaded(priceRows, sortedAssets(assets))
	joins, err := trend.joins(ctx, openings, steps[0].from, instants[len(instants)-1], currency)
	if err != nil {
		return nil, err
	}
	out := make([]NetWorthPoint, 0, len(instants))
	for i, at := range instants {
		// Before the first holding the history is unknown, not zero (#618).
		// A later empty day is a known zero.
		if len(holdings[i]) == 0 && len(out) == 0 {
			continue
		}
		worth, err := trend.value(ctx, holdings[i], at, currency)
		if err != nil {
			return nil, err
		}
		since := joins
		joins = joins[countThrough(joins, at):]
		var joined []JoinedValue
		if len(out) > 0 { // The first point is what the rest is compared with.
			joined = joinedValues(since[:len(since)-len(joins)])
		}
		out = append(out, NetWorthPoint{
			Date:     at.Format(time.DateOnly),
			Total:    worth.total.String(),
			Complete: worth.complete && (!pending || at.Before(now)),
			ByKind:   worth.byKind,
			Joined:   joined,
		})
	}
	return out, nil
}

// join is an opening from the day it counts in the totals.
type join struct {
	repository.Opening
	day   time.Time
	value decimal.NullDecimal // of the opening, null without any price
}

// joins values openings at the close of the day before their history starts,
// or else at their first price through `last`, and sorts them by that day.
func (s *DashboardService) joins(ctx context.Context, openings []repository.Opening, start, last time.Time, currency model.Asset) ([]join, error) {
	out := make([]join, 0, len(openings))
	type quote struct {
		account, asset int64
		at             time.Time
	}
	late := map[quote]int{}
	days := map[int64][]time.Time{}
	for _, o := range openings {
		j := join{Opening: o, day: o.Day}
		position := model.Position{AssetID: o.AssetID, Quantity: decimal.NewFromInt(1)}
		// A position can predate the report and still have its first price
		// within it. Prices before the baseline need no further lookup.
		from := o.Day
		if from.Before(start) {
			from = start
		}
		for closes := from; !closes.After(last.Add(time.Nanosecond)); closes = closes.AddDate(0, 0, 1) {
			v, err := s.val.Value(ctx, position, closes.Add(-time.Nanosecond), currency.ID)
			if errors.Is(err, valuation.ErrNoPrice) {
				continue
			}
			if err != nil {
				return nil, err
			}
			j.value = decimal.NewNullDecimal(v.Value.Mul(o.Quantity))
			if closes.After(from) {
				// The asset had no price at the start. Only the units
				// still held at its first priced close enter the total.
				at := closes.Add(-time.Nanosecond)
				k := quote{o.AccountID, o.AssetID, at}
				j.day = closes.AddDate(0, 0, -1)
				j.Quantity = decimal.Zero
				j.value = decimal.NewNullDecimal(v.Value)
				if _, seen := late[k]; !seen {
					late[k] = len(out)
					days[o.AccountID] = append(days[o.AccountID], at)
				}
			}
			break
		}
		out = append(out, j)
	}
	// Use the same holdings as the chart, even for a quote between two
	// plotted days. Several source symbols can map to one priced asset.
	for account, dates := range days {
		slices.SortFunc(dates, time.Time.Compare)
		dates = slices.Compact(dates)
		positions, err := s.repo.HoldingsOn(ctx, repository.Accounts(account), dates)
		if err != nil {
			return nil, err
		}
		for i, held := range positions {
			for _, h := range held {
				if n, ok := late[quote{account, h.AssetID, dates[i]}]; ok && !h.BalanceUnconfirmed {
					out[n].Quantity = h.CountedQuantityValue()
					out[n].value.Decimal = out[n].value.Decimal.Mul(out[n].Quantity)
				}
			}
		}
	}
	out = slices.DeleteFunc(out, func(j join) bool { return j.Quantity.IsZero() })
	slices.SortStableFunc(out, func(a, b join) int { return a.day.Compare(b.day) })
	return out, nil
}

// countThrough counts the joins, oldest first, up to an instant.
func countThrough(joins []join, at time.Time) int {
	after := slices.IndexFunc(joins, func(j join) bool { return j.day.After(at) })
	if after < 0 {
		return len(joins)
	}
	return after
}

// joinedValues adds up joins by account and asset kind.
func joinedValues(joins []join) []JoinedValue {
	var out []JoinedValue
	sums := map[JoinedValue]decimal.Decimal{}
	for _, j := range joins {
		kind := allocationKind(j.Kind, j.Symbol, j.AccountType, j.FixedAsset)
		row := JoinedValue{
			AccountID: j.AccountID, Name: j.AccountName, Date: j.Day.Format(time.DateOnly),
			Kind: kind,
		}
		if !j.value.Valid {
			if !slices.Contains(out, row) {
				out = append(out, row)
			}
			continue
		}
		row.Value = "sum"
		if _, ok := sums[row]; !ok {
			out = append(out, row)
		}
		sums[row] = sums[row].Add(j.value.Decimal)
	}
	for i := range out {
		if sum, ok := sums[out[i]]; ok {
			out[i].Value = sum.String()
		}
	}
	return out
}

// HistoryBounds are the first ledger day and the first day with income or
// spending, the same values the summary carries. Insights reads them before
// the slow summary so its cards can settle without waiting for net worth (#1294).
type HistoryBounds struct {
	HistoryFrom *string `json:"history_from"`
	FlowsFrom   *string `json:"flows_from"`
}

// HistoryBounds reports where the book's history and flows start.
func (s *DashboardService) HistoryBounds(ctx context.Context, book repository.Book) (HistoryBounds, error) {
	history, err := s.repo.EarliestEntryDate(ctx, book)
	if err != nil {
		return HistoryBounds{}, err
	}
	flows, err := s.repo.EarliestFlowDate(ctx, book)
	if err != nil {
		return HistoryBounds{}, err
	}
	return HistoryBounds{HistoryFrom: dateOrNil(history), FlowsFrom: dateOrNil(flows)}, nil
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
	worth, err := s.value(ctx, holdings, s.now(), currency)
	return worth.byKind, err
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
