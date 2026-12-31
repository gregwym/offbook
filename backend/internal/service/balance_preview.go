package service

import (
	"context"
	"math"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// BalanceChange is what an import does to the balance of a cash account: to
// the total, the opening and the adjustments between statements.
type BalanceChange struct {
	Before      decimal.Decimal       `json:"before"`
	After       decimal.Decimal       `json:"after"`
	Opening     *BalanceMove          `json:"opening,omitempty"`
	Adjustments []BalanceMove         `json:"adjustments,omitempty"`
	Differences []StatementDifference `json:"differences,omitempty"`
}

// BalanceMove is an entry the system writes, changes or removes. Zero before
// means it is new, zero after that it goes away.
type BalanceMove struct {
	Day    time.Time       `json:"day"`
	Before decimal.Decimal `json:"before"`
	After  decimal.Decimal `json:"after"`
}

// change compares the ledger with the plan. added are entries that are not in
// it yet, and left those that stop counting.
func (b *balanceBook) change(added []model.Transaction, left map[int64]bool) *BalanceChange {
	c := &BalanceChange{}
	plain := b.plainRows && len(left) == 0
	if b.plainRows {
		c.Before = b.beforeSum
	} else {
		for _, t := range b.rows {
			if !t.DeletedAt.Valid {
				c.Before = c.Before.Add(t.Amount)
			}
		}
	}
	current := b.opening()
	if plain {
		for i := range added {
			if added[i].DeletedAt.Valid || (added[i].Kind == model.KindAdjustment && added[i].Source == "system") {
				plain = false
				break
			}
		}
	}
	if plain {
		b.rows = append(slices.Clone(b.rows), added...)
	} else {
		b.rows = append(slices.DeleteFunc(slices.Clone(b.rows), func(t model.Transaction) bool { return left[t.ID] }), added...)
	}
	p := b.plan()
	if p == nil {
		if plain {
			c.After = b.beforeSum
			for i := range added {
				if !added[i].DeletedAt.Valid {
					c.After = c.After.Add(added[i].Amount)
				}
			}
			return c
		}
		for _, t := range b.rows {
			if !t.DeletedAt.Valid {
				c.After = c.After.Add(t.Amount)
			}
		}
		return c
	}
	opening := BalanceMove{Day: p.opening.day, After: p.opening.amount}
	if current != nil {
		opening.Before = current.Amount
	}
	if !opening.Before.Equal(opening.After) {
		c.Opening = &opening
	}
	moves := map[string]*BalanceMove{}
	move := func(day time.Time) *BalanceMove {
		if moves[dayOf(day)] == nil {
			moves[dayOf(day)] = &BalanceMove{Day: day}
		}
		return moves[dayOf(day)]
	}
	if plain {
		c.After = p.opening.amount.Add(b.beforeSum)
		if current != nil {
			c.After = c.After.Sub(current.Amount)
		}
		for i := range added {
			c.After = c.After.Add(added[i].Amount)
		}
		for _, e := range p.adjustments {
			m := move(e.day)
			m.After = m.After.Add(e.amount)
			c.After = c.After.Add(e.amount)
		}
	} else {
		c.After = p.opening.amount
		derived := b.derived()
		for i := range b.rows {
			t := &b.rows[i]
			switch {
			case derived(*t):
				if !t.DeletedAt.Valid {
					m := move(t.TransactionDate)
					m.Before = m.Before.Add(t.Amount)
				}
			case current == nil || t.ID != current.ID:
				c.After = c.After.Add(t.Amount)
			}
		}
		for _, e := range p.adjustments {
			m := move(e.day)
			m.After = m.After.Add(e.amount)
			c.After = c.After.Add(e.amount)
		}
	}
	for _, m := range moves {
		if !m.Before.Equal(m.After) {
			c.Adjustments = append(c.Adjustments, *m)
		}
	}
	slices.SortFunc(c.Adjustments, func(a, b BalanceMove) int { return a.Day.Compare(b.Day) })
	c.Differences = b.statementDifferences(p)
	return c
}

// withNote counts the noted balance in a preview, which writes no note.
// changeSummary works out only what a list summary reads from a balance
// preview: the printed differences.
func (b *balanceBook) changeSummary(added []model.Transaction, left map[int64]bool) *BalanceChange {
	b.rows = append(slices.DeleteFunc(slices.Clone(b.rows), func(t model.Transaction) bool { return left[t.ID] }), added...)
	c := &BalanceChange{}
	if p := b.plan(); p != nil {
		c.Differences = b.statementDifferences(p)
	}
	return c
}

func (b *balanceBook) withNote() *balanceBook {
	if b.anchor == nil {
		anchor, report := b.note()
		if b.anchor = anchor; anchor != nil && anchor.ObservationID == 0 {
			b.reports = append(b.reports, *report)
		}
	}
	return b
}

// newReport is an ID above every stored report.
func (b *balanceBook) newReport() int64 { return math.MaxInt64 - 100000 + int64(len(b.reports)) }

// previewBalance settles the account as if this file were imported.
func (s *TransactionService) previewBalance(ctx context.Context, a *model.Account, asset int64, ext *ingestion.Extraction, source string, lines []importLine, r *ImportResult) error {
	b, err := s.readPreviewBalanceBook(ctx, a, asset)
	if err != nil {
		return err
	}
	b.withNote()
	// The file has no ID yet. Its entries get negative ones, and its reports
	// count as the newest.
	const file = int64(-1)
	job := file
	b.exports[file] = source == "csv"
	report := func(kind string, day time.Time, quantity decimal.Decimal) {
		b.reports = append(b.reports, model.AccountBalanceObservation{
			ID: b.newReport(), Source: "statement", ReportKind: kind, AsOf: day, ObservedQuantity: quantity, ImportJobID: &job,
		})
	}
	var added []model.Transaction
	for i := range lines {
		l := &lines[i]
		if l.asset != asset || l.repeat {
			continue
		}
		switch l.result.Status {
		case ImportNew:
			t := l.tx
			t.ID = -int64(i + 1)
			added = append(added, t)
			b.list(file, t.ID)
		case ImportDuplicate:
			b.list(file, l.result.Match)
			if l.result.Restored {
				added = append(added, l.tx)
			}
		case ImportReport:
			if l.row.Activity == "closing" || l.row.Activity == "opening" {
				report(l.row.Activity, l.row.Date, l.row.Amount)
			}
		}
	}
	if ext.ClosingBalance != nil && ext.ClosingBalanceAt != nil {
		report("closing", *ext.ClosingBalanceAt, *ext.ClosingBalance)
	}
	if ds, ok := printedDepositOpening(ext, a.AccountType); ok {
		for _, r := range []struct {
			kind string
			day  time.Time
			qty  decimal.Decimal
		}{{"opening", ds.Start, ds.Opening}, {"closing", ds.End, ds.Closing}} {
			if !hasBalanceReport(b.reports, r.kind, r.day, r.qty) {
				b.reports = append(b.reports, model.AccountBalanceObservation{ID: b.newReport(), Source: "statement", ReportKind: r.kind, AsOf: r.day, ObservedQuantity: r.qty, ImportJobID: &job})
			}
		}
	}
	left := map[int64]bool{}
	if r.NotListed != nil {
		for _, e := range r.NotListed.Entries {
			left[e.ID] = e.LeaveOut
		}
	}
	if s.summaryOnly {
		r.Balance = b.changeSummary(added, left)
		return nil
	}
	r.Balance = b.change(added, left)
	if r.ClosingBalance != nil {
		e := &r.ClosingBalance.Effect
		e.Kind, e.Adjustment = "", decimal.Zero
		for _, m := range r.Balance.Adjustments {
			if dayOf(m.Day) == dayOf(r.ClosingBalance.AsOf) {
				e.Kind, e.Adjustment = model.KindAdjustment, m.After.Sub(m.Before)
			}
		}
	}
	return nil
}
