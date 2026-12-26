package service

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// A stock plan statement prints a release for each grant and the shares
// withheld for tax on lines of their own. A bank can report the same day as
// one movement of all of them. So the lines of a day are compared as a total
// with single movements of a bank, and one by one (ADR 0057).

// shareDayGap is how many days apart two sources can date the same shares.
const shareDayGap = 2

// shareMove is stock that came or went without cash, as one source tells it.
type shareMove struct {
	id     int64
	day    time.Time
	amount decimal.Decimal
}

// shareTotal is the lines that one statement prints for a day, and the
// bank movements with the same total. Only a certain one has a single match
// that no other lines fit as well.
type shareTotal struct {
	day     time.Time
	lines   []shareMove
	total   decimal.Decimal
	bank    []shareMove
	certain bool
}

// The parts of a day that a bank can report: everything, so that withheld
// shares count, or only what arrived or left.
var shareParts = []func(decimal.Decimal) bool{
	func(decimal.Decimal) bool { return true },
	decimal.Decimal.IsPositive,
	decimal.Decimal.IsNegative,
}

func moveIDs(moves []shareMove) []int64 {
	var out []int64
	for _, m := range moves {
		out = append(out, m.id)
	}
	return out
}

func otherMoves(moves []shareMove, not map[int64]bool) []shareMove {
	return slices.DeleteFunc(slices.Clone(moves), func(m shareMove) bool { return not[m.id] })
}

func addMoves(set map[int64]bool, moves []shareMove) {
	for _, m := range moves {
		set[m.id] = true
	}
}

// pairMoves notes the moves that have one of the same day and shares among
// others, each of which counts once, and returns the other of each.
func pairMoves(paired map[int64]bool, moves, others []shareMove) map[int64]int64 {
	pairs := map[int64]int64{}
	others = slices.Clone(others)
	for _, m := range moves {
		i := slices.IndexFunc(others, func(o shareMove) bool { return o.day.Equal(m.day) && o.amount.Equal(m.amount) })
		if i >= 0 && !paired[m.id] {
			paired[m.id], pairs[m.id] = true, others[i].id
			others = slices.Delete(others, i, i+1)
		}
	}
	return pairs
}

// apart is how many days two moves of the same shares are dated apart, or more
// than shareDayGap when they differ in shares.
func (m shareMove) apart(o shareMove) int {
	if !m.amount.Equal(o.amount) {
		return shareDayGap + 1
	}
	return daysBetween(m.day, o.day)
}

func daysBetween(a, b time.Time) int {
	return int(a.Sub(b).Abs().Hours() / 24)
}

// near lists the moves that can be m, and whether all have the same date.
// Those of one date are interchangeable.
func (m shareMove) near(moves []shareMove) ([]shareMove, bool) {
	found := slices.DeleteFunc(slices.Clone(moves), func(o shareMove) bool { return m.apart(o) > shareDayGap })
	return found, !slices.ContainsFunc(found, func(o shareMove) bool { return !o.day.Equal(found[0].day) })
}

// oneByOne says that each line has a free movement of its own a day or two
// apart.
func oneByOne(lines, bank []shareMove, free func(shareMove) bool) bool {
	used := map[int64]bool{}
	return !slices.ContainsFunc(lines, func(m shareMove) bool {
		i := slices.IndexFunc(bank, func(o shareMove) bool { return m.apart(o) <= shareDayGap && !used[o.id] && free(o) })
		if i >= 0 {
			used[bank[i].id] = true
		}
		return i < 0
	})
}

// within says that one total is only a part of the other, so that they do
// not compete for a movement.
func (t shareTotal) within(o shareTotal) bool {
	in := func(a, b []shareMove) bool {
		ids := moveIDs(b)
		return !slices.ContainsFunc(a, func(m shareMove) bool { return !slices.Contains(ids, m.id) })
	}
	return in(t.lines, o.lines) || in(o.lines, t.lines)
}

