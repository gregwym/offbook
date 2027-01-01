package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// PortfolioQuery picks the days [From, To) and, if set, one account. A zero
// From means since the records start, and a zero To through today. Every may
// be empty for steps that read well.
type PortfolioQuery struct {
	Span
	AccountID int64
}

// Portfolio is what the investment and crypto accounts of a book did over some
// days. Start, net deposits and gain add up to the end.
type Portfolio struct {
	Currency string `json:"currency"`
	// From and To are the first and the last day, both included. From is later
	// than asked when no account has records before it.
	From     string `json:"from"`
	To       string `json:"to"`
	Interval string `json:"interval"`
	// Joined are the accounts that come in after From with what they already
	// held. That is a change in coverage and no gain.
	Joined []PortfolioJoined `json:"joined"`
	// Current is true when the report ends with what is held now.
	Current bool `json:"current"`
	// Accounts are all investment accounts to choose from. Those with a value at
	// the start are part of the report.
	Accounts []PortfolioAccount `json:"accounts"`
	// Points are the closes, the first of them the day before From. There are
	// none when no account has records by To.
	Points      []PortfolioPoint   `json:"points"`
	Start       decimal.Decimal    `json:"start"`
	End         decimal.Decimal    `json:"end"`
	NetDeposits PortfolioDeposits  `json:"net_deposits"`
	Gain        PortfolioGain      `json:"gain"`
	Return      *decimal.Decimal   `json:"return"`
	Holdings    []PortfolioHolding `json:"holdings"`
	Income      []PortfolioIncome  `json:"income"`
	// Complete is false when a quantity is unconfirmed or a holding of any day
	// has no price. Unpriced names the latter.
	Complete    bool                `json:"complete"`
	Unpriced    []PortfolioUnpriced `json:"unpriced"`
	OldestPrice *time.Time          `json:"oldest_price"`
	Activity    []PortfolioActivity `json:"activity"` // the latest few
	Activities  int                 `json:"activity_count"`
}

// PortfolioJoined is an account that counts only from a later day.
type PortfolioJoined struct {
	AccountID int64  `json:"account_id"`
	From      string `json:"from"`
}

// PortfolioAccount is one investment account, in the report's currency.
type PortfolioAccount struct {
	AccountID   int64  `json:"account_id"`
	Name        string `json:"name"`
	AccountType string `json:"account_type"`
	OwnerUserID int64  `json:"owner_user_id"`
	Visibility  string `json:"visibility"`
	Selected    bool   `json:"selected"`
	// Value is what it holds now.
	Value    decimal.Decimal `json:"value"`
	Complete bool            `json:"complete"`
	// RecordsFrom is the first day in its ledger, and StartsWith is true when it
	// held something before that nobody recorded. Only a fully readable account
	// shows them: a reports-only account gives its value but no per-account
	// return.
	RecordsFrom *string `json:"records_from"`
	StartsWith  bool    `json:"starts_with_balance"`
	// Start and End are its part of the totals, for a fully readable account.
	Start decimal.Decimal `json:"start"`
	End   decimal.Decimal `json:"end"`
	// counted marks an account whose records the report totals cover.
	counted bool
}

// PortfolioPoint is a close. All but the value count from the start.
type PortfolioPoint struct {
	Date        string           `json:"date"`
	Value       decimal.Decimal  `json:"value"`
	NetDeposits decimal.Decimal  `json:"net_deposits"`
	Gain        decimal.Decimal  `json:"gain"`
	Return      *decimal.Decimal `json:"return"`
	Complete    bool             `json:"complete"`
}

// PortfolioDeposits separates transfers from changes in coverage. Other is
// value already held, a correction or a change in what can be priced.
type PortfolioDeposits struct {
	Total       decimal.Decimal `json:"total"`
	Deposits    decimal.Decimal `json:"deposits"`
	Withdrawals decimal.Decimal `json:"withdrawals"`
	Other       decimal.Decimal `json:"other"`
}

// PortfolioGain is a gain and its parts: Market + income - Fees.
type PortfolioGain struct {
	Total     decimal.Decimal `json:"total"`
	Market    decimal.Decimal `json:"market"`
	Dividends decimal.Decimal `json:"dividends"`
	Interest  decimal.Decimal `json:"interest"`
	Rewards   decimal.Decimal `json:"rewards"`
	Fees      decimal.Decimal `json:"fees"`
}

