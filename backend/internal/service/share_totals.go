package service

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// A stock plan statement prints a release for each grant and the shares
// withheld for tax on lines of their own. A bank can report the same day as
// one movement of all of them. So when no single entry fits, the stock that
// moved on a day is compared as a total (ADR 0057). One side always counts a
// whole day; the other can be a day or one entry of it.

// shareDayGap is how many days apart two sources can date the same shares.
const shareDayGap = 2

// shareMove is stock that came or went without cash, as one source tells it.
type shareMove struct {
	id     int64
	day    time.Time
	amount decimal.Decimal
}

// shareGroup is what moved on one day on one side.
type shareGroup struct {
	day   time.Time
	moves []shareMove
	total decimal.Decimal
}

// shareTotal is a group and the groups of the other side with the same total.
// Only a certain one has a single match that no other group fits as well.
type shareTotal struct {
	shareGroup
	matches []shareGroup
	certain bool
}

// The parts of a day that can equal a total: everything, so that withheld
// shares count, or only what arrived or left.
var shareParts = []func(decimal.Decimal) bool{
	func(decimal.Decimal) bool { return true },
	decimal.Decimal.IsPositive,
	decimal.Decimal.IsNegative,
}

func shareGroups(moves []shareMove, taken map[int64]bool, part func(decimal.Decimal) bool) []shareGroup {
	days := map[time.Time]*shareGroup{}
	for _, m := range moves {
		if taken[m.id] || !part(m.amount) {
			continue
		}
		if days[m.day] == nil {
			days[m.day] = &shareGroup{day: m.day}
		}
		g := days[m.day]
		g.moves, g.total = append(g.moves, m), g.total.Add(m.amount)
	}
	var out []shareGroup
	for _, g := range days {
		if !g.total.IsZero() {
			out = append(out, *g)
		}
	}
	slices.SortFunc(out, func(a, b shareGroup) int { return a.day.Compare(b.day) })
	return out
}

// shareEntries lists each of the moves as a group of its own.
func shareEntries(moves []shareMove, taken map[int64]bool) []shareGroup {
	var out []shareGroup
	for _, m := range moves {
		if !taken[m.id] {
			out = append(out, shareGroup{m.day, []shareMove{m}, m.amount})
		}
	}
	return out
}

func severalShares(groups []shareGroup) []shareGroup {
	return slices.DeleteFunc(groups, func(g shareGroup) bool { return len(g.moves) == 1 })
}

// matchShareTotals compares the days of two sources, the same day first. It
// never looks for a selection of lines that happens to fit.
func matchShareTotals(ours, theirs []shareMove) []shareTotal {
	var out []shareTotal
	taken, claimed := map[int64]bool{}, map[int64]bool{}
	compare := func(mine, others []shareGroup, near, far int) {
		fits := make([]int, len(others))
		var found []shareTotal
		var last []int
		for _, g := range mine {
			t := shareTotal{shareGroup: g}
			at := 0
			for i, o := range others {
				d := daysApart([]time.Time{g.day}, []time.Time{o.day})
				if d < near || d > far || !o.total.Equal(g.total) || d == 0 && len(g.moves) == 1 && len(o.moves) == 1 {
					continue // two single entries of a day are no total
				}
				t.matches = append(t.matches, o)
				fits[i]++
				at = i
			}
			if len(t.matches) > 0 {
				found, last = append(found, t), append(last, at)
			}
		}
		for i, t := range found {
			t.certain = len(t.matches) == 1 && fits[last[i]] == 1
			for _, id := range t.ids() {
				taken[id] = true
			}
			for _, o := range t.matches {
				for _, id := range o.ids() {
					claimed[id] = true
				}
			}
			out = append(out, t)
		}
	}
	for _, apart := range [][2]int{{0, 0}, {1, shareDayGap}} {
		for _, part := range shareParts {
			compare(shareGroups(ours, taken, part), shareGroups(theirs, claimed, part), apart[0], apart[1])
		}
		for _, part := range shareParts {
			compare(severalShares(shareGroups(ours, taken, part)), shareEntries(theirs, claimed), apart[0], apart[1])
			compare(shareEntries(ours, taken), severalShares(shareGroups(theirs, claimed, part)), apart[0], apart[1])
		}
	}
	return out
}

