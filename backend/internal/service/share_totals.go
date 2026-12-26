package service

import (
	"context"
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
// moved on a day is compared as a total (ADR 0057).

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

// matchShareTotals compares the days of two sources, the same day first. It
// never looks for a selection of lines that happens to fit.
func matchShareTotals(ours, theirs []shareMove) []shareTotal {
	var out []shareTotal
	taken, claimed := map[int64]bool{}, map[int64]bool{}
	for _, apart := range [][2]int{{0, 0}, {1, shareDayGap}} {
		for _, part := range shareParts {
			others := shareGroups(theirs, claimed, part)
			fits := map[time.Time]int{}
			var found []shareTotal
			for _, g := range shareGroups(ours, taken, part) {
				t := shareTotal{shareGroup: g}
				for _, o := range others {
					if d := daysApart([]time.Time{g.day}, []time.Time{o.day}); d >= apart[0] && d <= apart[1] && o.total.Equal(g.total) {
						t.matches = append(t.matches, o)
						fits[o.day]++
					}
				}
				if len(t.matches) > 0 {
					found = append(found, t)
				}
			}
			for _, t := range found {
				t.certain = len(t.matches) == 1 && fits[t.matches[0].day] == 1
				for _, m := range t.moves {
					taken[m.id] = true
				}
				for _, o := range t.matches {
					for _, m := range o.moves {
						claimed[m.id] = true
					}
				}
				out = append(out, t)
			}
		}
	}
	return out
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

// matchTotals settles the lines of a file that no single entry fits. An
// owner's choice for one line decides for all the lines of its total.
func (b accountBook) matchTotals(lines []importLine, rest []int, used map[int64]bool, matches map[int]int64) error {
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
			for _, t := range matchShareTotals(moves, b.shares(asset, true, used)) {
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
	for _, i := range rest {
		if matches[lines[i].row.Line] > 0 && lines[i].result.Match == 0 {
			return ErrDifferenceChanged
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

// bankTotals lists the entries of files that a bank's totals stand for. The
// bank record names one of them, and the others follow from the total. item
// limits it to one connection; nil takes all.
func (b accountBook) bankTotals(item *int64) map[int64]bool {
	sums, exact := map[int64]decimal.Decimal{}, map[int64]bool{}
	for _, e := range b.Links {
		if e.Source != model.SourcePlaid || e.TransactionID == nil || item != nil && (e.PlaidItemID == nil || *e.PlaidItemID != *item) {
			continue
		}
		if e.Outcome == model.SourceLinked && e.Reason == model.SourceTotal {
			sums[*e.TransactionID] = sums[*e.TransactionID].Add(e.Amount)
		} else {
			exact[*e.TransactionID] = true
		}
	}
	out := map[int64]bool{}
	for id, sum := range sums {
		out[id] = true
		first := b.row(id)
		if first == nil || first.Amount.Equal(sum) {
			continue
		}
		day := slices.DeleteFunc(b.shares(first.AssetID, first.Source == model.SourcePlaid, exact), func(m shareMove) bool {
			return !m.day.Equal(calendarDay(first.TransactionDate))
		})
		// Without the exact part, as after the owner changed an amount, the
		// whole day stays together.
		for _, m := range day {
			out[m.id] = true
		}
		for _, part := range shareParts {
			if g := shareGroups(day, nil, part); len(g) == 1 && g[0].total.Equal(sum) {
				for _, m := range day {
					if !part(m.amount) && sums[m.id].IsZero() {
						delete(out, m.id)
					}
				}
				break
			}
		}
	}
	return out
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

// ShareArrival is stock that a bank record moved without cash and that no
// single entry of a file explains.
type ShareArrival struct {
	Record *model.SourceRecord
	Entry  *model.Transaction
}

// ReviewShareTotals looks for entries of files that arrivals of one poll add
// up to, or the other way round. Each result is like that of
// ReviewProviderActivity.
func ReviewShareTotals(ctx context.Context, tx *gorm.DB, arrivals []ShareArrival) ([]*ingestion.ParsedRow, error) {
	held := make([]*ingestion.ParsedRow, len(arrivals))
	type holding struct{ account, asset int64 }
	groups := map[holding][]shareMove{}
	for i, a := range arrivals {
		key := holding{a.Entry.AccountID, a.Entry.AssetID}
		groups[key] = append(groups[key], shareMove{int64(i), calendarDay(a.Entry.TransactionDate), a.Entry.Amount})
	}
	books := map[int64]accountBook{}
	for key, moves := range groups {
		one := arrivals[moves[0].id]
		b, ok := books[key.account]
		if !ok {
			var err error
			if b, err = readBook(ctx, tx, one.Entry.UserID, key.account, false); err != nil {
				return nil, err
			}
			books[key.account] = b
		}
		for _, t := range matchShareTotals(moves, b.shares(key.asset, false, b.claimedBy(one.Record.PlaidItemID))) {
			for _, m := range t.moves {
				a := arrivals[m.id]
				input := arrivalRow(a.Record, a.Entry, nil)
				if t.certain {
					a.hold(input, model.SourceLinked, model.SourceTotal, b.row(t.matches[0].first()))
				} else {
					a.hold(input, model.SourceReview, model.SourceOverlap, nil)
				}
				held[m.id] = &input
			}
		}
	}
	return held, nil
}