func gainOf(t tally) PortfolioGain {
	return PortfolioGain{
		Total: t.gain(), Market: t.gain().Sub(t.paid()).Add(t.fees), Fees: t.fees,
		Dividends: t.income[ActivityDividend], Interest: t.income[ActivityInterest], Rewards: t.income[ActivityReward],
	}
}

// PortfolioHolding is one asset across the accounts. One that was sold within
// the days has no quantity left, but a gain.
type PortfolioHolding struct {
	AssetID  int64           `json:"asset_id"`
	Symbol   string          `json:"symbol"`
	Name     string          `json:"name"`
	Kind     string          `json:"kind"` // see model.AllocationKind
	Quantity decimal.Decimal `json:"quantity"`
	// Vested, unvested and unknown vesting quantities are present when the
	// asset came from a stock plan or reported vesting fields. Quantity stays
	// the reported total.
	VestedQuantity         *decimal.Decimal `json:"vested_quantity,omitempty"`
	UnvestedQuantity       *decimal.Decimal `json:"unvested_quantity,omitempty"`
	UnknownVestingQuantity *decimal.Decimal `json:"unknown_vesting_quantity,omitempty"`
	VestingState           string           `json:"vesting_state,omitempty"`
	VestingReason          string           `json:"vesting_reason,omitempty"`
	// Price and Value are nil without a price.
	Price       *decimal.Decimal          `json:"price"`
	PriceAsOf   *time.Time                `json:"price_as_of"`
	Value       *decimal.Decimal          `json:"value"`
	Unconfirmed bool                      `json:"unconfirmed"`
	Accounts    []PortfolioHoldingAccount `json:"accounts"`
	Start       decimal.Decimal           `json:"start"`
	NetInvested decimal.Decimal           `json:"net_invested"` // bought and added less sold and taken out
	Gain        PortfolioGain             `json:"gain"`
	Trend       []PortfolioPrice          `json:"trend"`
	// Cost is what the units held now cost, nil when it is not known for all of
	// them, for money, and for a report that ends in the past.
	Cost *decimal.Decimal `json:"cost"`
}

type PortfolioHoldingAccount struct {
	AccountID int64           `json:"account_id"`
	Quantity  decimal.Decimal `json:"quantity"`
	// VestedQuantity is the part of Quantity that Value counts, present when
	// this account has vesting evidence for the asset.
	VestedQuantity *decimal.Decimal `json:"vested_quantity,omitempty"`
	Value          *decimal.Decimal `json:"value"`
	Cost           *decimal.Decimal `json:"cost"`
}

type PortfolioPrice struct {
	Date  string          `json:"date"`
	Price decimal.Decimal `json:"price"`
}

// PortfolioIncome is what the days [From, To) paid.
type PortfolioIncome struct {
	From      string          `json:"from"`
	To        string          `json:"to"`
	Dividends decimal.Decimal `json:"dividends"`
	Interest  decimal.Decimal `json:"interest"`
	Rewards   decimal.Decimal `json:"rewards"`
}

// PortfolioUnpriced is a holding that is left out until PricedFrom, or
// throughout.
type PortfolioUnpriced struct {
	AssetID    int64   `json:"asset_id"`
	Symbol     string  `json:"symbol"`
	Kind       string  `json:"kind"`
	PricedFrom *string `json:"priced_from"`
}

const (
	latestActivities = 5
	trendPrices      = 24
)

// portfolioRun is a replay with what the report says around it. result covers
// every account whose numbers count; named, when set, is the replay of the
// fully readable ones only, which supplies holdings, activity and per-account
// returns.
type portfolioRun struct {
	report    *Portfolio
	replay    *replay
	result    replayed
	positions []repository.PortfolioPosition
	named     *portfolioRun
}

// Portfolio reports on the investment accounts of a book. Totals cover every
// account whose numbers count; holdings, activity and per-account returns
// cover only accounts whose transactions may be named.
func (s *DashboardService) Portfolio(ctx context.Context, book repository.Book, q PortfolioQuery) (*Portfolio, error) {
	run, err := s.portfolio(ctx, book, q)
	if err != nil {
		return nil, err
	}
	out := run.report
	if len(run.result.days) == 0 {
		return out, nil
	}
	if err := s.fillPortfolio(ctx, run); err != nil {
		return nil, err
	}
	return out, nil
}