// matchShareTotals finds the movements of a bank that the lines of statements
// are about. paired are lines that have another entry already.
//
// A day whose lines all pair one by one needs no total. Otherwise the whole day
// is compared, then the lines that do not pair: releases of 10, 6 and 4 are a
// bank's 20 even if it also reports another 4. It never looks for a selection
// of lines that happens to fit. What no total explains is compared line by
// line. Each time the same day goes before a day or two apart, and a movement
// that fits the lines of two days is certain for neither. Lines of two
// statements with the same id are one event.
func matchShareTotals(statements [][]shareMove, paired map[int64]bool, bank []shareMove) []shareTotal {
	lines, all := slices.Concat(statements...), bank
	alone := map[int64]bool{}
	maps.Copy(alone, paired)
	pairs := pairMoves(alone, lines, bank)
	var whole, rest [][]shareMove
	for _, lines := range statements {
		days := map[time.Time][]shareMove{}
		for _, m := range lines {
			days[m.day] = append(days[m.day], m)
		}
		for _, day := range slices.SortedFunc(maps.Keys(days), time.Time.Compare) {
			if left := otherMoves(days[day], alone); len(left) > 0 {
				whole, rest = append(whole, days[day]), append(rest, left)
			}
		}
	}
	var out []shareTotal
	taken, claimed := map[int64]bool{}, map[int64]bool{}
	for _, apart := range [][2]int{{0, 0}, {1, shareDayGap}} {
		// Another day does not take what pairs with a line of its own day.
		sameDay := map[int64]bool{}
		for line, m := range pairs {
			sameDay[m] = apart[0] > 0 && !taken[line]
		}
		free := func(m shareMove) bool { return !claimed[m.id] && !sameDay[m.id] }
		// fits looks for movements that can be these lines together.
		fits := func(lines []shareMove) (t shareTotal) {
			t.lines = lines
			for _, m := range lines {
				t.day, t.total = m.day, t.total.Add(m.amount)
			}
			for _, m := range bank {
				if d := m.apart(shareMove{day: t.day, amount: t.total}); d >= apart[0] && d <= apart[1] && !t.total.IsZero() && free(m) {
					t.bank = append(t.bank, m)
				}
			}
			return t
		}
		sum := func(day []shareMove, part func(decimal.Decimal) bool) shareTotal {
			left := otherMoves(day, taken)
			if apart[0] > 0 && oneByOne(left, bank, free) {
				return shareTotal{}
			}
			t := fits(slices.DeleteFunc(left, func(m shareMove) bool { return !part(m.amount) }))
			if len(t.lines) < 2 {
				return shareTotal{}
			}
			return t
		}
		// rivals adds the lines of any day that want the same movements.
		rivals := func(t shareTotal) []shareTotal {
			all := []shareTotal{t}
			for i := 0; i < len(all); i++ {
				near := func(day []shareMove) bool { return daysBetween(day[0].day, all[i].day) <= 2*apart[1] }
				add := func(o shareTotal) {
					if !slices.ContainsFunc(all, o.within) && slices.ContainsFunc(o.bank, func(m shareMove) bool { return slices.Contains(moveIDs(all[i].bank), m.id) }) {
						all = append(all, o)
					}
				}
				for n := range whole {
					if !near(whole[n]) {
						continue
					}
					for _, part := range shareParts {
						add(sum(whole[n], part))
						add(sum(rest[n], part))
					}
					for _, m := range otherMoves(rest[n], taken) {
						add(fits([]shareMove{m}))
					}
				}
			}
			return all
		}
		for _, days := range [][][]shareMove{whole, rest} {
			for _, part := range shareParts {
				for _, day := range days {
					t := sum(day, part)
					if len(t.bank) == 0 {
						continue
					}
					all := rivals(t)
					for _, o := range all {
						o.certain = len(o.bank) == 1 && len(all) == 1
						addMoves(taken, o.lines)
						addMoves(claimed, o.bank)
						out = append(out, o)
					}
					if out[len(out)-1].certain {
						continue
					}
					// While that is open, so is a movement like one of the
					// lines. It is theirs if the total turns out to be another.
					for _, o := range all {
						for _, m := range o.lines {
							if t := fits([]shareMove{m}); len(t.bank) > 0 && !paired[m.id] {
								addMoves(claimed, t.bank)
								out = append(out, t)
							}
						}
					}
				}
			}
		}
	}

	for id, ok := range paired {
		taken[id] = taken[id] || ok
	}
	pairs = pairMoves(taken, lines, otherMoves(bank, claimed))
	for _, m := range lines {
		if id, ok := pairs[m.id]; ok && !claimed[id] {
			i := slices.IndexFunc(bank, func(o shareMove) bool { return o.id == id })
			claimed[id] = true
			out = append(out, shareTotal{day: m.day, lines: []shareMove{m}, total: m.amount, bank: bank[i : i+1], certain: true})
		}
	}
	lines, bank = otherMoves(lines, taken), otherMoves(bank, claimed)
	for _, m := range lines {
		near, oneDay := m.near(bank)
		if taken[m.id] || len(near) == 0 {
			continue
		}
		taken[m.id] = true
		if oneDay {
			_, oneDay = near[0].near(lines)
		}
		if oneDay {
			// The bank can report fewer of them than there are lines.
			near = otherMoves(near, claimed)
			near = near[:min(1, len(near))]
			addMoves(claimed, near)
		}
		if len(near) > 0 {
			out = append(out, shareTotal{day: m.day, lines: []shareMove{m}, total: m.amount, bank: near, certain: oneDay})
		}
	}
	askUnlessSole(out, whole, all, paired)
	return out
}

