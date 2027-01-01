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
// one movement of all of them. So the lines of a day are also compared as a
// total with single movements of a bank (ADR 0057).

// shareDayGap is how many days apart two sources can date the same shares.
const shareDayGap = 2

// shareMove is stock that came or went without cash, as one source tells it.
type shareMove struct {
	id     int64
	day    time.Time
	amount decimal.Decimal
}

// shareFit is what a movement of a bank can be about: a day of a statement,
// what only arrived or left on it, or one of its lines. A lower rank goes
// first.
type shareFit struct {
	bank  shareMove
	lines []shareMove
	rank  int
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

const lineRank = 6

func (f shareFit) day() time.Time { return f.lines[0].day }

func (f shareFit) sameDay() bool { return f.day().Equal(f.bank.day) }

func (f shareFit) has(line int64) bool { return slices.Contains(moveIDs(f.lines), line) }

func (f shareFit) hits(set map[int64]bool) bool {
	return slices.ContainsFunc(f.lines, func(m shareMove) bool { return set[m.id] })
}

// shareFits lists all that each movement can be, up to two days apart. paired
// are lines that have another entry already, so none is compared by itself.
// Without those and what pairs on its own day, the rest of a day is a total
// too. It never looks for a selection of lines that happens to fit. Lines of
// two statements with the same id are one event.
func shareFits(statements [][]shareMove, paired map[int64]bool, bank []shareMove) []shareFit {
	alone := map[int64]bool{}
	maps.Copy(alone, paired)
	pairMoves(alone, slices.Concat(statements...), bank)
	var out []shareFit
	for _, m := range bank {
		of := len(out)
		add := func(rank int, lines []shareMove) {
			var total decimal.Decimal
			for _, l := range lines {
				total = total.Add(l.amount)
			}
			if !total.IsZero() && total.Equal(m.amount) && len(otherMoves(lines, paired)) > 0 &&
				!slices.ContainsFunc(out[of:], func(o shareFit) bool { return slices.Equal(moveIDs(o.lines), moveIDs(lines)) }) {
				out = append(out, shareFit{m, lines, rank})
			}
		}
		for _, all := range statements {
			for apart := -shareDayGap; apart <= shareDayGap; apart++ {
				day := m.day.AddDate(0, 0, apart)
				lines := slices.DeleteFunc(slices.Clone(all), func(l shareMove) bool { return !l.day.Equal(day) })
				for i, set := range [][]shareMove{lines, otherMoves(lines, alone)} {
					for n, part := range shareParts {
						add(3*i+n, slices.DeleteFunc(slices.Clone(set), func(l shareMove) bool { return !part(l.amount) }))
					}
				}
				for _, l := range otherMoves(lines, paired) {
					add(lineRank, []shareMove{l})
				}
			}
		}
	}
	return out
}

// matchShareTotals compares each day of a statement with single movements of
// a bank. sure are the matches, without lines that pair on their own day.
// open is what the owner has to decide: whatever else could be the same
// event (ADR 0057).
//
// A day whose lines all pair with the same day needs nothing else. Then whole
// days go before parts of them, and the same day before another one: releases
// of 10, 6 and 4 are a bank's 20 even if it also reports another 4. A
// movement that fits two days is never sure.
func matchShareTotals(statements [][]shareMove, paired map[int64]bool, bank []shareMove) (sure, open []shareFit) {
	alone, taken, claimed := map[int64]bool{}, map[int64]bool{}, map[int64]bool{}
	maps.Copy(alone, paired)
	pairs := pairMoves(alone, slices.Concat(statements...), bank)
	for _, lines := range statements {
		for _, l := range lines {
			if !slices.ContainsFunc(lines, func(o shareMove) bool { return o.day.Equal(l.day) && !alone[o.id] }) {
				taken[l.id] = true
				if m, ok := pairs[l.id]; ok {
					claimed[m] = true
				}
			}
		}
	}
	gone := func(f shareFit) bool { return claimed[f.bank.id] || f.hits(taken) }
	fits := slices.DeleteFunc(shareFits(statements, paired, bank), gone)
	twoDays := func(m int64) bool {
		i := slices.IndexFunc(fits, func(f shareFit) bool { return f.bank.id == m })
		return slices.ContainsFunc(fits, func(f shareFit) bool { return f.bank.id == m && !f.day().Equal(fits[i].day()) })
	}
	// What more than one can take is not free for a lower rank.
	unsure := map[int64]bool{}
	for step := range 2 * lineRank {
		free := slices.DeleteFunc(slices.Clone(fits), func(f shareFit) bool {
			return f.rank != step%lineRank || f.sameDay() != (step < lineRank) || f.sameDay() && len(f.lines) == 1 || gone(f) || f.hits(unsure)
		})
		for i, f := range free {
			if twoDays(f.bank.id) || slices.ContainsFunc(slices.Concat(free[:i], free[i+1:]), func(o shareFit) bool {
				return o.bank.id == f.bank.id || slices.ContainsFunc(o.lines, func(l shareMove) bool { return f.has(l.id) })
			}) {
				addMoves(unsure, f.lines)
				continue
			}
			sure = append(sure, f)
			addMoves(taken, f.lines)
			claimed[f.bank.id] = true
		}
	}
	// A line that pairs on its own day can still be part of a total that the
	// owner has to decide. Then both wait.
	maps.DeleteFunc(pairs, func(l, m int64) bool {
		return taken[l] || claimed[m] || twoDays(m) || slices.ContainsFunc(fits, func(f shareFit) bool { return len(f.lines) > 1 && f.has(l) && !gone(f) })
	})
	for l, m := range pairs {
		taken[l], claimed[m] = true, true
	}
	return sure, slices.DeleteFunc(fits, gone)
}

// shares lists the entries of a stock that moved without cash, from the bank
// or from everything else.
func (b accountBook) shares(asset int64, bank bool, not map[int64]bool) []shareMove {
	var out []shareMove
	for _, t := range b.Rows {
		if t.AssetID == asset && t.Kind == model.KindFlow && listable(&t) && !t.Pending && (t.Source == model.SourcePlaid) == bank && !not[t.ID] {
			out = append(out, shareMove{t.ID, calendarDay(t.TransactionDate), t.Amount})
		}
	}
	return out
}

// shareCandidates lists what the owner can choose for a line, or for a
// movement of the bank.
func (b accountBook) shareCandidates(fits []shareFit, bank bool) (out []Candidate) {
	for _, f := range fits {
		c := Candidate{ID: f.bank.id, Day: f.bank.day.Format(time.DateOnly), Total: &f.bank.amount}
		if bank {
			c.ID, c.Day, c.Entries = f.first(), f.day().Format(time.DateOnly), moveIDs(f.lines)
		}
		if row := b.row(c.ID); !slices.ContainsFunc(out, func(o Candidate) bool { return o.ID == c.ID }) {
			c.Source, c.Description = row.Source, row.Description
			out = append(out, c)
		}
	}
	return out
}

func fitsOf(fits []shareFit, line int64) []shareFit {
	return slices.DeleteFunc(slices.Clone(fits), func(f shareFit) bool { return !f.has(line) })
}

// together are the lines that can only be the same totals as this one, so one
// choice is enough for all.
func together(fits []shareFit, line int64) (out []int64) {
	same := func(a, b shareFit) bool {
		return a.bank.id == b.bank.id && slices.Equal(moveIDs(a.lines), moveIDs(b.lines))
	}
	own := fitsOf(fits, line)
	for _, f := range own {
		for _, l := range f.lines {
			if !slices.Contains(out, l.id) && slices.EqualFunc(fitsOf(fits, l.id), own, same) {
				out = append(out, l.id)
			}
		}
	}
	return out
}

// matchTotals settles the lines of a file that are about a bank entry. An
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
		pairMoves(paired, moves, b.shares(asset, false, used))
		settled := map[int64]bool{}
		all := shareFits([][]shareMove{moves}, paired, b.shares(asset, true, used))
		show := func(id int64, fits []shareFit, group []int64) {
			r := &lines[id].result
			r.Candidates, r.Together = b.shareCandidates(fits, false), nil
			for _, l := range group {
				r.Together = append(r.Together, lines[l].row.Line)
			}
		}
		link := func(f shareFit) {
			used[f.bank.id] = true
			addMoves(settled, f.lines)
			for _, m := range f.lines {
				l := &lines[m.id]
				l.result.Status, l.result.Match = ImportDuplicate, f.bank.id
				l.evidence.TransactionID = &l.result.Match
				if len(f.lines) > 1 {
					l.evidence.Reason = model.SourceTotal
				}
			}
		}
		// What the owner decided goes first and leaves less to choose from.
		for _, matching := range []bool{true, false} {
			for _, m := range moves {
				choice, explicit := matches[lines[m.id].row.Line]
				fits := fitsOf(all, m.id)
				if !explicit || settled[m.id] || (choice > 0) != matching {
					continue
				}
				if choice > 0 {
					i := slices.IndexFunc(fits, func(f shareFit) bool { return f.bank.id == choice })
					if i < 0 || used[choice] || fits[i].hits(settled) {
						return ErrDifferenceChanged
					}
					link(fits[i])
				} else if settled[m.id] = true; choice == 0 && len(fits) > 0 {
					lines[m.id].result.Status, lines[m.id].result.Error = ImportReviewRow, "Check the matching entry"
				}
			}
		}
		for id := range settled {
			if fits := fitsOf(all, id); len(fits) > 0 {
				show(id, fits, together(all, id))
			}
		}
		sure, open := matchShareTotals([][]shareMove{otherMoves(moves, settled)}, paired, b.shares(asset, true, used))
		for _, f := range sure {
			link(f)
			for _, m := range f.lines {
				show(m.id, []shareFit{f}, moveIDs(f.lines))
			}
		}
		for _, m := range moves {
			if fits := fitsOf(open, m.id); len(fits) > 0 && !paired[m.id] {
				lines[m.id].result.Status, lines[m.id].result.Error = ImportReviewRow, "Check the matching entry"
				show(m.id, fits, together(open, m.id))
			}
		}
	}
	return nil
}