// PortfolioActivityQuery filters the activity of a portfolio. Kind is one of
// the activity kinds, or income, or deposits for everything that counts as a
// net deposit and for moves between the accounts.
type PortfolioActivityQuery struct {
	PortfolioQuery
	AssetID       int64
	Kind          string
	Day           string // Filter after replay so the rest of the period still informs the event.
	Limit, Offset int
}

// PortfolioActivity lists what happened over the days, newest first, and how
// many there are.
func (s *DashboardService) PortfolioActivity(ctx context.Context, book repository.Book, q PortfolioActivityQuery) ([]PortfolioActivity, int, error) {
	run, err := s.portfolio(ctx, book, q.PortfolioQuery)
	if err != nil {
		return nil, 0, err
	}
	matches, err := activityFilter(q)
	if err != nil {
		return nil, 0, err
	}
	activity := run.result.activity
	if run.named != nil {
		activity = run.named.result.activity
	}
	all := slices.DeleteFunc(activity, func(a PortfolioActivity) bool { return !matches(a) })
	slices.Reverse(all)
	remaining := all[min(max(q.Offset, 0), len(all)):]
	page := remaining[:min(max(q.Limit, 0), len(remaining))]
	return append([]PortfolioActivity{}, page...), len(all), nil
}

func activityFilter(q PortfolioActivityQuery) (func(PortfolioActivity) bool, error) {
	kinds := []string{q.Kind}
	switch q.Kind {
	case "", "deposits":
	case "income":
		kinds = []string{ActivityDividend, ActivityInterest, ActivityReward}
	case ActivityBuy, ActivitySell, ActivityDividend, ActivityInterest, ActivityReward, ActivityFee,
		ActivityDeposit, ActivityWithdrawal, ActivitySplit, ActivityAdded, ActivityPriced, ActivityAdjustment:
	default:
		return nil, NewInputError("kind must be income, deposits, buy, sell, dividend, interest, reward, fee, deposit, withdrawal, split, added, priced or adjustment")
	}
	return func(a PortfolioActivity) bool {
		if q.Day != "" && a.Date != q.Day {
			return false
		}
		if q.AssetID != 0 && a.AssetID != q.AssetID && a.counterAssetID != q.AssetID {
			return false
		}
		switch q.Kind {
		case "":
			return true
		case "deposits":
			return !a.NetDeposit.IsZero()
		}
		return slices.Contains(kinds, a.Kind)
	}, nil
}

