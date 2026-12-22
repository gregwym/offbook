package organize

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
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
	for _, it := range g.items {
		if it[0].ReviewedAt == nil {
			return true
		}
	}
	return g.from == 0 || !g.suggested.empty() && g.suggested.category != g.from
}

// display joins groups that ask the owner the same thing: one merchant, one
// suggested category.
func (b *book) display() []Group {
	type merged struct {
		*group
		mixed   bool
		waiting bool
	}
	byKey := map[string]*merged{}
	var order []*merged
	targets := map[string]map[string]bool{}
	for _, g := range b.groups {
		if !g.open() {
			continue
		}
		merchant := words(g.merchant)
		target := g.suggested.target()
		if g.suggested.source != fromCurrent && target != "" {
			if targets[merchant] == nil {
				targets[merchant] = map[string]bool{}
			}
			targets[merchant][target] = true
		}
		waiting := b.waiting(g) && !g.local.ready
		key := digest(merchant, target, g.markOnly, waiting, g.first().symbol)
		m := byKey[key]
		if m == nil {
			joined := *g
			joined.items = slices.Clone(g.items)
			m = &merged{group: &joined, waiting: waiting}
			byKey[key] = m
			order = append(order, m)
			continue
		}
		m.items = append(m.items, g.items...)
		m.mixed = m.mixed || m.from != g.from
		if g.suggested.confidence > 0 && g.suggested.confidence < m.suggested.confidence {
			m.suggested.confidence = g.suggested.confidence
		}
		m.suggested.ready = m.suggested.ready && g.suggested.ready
	}
	out := make([]Group, 0, len(order))
	for _, m := range order {
		slices.SortStableFunc(m.items, func(x, y item) int {
			return cmp.Or(y[0].TransactionDate.Compare(x[0].TransactionDate), cmp.Compare(y[0].ID, x[0].ID))
		})
		first := m.items[0][0].ID
		v := Group{
			Merchant: m.merchant, Direction: direction(m.first()), FromID: m.from, FromMixed: m.mixed, Reason: m.suggested.reason,
			Pending: m.waiting, MarkOnly: m.markOnly,
		}
		for _, it := range m.items {
			first = min(first, it[0].ID)
			v.Transactions = append(v.Transactions, it.view())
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
			v.Conflict = s.source != fromCurrent && len(targets[words(m.merchant)]) > 1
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

// view shows a trade once, with its cash amount.
func (it item) view() Transaction {
	t := it[0]
	name := merchantName(&t.Transaction)
	out := Transaction{
		ID: t.ID, Date: t.TransactionDate.Format("2006-01-02"), Name: name,
		Amount: t.Amount.String(), Currency: t.symbol, AccountID: t.AccountID, CategoryID: t.CategoryID,
		Unreviewed: t.Kind == model.KindFlow && t.ReviewedAt == nil,
	}
	if raw := squash(value(t.Description)); !strings.EqualFold(raw, name) {
		out.BankDescription = raw
	}
	return out
}