// askUnlessSole leaves a match of another day to the owner unless it was the
// only one: its lines fit no other movement, and its movement fits no lines of
// another day. What the same day or another sole match settles does not count.
func askUnlessSole(found []shareTotal, days [][]shareMove, bank []shareMove, paired map[int64]bool) {
	closed, used := maps.Clone(paired), map[int64]bool{}
	if closed == nil {
		closed = map[int64]bool{}
	}
	var open []int
	settle := func(t shareTotal) {
		addMoves(closed, t.lines)
		addMoves(used, t.bank)
	}
	for i, t := range found {
		if t.certain && t.bank[0].day.Equal(t.day) {
			settle(t)
		} else if t.certain {
			open = append(open, i)
		}
	}
	sole := func(t shareTotal) bool {
		m := t.bank[0]
		same := func(lines []shareMove) bool {
			var sum decimal.Decimal
			for _, l := range lines {
				sum = sum.Add(l.amount)
			}
			return sum.Equal(m.amount) && len(otherMoves(lines, closed)) > 0
		}
		if slices.ContainsFunc(bank, func(o shareMove) bool {
			return !used[o.id] && !o.day.Equal(m.day) && o.apart(shareMove{day: t.day, amount: t.total}) <= shareDayGap
		}) {
			return false
		}
		return !slices.ContainsFunc(days, func(day []shareMove) bool {
			if day[0].day.Equal(t.day) || daysBetween(day[0].day, m.day) > shareDayGap {
				return false
			}
			return slices.ContainsFunc(shareParts, func(part func(decimal.Decimal) bool) bool {
				set := slices.DeleteFunc(slices.Clone(day), func(l shareMove) bool { return !part(l.amount) })
				return same(set) || same(otherMoves(set, closed))
			}) || slices.ContainsFunc(day, func(l shareMove) bool { return same([]shareMove{l}) })
		})
	}
	for more := true; more; {
		n := len(open)
		open = slices.DeleteFunc(open, func(i int) bool {
			ok := sole(found[i])
			if ok {
				settle(found[i])
			}
			return ok
		})
		more = len(open) < n
	}
	for _, i := range open {
		found[i].certain = false
	}
}

