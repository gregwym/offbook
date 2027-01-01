package service

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// One order can fill in parts. Then one source lists each part and another
// lists the order, so the trades of a day are also compared as totals. As with
// shares that move without cash, only whole days count, never a selection of
// trades that happens to fit (ADR 0057).

// halfCent is how far an amount that was rounded to the cent can be from the
// real one.
var halfCent = decimal.New(5, -3)

// sameCash: the sources can round, so amounts that differ by less than the
// rounding of n printed amounts are the same money.
func sameCash(a, b decimal.Decimal, n int) bool {
	return a.Equal(b) || a.Sign() == b.Sign() && a.Sub(b).Abs().LessThan(halfCent.Mul(decimal.NewFromInt(int64(n))))
}

// feeShare is how much of its cash a trade can lose to a fee or a spread that
// only one source counts: 3%. It is our own choice, above what retail orders and
// conversions usually cost.
var feeShare = decimal.New(3, -2)

// nearCash: two sources tell the same trade and only one of them counts the fee.
func nearCash(a, b decimal.Decimal) bool {
	return a.Sign() == b.Sign() && a.Sub(b).Abs().LessThanOrEqual(decimal.Max(a.Abs(), b.Abs()).Mul(feeShare))
}

// matchFees settles the trades of a file that entries have with a little more or
// less cash. The units, the day and the direction are the same, and both sources
// list as many of them, so each has its entry. With another number one of them
// can be a trade that only one source knows, and the owner is asked.
func (b accountBook) matchFees(lines []importLine, which []int, used map[int64]bool, matches map[int]int64) {
	type side struct {
		asset      int64
		day, units string
	}
	groups := map[side][]int{}
	var order []side
	for _, i := range which {
		l := &lines[i]
		if l.row.Cash == nil || l.asset == 0 || l.result.Match > 0 || l.result.Status == ImportReviewRow {
			continue
		}
		key := side{l.asset, l.row.Date.Format(time.DateOnly), l.row.Amount.String()}
		if groups[key] == nil {
			order = append(order, key)
		}
		groups[key] = append(groups[key], i)
	}
	cash := func(id int64) decimal.Decimal { return b.row(*b.row(id).TransferPairID).Amount }
	for _, key := range order {
		group := groups[key]
		var ids []int64
		asks := false
		for _, i := range group {
			_, chosen := matches[lines[i].row.Line]
			asks = asks || chosen
			for _, c := range lines[i].result.Candidates {
				if !used[c.ID] && !slices.Contains(ids, c.ID) && linkable(b, b.row(c.ID), lines[i].row.Cash) {
					ids, asks = append(ids, c.ID), asks || c.Pending
				}
			}
		}
		if asks || len(ids) != len(group) {
			continue
		}
		slices.SortFunc(ids, func(x, y int64) int { return cmp.Or(cash(x).Cmp(cash(y)), cmp.Compare(x, y)) })
		slices.SortStableFunc(group, func(x, y int) int { return lines[x].row.Cash.Cmp(*lines[y].row.Cash) })
		fits := true
		for n, i := range group {
			fits = fits && nearCash(*lines[i].row.Cash, cash(ids[n])) &&
				slices.ContainsFunc(lines[i].result.Candidates, func(c Candidate) bool { return c.ID == ids[n] })
		}
		for n, i := range group {
			if fits {
				lines[i].matchEntry(*b.row(ids[n]))
				used[ids[n]] = true
			}
		}
	}
}

// tradeMove is one trade of an asset, as one source tells it.
type tradeMove struct {
	id          int64
	day         time.Time
	units, cash decimal.Decimal
}

func (m tradeMove) beside(o tradeMove) bool {
	return m.day.Equal(o.day) && m.units.Sign() == o.units.Sign()
}

// tradeFit is trades of one source that have the units of trades of another.
type tradeFit struct{ lines, entries []tradeMove }

func tradeTotal(moves []tradeMove) (units, cash decimal.Decimal) {
	for _, m := range moves {
		units, cash = units.Add(m.units), cash.Add(m.cash)
	}
	return units, cash
}

func tradeIDs(moves []tradeMove) []int64 {
	out := make([]int64, len(moves))
	for i, m := range moves {
		out[i] = m.id
	}
	return out
}