// portfolio finds the accounts and the days their records cover, and replays
// them. The result is empty when there are none. Totals cover every account
// whose numbers count; holdings, activity and per-account returns cover only
// the fully readable ones.
func (s *DashboardService) portfolio(ctx context.Context, book repository.Book, q PortfolioQuery) (*portfolioRun, error) {
	ctx = repository.WithLedgerDays(ctx)
	report := &Portfolio{
		Joined: []PortfolioJoined{}, Accounts: []PortfolioAccount{}, Points: []PortfolioPoint{},
		Holdings: []PortfolioHolding{}, Income: []PortfolioIncome{}, Unpriced: []PortfolioUnpriced{}, Activity: []PortfolioActivity{}, Complete: true,
	}
	run := &portfolioRun{report: report}

	now := s.now()
	today := utcDay(now)
	last := today
	if !q.To.IsZero() {
		last = utcDay(q.To).AddDate(0, 0, -1)
	}
	if last.After(today) {
		last = today
	}
	// Where the day has not ended yet anywhere behind UTC, it is still open.
	report.Current = !last.Before(utcDay(now.Add(-12 * time.Hour)))
	at := last.AddDate(0, 0, 1).Add(-time.Nanosecond)
	if report.Current && now.After(at) {
		at = now
	}
	from := utcDay(q.From)
	if !q.From.IsZero() && from.After(last) {
		return nil, NewInputError("from must be before to and not in the future")
	}

	currency, err := s.repo.Currency(ctx, book)
	if err != nil {
		return nil, err
	}
	report.Currency = currency.Symbol
	counted, namedIDs, err := s.portfolioAccounts(ctx, book, q, report, currency)
	if err != nil {
		return nil, err
	}
	report.To = last.Format(time.DateOnly)
	entries, err := s.repo.PortfolioEntries(ctx, repository.Accounts(counted...), today)
	if err != nil {
		return nil, err
	}
	since := recordsOf(report, entries, from, last)
	for i := range report.Accounts {
		if !report.Accounts[i].Selected {
			report.Accounts[i].RecordsFrom, report.Accounts[i].StartsWith = nil, false
		}
	}
	if since.IsZero() {
		since = last // There are no records at all.
	}
	report.From = since.Format(time.DateOnly)
	span := Span{From: since, To: last.AddDate(0, 0, 1), Every: q.Every}
	if span.Every == "" {
		span.Every = readableStep(span.From, span.To)
	}
	report.Interval = span.Every

	selected := map[int64]bool{}
	for _, id := range counted {
		selected[id] = true
	}
	entries = slices.DeleteFunc(entries, func(e repository.PortfolioEntry) bool { return !selected[e.AccountID] || e.Day.After(last) })
	if len(entries) == 0 || since.After(last) {
		return run, nil
	}

	ids := []int64{currency.ID}
	for _, e := range entries {
		ids = append(ids, e.AssetID)
	}
	run.replay = &replay{since: since, last: last, entries: entries, currency: currency}
	if run.replay.vesting, err = s.repo.VestingTimeline(ctx, repository.Accounts(counted...)); err != nil {
		return nil, err
	}
	if report.Current {
		if run.positions, err = s.repo.PortfolioPositions(ctx, repository.Accounts(counted...)); err != nil {
			return nil, err
		}
		run.positions = slices.DeleteFunc(run.positions, func(p repository.PortfolioPosition) bool { return !selected[p.AccountID] })
		run.replay.now, run.replay.mapped = map[holdingKey]decimal.Decimal{}, map[holdingKey]bool{}
		for _, p := range run.positions {
			ids = append(ids, p.AssetID)
			key := holdingKey{p.AccountID, p.AssetID}
			run.replay.now[key] = run.replay.now[key].Add(p.Quantity)
			run.replay.mapped[key] = p.Mapped
		}
	}
	if run.replay.assets, err = s.repo.Assets(ctx, ids); err != nil {
		return nil, err
	}
	priceAssets := map[int64]bool{}
	for id := range run.replay.assets {
		priceAssets[id] = true
	}
	priceFrom := since.AddDate(0, 0, -1)
	val, _, err := preloadValuation(ctx, s.repo.DB(), s.val, priceAssets, map[int64]bool{currency.ID: true}, priceFrom, at.Add(time.Microsecond))
	if err != nil {
		return nil, err
	}
	prices, failed := s.dailyPrices(ctx, val, currency, last, at)
	run.replay.price = func(asset int64, day time.Time) (decimal.Decimal, bool) {
		p := prices(asset, day)
		return p.Value, p.known
	}
	steps, err := span.steps()
	if err != nil {
		return nil, err
	}
	run.result = run.replay.run()
	if err := failed(); err != nil {
		return nil, err
	}
	s.portfolioSteps(run, steps)
	report.Gain = portfolioGainTotal(run.result)
	activity := run.result.activity
	named := run
	if len(namedIDs) != len(counted) {
		named = &portfolioRun{report: report}
		if len(namedIDs) > 0 {
			namedSet := map[int64]bool{}
			for _, id := range namedIDs {
				namedSet[id] = true
			}
			namedPositions := slices.Clone(run.positions)
			namedPositions = slices.DeleteFunc(namedPositions, func(p repository.PortfolioPosition) bool { return !namedSet[p.AccountID] })
			named.positions = namedPositions
			named.replay = &replay{
				since: since, last: last, entries: slicePortfolioEntries(entries, namedSet), assets: run.replay.assets, currency: currency,
				price: run.replay.price, vesting: run.replay.vesting,
			}
			// Past days end with what the ledger says, not with what is held now.
			if report.Current {
				named.replay.now, named.replay.mapped = map[holdingKey]decimal.Decimal{}, map[holdingKey]bool{}
				for _, p := range named.positions {
					key := holdingKey{p.AccountID, p.AssetID}
					named.replay.now[key] = named.replay.now[key].Add(p.Quantity)
					named.replay.mapped[key] = p.Mapped
				}
			}
			named.result = named.replay.run()
		}
		run.named = named
		activity = named.result.activity
	}
	s.portfolioHoldings(named, prices)
	setPortfolioActivity(report, activity)
	return run, nil
}

// slicePortfolioEntries keeps the entries of the named accounts.
func slicePortfolioEntries(entries []repository.PortfolioEntry, named map[int64]bool) []repository.PortfolioEntry {
	var out []repository.PortfolioEntry
	for _, e := range entries {
		if named[e.AccountID] {
			out = append(out, e)
		}
	}
	return out
}