// shares lists the entries of a stock that moved without cash, from the bank
// or from everything else.
func (b accountBook) shares(asset int64, bank bool, not map[int64]bool) []shareMove {
	var out []shareMove
	for _, t := range b.Rows {
		if t.AssetID == asset && t.Kind == model.KindFlow && !t.Pending && (t.Source == model.SourcePlaid) == bank && !not[t.ID] {
			out = append(out, shareMove{t.ID, calendarDay(t.TransactionDate), t.Amount})
		}
	}
	return out
}

func (b accountBook) bankCandidates(t shareTotal) []Candidate {
	var out []Candidate
	for _, m := range t.bank {
		row := b.row(m.id)
		out = append(out, Candidate{ID: m.id, Source: row.Source, Description: row.Description, Day: m.day.Format(time.DateOnly), Total: &m.amount})
	}
	return out
}

// matchTotals settles the lines of a file that move shares without cash. An
// owner's choice for one line decides for all the lines of its total.
func (b accountBook) matchTotals(lines []importLine, which []int, used map[int64]bool, matches map[int]int64) error {
	assets := map[int64][]shareMove{}
	paired := map[int64]bool{}
	for _, i := range which {
		if l := &lines[i]; l.row.Cash == nil && b.Stocks[l.asset] {
			assets[l.asset] = append(assets[l.asset], shareMove{int64(i), calendarDay(l.row.Date), l.row.Amount})
			paired[int64(i)] = l.result.Match > 0
		}
	}
	for asset, moves := range assets {
		// What another file already recorded needs no total.
		recorded := pairMoves(paired, slices.DeleteFunc(slices.Clone(moves), func(m shareMove) bool {
			choice, explicit := matches[lines[m.id].row.Line]
			return explicit && choice <= 0
		}), b.shares(asset, false, used))
		settled := map[int64]bool{}
		// What the owner decided goes first and leaves less to choose from.
		for _, decided := range []bool{true, false} {
			seen := map[int64]bool{}
			for _, t := range matchShareTotals([][]shareMove{otherMoves(moves, settled)}, paired, b.shares(asset, true, used)) {
				if seen[t.lines[0].id] {
					continue // the choice for its total goes first
				}
				addMoves(seen, t.lines)
				var choice int64
				var together []int
				explicit := false
				for _, m := range t.lines {
					line := lines[m.id].row.Line
					together = append(together, line)
					if c, ok := matches[line]; ok {
						if explicit && c != choice {
							c = 0
						}
						choice, explicit = c, true
					}
				}
				if (explicit && choice != 0) != decided {
					continue
				}
				if !explicit && t.certain {
					choice = t.bank[0].id
				}
				if choice > 0 && !slices.Contains(moveIDs(t.bank), choice) {
					return ErrDifferenceChanged
				}
				addMoves(settled, t.lines)
				for _, m := range t.lines {
					l := &lines[m.id]
					l.result.Candidates, l.result.Together = b.bankCandidates(t), together
					switch {
					case choice > 0:
						used[choice] = true
						l.result.Status, l.result.Match = ImportDuplicate, choice
						l.evidence.TransactionID = &l.result.Match
						if len(t.lines) > 1 {
							l.evidence.Reason = model.SourceTotal
						}
					case choice == 0 && !paired[m.id]:
						l.result.Status, l.result.Error = ImportReviewRow, "Check the matching entry"
					}
				}
			}
		}
		for i, id := range recorded {
			if l := &lines[i]; l.result.Match == 0 {
				used[id] = true
				l.result.Status, l.result.Match = ImportDuplicate, id
				l.evidence.TransactionID = &l.result.Match
			}
		}
	}
	return nil
}