// sure: the cash agrees as well.
func (f tradeFit) sure() bool {
	_, a := tradeTotal(f.lines)
	_, b := tradeTotal(f.entries)
	return sameCash(a, b, len(f.lines)+len(f.entries))
}

func (f tradeFit) has(line int64) bool { return slices.Contains(tradeIDs(f.lines), line) }

func (f tradeFit) overlaps(o tradeFit) bool {
	shared := func(a, b []tradeMove) bool {
		return slices.ContainsFunc(a, func(m tradeMove) bool { return slices.Contains(tradeIDs(b), m.id) })
	}
	return shared(f.lines, o.lines) || shared(f.entries, o.entries)
}

// tradeFits compares, for each day and direction, all the lines with all the
// entries, then one line with all the entries and all the lines with one entry.
// Those whose cash agrees go first. Two single trades are not a total.
func tradeFits(lines, entries []tradeMove) []tradeFit {
	var out []tradeFit
	add := func(lines, entries []tradeMove) {
		a, _ := tradeTotal(lines)
		b, _ := tradeTotal(entries)
		if len(lines) > 0 && len(entries) > 0 && len(lines)+len(entries) > 2 && a.Equal(b) {
			out = append(out, tradeFit{lines, entries})
		}
	}
	for i, m := range lines {
		if slices.ContainsFunc(lines[:i], m.beside) {
			continue
		}
		group := slices.DeleteFunc(slices.Clone(lines), func(o tradeMove) bool { return !m.beside(o) })
		against := slices.DeleteFunc(slices.Clone(entries), func(o tradeMove) bool { return !m.beside(o) })
		add(group, against)
		if len(group) > 1 {
			for _, l := range group {
				add([]tradeMove{l}, against)
			}
		}
		if len(against) > 1 {
			for _, e := range against {
				add(group, []tradeMove{e})
			}
		}
	}
	slices.SortStableFunc(out, func(a, b tradeFit) int {
		rank := func(f tradeFit) int {
			if f.sure() {
				return 0
			}
			return 1
		}
		return cmp.Compare(rank(a), rank(b))
	})
	return out
}

// matchTradeTotals settles what tradeFits found. open is what the owner has to
// decide, because the units agree and the cash does not.
func matchTradeTotals(lines, entries []tradeMove) (sure, open []tradeFit) {
	for _, f := range tradeFits(lines, entries) {
		switch {
		case slices.ContainsFunc(sure, f.overlaps):
		case f.sure():
			sure = append(sure, f)
		default:
			open = append(open, f)
		}
	}
	return sure, open
}

// partTrades finds the lines of which the entries are only some of the parts: a
// source can start in the middle of an order. A day has to have one line and
// some entries left, and those have to be at the price of the line.
func partTrades(lines, entries []tradeMove) []tradeFit {
	var out []tradeFit
	for i, l := range lines {
		beside := func(o tradeMove) bool { return l.beside(o) }
		if slices.ContainsFunc(lines[:i], beside) || slices.ContainsFunc(lines[i+1:], beside) {
			continue
		}
		parts := slices.DeleteFunc(slices.Clone(entries), func(o tradeMove) bool { return !l.beside(o) })
		units, cash := tradeTotal(parts)
		if len(parts) > 0 && units.Abs().LessThan(l.units.Abs()) && sameCash(l.cash.Mul(units).Div(l.units), cash, 1+len(parts)) {
			out = append(out, tradeFit{[]tradeMove{l}, parts})
		}
	}
	return out
}

// trades lists the trades of an asset that are in the ledger, by security leg.
func (b accountBook) trades(asset int64, keep func(model.Transaction) bool) []tradeMove {
	var out []tradeMove
	for _, t := range b.Rows {
		if t.AssetID != asset || t.Kind != model.KindTradeLeg || t.TransferPairID == nil || t.Pending || !keep(t) {
			continue
		}
		if cash := b.row(*t.TransferPairID); cash != nil {
			out = append(out, tradeMove{t.ID, calendarDay(t.TransactionDate), t.Amount, cash.Amount})
		}
	}
	return out
}

// tradeCandidate is what the owner can choose for the lines of a total.
func (b accountBook) tradeCandidate(f tradeFit) Candidate {
	units, cash := tradeTotal(f.entries)
	first := b.row(f.entries[0].id)
	c := Candidate{ID: first.ID, Source: first.Source, Description: first.Description, Cash: &cash, Day: f.entries[0].day.Format(time.DateOnly), Total: &units}
	if len(f.entries) > 1 {
		c.Entries = tradeIDs(f.entries)
	}
	return c
}