// portfolioGainTotal is the gain of every holding the totals cover.
func portfolioGainTotal(result replayed) PortfolioGain {
	var total tally
	for _, did := range result.holdings {
		total.add(*did)
	}
	return gainOf(total)
}

// setPortfolioActivity records the latest few activities and how many there are.
func setPortfolioActivity(out *Portfolio, activity []PortfolioActivity) {
	out.Activities = len(activity)
	latest := slices.Clone(activity[max(0, out.Activities-latestActivities):])
	slices.Reverse(latest)
	out.Activity = append([]PortfolioActivity{}, latest...)
}

// portfolioAccounts lists the investment accounts with their present value and
// marks the chosen ones. It returns the accounts whose numbers the totals
// cover (every shared account on the all-accounts view, else the chosen one)
// and those among them whose transactions may be read in full.
func (s *DashboardService) portfolioAccounts(ctx context.Context, book repository.Book, q PortfolioQuery, report *Portfolio, currency model.Asset) (counted, detailed []int64, err error) {
	accounts, err := s.repo.Accounts(ctx, book.Balances)
	if err != nil {
		return nil, nil, err
	}
	accounts = slices.DeleteFunc(accounts, func(a repository.AccountInfo) bool { return !model.IsPortfolioAccountType(a.AccountType) })
	holdings, err := s.repo.Holdings(ctx, book.Balances)
	if err != nil {
		return nil, nil, err
	}
	held := map[int64][]repository.Holding{}
	for _, h := range holdings {
		held[h.AccountID] = append(held[h.AccountID], h)
	}
	now := s.now()
	assetIDs := map[int64]bool{}
	for _, h := range holdings {
		assetIDs[h.AssetID] = true
	}
	val, _, err := preloadValuation(ctx, s.repo.DB(), s.val, assetIDs, map[int64]bool{currency.ID: true}, now.UTC(), now.UTC())
	if err != nil {
		return nil, nil, err
	}
	found := q.AccountID == 0
	for _, a := range accounts {
		worth, err := s.valueWith(ctx, val, book, held[a.ID], now, currency)
		if err != nil {
			return nil, nil, err
		}
		row := PortfolioAccount{
			AccountID: a.ID, Name: a.Name, AccountType: a.AccountType, OwnerUserID: a.OwnerUserID,
			Visibility: model.VisibilityReportsOnly, Value: worth.total, Complete: worth.complete && !a.HoldingsPending,
		}
		if book.Names(a.ID) {
			row.Visibility = model.VisibilityFullRead
			row.Selected = q.AccountID == 0 || q.AccountID == a.ID
			found = found || row.Selected
		}
		if q.AccountID == 0 || row.Selected {
			row.counted = true
			counted = append(counted, a.ID)
			if book.Names(a.ID) {
				detailed = append(detailed, a.ID)
			}
			if !row.Complete {
				report.Complete = false
			}
		}
		report.Accounts = append(report.Accounts, row)
	}
	if !found {
		return nil, nil, NewInputError("account_id is not an investment account whose transactions you can see")
	}
	return counted, detailed, nil
}

// recordsOf notes where the records of each account start, and returns the
// first day the report can cover: `from`, or the first entry of any account.
// One account that starts later does not shorten the period of the others. It
// joins on the day its records start.
func recordsOf(report *Portfolio, entries []repository.PortfolioEntry, from, last time.Time) time.Time {
	starts := map[int64]time.Time{}
	opens := map[int64]bool{}
	for _, e := range entries {
		if _, ok := starts[e.AccountID]; !ok {
			starts[e.AccountID] = e.Day
		}
		opens[e.AccountID] = opens[e.AccountID] || e.Kind == model.KindOpeningBalance && e.Day.Equal(starts[e.AccountID])
	}
	var first time.Time
	for i := range report.Accounts {
		a := &report.Accounts[i]
		start, ok := starts[a.AccountID]
		if !ok {
			continue
		}
		a.RecordsFrom, a.StartsWith = new(start.Format(time.DateOnly)), opens[a.AccountID]
		if a.counted && (first.IsZero() || start.Before(first)) {
			first = start
		}
	}
	since := first
	if from.After(since) {
		since = from
	}
	for _, a := range report.Accounts {
		if start := starts[a.AccountID]; a.counted && a.StartsWith && start.After(since) && !start.After(last) {
			report.Joined = append(report.Joined, PortfolioJoined{AccountID: a.AccountID, From: *a.RecordsFrom})
		}
	}
	return since
}