// totalsBeforeEntries finds the days on which a total has to go before single
// entries. Releases of 10, 6 and 4 are a bank's 20 even if the bank also has
// another 4 that day: with the 4 paired first, neither side adds up any more.
func totalsBeforeEntries(ours, theirs []shareMove) []shareTotal {
	days := map[time.Time][2][]shareMove{}
	for side, moves := range [][]shareMove{ours, theirs} {
		for _, m := range moves {
			d := days[m.day]
			d[side] = append(d[side], m)
			days[m.day] = d
		}
	}
	var out []shareTotal
	for _, day := range slices.SortedFunc(maps.Keys(days), time.Time.Compare) {
		mine, others := days[day][0], days[day][1]
		left, right := unpairedShares(mine, others)
		if len(left) == len(mine) {
			continue // no single entry fits
		}
		explained := map[int64]bool{}
		counted := map[int64]bool{}
		for _, t := range matchShareTotals(left, right) {
			for _, id := range t.ids() {
				explained[id] = true
			}
			for _, o := range t.matches {
				for _, id := range o.ids() {
					counted[id] = true
				}
			}
		}
		if len(explained) < len(left) && len(counted) < len(right) {
			out = append(out, matchShareTotals(mine, others)...)
		}
	}
	return out
}

// unpairedShares leaves out what has an entry of the same amount.
func unpairedShares(ours, theirs []shareMove) (left, right []shareMove) {
	right = slices.Clone(theirs)
	for _, m := range ours {
		if i := slices.IndexFunc(right, func(o shareMove) bool { return o.amount.Equal(m.amount) }); i >= 0 {
			right = slices.Delete(right, i, i+1)
		} else {
			left = append(left, m)
		}
	}
	return left, right
}

// first is the entry that a record of the whole group points to.
func (g shareGroup) first() int64 {
	i := slices.IndexFunc(g.moves, func(m shareMove) bool { return m.amount.Sign() == g.total.Sign() })
	return g.moves[i].id
}

func (g shareGroup) ids() []int64 {
	var out []int64
	for _, m := range g.moves {
		out = append(out, m.id)
	}
	return out
}

// shares lists the entries of a stock that moved without cash, from the bank
// or from everything else.
func (b accountBook) shares(asset int64, bank bool, not map[int64]bool) []shareMove {
	if !b.Stocks[asset] {
		return nil
	}
	var out []shareMove
	for _, t := range b.Rows {
		if t.AssetID == asset && t.Kind == model.KindFlow && !t.Pending && (t.Source == model.SourcePlaid) == bank && !not[t.ID] {
			out = append(out, shareMove{t.ID, calendarDay(t.TransactionDate), t.Amount})
		}
	}
	return out
}

// candidate offers a group as one choice.
func (b accountBook) candidate(g shareGroup) Candidate {
	t := b.row(g.first())
	c := Candidate{ID: t.ID, Source: t.Source, Description: t.Description, Day: g.day.Format(time.DateOnly), Total: &g.total}
	if len(g.moves) > 1 {
		c.Entries = g.ids()
	}
	return c
}

// matchTotals settles the lines of a file that find finds in a total. An
// owner's choice for one line decides for all the lines of its total.
func (b accountBook) matchTotals(lines []importLine, rest []int, used map[int64]bool, matches map[int]int64, find func(ours, theirs []shareMove) []shareTotal) error {
	assets := map[int64][]shareMove{}
	for _, i := range rest {
		if l := &lines[i]; l.result.Match == 0 && l.row.Cash == nil && b.Stocks[l.asset] {
			assets[l.asset] = append(assets[l.asset], shareMove{int64(i), calendarDay(l.row.Date), l.row.Amount})
		}
	}
	for asset, moves := range assets {
		// What the owner decided goes first and leaves less to choose from.
		for _, decided := range []bool{true, false} {
			settled := func(m shareMove) bool { return lines[m.id].result.Match > 0 || len(lines[m.id].result.Together) > 0 }
			moves = slices.DeleteFunc(moves, settled)
			for _, t := range find(moves, b.shares(asset, true, used)) {
				var choice int64
				explicit := false
				for _, m := range t.moves {
					if c, ok := matches[lines[m.id].row.Line]; ok {
						if explicit && c != choice {
							c = 0
						}
						choice, explicit = c, true
					}
				}
				if (explicit && choice != 0) != decided {
					continue
				}
				var together []int
				for _, m := range t.moves {
					together = append(together, lines[m.id].row.Line)
				}
				var candidates []Candidate
				var match *shareGroup
				for i, g := range t.matches {
					candidates = append(candidates, b.candidate(g))
					if g.first() == choice || !explicit && t.certain {
						match = &t.matches[i]
					}
				}
				if choice > 0 && match == nil {
					return ErrDifferenceChanged
				}
				for _, m := range t.moves {
					l := &lines[m.id]
					l.result.Candidates, l.result.Together = candidates, together
					switch {
					case match != nil:
						l.result.Status, l.result.Match = ImportDuplicate, match.first()
						l.evidence.TransactionID, l.evidence.Reason = &l.result.Match, model.SourceTotal
					case choice == 0:
						l.result.Status, l.result.Error = ImportReviewRow, "Check the matching entry"
					}
				}
				if match != nil {
					for _, id := range match.ids() {
						used[id] = true
					}
				}
			}
		}
	}
	return nil
}