// matchTrades settles the trades of a file that no single entry matches but a
// total does. An owner's choice for one line decides for all lines of its total.
func (b accountBook) matchTrades(lines []importLine, which []int, used map[int64]bool, matches map[int]int64) {
	moves := map[int64][]tradeMove{}
	var assets []int64
	single := map[int64]bool{}
	for _, i := range which {
		l := &lines[i]
		if l.row.Cash == nil || l.asset == 0 || l.result.Match > 0 || l.result.Status == ImportReviewRow || matches[l.row.Line] < 0 {
			continue
		}
		// Units that one entry has are a question about that entry alone.
		asked := false
		for _, c := range l.result.Candidates {
			if !used[c.ID] {
				single[c.ID], asked = true, true
			}
		}
		if asked {
			continue
		}
		if moves[l.asset] == nil {
			assets = append(assets, l.asset)
		}
		moves[l.asset] = append(moves[l.asset], tradeMove{int64(i), calendarDay(l.row.Date), l.row.Amount, *l.row.Cash})
	}
	for _, asset := range assets {
		show := func(f tradeFit) {
			var together []int
			for _, m := range f.lines {
				together = append(together, lines[m.id].row.Line)
			}
			for _, m := range f.lines {
				r := &lines[m.id].result
				r.Candidates, r.Together = append(r.Candidates, b.tradeCandidate(f)), together
			}
		}
		link := func(f tradeFit) {
			show(f)
			for _, m := range f.entries {
				used[m.id] = true
			}
			for _, m := range f.lines {
				l := &lines[m.id]
				l.result.Status, l.result.Match = ImportDuplicate, f.entries[0].id
				l.evidence.TransactionID, l.evidence.Reason = &l.result.Match, model.SourceTotal
				if len(f.entries) > 1 {
					l.evidence.TotalOf = tradeIDs(f.entries)
				}
			}
		}
		free := func(t model.Transaction) bool { return !used[t.ID] && !single[t.ID] }
		choice := func(m tradeMove) (int64, bool) {
			id, ok := matches[lines[m.id].row.Line]
			return id, ok
		}
		rest := moves[asset]
		// What the owner chose goes first.
		for _, f := range tradeFits(rest, b.trades(asset, free)) {
			if slices.ContainsFunc(f.lines, func(m tradeMove) bool { id, _ := choice(m); return id == f.entries[0].id }) &&
				!slices.ContainsFunc(f.lines, func(m tradeMove) bool { return lines[m.id].result.Match > 0 }) &&
				!slices.ContainsFunc(f.entries, func(m tradeMove) bool { return used[m.id] }) {
				link(f)
			}
		}
		rest = slices.DeleteFunc(rest, func(m tradeMove) bool { return lines[m.id].result.Match > 0 })
		sure, open := matchTradeTotals(rest, b.trades(asset, free))
		waits := func(f tradeFit) {
			show(f)
			for _, m := range f.entries {
				single[m.id] = true
			}
			for _, m := range f.lines {
				lines[m.id].result.Status, lines[m.id].result.Error = ImportReviewRow, "Check the matching entry"
			}
		}
		for _, f := range sure {
			// The owner put it off.
			if slices.ContainsFunc(f.lines, func(m tradeMove) bool { _, ok := choice(m); return ok }) {
				waits(f)
			} else {
				link(f)
			}
		}
		for _, f := range open {
			waits(f)
		}
		rest = slices.DeleteFunc(rest, func(m tradeMove) bool {
			return lines[m.id].result.Match > 0 || lines[m.id].result.Status == ImportReviewRow
		})
		for _, f := range partTrades(rest, b.trades(asset, free)) {
			if _, ok := choice(f.lines[0]); ok {
				continue
			}
			for _, m := range f.entries {
				used[m.id] = true
			}
			lines[f.lines[0].id].addRest(f.entries)
		}
	}
}

// addRest leaves of a trade what the ledger does not have yet. The record of
// the line keeps what the file says.
func (l *importLine) addRest(entries []tradeMove) {
	units, cash := tradeTotal(entries)
	listed := l.row.Amount
	units, cash = listed.Sub(units), l.row.Cash.Sub(cash)
	l.row.Amount, l.row.Cash, l.tx.Amount = units, &cash, units
	l.result.Amount, l.result.Cash, l.result.Listed = units, &cash, &listed
	l.evidence.Reason, l.evidence.TotalOf = model.SourceTotal, tradeIDs(entries)
}