// readableStep is the finest step that still leaves a chart of these days
// clear, as on the page (readable in lib/period.ts).
func readableStep(from, to time.Time) string {
	switch days := int(to.Sub(from).Hours() / 24); {
	case days <= 100:
		return EveryDay
	case days <= 190:
		return EveryWeek
	case days <= 750:
		return EveryMonth
	}
	return EveryQuarter
}

type dayPrice struct {
	valuation.Priced
	known bool
}

// dailyPrices reads the close of a unit on any day up to `last`, which counts
// with the prices of the instant `at`. The second function is the first error.
func (s *DashboardService) dailyPrices(ctx context.Context, val *valuation.Service, currency model.Asset, last, at time.Time) (func(int64, time.Time) dayPrice, func() error) {
	type key struct {
		asset int64
		day   time.Time
	}
	seen := map[key]dayPrice{}
	var failed error
	read := func(asset int64, day time.Time) dayPrice {
		k := key{asset, day}
		if p, ok := seen[k]; ok {
			return p
		}
		instant := day.AddDate(0, 0, 1).Add(-time.Nanosecond)
		if !day.Before(last) {
			instant = at
		}
		priced, err := val.Value(ctx, model.Position{AssetID: asset, Quantity: decimal.NewFromInt(1)}, instant, currency.ID)
		if err != nil && !errors.Is(err, valuation.ErrNoPrice) && failed == nil {
			failed = err
		}
		seen[k] = dayPrice{priced, err == nil}
		return seen[k]
	}
	return read, func() error { return failed }
}

func portfolioReturn(growth decimal.NullDecimal) *decimal.Decimal {
	if !growth.Valid {
		return nil
	}
	return new(growth.Decimal.Sub(decimal.NewFromInt(1)).Round(6))
}

// portfolioSteps fills in what is told over time.
func (s *DashboardService) portfolioSteps(run *portfolioRun, steps []step) {
	out, days := run.report, run.result.days
	point := func(d portfolioDay) PortfolioPoint {
		return PortfolioPoint{
			Date: d.day.Format(time.DateOnly), Value: d.value, NetDeposits: d.deposits, Gain: d.gain,
			Return: portfolioReturn(d.growth), Complete: !d.incomplete,
		}
	}
	out.Points = append(out.Points, point(days[0]))
	for _, d := range days {
		out.Complete = out.Complete && !d.incomplete
	}
	next := 1
	for _, p := range steps {
		income := map[string]decimal.Decimal{}
		for ; next < len(days) && days[next].day.Before(p.to); next++ {
			for kind, value := range run.result.income[days[next].day] {
				income[kind] = income[kind].Add(value)
			}
		}
		out.Points = append(out.Points, point(days[next-1]))
		out.Income = append(out.Income, PortfolioIncome{
			From: p.from.Format(time.DateOnly), To: p.to.Format(time.DateOnly),
			Dividends: income[ActivityDividend], Interest: income[ActivityInterest], Rewards: income[ActivityReward],
		})
	}
	first, end := days[0], days[len(days)-1]
	out.Start, out.End, out.Return = first.value, end.value, portfolioReturn(end.growth)
	out.NetDeposits.Total = end.deposits
	for _, a := range run.result.activity {
		switch {
		case a.funded && a.NetDeposit.IsPositive():
			out.NetDeposits.Deposits = out.NetDeposits.Deposits.Add(a.NetDeposit)
		case a.Kind != ActivityDeposit && a.Kind != ActivityWithdrawal:
			out.NetDeposits.Other = out.NetDeposits.Other.Add(a.NetDeposit)
		case a.NetDeposit.IsPositive():
			out.NetDeposits.Deposits = out.NetDeposits.Deposits.Add(a.NetDeposit)
		default:
			out.NetDeposits.Withdrawals = out.NetDeposits.Withdrawals.Add(a.NetDeposit)
		}
	}
}

