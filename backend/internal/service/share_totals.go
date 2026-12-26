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

// matchShareTotals compares each day of a statement with single movements of
// a bank. paired are lines that have another entry already. A day whose lines
// all pair one by one needs no total. Otherwise the whole day is compared,
// then the lines that do not pair: releases of 10, 6 and 4 are a bank's 20
// even if it also reports another 4. A total can be a single line that has no
// pair, when the bank dates it differently. It never looks for a selection of
// lines that happens to fit. Lines of two statements with the same id are one
// event.
func matchShareTotals(statements [][]shareMove, paired map[int64]bool, bank []shareMove) []shareTotal {
	alone := map[int64]bool{}
	maps.Copy(alone, paired)
	pairs := pairMoves(alone, slices.Concat(statements...), bank)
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
		for line, m := range pairs {
			if apart[0] > 0 && !taken[line] {
				claimed[m] = true
			}
		}
		for _, days := range [][][]shareMove{whole, rest} {
			for _, part := range shareParts {
				var found []shareTotal
				fits := map[int64]int{}
				for _, lines := range days {
					t := shareTotal{day: lines[0].day}
					for _, m := range otherMoves(lines, taken) {
						if part(m.amount) {
							t.lines, t.total = append(t.lines, m), t.total.Add(m.amount)
						}
					}
					if t.total.IsZero() || len(t.lines) == 1 && (apart[0] == 0 || alone[t.lines[0].id]) || slices.ContainsFunc(found, func(o shareTotal) bool { return slices.Equal(moveIDs(o.lines), moveIDs(t.lines)) }) {
						continue
					}
					for _, m := range otherMoves(bank, claimed) {
						if d := daysApart([]time.Time{t.day}, []time.Time{m.day}); d >= apart[0] && d <= apart[1] && m.amount.Equal(t.total) {
							t.bank = append(t.bank, m)
							fits[m.id]++
						}
					}
					if len(t.bank) > 0 {
						found = append(found, t)
					}
				}
				for _, t := range found {
					t.certain = len(t.bank) == 1 && fits[t.bank[0].id] == 1
					addMoves(taken, t.lines)
					addMoves(claimed, t.bank)
					out = append(out, t)
				}
			}
		}
	}
	return out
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

// matchTotals settles the lines of a file that add up to a bank entry. An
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
		// What the owner decided goes first and leaves less to choose from.
		for _, decided := range []bool{true, false} {
			for _, t := range matchShareTotals([][]shareMove{otherMoves(moves, settled)}, paired, b.shares(asset, true, used)) {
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
				candidates = b.bankCandidates(t)
			}
		}
		return together, candidates
	}
	statements, _ := b.statementShares(e.AssetID, e.PlaidItemID, nil)
	for i := range statements {
		statements[i] = otherMoves(statements[i], used)
	}
	for _, t := range matchShareTotals(statements, nil, waiting) {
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
			input, err := ReviewProviderActivity(ctx, tx, arrivals[i].Record, arrivals[i].Entry, nil, nil)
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
	matched := map[int64]int{}
	for _, i := range which {
		a := arrivals[i]
		prior := b.link(model.SourcePlaid, a.Record.SourceKey)
		printed := slices.ContainsFunc(b.Links, func(e ActivityEvidence) bool {
			return e.Source != model.SourcePlaid && value(e.ReferenceDigest) == checksum(uid, aid, a.Record.SourceKey)
		})
		single := prior != nil && prior.Outcome == model.SourceLinked && prior.Reason == "" && prior.TransactionID != nil && prior.Amount.Equal(a.Entry.Amount)
		if printed || prior != nil && !single {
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
	for _, t := range matchShareTotals(statements, paired, fresh) {
		if t.certain {
			err := b.separate(ctx, tx, uid, aid, t.lines, own)
			if errors.Is(err, ErrDifferenceChanged) {
				t.certain = false
			} else if err != nil {
				return nil, err
			}
		}
		for _, m := range t.bank {
			i := int(m.id)
			a := arrivals[i]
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
							return nil, err
						}
					}
				}
			} else {
				a.hold(input, model.SourceReview, model.SourceOverlap, nil)
			}
			if err := keep(i, &input); err != nil {
				return nil, err
			}
			held[i] = true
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