// tradeChoices lists the totals that a trade of a source that waits, or is
// matched, can be part of. Its lines are records, next to what else waits.
func (b accountBook) tradeChoices(e ActivityEvidence) []tradeFit {
	if e.Original.Cash == nil || e.AssetID == 0 {
		return nil
	}
	var waiting []tradeMove
	used := map[int64]bool{}
	for _, x := range b.Links {
		if x.Source != e.Source || value(x.JobID) != value(e.JobID) || value(x.PlaidItemID) != value(e.PlaidItemID) || x.Outcome == model.SourceCancelled {
			continue
		}
		if x.ID != e.ID && !e.sameTotal(x) && (x.Outcome != model.SourceReview || x.Reason != model.SourceOverlap || x.TransactionID != nil) {
			for _, id := range x.Entries() {
				used[id] = true
			}
		} else if day, err := time.Parse(time.DateOnly, x.BookedDate); err == nil && x.AssetID == e.AssetID && x.Original.Cash != nil {
			waiting = append(waiting, tradeMove{x.ID, day, x.Amount, *x.Original.Cash})
		}
	}
	fits := tradeFits(waiting, b.trades(e.AssetID, func(t model.Transaction) bool {
		return !used[t.ID] && (e.Source != model.SourcePlaid || t.Source != model.SourcePlaid)
	}))
	return slices.DeleteFunc(fits, func(f tradeFit) bool { return !f.has(e.ID) })
}

// ReviewTradeArrivals looks for the entries of files that the trades of one
// poll add up to, after none of them had an entry of its own. It passes the
// index of each that is not one to keep, and returns the indexes of the others.
func ReviewTradeArrivals(ctx context.Context, tx *gorm.DB, arrivals []ShareArrival, keep func(int, *ingestion.ParsedRow) error) ([]int, error) {
	type holding struct{ account, asset int64 }
	groups := map[holding][]tradeMove{}
	var order []holding
	for i, a := range arrivals {
		key := holding{a.Entry.AccountID, a.Entry.AssetID}
		if groups[key] == nil {
			order = append(order, key)
		}
		groups[key] = append(groups[key], tradeMove{int64(i), calendarDay(a.Entry.TransactionDate), a.Entry.Amount, a.Cash.Amount})
	}
	held, books := map[int]bool{}, map[int64]accountBook{}
	for _, key := range order {
		first := arrivals[groups[key][0].id]
		b, ok := books[key.account]
		if !ok {
			var err error
			if b, err = readBook(ctx, tx, first.Entry.UserID, key.account, false); err != nil {
				return nil, err
			}
			books[key.account] = b
		}
		reported := map[int64]bool{}
		for _, e := range b.Links {
			if e.Source != model.SourcePlaid || value(e.PlaidItemID) != value(first.Record.PlaidItemID) || e.Outcome == model.SourceCancelled {
				continue
			}
			for _, id := range e.Entries() {
				reported[id] = true
			}
			if e.Outcome == model.SourceReview && e.TransactionID == nil {
				// It already waits for the owner's word on these.
				for _, c := range e.candidates(b.Rows) {
					reported[c.ID] = true
				}
			}
		}
		sure, open := matchTradeTotals(groups[key], b.trades(key.asset, func(t model.Transaction) bool {
			return t.Source != model.SourcePlaid && !reported[t.ID]
		}))
		for n, f := range slices.Concat(sure, open) {
			for _, m := range f.lines {
				i := int(m.id)
				if held[i] {
					continue
				}
				held[i] = true
				a := arrivals[i]
				input := arrivalRow(a.Record, a.Entry, a.Cash)
				if n < len(sure) {
					if len(f.entries) > 1 {
						a.Record.TotalOf = tradeIDs(f.entries)
					}
					a.hold(input, model.SourceLinked, model.SourceTotal, b.row(f.entries[0].id))
				} else {
					a.hold(input, model.SourceReview, model.SourceOverlap, nil)
				}
				if err := keep(i, &input); err != nil {
					return nil, err
				}
			}
		}
	}
	var book []int
	for i := range arrivals {
		if !held[i] {
			book = append(book, i)
		}
	}
	return book, nil
}