// entries are the ones that the match of a line stands for.
func (r ImportRowResult) entries() []int64 {
	for _, c := range r.Candidates {
		if c.ID == r.Match && len(c.Entries) > 0 {
			return c.Entries
		}
	}
	return []int64{r.Match}
}

// bankTotals lists the entries of files that a bank's totals stand for. item
// limits it to one connection; nil takes all.
func (b accountBook) bankTotals(item *int64) map[int64]bool {
	return b.totals(func(e ActivityEvidence) (int64, bool) {
		return value(e.PlaidItemID), e.Source == model.SourcePlaid && (item == nil || value(e.PlaidItemID) == *item)
	})
}

// fileTotals lists the entries of banks that the totals of files stand for.
func (b accountBook) fileTotals() map[int64]bool {
	return b.totals(func(e ActivityEvidence) (int64, bool) { return value(e.JobID), e.Source != model.SourcePlaid })
}

// totals lists the entries that totals stand for. A record names one of them,
// and the others follow from the amounts of the day. from says which records
// count and which connection or file each came from: two files can show the
// same total.
func (b accountBook) totals(from func(ActivityEvidence) (int64, bool)) map[int64]bool {
	sums, exact := map[int64]map[int64]decimal.Decimal{}, map[int64]map[int64]bool{}
	for _, e := range b.Links {
		origin, ok := from(e)
		if !ok || e.TransactionID == nil {
			continue
		}
		if sums[origin] == nil {
			sums[origin], exact[origin] = map[int64]decimal.Decimal{}, map[int64]bool{}
		}
		if e.Outcome == model.SourceLinked && e.Reason == model.SourceTotal {
			sums[origin][*e.TransactionID] = sums[origin][*e.TransactionID].Add(e.Amount)
		} else {
			exact[origin][*e.TransactionID] = true
		}
	}
	out := map[int64]bool{}
	for origin := range sums {
		for id, sum := range sums[origin] {
			for _, id := range b.entriesOf(id, sum, sums[origin], exact[origin]) {
				out[id] = true
			}
		}
	}
	return out
}

// entriesOf finds the entries that a total stands for, given one of them, the
// other totals and the entries that have a record of their own.
func (b accountBook) entriesOf(id int64, sum decimal.Decimal, totals map[int64]decimal.Decimal, exact map[int64]bool) []int64 {
	first := b.row(id)
	if first == nil || first.Amount.Equal(sum) {
		return []int64{id}
	}
	day := slices.DeleteFunc(b.shares(first.AssetID, first.Source == model.SourcePlaid, exact), func(m shareMove) bool {
		_, other := totals[m.id]
		return !m.day.Equal(calendarDay(first.TransactionDate)) || m.id != id && other
	})
	for _, part := range shareParts {
		if g := shareGroups(day, nil, part); len(g) == 1 && g[0].total.Equal(sum) {
			return g[0].ids()
		}
	}
	// Without the exact part, as after the owner changed an amount, the whole
	// day stays together.
	return append(shareGroup{moves: day}.ids(), id)
}

// waitingTotal finds the records that wait together with e and add up to
// what the other side reports, and the entries they could be.
func (b accountBook) waitingTotal(e ActivityEvidence) (map[int64]bool, []Candidate) {
	waits := func(x ActivityEvidence) bool {
		return x.Outcome == model.SourceReview && x.Reason == model.SourceOverlap && x.TransactionID == nil && x.Original.Cash == nil
	}
	if !waits(e) || !b.Stocks[e.AssetID] {
		return nil, nil
	}
	bank := e.Source == model.SourcePlaid
	var taken map[int64]bool
	if bank {
		taken = b.claimedBy(e.PlaidItemID)
	}
	var moves []shareMove
	for _, x := range b.Links {
		if day, err := time.Parse(time.DateOnly, x.BookedDate); err == nil && waits(x) && x.AssetID == e.AssetID && x.Source == e.Source &&
			value(x.JobID) == value(e.JobID) && value(x.PlaidItemID) == value(e.PlaidItemID) {
			moves = append(moves, shareMove{x.ID, day, x.Amount})
		}
	}
	for _, t := range matchShareTotals(moves, b.shares(e.AssetID, !bank, taken)) {
		if !slices.Contains(t.ids(), e.ID) {
			continue
		}
		together := map[int64]bool{}
		for _, id := range t.ids() {
			together[id] = true
		}
		var candidates []Candidate
		for _, g := range t.matches {
			candidates = append(candidates, b.candidate(g))
		}
		return together, candidates
	}
	return nil, nil
}