// portfolioHoldings adds up what each asset and each account did.
func (s *DashboardService) portfolioHoldings(run *portfolioRun, prices func(int64, time.Time) dayPrice) {
	out, r := run.report, run.replay
	unconfirmed := map[int64]bool{}
	for _, p := range run.positions {
		unconfirmed[p.AssetID] = unconfirmed[p.AssetID] || p.Unconfirmed
	}
	keys := make([]holdingKey, 0, len(run.result.units))
	for key := range run.result.units {
		keys = append(keys, key)
	}
	for key := range run.result.holdings {
		if _, ok := run.result.units[key]; !ok {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, compareKeys)
	index := map[int64]int{}
	sums := map[int64]*tally{}
	type assetVesting struct {
		tracked           bool
		counted, unvested decimal.Decimal
		unknown           decimal.Decimal
		reason            string
	}
	vesting := map[int64]*assetVesting{}
	trackedAsset := map[int64]bool{}
	for key, split := range run.result.vesting {
		if split.Tracked {
			trackedAsset[key.asset] = true
		}
	}
	for _, key := range keys {
		units, did := run.result.units[key], run.result.holdings[key]
		if did == nil {
			did = &tally{}
		}
		if units.IsZero() && did.start.IsZero() && did.in.IsZero() && did.gain().IsZero() {
			continue // Gone before the first day.
		}
		i, ok := index[key.asset]
		if !ok {
			i = len(out.Holdings)
			index[key.asset], sums[key.asset] = i, &tally{}
			out.Holdings = append(out.Holdings, r.holding(key.asset, prices))
		}
		h := &out.Holdings[i]
		sums[key.asset].add(*did)
		h.Quantity = h.Quantity.Add(units)
		if split, ok := run.result.vesting[key]; ok && split.Tracked {
			v := vesting[key.asset]
			if v == nil {
				v = &assetVesting{tracked: true}
				vesting[key.asset] = v
			}
			v.counted = v.counted.Add(split.CountedQuantity)
			v.unvested = v.unvested.Add(split.UnvestedQuantity)
			v.unknown = v.unknown.Add(split.UnknownQuantity)
			if split.Reason != "" && !strings.Contains(v.reason, split.Reason) {
				if v.reason == "" {
					v.reason = split.Reason
				} else {
					v.reason += "; " + split.Reason
				}
			}
		} else if trackedAsset[key.asset] && run.result.vesting[key].State == "" {
			// An ordinary holding in another account is owned in full; it
			// must not be deducted because a second account holds an award.
			v := vesting[key.asset]
			if v == nil {
				v = &assetVesting{tracked: true}
				vesting[key.asset] = v
			}
			v.counted = v.counted.Add(units)
		}
		if !units.IsZero() {
			part := PortfolioHoldingAccount{AccountID: key.account, Quantity: units}
			if split := run.result.vesting[key]; split.Tracked {
				part.VestedQuantity = new(split.CountedQuantity)
			}
			if h.Price != nil {
				part.Value = new(did.end)
			}
			h.Accounts = append(h.Accounts, part)
		}
		for j := range out.Accounts {
			if a := &out.Accounts[j]; a.AccountID == key.account {
				a.Start, a.End = a.Start.Add(did.start), a.End.Add(did.end)
			}
		}
	}
	for i := range out.Holdings {
		h := &out.Holdings[i]
		sum := sums[h.AssetID]
		h.Start, h.NetInvested, h.Gain = sum.start, sum.in, gainOf(*sum)
		h.Unconfirmed = unconfirmed[h.AssetID]
		if v := vesting[h.AssetID]; v != nil && v.tracked {
			counted, unvested, unknown := v.counted, v.unvested, v.unknown
			h.VestedQuantity, h.UnvestedQuantity, h.UnknownVestingQuantity = &counted, &unvested, &unknown
			h.VestingState, h.VestingReason = model.VestingComplete, v.reason
			if unknown.IsPositive() || v.counted.IsZero() && unvested.IsZero() && unknown.IsPositive() {
				if counted.IsPositive() || unvested.IsPositive() {
					h.VestingState = model.VestingPartial
				} else {
					h.VestingState = model.VestingUnknown
				}
			}
		}
		if h.Price != nil {
			h.Value = new(sum.end)
			if !h.Quantity.IsZero() {
				out.OldestPrice = valuation.Older(out.OldestPrice, h.PriceAsOf)
			}
		}
	}
	slices.SortStableFunc(out.Holdings, func(a, b PortfolioHolding) int {
		if a.Value != nil && b.Value != nil && !a.Value.Equal(*b.Value) {
			return b.Value.Cmp(*a.Value)
		}
		if (a.Value == nil) != (b.Value == nil) {
			if a.Value == nil {
				return 1
			}
			return -1
		}
		return strings.Compare(a.Symbol, b.Symbol)
	})
	for asset, day := range run.result.pricedFrom {
		a := r.assets[asset]
		row := PortfolioUnpriced{AssetID: asset, Symbol: a.Symbol, Kind: a.Kind}
		if !day.IsZero() {
			row.PricedFrom = new(day.Format(time.DateOnly))
		}
		out.Unpriced = append(out.Unpriced, row)
		out.Complete = false
	}
	slices.SortFunc(out.Unpriced, func(a, b PortfolioUnpriced) int { return strings.Compare(a.Symbol, b.Symbol) })
}

// holding describes an asset and how its price moved over the days.
func (r *replay) holding(asset int64, prices func(int64, time.Time) dayPrice) PortfolioHolding {
	a := r.assets[asset]
	h := PortfolioHolding{AssetID: asset, Symbol: a.Symbol, Name: a.Symbol, Kind: model.AllocationKind(a.Kind, a.Symbol), Accounts: []PortfolioHoldingAccount{}, Trend: []PortfolioPrice{}}
	if a.DisplayName != nil && *a.DisplayName != "" {
		h.Name = *a.DisplayName
	}
	if p := prices(asset, r.last); p.known {
		h.Price, h.PriceAsOf = &p.Value, p.AsOf
	}
	if asset == r.currency.ID {
		return h
	}
	first := r.since.AddDate(0, 0, -1)
	days := int(r.last.Sub(first).Hours() / 24)
	samples := min(days, trendPrices-1)
	for i := range samples + 1 {
		day := first.AddDate(0, 0, i*days/samples)
		if p := prices(asset, day); p.known {
			h.Trend = append(h.Trend, PortfolioPrice{Date: day.Format(time.DateOnly), Price: p.Value})
		}
	}
	return h
}

// fillPortfolio adds what the units held now cost. Costs are kept in their
// owner's primary currency (ADR 0013), and money has none.
func (s *DashboardService) fillPortfolio(ctx context.Context, run *portfolioRun) error {
	type costPosition struct {
		key      holdingKey
		held     model.Position
		currency int64
	}
	targets, users := map[holdingKey]int64{}, map[int64]bool{}
	var needed []costPosition
	for _, p := range run.positions {
		a := run.replay.assets[p.AssetID]
		if p.Quantity.IsZero() || p.CostCurrencyID != run.replay.currency.ID || model.AllocationKind(a.Kind, a.Symbol) == model.AssetKindFiat {
			continue
		}
		held := model.Position{UserID: p.OwnerUserID, AccountID: p.AccountID,
			AssetID: p.AssetID, Quantity: p.Quantity, CostBasis: p.CostBasis, Mapped: p.Mapped,
			VestingTracked: p.VestingTracked, VestedQuantity: p.VestedQuantity, UnvestedQuantity: p.UnvestedQuantity,
			UnknownVestingQuantity: p.UnknownVestingQuantity, VestingState: p.VestingState, VestingReason: p.VestingReason}
		key := holdingKey{p.AccountID, p.AssetID}
		targets[key], users[p.OwnerUserID] = p.CostCurrencyID, true
		needed = append(needed, costPosition{key: key, held: held, currency: p.CostCurrencyID})
	}
	src, err := prepareBatchCostTargets(ctx, s.repo.DB(), users, targets)
	if err != nil {
		return err
	}
	costs, unowned := map[holdingKey]*decimal.Decimal{}, map[holdingKey]bool{}
	for _, need := range needed {
		cost, err := positionCost(ctx, need.held, need.currency, src)
		if err != nil {
			return err
		}
		costs[need.key], unowned[need.key] = cost, ownsNone(need.held)
	}
	for i := range run.report.Holdings {
		h := &run.report.Holdings[i]
		sum, owned, known := decimal.Zero, false, true
		for j := range h.Accounts {
			key := holdingKey{h.Accounts[j].AccountID, h.AssetID}
			if unowned[key] {
				continue
			}
			owned = true
			cost := costs[key]
			h.Accounts[j].Cost = cost
			if cost == nil {
				known = false
				continue
			}
			sum = sum.Add(*cost)
		}
		if owned && known {
			h.Cost = &sum
		}
	}
	return nil
}
