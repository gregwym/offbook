package organize

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// waiting reports whether the group's question still needs the model.
func (b *book) waiting(g *group) bool {
	if b.target == nil || !g.ask {
		return false
	}
	_, ok := b.answers[g.question]
	return !ok
}

// open reports whether the owner still has something to decide.
func (g *group) open() bool {
	return g.unsettled || !g.suggested.empty() && g.suggested.category != g.from
}

// display joins groups that ask the owner the same thing: one payee and
// purpose in one direction. It stays one group while the model has no
// suggestion for a part of it, and splits only when suggestions differ.
func (b *book) display() []Group {
	type merged struct {
		*group
		mixed bool
		// Some parts wait for the model, some do not.
		waiting, answered bool
	}
	targets := map[string]map[string]bool{}
	// Entries that came back after a delete are another question.
	about := func(g *group) string { return digest(g.subject, g.restored) }
	for _, g := range b.groups {
		if target := g.suggested.target(); g.suggested.source != fromCurrent && target != "" {
			if targets[about(g)] == nil {
				targets[about(g)] = map[string]bool{}
			}
			targets[about(g)][target] = true
		}
	}
	byKey := map[string]*merged{}
	var order []*merged
	for _, g := range b.groups {
		if !g.open() {
			continue
		}
		key, waiting := about(g), b.waiting(g) && !g.local.ready
		if len(targets[key]) > 1 {
			key = digest(key, g.suggested.target(), waiting)
		}
		m := byKey[key]
		if m == nil {
			joined := *g
			joined.rows = slices.Clone(g.rows)
			m = &merged{group: &joined, waiting: waiting, answered: !waiting}
			byKey[key] = m
			order = append(order, m)
			continue
		}
		m.rows = append(m.rows, g.rows...)
		m.mixed = m.mixed || m.from != g.from
		m.waiting, m.answered = m.waiting || waiting, m.answered || !waiting
		// Only what is suggested for every part starts selected.
		ready, confidence := m.suggested.ready && g.suggested.ready, m.suggested.confidence
		if m.suggested.empty() {
			m.suggested, confidence = g.suggested, 0
		}
		if c := g.suggested.confidence; c > 0 && (c < confidence || confidence == 0) {
			confidence = c
		}
		m.suggested.ready, m.suggested.confidence = ready, confidence
	}
	out := make([]Group, 0, len(order))
	for _, m := range order {
		slices.SortStableFunc(m.rows, func(x, y row) int {
			return cmp.Or(y.TransactionDate.Compare(x.TransactionDate), cmp.Compare(y.ID, x.ID))
		})
		first := m.rows[0].ID
		v := Group{
			Merchant: m.title, Direction: direction(m.first()), FromID: m.from, FromMixed: m.mixed, Reason: m.suggested.reason,
			Pending: m.waiting && (!m.answered || m.suggested.empty()),
		}
		for i := range m.rows {
			first = min(first, m.rows[i].ID)
			v.Transactions = append(v.Transactions, m.rows[i].view())
		}
		v.Key = strconv.FormatInt(first, 10)
		if s := m.suggested; !s.empty() {
			v.Suggestion = &Suggestion{CategoryID: s.category}
			if s.creates() {
				v.Suggestion.New = &NewCategory{Name: s.name, ParentName: s.newParent}
				if s.parent != 0 {
					v.Suggestion.New.ParentID = &s.parent
				}
			}
			v.Source, v.Confidence = s.source, s.confidence
			v.Conflict = s.source != fromCurrent && len(targets[about(m.group)]) > 1
			v.Ready = s.ready && !v.Conflict
		}
		out = append(out, v)
	}
	return out
}

func direction(r *row) string {
	if r.Amount.IsNegative() {
		return categorization.AmountSignDebit
	}
	return categorization.AmountSignCredit
}

func (t *row) view() Transaction {
	name := title(&t.Transaction)
	out := Transaction{
		ID: t.ID, Date: t.TransactionDate.Format("2006-01-02"), Name: name,
		Amount: t.Amount.String(), Currency: t.symbol, AccountID: t.AccountID, CategoryID: t.CategoryID,
		Unsettled: t.Unsettled(),
	}
	if raw := squash(value(t.Description)); !strings.EqualFold(raw, name) {
		out.BankDescription = raw
	}
	return out
}