// statementShares lists the lines behind the entries of a stock, by file, for
// a bank connection to compare with, and entries without a file each on their
// own. It leaves out what the connection already reported, but for the single
// entries in open. own are lines that stand behind the bank's own entry.
func (b accountBook) statementShares(asset int64, item *int64, open map[int64]int) (statements [][]shareMove, own map[int64]*ActivityEvidence) {
	reported, known := map[int64]string{}, map[int64]bool{}
	cancelled := map[int64]bool{}
	for _, e := range b.Links {
		if e.Source != model.SourcePlaid {
			continue
		}
		for _, id := range e.Entries() {
			if e.Outcome == model.SourceCancelled {
				cancelled[id] = true
			} else if value(e.PlaidItemID) == value(item) {
				reported[id] = e.Outcome
			}
		}
	}
	jobs := map[int64]int{}
	own = map[int64]*ActivityEvidence{}
	for i := range b.Links {
		e := &b.Links[i]
		if e.JobID == nil || e.TransactionID == nil || e.AssetID != asset || e.Original.Cash != nil || e.Reason == model.SourceTotal || b.row(*e.TransactionID) == nil {
			continue
		}
		id := *e.TransactionID
		known[id] = true
		_, again := open[id]
		switch {
		case reported[id] == model.SourceBooked:
			own[id] = e
		case reported[id] != "" && !again:
			continue
		}
		day, err := time.Parse(time.DateOnly, e.BookedDate)
		if err != nil {
			continue
		}
		n, ok := jobs[*e.JobID]
		if !ok {
			n, statements = len(statements), append(statements, nil)
			jobs[*e.JobID] = n
		}
		statements[n] = append(statements[n], shareMove{id, day, e.Amount})
	}
	for _, m := range slices.Concat(b.shares(asset, false, known), b.shares(asset, true, known)) {
		_, again := open[m.id]
		if (reported[m.id] == "" || again) && (cancelled[m.id] || b.row(m.id).Source != model.SourcePlaid) {
			statements = append(statements, []shareMove{m})
		}
	}
	return statements, own
}

// single says that a bank record of shares matched one entry.
func (e ActivityEvidence) single() bool {
	return e.Source == model.SourcePlaid && e.Outcome == model.SourceLinked && e.TransactionID != nil && len(e.TotalOf) == 0 && e.Original.Cash == nil
}

// waitingTotal finds the records that are decided together with e because
// they are lines of one total, and the entries they could be.
func (b accountBook) waitingTotal(e ActivityEvidence) (map[int64]bool, []Candidate) {
	waits := func(x ActivityEvidence) bool {
		return x.Outcome == model.SourceReview && x.Reason == model.SourceOverlap && x.TransactionID == nil && x.Original.Cash == nil
	}
	if !waits(e) || !b.Stocks[e.AssetID] {
		return nil, nil
	}
	var waiting []shareMove
	used := map[int64]bool{}
	for _, x := range b.Links {
		if x.Source != e.Source || value(x.JobID) != value(e.JobID) || value(x.PlaidItemID) != value(e.PlaidItemID) {
			continue
		}
		for _, id := range x.Entries() {
			used[id] = true
		}
		if day, err := time.Parse(time.DateOnly, x.BookedDate); err == nil && waits(x) && x.AssetID == e.AssetID {
			waiting = append(waiting, shareMove{x.ID, day, x.Amount})
		}
	}
	together := map[int64]bool{}
	var candidates []Candidate
	if e.Source != model.SourcePlaid {
		for _, t := range matchShareTotals([][]shareMove{waiting}, nil, b.shares(e.AssetID, true, used)) {
			if slices.Contains(moveIDs(t.lines), e.ID) {
				addMoves(together, t.lines)
				return together, b.bankCandidates(t)
			}
		}
		return nil, nil
	}
	// A total can also have lines that single movements matched before.
	open, paired := map[int64]int{}, map[int64]bool{}
	for i, x := range b.Links {
		if x.single() && value(x.PlaidItemID) == value(e.PlaidItemID) {
			open[*x.TransactionID], paired[*x.TransactionID] = i, true
			delete(used, *x.TransactionID)
		}
	}
	statements, _ := b.statementShares(e.AssetID, e.PlaidItemID, open)
	for i := range statements {
		statements[i] = otherMoves(statements[i], used)
	}
	for _, t := range matchShareTotals(statements, paired, waiting) {
		if slices.Contains(moveIDs(t.bank), e.ID) {
			together[e.ID] = true
			row := b.row(t.first())
			candidates = append(candidates, Candidate{ID: row.ID, Source: row.Source, Description: row.Description, Day: t.day.Format(time.DateOnly), Total: &t.total, Entries: moveIDs(t.lines)})
		}
	}
	return together, candidates
}