// statementShares lists the lines behind the entries of a stock, by file, for
// a bank connection to compare its totals with. It leaves out what the
// connection already reported, but for the single entries in open, which it
// can match again. own are lines that stand behind the bank's own entry.
func (b accountBook) statementShares(asset int64, item *int64, open map[int64]int) (statements [][]shareMove, own map[int64]*ActivityEvidence) {
	reported := map[int64]string{}
	for _, e := range b.Links {
		if e.Source == model.SourcePlaid && value(e.PlaidItemID) == value(item) && e.Outcome != model.SourceCancelled {
			for _, id := range e.Entries() {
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
	return statements, own
}

// sameTotal: x is another line of the file that was matched together with e.
func (e ActivityEvidence) sameTotal(x ActivityEvidence) bool {
	return e.TransactionID != nil && e.Reason == model.SourceTotal && x.Reason == model.SourceTotal && value(x.TransactionID) == *e.TransactionID &&
		x.Source == e.Source && value(x.JobID) == value(e.JobID)
}

// shareChoices lists what a record that waits or is matched can be, next to
// what else waits. Its lines are records of a file, or entries if the record
// is of a bank.
func (b accountBook) shareChoices(e ActivityEvidence) []shareFit {
	mine := func(x ActivityEvidence) bool {
		return x.ID == e.ID || e.sameTotal(x) ||
			x.Outcome == model.SourceReview && x.Reason == model.SourceOverlap && x.TransactionID == nil
	}
	if !b.Stocks[e.AssetID] || e.Original.Cash != nil || e.Amount.IsZero() {
		return nil
	}
	var waiting []shareMove
	used := map[int64]bool{}
	for _, x := range b.Links {
		if x.Source != e.Source || value(x.JobID) != value(e.JobID) || value(x.PlaidItemID) != value(e.PlaidItemID) {
			continue
		}
		if !mine(x) {
			for _, id := range x.Entries() {
				used[id] = true
			}
		} else if day, err := time.Parse(time.DateOnly, x.BookedDate); err == nil && x.AssetID == e.AssetID && x.Original.Cash == nil {
			waiting = append(waiting, shareMove{x.ID, day, x.Amount})
		}
	}
	if e.Source != model.SourcePlaid {
		return shareFits([][]shareMove{waiting}, nil, b.shares(e.AssetID, true, used))
	}
	open := map[int64]int{}
	for _, id := range e.Entries() {
		open[id] = 0
	}
	statements, _ := b.statementShares(e.AssetID, e.PlaidItemID, open)
	for i := range statements {
		statements[i] = otherMoves(statements[i], used)
	}
	return shareFits(statements, nil, slices.DeleteFunc(waiting, func(m shareMove) bool { return m.id != e.ID }))
}

// first is the entry that a bank record of the total names.
func (f shareFit) first() int64 {
	return f.lines[slices.IndexFunc(f.lines, func(m shareMove) bool { return m.amount.Sign() == f.bank.amount.Sign() })].id
}

// ShareArrival is a security that a bank record moved. Cash is the other side
// of a trade.
type ShareArrival struct {
	Record *model.SourceRecord
	Entry  *model.Transaction
	Cash   *model.Transaction
}

// ReviewShareArrivals looks for the entries of files that the arrivals of one
// poll are about, one by one or as the total of a day. It passes the index of
// each that is not an entry of its own to keep, with the record in Offbook's
// terms, and returns the indexes of the others.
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
		uid := arrivals[groups[key][0]].Entry.UserID
		b, err := readBook(ctx, tx, uid, key.account, false)
		if err != nil {
			return nil, err
		}
		held, err := b.reviewShareTotals(ctx, tx, uid, key.account, arrivals, groups[key], keep)
		if err != nil {
			return nil, err
		}
		for _, i := range groups[key] {
			if held[i] {
				continue
			}
			input, err := ReviewProviderActivity(ctx, tx, arrivals[i].Record, arrivals[i].Entry, nil, nil, false)
			if err != nil {
				return nil, err
			}
			if input == nil {
				book = append(book, i)
			} else if err := keep(i, input); err != nil {
				return nil, err
			}
		}
	}
	return book, nil
}

// reviewShareTotals keeps the arrivals of one stock that are the total of a
// day and returns which they are.
func (b accountBook) reviewShareTotals(ctx context.Context, tx *gorm.DB, uid, aid int64, arrivals []ShareArrival, which []int, keep func(int, *ingestion.ParsedRow) error) (map[int]bool, error) {
	// What an earlier poll matched with a single entry stays, unless that
	// turns out to be part of a total that arrives now.
	var fresh []shareMove
	matched, waits := map[int64]int{}, map[int]bool{}
	for _, i := range which {
		a := arrivals[i]
		prior := b.link(model.SourcePlaid, a.Record.SourceKey)
		printed := slices.ContainsFunc(b.Links, func(e ActivityEvidence) bool {
			return e.Source != model.SourcePlaid && value(e.ReferenceDigest) == checksum(uid, aid, a.Record.SourceKey)
		})
		single := prior != nil && prior.Outcome == model.SourceLinked && prior.Reason == "" && prior.TransactionID != nil && prior.Amount.Equal(a.Entry.Amount)
		// One that waits still can be any of its lines.
		waits[i] = prior != nil && prior.Outcome == model.SourceReview && prior.Reason == model.SourceOverlap
		if printed || prior != nil && !single && !waits[i] {
			continue
		}
		if single {
			matched[*prior.TransactionID] = i
			continue
		}
		fresh = append(fresh, shareMove{int64(i), calendarDay(a.Entry.TransactionDate), a.Entry.Amount})
	}
	held := map[int]bool{}
	if len(fresh) == 0 {
		return held, nil
	}
	statements, own := b.statementShares(arrivals[which[0]].Entry.AssetID, arrivals[which[0]].Record.PlaidItemID, matched)
	paired := map[int64]bool{}
	for id := range own {
		paired[id] = true
	}
	for id := range matched {
		paired[id] = true
	}
	wait := func(i int) error {
		if held[i] || waits[i] {
			return nil
		}
		held[i] = true
		a := arrivals[i]
		input := arrivalRow(a.Record, a.Entry, nil)
		a.hold(input, model.SourceReview, model.SourceOverlap, nil)
		return keep(i, &input)
	}
	sure, open := matchShareTotals(statements, paired, fresh)
	for _, f := range sure {
		i := int(f.bank.id)
		if waits[i] {
			continue
		}
		err := b.separate(ctx, tx, uid, aid, f.lines, own)
		if errors.Is(err, ErrDifferenceChanged) {
			open = append(open, f)
			continue
		} else if err != nil {
			return nil, err
		}
		a := arrivals[i]
		input := arrivalRow(a.Record, a.Entry, nil)
		reason := ""
		if len(f.lines) > 1 {
			reason, a.Record.TotalOf = model.SourceTotal, moveIDs(f.lines)
		}
		a.hold(input, model.SourceLinked, reason, &model.Transaction{ID: f.first()})
		for _, line := range f.lines {
			if other, ok := matched[line.id]; ok {
				if err := WithdrawProviderEvidence(tx, uid, []int64{aid}, arrivals[other].Record.SourceKey); err != nil {
					return nil, err
				}
			}
		}
		if err := keep(i, &input); err != nil {
			return nil, err
		}
		held[i] = true
	}
	for _, f := range open {
		if err := wait(int(f.bank.id)); err != nil {
			return nil, err
		}
		// Whoever took one of these lines before can be other shares.
		for _, line := range f.lines {
			if other, ok := matched[line.id]; ok {
				if err := wait(other); err != nil {
					return nil, err
				}
			}
		}
	}
	return held, nil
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
		a, err := accounts.GetWithHidden(ctx, uid, aid)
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
