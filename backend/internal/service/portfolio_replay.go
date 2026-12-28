package service

import (
	"maps"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// What an activity of an investment account is.
const (
	ActivityBuy        = "buy"
	ActivitySell       = "sell"
	ActivityDividend   = "dividend"
	ActivityInterest   = "interest"
	ActivityReward     = "reward"
	ActivityFee        = "fee"
	ActivityDeposit    = "deposit"
	ActivityWithdrawal = "withdrawal"
	// ActivitySplit changes the units of a holding and not what it is worth: the
	// price of a unit changes the other way.
	ActivitySplit = "split"
	// ActivityAdded is a holding whose history starts within the period, and
	// ActivityPriced one whose prices do. It was there already, so it is no gain.
	ActivityAdded  = "added"
	ActivityPriced = "priced"
	// ActivityAdjustment is a change nobody explained. It is no gain either.
	ActivityAdjustment = "adjustment"
)

// incomeKinds are the categories of what a holding pays.
var incomeKinds = map[string]string{
	model.DividendsCategorySlug: ActivityDividend,
	model.InterestCategorySlug:  ActivityInterest,
	model.RewardsCategorySlug:   ActivityReward,
}

const feesCategorySlug = "fees-and-charges"

// PortfolioActivity is one event in an investment account. Money is in the
// report's currency.
type PortfolioActivity struct {
	// TransactionID is the entry to open, nil when no entry says it.
	TransactionID *int64          `json:"transaction_id"`
	Date          string          `json:"date"`
	Kind          string          `json:"kind"`
	AccountID     int64           `json:"account_id"`
	AssetID       int64           `json:"asset_id"`
	Symbol        string          `json:"symbol"`
	Quantity      decimal.Decimal `json:"quantity"`
	// Value is what the units were worth, or cost in a trade. It has the sign of
	// the money: negative for a purchase, a fee or a withdrawal. Nil without a
	// price.
	Value *decimal.Decimal `json:"value"`
	// ValueEstimated is true when Value is a market valuation rather than a
	// recorded payment. An unpaired buy has no payment of its own.
	ValueEstimated bool   `json:"value_estimated,omitempty"`
	Label          string `json:"label"`
	// CounterSymbol and CounterQuantity are the other side of a trade.
	CounterSymbol   string           `json:"counter_symbol,omitempty"`
	CounterQuantity *decimal.Decimal `json:"counter_quantity,omitempty"`
	// NetDeposit is how much of it came from outside the portfolio.
	NetDeposit     decimal.Decimal `json:"net_deposit"`
	counterAssetID int64
	// vesting marks the coverage change of vested units, counted at the close.
	vesting bool
	// funded marks value contributed from outside by an unpaired buy. The
	// event is a buy, while its contribution still belongs to deposits.
	funded bool
}

// holdingKey is one asset in one account.
type holdingKey struct{ account, asset int64 }

// tally is what happened to a holding, or a sum of them:
// end = start + in + gain, and the gain is market change + income - fees.
type tally struct {
	start, end decimal.Decimal
	in         decimal.Decimal // from trades and from outside
	income     map[string]decimal.Decimal
	fees       decimal.Decimal
}

func (t tally) gain() decimal.Decimal { return t.end.Sub(t.start).Sub(t.in) }

func (t tally) paid() decimal.Decimal {
	return decimal.Sum(decimal.Zero, slices.Collect(maps.Values(t.income))...)
}

func (t *tally) earn(kind string, value decimal.Decimal) {
	if t.income == nil {
		t.income = map[string]decimal.Decimal{}
	}
	t.income[kind] = t.income[kind].Add(value)
}

func (t *tally) add(o tally) {
	t.start, t.end, t.in, t.fees = t.start.Add(o.start), t.end.Add(o.end), t.in.Add(o.in), t.fees.Add(o.fees)
	for kind, value := range o.income {
		t.earn(kind, value)
	}
}

// replay goes through a portfolio day by day, from the close before `since` to
// the close of `last`.
type replay struct {
	since, last time.Time
	entries     []repository.PortfolioEntry // up to last, oldest first
	assets      map[int64]model.Asset
	currency    model.Asset
	// price is the close of a unit on a day, or not ok while there is none.
	price func(asset int64, day time.Time) (value decimal.Decimal, ok bool)
	// now is what the accounts hold at the end, when that is today.
	now map[holdingKey]decimal.Decimal
	// mapped marks the holdings of now that add up the reports mapped to them.
	mapped map[holdingKey]bool
	// vesting is the evidence timeline of the report's accounts.
	vesting repository.VestingTimeline
}

// portfolioDay is the close of a day. Everything but the value adds up from
// the start.
type portfolioDay struct {
	day        time.Time
	value      decimal.Decimal
	deposits   decimal.Decimal
	gain       decimal.Decimal
	growth     decimal.NullDecimal // 1.1 is a return of 10 %
	incomplete bool
}

type replayed struct {
	days     []portfolioDay // the first is the start
	holdings map[holdingKey]*tally
	units    map[holdingKey]decimal.Decimal
	activity []PortfolioActivity // oldest first
	income   map[time.Time]map[string]decimal.Decimal
	// pricedFrom is the first day of the period with a price, for an asset that
	// was held before it. The zero day means it has none.
	pricedFrom map[int64]time.Time
	// vesting is the split at the last read day of each tracked holding.
	vesting map[holdingKey]repository.VestingSplit
}

func (r *replay) dayEnd(day time.Time) time.Time {
	return day.Add(24*time.Hour - time.Nanosecond)
}

func (r *replay) stockPlan(key holdingKey) bool {
	return r.vesting.StockPlan[key.account] && r.assets[key.asset].Kind == model.AssetKindEquity
}

func (r *replay) tracked(key holdingKey) bool {
	if r.stockPlan(key) {
		return true
	}
	return r.vesting.Tracked(key.account, key.asset, false) || r.vesting.Tracked(key.account, key.asset, r.mapped[key])
}

func (r *replay) splitAt(key holdingKey, total decimal.Decimal, day time.Time) repository.VestingSplit {
	return r.vesting.Split(total, key.account, key.asset, r.stockPlan(key), r.dayEnd(day), r.mapped[key] && day.Equal(r.last))
}

func (r *replay) run() replayed {
	out := replayed{
		holdings: map[holdingKey]*tally{}, units: map[holdingKey]decimal.Decimal{},
		income: map[time.Time]map[string]decimal.Decimal{}, pricedFrom: map[int64]time.Time{},
		vesting: map[holdingKey]repository.VestingSplit{},
	}
	at := func(key holdingKey) *tally {
		if out.holdings[key] == nil {
			out.holdings[key] = &tally{}
		}
		return out.holdings[key]
	}
	before := r.since.AddDate(0, 0, -1)
	next := 0
	for ; next < len(r.entries); next++ {
		e := r.entries[next]
		if !e.Day.Before(r.since) {
			break
		}
		key := holdingKey{e.AccountID, e.AssetID}
		out.units[key] = out.units[key].Add(e.Amount)
	}
	// An opening on the first day was there before it.
	rest := slices.DeleteFunc(slices.Clone(r.entries[next:]), func(e repository.PortfolioEntry) bool {
		opens := e.Kind == model.KindOpeningBalance && e.Day.Equal(r.since)
		if opens {
			key := holdingKey{e.AccountID, e.AssetID}
			out.units[key] = out.units[key].Add(e.Amount)
		}
		return opens
	})
	known := map[int64]bool{}
	total := portfolioDay{day: before, growth: decimal.NewNullDecimal(decimal.NewFromInt(1))}
	countedPrev := map[holdingKey]decimal.Decimal{}
	for key, units := range out.units {
		split := r.splitAt(key, units, before)
		countedPrev[key] = split.CountedQuantity
		if units.IsZero() {
			continue
		}
		if split.Incomplete() {
			total.incomplete = true
		}
		if r.tracked(key) {
			out.vesting[key] = split
		}
		price, ok := r.price(key.asset, before)
		if !ok {
			total.incomplete = true
			continue
		}
		known[key.asset] = true
		if split.CountedQuantity.IsZero() {
			continue
		}
		at(key).start = split.CountedQuantity.Mul(price)
		total.value = total.value.Add(at(key).start)
	}
	// Keep a neutral factor internally until there is a comparable base.
	// An unpriced period has no published return, even on the first quote.
	hasBase := total.value.IsPositive()
	appendPoint := func(d portfolioDay) {
		d.growth.Valid = d.growth.Valid && hasBase
		out.days = append(out.days, d)
	}
	appendPoint(total)

	for day := r.since; !day.After(r.last); day = day.AddDate(0, 0, 1) {
		atOpen, atClose := decimal.Zero, decimal.Zero
		record := func(a PortfolioActivity) {
			a.Date, a.Symbol = day.Format(time.DateOnly), r.assets[a.AssetID].Symbol
			// Only money available at the open belongs in today's base.
			// The first quote is a change in coverage at the close.
			open := a.NetDeposit.IsPositive() && a.Kind != ActivityPriced && !a.vesting
			if open && a.Kind == ActivityAdded {
				_, open = r.price(a.AssetID, total.day)
			}
			if open {
				atOpen = atOpen.Add(a.NetDeposit)
			} else {
				atClose = atClose.Add(a.NetDeposit)
			}
			out.activity = append(out.activity, a)
		}
		knownBefore := maps.Clone(known)
		inStart := map[holdingKey]decimal.Decimal{}
		for key := range out.units {
			inStart[key] = at(key).in
		}
		// From the first price on, a holding counts with what it was worth then.
		for _, key := range slices.SortedFunc(maps.Keys(out.units), compareKeys) {
			units := out.units[key]
			if units.IsZero() || known[key.asset] {
				continue
			}
			price, ok := r.price(key.asset, day)
			if !ok {
				out.pricedFrom[key.asset] = time.Time{}
				continue
			}
			counted := units
			if r.tracked(key) {
				counted = countedPrev[key]
			}
			value := counted.Mul(price)
			out.pricedFrom[key.asset] = day
			if value.IsZero() {
				continue
			}
			at(key).in = at(key).in.Add(value)
			record(PortfolioActivity{Kind: ActivityPriced, AccountID: key.account, AssetID: key.asset, Quantity: counted, Value: &value, NetDeposit: value})
		}
		for key, units := range out.units {
			if _, ok := r.price(key.asset, day); ok && !units.IsZero() {
				known[key.asset] = true
			}
		}

		var today []repository.PortfolioEntry
		for len(rest) > 0 && rest[0].Day.Equal(day) {
			today, rest = append(today, rest[0]), rest[1:]
		}
		for _, e := range today {
			key := holdingKey{e.AccountID, e.AssetID}
			out.units[key] = out.units[key].Add(e.Amount)
		}
		if day.Equal(r.last) {
			today = append(today, r.unexplained(out.units, day)...)
		}
		for _, e := range today {
			if _, ok := r.price(e.AssetID, day); ok {
				known[e.AssetID] = true
			} else if _, seen := out.pricedFrom[e.AssetID]; !seen {
				out.pricedFrom[e.AssetID] = time.Time{}
			}
		}
		tradeUnits := map[holdingKey]decimal.Decimal{}
		tradeMoved := map[holdingKey]decimal.Decimal{}
		for _, e := range today {
			partner, isTrade := tradePartner(e, today)
			switch {
			case e.ID == 0 && r.tracked(holdingKey{e.AccountID, e.AssetID}):
				// The bank's total has awards that the ledger has not. The
				// owned part of the difference is counted below.
			case r.split(e):
				key := holdingKey{e.AccountID, e.AssetID}
				tradeUnits[key] = tradeUnits[key].Add(e.Amount)
				record(PortfolioActivity{TransactionID: &e.ID, Kind: ActivitySplit, AccountID: e.AccountID, AssetID: e.AssetID, Quantity: e.Amount, Label: e.Label})
			case !isTrade:
				r.single(e, day, at, record, out.income)
			case e.ID < partner.ID: // Each trade once.
				r.trade(e, partner, day, at, record, tradeUnits, tradeMoved)
			}
		}

		// Vesting changes the counted units without changing the ledger. The
		// value of newly vested units enters as coverage, never as gain, and
		// any difference from what the ledger entries counted is corrected once.
		incompleteToday := false
		for key, raw := range out.units {
			if !r.tracked(key) {
				continue
			}
			split := r.splitAt(key, raw, day)
			out.vesting[key] = split
			if split.Incomplete() {
				incompleteToday = true
			}
			countedNow := split.CountedQuantity
			prev := countedPrev[key]
			if price, ok := r.price(key.asset, day); ok {
				desired := countedNow.Mul(price)
				if knownBefore[key.asset] {
					// Trades already book their actual proceeds and a split is worth
					// nothing, so only the vested-unit change that neither explains
					// is coverage.
					desired = tradeMoved[key].Add(countedNow.Sub(prev).Sub(tradeUnits[key]).Mul(price))
				}
				existing := at(key).in.Sub(inStart[key])
				if correction := desired.Sub(existing); !correction.IsZero() {
					at(key).in = at(key).in.Add(correction)
					value := correction
					kind := ActivityAdded
					if correction.IsNegative() {
						kind = ActivityAdjustment
					}
					record(PortfolioActivity{Kind: kind, AccountID: key.account, AssetID: key.asset,
						Quantity: countedNow.Sub(prev), Value: &value, NetDeposit: correction, vesting: true})
				}
			}
			countedPrev[key] = countedNow
		}

		was := total
		total = portfolioDay{day: day, growth: was.growth, deposits: was.deposits.Add(atOpen).Add(atClose), incomplete: incompleteToday}
		for key, units := range out.units {
			if units.IsZero() {
				continue
			}
			counted := units
			if r.tracked(key) {
				counted = out.vesting[key].CountedQuantity
			}
			if counted.IsZero() {
				continue
			}
			price, ok := r.price(key.asset, day)
			if !ok {
				total.incomplete = true
				continue
			}
			total.value = total.value.Add(counted.Mul(price))
		}
		total.gain = total.value.Sub(out.days[0].value).Sub(total.deposits)
		if total.growth.Valid {
			base := was.value.Add(atOpen)
			hasBase = hasBase || base.IsPositive()
			factor, ok := growth(base, total.value.Sub(atClose))
			total.growth = decimal.NullDecimal{Decimal: total.growth.Decimal.Mul(factor).Round(16), Valid: ok}
		}
		appendPoint(total)
	}
	for key, units := range out.units {
		counted := units
		if r.tracked(key) {
			split := r.splitAt(key, units, r.last)
			out.vesting[key] = split
			counted = split.CountedQuantity
		}
		if price, ok := r.price(key.asset, r.last); ok && !counted.IsZero() {
			at(key).end = counted.Mul(price)
		}
	}
	return out
}

func compareKeys(a, b holdingKey) int {
	if a.account != b.account {
		return int(a.account - b.account)
	}
	return int(a.asset - b.asset)
}

// opening is the price an opening counts with: the close of the day before, or
// else of the day itself.
func (r *replay) opening(asset int64, day time.Time) (decimal.Decimal, bool) {
	if price, ok := r.price(asset, day.AddDate(0, 0, -1)); ok {
		return price, true
	}
	return r.price(asset, day)
}

// unexplained is where the accounts now hold something else than the ledger
// adds up to. It updates the units.
func (r *replay) unexplained(units map[holdingKey]decimal.Decimal, day time.Time) []repository.PortfolioEntry {
	if r.now == nil {
		return nil
	}
	keys := maps.Clone(units)
	maps.Copy(keys, r.now)
	var out []repository.PortfolioEntry
	for _, key := range slices.SortedFunc(maps.Keys(keys), compareKeys) {
		if differs := r.now[key].Sub(units[key]); !differs.IsZero() {
			units[key] = r.now[key]
			out = append(out, repository.PortfolioEntry{AccountID: key.account, AssetID: key.asset, Day: day, Kind: model.KindAdjustment, Amount: differs})
		}
	}
	return out
}

// tradePartner finds the other side of a trade among the rows of the same day.
func tradePartner(e repository.PortfolioEntry, today []repository.PortfolioEntry) (repository.PortfolioEntry, bool) {
	if e.Kind != model.KindTradeLeg || e.PairID == nil {
		return repository.PortfolioEntry{}, false
	}
	i := slices.IndexFunc(today, func(o repository.PortfolioEntry) bool {
		return o.ID == *e.PairID && o.Kind == model.KindTradeLeg && o.PairID != nil && *o.PairID == e.ID && o.Amount.Sign() != e.Amount.Sign()
	})
	if i < 0 {
		return repository.PortfolioEntry{}, false
	}
	return today[i], true
}

// single books a row that is not a trade between two holdings of the portfolio.
func (r *replay) single(e repository.PortfolioEntry, day time.Time, at func(holdingKey) *tally, record func(PortfolioActivity), paid map[time.Time]map[string]decimal.Decimal) {
	a := PortfolioActivity{AccountID: e.AccountID, AssetID: e.AssetID, Quantity: e.Amount, Label: e.Label}
	if e.ID != 0 {
		a.TransactionID = &e.ID
	}
	price, ok := r.price(e.AssetID, day)
	switch {
	case e.Kind == model.KindOpeningBalance:
		a.Kind = ActivityAdded
		price, ok = r.opening(e.AssetID, day)
	case e.Kind == model.KindAdjustment:
		a.Kind = ActivityAdjustment
	case e.Kind == model.KindFlow && incomeKinds[e.Slug] != "":
		a.Kind = incomeKinds[e.Slug]
	case e.Kind == model.KindFlow && incomeKinds[e.ParentSlug] != "":
		a.Kind = incomeKinds[e.ParentSlug]
	case e.Kind == model.KindFlow && (e.Slug == feesCategorySlug || e.ParentSlug == feesCategorySlug):
		a.Kind = ActivityFee
	case r.explicitUnpairedBuy(e):
		a.Kind = ActivityBuy
		a.ValueEstimated = true
		a.funded = true
	case e.Amount.IsPositive():
		a.Kind = ActivityDeposit
	default:
		a.Kind = ActivityWithdrawal
	}
	if ok {
		value := e.Amount.Mul(price)
		shown := value
		if a.Kind == ActivityBuy {
			shown = value.Neg()
		}
		a.Value = &shown
		t := at(holdingKey{e.AccountID, e.AssetID})
		switch a.Kind {
		case ActivityDividend, ActivityInterest, ActivityReward:
			t.earn(a.Kind, value)
			if paid[day] == nil {
				paid[day] = map[string]decimal.Decimal{}
			}
			paid[day][a.Kind] = paid[day][a.Kind].Add(value)
		case ActivityFee:
			t.fees = t.fees.Sub(value)
		default:
			t.in = t.in.Add(value)
			a.NetDeposit = value
		}
	}
	record(a)
}

// split reports whether a row holds the units of a stock split.
func (r *replay) split(e repository.PortfolioEntry) bool {
	return e.Kind == model.KindFlow && e.PairID == nil && !r.isCash(e.AssetID) &&
		(e.Slug == model.StockSplitsCategorySlug || e.ParentSlug == model.StockSplitsCategorySlug)
}

// explicitUnpairedBuy reports whether a row is a positive, unpaired non-cash
// flow that the owner explicitly categorized as an Investment Buy. A valid
// trade pair is handled before this; no quote is needed and no cash leg is
// invented.
func (r *replay) explicitUnpairedBuy(e repository.PortfolioEntry) bool {
	if e.Kind != model.KindFlow || e.PairID != nil || !e.Amount.IsPositive() || r.isCash(e.AssetID) {
		return false
	}
	return e.Slug == model.InvestmentBuysCategorySlug || e.ParentSlug == model.InvestmentBuysCategorySlug
}

// trade books both sides of a trade at one price. Against a holding without a
// price the money comes from outside, or leaves.
func (r *replay) trade(e, partner repository.PortfolioEntry, day time.Time, at func(holdingKey) *tally, record func(PortfolioActivity), tradeUnits, tradeMoved map[holdingKey]decimal.Decimal) {
	in, out := e, partner
	if in.Amount.IsNegative() {
		in, out = out, in
	}
	a := PortfolioActivity{Kind: ActivityBuy}
	main, counter := in, out
	if r.isCash(in.AssetID) && !r.isCash(out.AssetID) {
		a.Kind, main, counter = ActivitySell, out, in
	}
	a.TransactionID, a.AccountID, a.AssetID, a.Quantity, a.Label = &main.ID, main.AccountID, main.AssetID, main.Amount, main.Label
	a.counterAssetID = counter.AssetID
	a.CounterSymbol, a.CounterQuantity = r.assets[counter.AssetID].Symbol, &counter.Amount

	if paid, ok := r.tradeValue(in, out, day); ok {
		value := paid
		if a.Kind == ActivityBuy {
			value = paid.Neg()
		}
		a.Value = &value
		for _, leg := range []repository.PortfolioEntry{in, out} {
			if _, ok := r.price(leg.AssetID, day); !ok {
				continue
			}
			moved := paid
			if leg.Amount.IsNegative() {
				moved = paid.Neg()
			}
			key := holdingKey{leg.AccountID, leg.AssetID}
			t := at(key)
			t.in = t.in.Add(moved)
			tradeUnits[key] = tradeUnits[key].Add(leg.Amount)
			tradeMoved[key] = tradeMoved[key].Add(moved)
			a.NetDeposit = a.NetDeposit.Add(moved)
		}
	}
	record(a)
}

func (r *replay) isCash(asset int64) bool {
	a := r.assets[asset]
	return asset == r.currency.ID || model.AllocationKind(a.Kind, a.Symbol) == model.AssetKindFiat
}

// tradeValue is what changed hands: the money, or else what was given up.
func (r *replay) tradeValue(in, out repository.PortfolioEntry, day time.Time) (decimal.Decimal, bool) {
	legs := []repository.PortfolioEntry{out, in}
	slices.SortStableFunc(legs, func(a, b repository.PortfolioEntry) int { return r.moneyRank(a.AssetID) - r.moneyRank(b.AssetID) })
	for _, leg := range legs {
		if price, ok := r.price(leg.AssetID, day); ok {
			return leg.Amount.Abs().Mul(price), true
		}
	}
	return decimal.Zero, false
}

func (r *replay) moneyRank(asset int64) int {
	switch {
	case asset == r.currency.ID:
		return 0
	case r.assets[asset].Kind == model.AssetKindFiat:
		return 1
	case r.isCash(asset):
		return 2
	}
	return 3
}

// growth is how a day changed one unit of money. What came in was there all
// day, and what left stayed until the close. An empty portfolio has no return,
// and one that owes more than it holds has none that can be told.
func growth(was, is decimal.Decimal) (decimal.Decimal, bool) {
	if was.IsZero() {
		return decimal.NewFromInt(1), is.IsZero()
	}
	if was.IsNegative() || is.IsNegative() {
		return decimal.Zero, false
	}
	return is.DivRound(was, 16), true
}