// first is the entry that a bank record of the total names.
func (t shareTotal) first() int64 {
	return t.lines[slices.IndexFunc(t.lines, func(m shareMove) bool { return m.amount.Sign() == t.total.Sign() })].id
}

// ShareArrival is stock that a bank record moved without cash.
type ShareArrival struct {
	Record *model.SourceRecord
	Entry  *model.Transaction
}

// ReviewShareArrivals looks for the entries that the arrivals of one poll are
// about, one by one or as the total of a day. It passes the index of each that
// is not an entry of its own to keep, with the record in Offbook's terms, and
// returns the indexes of the others.
func ReviewShareArrivals(ctx context.Context, tx *gorm.DB, arrivals []ShareArrival, keep func(int, *ingestion.ParsedRow) error) ([]int, error) {
	type holding struct{ user, account, asset int64 }
	groups := map[holding][]int{}
	var order []holding
	for i, a := range arrivals {
		key := holding{a.Entry.UserID, a.Entry.AccountID, a.Entry.AssetID}
		if groups[key] == nil {
			order = append(order, key)
		}
		groups[key] = append(groups[key], i)
	}
	var book []int
	for _, key := range order {
		left := groups[key]
		for freed := true; freed; {
			b, err := readBook(ctx, tx, key.user, key.account, false)
			if err != nil {
				return nil, err
			}
			if left, freed, err = b.reviewShares(ctx, tx, key.user, key.account, arrivals, left, keep); err != nil {
				return nil, err
			}
		}
		book = append(book, left...)
	}
	return book, nil
}