// claimedBy lists the entries a bank connection already reported.
func (b accountBook) claimedBy(item *int64) map[int64]bool {
	out := b.bankTotals(item)
	for _, e := range b.Links {
		if e.Source == model.SourcePlaid && e.TransactionID != nil && value(e.PlaidItemID) == value(item) {
			out[*e.TransactionID] = true
		}
	}
	return out
}

// ShareArrival is stock that a bank record moved without cash.
type ShareArrival struct {
	Record *model.SourceRecord
	Entry  *model.Transaction
}

// ReviewShareArrivals looks for the entries of files that the arrivals of one
// poll are about, one by one and as totals of a day, whichever explains the
// day. It passes the index of each that is not an entry of its own to keep,
// with the record in Offbook's terms, and returns the indexes of the others.
func ReviewShareArrivals(ctx context.Context, tx *gorm.DB, arrivals []ShareArrival, keep func(int, *ingestion.ParsedRow) error) ([]int, error) {
	type holding struct{ account, asset int64 }
	groups := map[holding][]int{}
	var order []holding
	for i, a := range arrivals {
		key := holding{a.Entry.AccountID, a.Entry.AssetID}
		if groups[key] == nil {
			order = append(order, key)
		}
		groups[key] = append(groups[key], i)
	}
	var book []int
	for _, key := range order {
		open := groups[key]
		uid, item := arrivals[open[0]].Entry.UserID, arrivals[open[0]].Record.PlaidItemID
		moves := func(which []int) (out []shareMove) {
			for _, i := range which {
				out = append(out, shareMove{int64(i), calendarDay(arrivals[i].Entry.TransactionDate), arrivals[i].Entry.Amount})
			}
			return out
		}
		settled := map[int]bool{}
		settle := func(b accountBook, totals []shareTotal) error {
			for _, t := range totals {
				for _, id := range t.ids() {
					a := arrivals[id]
					input := arrivalRow(a.Record, a.Entry, nil)
					if t.certain {
						a.hold(input, model.SourceLinked, model.SourceTotal, b.row(t.matches[0].first()))
					} else {
						a.hold(input, model.SourceReview, model.SourceOverlap, nil)
					}
					if err := keep(int(id), &input); err != nil {
						return err
					}
					settled[int(id)] = true
				}
			}
			open = slices.DeleteFunc(open, func(i int) bool { return settled[i] })
			return nil
		}

		b, err := readBook(ctx, tx, uid, key.account, false)
		if err != nil {
			return nil, err
		}
		// A record that an earlier poll matched with a single entry can turn
		// out to be extra once the total arrives.
		matched, fresh, claimed := map[int]int64{}, []int{}, b.claimedBy(item)
		for _, i := range open {
			ref := arrivals[i].Record.SourceKey
			prior := b.link(model.SourcePlaid, ref)
			switch {
			case slices.ContainsFunc(b.Links, func(e ActivityEvidence) bool {
				return e.Source != model.SourcePlaid && value(e.ReferenceDigest) == checksum(uid, key.account, ref)
			}): // a file prints its ID
			case prior == nil:
				fresh = append(fresh, i)
			case prior.Outcome == model.SourceLinked && prior.Reason == "" && prior.TransactionID != nil && prior.Amount.Equal(arrivals[i].Entry.Amount):
				matched[i] = *prior.TransactionID
				fresh = append(fresh, i)
				delete(claimed, *prior.TransactionID)
			}
		}
		first := totalsBeforeEntries(moves(fresh), b.shares(key.asset, false, claimed))
		if err := settle(b, first); err != nil {
			return nil, err
		}
		for _, t := range first {
			for _, o := range t.matches {
				for i, id := range matched {
					if t.certain && !settled[i] && slices.Contains(o.ids(), id) {
						if err := WithdrawProviderEvidence(tx, uid, []int64{key.account}, arrivals[i].Record.SourceKey); err != nil {
							return nil, err
						}
					}
				}
			}
		}
		for _, i := range open {
			held, err := ReviewProviderActivity(ctx, tx, arrivals[i].Record, arrivals[i].Entry, nil, nil)
			if err != nil {
				return nil, err
			}
			if held != nil {
				if err := keep(i, held); err != nil {
					return nil, err
				}
				settled[i] = true
			}
		}
		open = slices.DeleteFunc(open, func(i int) bool { return settled[i] })
		if len(open) == 0 {
			continue
		}
		if b, err = readBook(ctx, tx, uid, key.account, false); err != nil {
			return nil, err
		}
		if err := settle(b, matchShareTotals(moves(open), b.shares(key.asset, false, b.claimedBy(item)))); err != nil {
			return nil, err
		}
		book = append(book, open...)
	}
	return book, nil
}