// reviewShares keeps the arrivals of one stock that have an entry or wait for
// the owner, and returns the others. freed says that some of these had an entry
// until another arrival fitted it better, so they have to look again.
func (b accountBook) reviewShares(ctx context.Context, tx *gorm.DB, uid, aid int64, arrivals []ShareArrival, which []int, keep func(int, *ingestion.ParsedRow) error) (left []int, freed bool, err error) {
	var fresh []shareMove
	matched, decided := map[int64]int{}, map[int]*ActivityEvidence{}
	for _, i := range which {
		a := arrivals[i]
		day := calendarDay(a.Entry.TransactionDate)
		prior := b.link(model.SourcePlaid, a.Record.SourceKey)
		printed := slices.ContainsFunc(b.Links, func(e ActivityEvidence) bool {
			return e.Source != model.SourcePlaid && value(e.ReferenceDigest) == checksum(uid, aid, a.Record.SourceKey)
		})
		waits := prior != nil && prior.Outcome == model.SourceReview && prior.Reason == model.SourceOverlap && prior.TransactionID == nil
		switch {
		case !printed && !a.Entry.Pending && (prior == nil || waits):
			fresh = append(fresh, shareMove{int64(i), day, a.Entry.Amount})
		case !printed && prior != nil && prior.Outcome == model.SourceLinked && prior.TransactionID != nil && b.row(*prior.TransactionID) != nil &&
			prior.AssetID == a.Entry.AssetID && prior.Amount.Equal(a.Entry.Amount) && prior.BookedDate == day.Format(time.DateOnly):
			// Once decided it stays, whatever else changed since.
			decided[i] = prior
			if len(prior.TotalOf) == 0 {
				matched[*prior.TransactionID] = i
			}
		default:
			// The bank's own ID, or a record that changed, decides.
			input, err := ReviewProviderActivity(ctx, tx, a.Record, a.Entry, nil, nil)
			if err != nil {
				return nil, false, err
			}
			if input == nil {
				left = append(left, i)
			} else if err := keep(i, input); err != nil {
				return nil, false, err
			}
		}
	}
	held := map[int64]bool{}
	if len(fresh) > 0 {
		statements, own := b.statementShares(arrivals[which[0]].Entry.AssetID, arrivals[which[0]].Record.PlaidItemID, matched)
		paired := map[int64]bool{}
		for _, m := range slices.Concat(statements...) {
			var day time.Time
			if i, ok := matched[m.id]; ok {
				day = arrivals[i].Entry.TransactionDate
			} else if own[m.id] != nil {
				day = b.row(m.id).TransactionDate
			} else {
				continue
			}
			// A movement of another day gives way to one of the same day.
			paired[m.id] = calendarDay(day).Equal(m.day) || !slices.ContainsFunc(fresh, func(o shareMove) bool { return m.apart(o) == 0 })
		}
		for _, t := range matchShareTotals(statements, paired, fresh) {
			if t.certain {
				err := b.separate(ctx, tx, uid, aid, t.lines, own)
				if errors.Is(err, ErrDifferenceChanged) {
					t.certain = false
				} else if err != nil {
					return nil, false, err
				}
			}
			for _, m := range t.bank {
				if held[m.id] {
					continue
				}
				held[m.id] = true
				a := arrivals[m.id]
				input := arrivalRow(a.Record, a.Entry, nil)
				if t.certain {
					reason := ""
					if len(t.lines) > 1 {
						reason, a.Record.TotalOf = model.SourceTotal, moveIDs(t.lines)
					}
					a.hold(input, model.SourceLinked, reason, &model.Transaction{ID: t.first()})
					for _, line := range t.lines {
						if other, ok := matched[line.id]; ok {
							if err := WithdrawProviderEvidence(tx, uid, []int64{aid}, arrivals[other].Record.SourceKey); err != nil {
								return nil, false, err
							}
							delete(decided, other)
							left, freed = append(left, other), true
						}
					}
				} else {
					a.hold(input, model.SourceReview, model.SourceOverlap, nil)
				}
				if err := keep(int(m.id), &input); err != nil {
					return nil, false, err
				}
			}
		}
	}
	for _, m := range otherMoves(fresh, held) {
		left = append(left, int(m.id))
	}
	for i, prior := range decided {
		a := arrivals[i]
		input := arrivalRow(a.Record, a.Entry, nil)
		a.Record.TotalOf = prior.TotalOf
		a.hold(input, model.SourceLinked, prior.Reason, b.row(*prior.TransactionID))
		if err := keep(i, &input); err != nil {
			return nil, false, err
		}
	}
	slices.Sort(left)
	return left, freed, nil
}

// separate gives lines that stand behind an entry of the bank one of their
// own, because the bank's turned out to be other shares.
func (b accountBook) separate(ctx context.Context, tx *gorm.DB, uid, aid int64, lines []shareMove, own map[int64]*ActivityEvidence) error {
	accounts := repository.NewAccountRepository(tx)
	ts := NewTransactionService(repository.NewTransactionRepository(tx), accounts, nil).WithStatementPositions(tx, nil)
	for i, m := range lines {
		e := own[m.id]
		if e == nil {
			continue
		}
		a, err := accounts.GetByID(ctx, uid, aid)
		if err != nil {
			return err
		}
		if err := ts.recordSeparately(ctx, a, b, e); err != nil {
			return err
		}
		lines[i].id = *e.TransactionID
	}
	return nil
}
