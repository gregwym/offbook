package organize

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// merchant is every settled transaction with one name in one direction.
type merchant struct {
	key  string
	rows []row
}

// merchantImprovements finds merchants whose transactions are in different
// categories although one is clearly meant, and choices the owner keeps
// repeating.
func (s *Service) merchantImprovements(ctx context.Context, b *book) ([]Improvement, error) {
	settled, err := s.reviews.Settled(ctx, b.uid)
	if err != nil {
		return nil, err
	}
	byKey := map[string][]model.Transaction{}
	var order []string
	for _, t := range settled {
		if squash(value(t.MerchantName)+value(t.DescriptionClean)+value(t.Description)) == "" || t.TransferPairID != nil || t.RestoredAfterUserDeleteAt != nil || b.cats.uncounted(value(t.CategoryID)) {
			continue
		}
		key := digest(words(merchantName(&t)), t.Amount.IsNegative())
		if byKey[key] == nil {
			order = append(order, key)
		}
		byKey[key] = append(byKey[key], t)
	}
	plans, err := s.plans(ctx, b)
	if err != nil {
		return nil, err
	}
	var out []Improvement
	for _, key := range order {
		if !worthALook(byKey[key]) {
			continue
		}
		rows, err := s.describe(ctx, b.uid, byKey[key])
		if err != nil {
			return nil, err
		}
		if v, ok := b.merchantImprovement(merchant{key, rows}, settled, plans); ok {
			out = append(out, v)
		}
	}
	slices.SortStableFunc(out, func(x, y Improvement) int { return cmp.Compare(y.size, x.size) })
	return out, nil
}

// worthALook is a cheap test before reading what the bank said.
func worthALook(list []model.Transaction) bool {
	first, manual := value(list[0].CategoryID), 0
	mixed := false
	for i := range list {
		mixed = mixed || value(list[i].CategoryID) != first
		manual += boolInt(corrected(&list[i]))
	}
	return mixed || manual >= minRepeats
}

// minRepeats is how often the owner has to make the same choice before a rule
// is worth it.
const minRepeats = 3

// corrected reports whether the owner chose the category of an entry that
// came in by itself.
func corrected(t *model.Transaction) bool {
	return t.Source != "manual" && value(t.CategorizationMethod) == "manual"
}

func (b *book) merchantImprovement(m merchant, settled []model.Transaction, plans []plan) (Improvement, bool) {
	target, chosen := m.target()
	c, live := b.cats.byID[target]
	if !live {
		return Improvement{}, false
	}
	// The bank tells a shop's fuel from its groceries. A kind that was never
	// seen in the target may be there on purpose.
	kinds := map[string]bool{}
	inTarget := 0
	for i := range m.rows {
		if r := &m.rows[i]; value(r.CategoryID) == target {
			inTarget++
			if !chosen || byOwner(&r.Transaction) {
				kinds[r.bank.Detailed] = true
			}
		}
	}
	var move, fixed []row
	apart := false
	for _, r := range m.rows {
		switch {
		case value(r.CategoryID) == target:
			if corrected(&r.Transaction) {
				if f := b.filer.Unaided(&r.Transaction, r.bank); f.Category != target || !f.Sure {
					fixed = append(fixed, r)
				}
			}
		case !byOwner(&r.Transaction) && kinds[r.bank.Detailed]:
			if rule := b.filer.Rule(&r.Transaction); rule.SetsCategory() && *rule.CategoryID != target {
				return Improvement{}, false
			}
			move = append(move, r)
		default:
			apart = true
		}
	}
	name := merchantName(&m.rows[len(m.rows)-1].Transaction)
	v := Improvement{
		Subject: name, Target: b.catalog.Path(c), TargetID: target,
		merchant: words(name), Impact: b.moves(move, b.catalog.Path(c)), BudgetMoves: b.refiled(plans, move, c),
	}
	for _, r := range move {
		v.ids = append(v.ids, r.ID)
		if from := value(r.CategoryID); !slices.Contains(v.leaves, from) {
			v.leaves = append(v.leaves, from)
		}
	}
	if !apart {
		if pattern := b.pattern(name, target, move, fixed, settled); pattern != "" {
			v.Kind, v.Key, v.pattern, v.size = addRule, fmt.Sprintf("rule:%s:%d", m.key, target), pattern, len(fixed)
			v.Reason = fmt.Sprintf("You chose this %d times by hand", len(fixed))
			v.show(append(slices.Clone(move), fixed...), len(move))
			return v, true
		}
	}
	if len(move) == 0 {
		return Improvement{}, false
	}
	v.Kind, v.Key, v.size = fileMerchant, fmt.Sprintf("file:%s:%d", m.key, target), len(move)
	v.Reason = fmt.Sprintf("%d of %s are there", inTarget, count(len(m.rows), "transaction"))
	if chosen {
		v.Reason = "You chose it for this merchant"
	}
	v.show(move, len(move))
	return v, true
}

// target is the one category the owner chose for the merchant, or else the
// one nearly all of it is in. chosen says which of the two. It is 0 when the
// owner uses several on purpose, or when none stands out.
func (m merchant) target() (id int64, chosen bool) {
	all, own := map[int64]int{}, map[int64]int{}
	for i := range m.rows {
		t := &m.rows[i].Transaction
		all[value(t.CategoryID)]++
		if byOwner(t) {
			own[value(t.CategoryID)]++
		}
	}
	if len(own) > 1 {
		return 0, false
	}
	for id, n := range own {
		if n >= 2 {
			return id, true
		}
	}
	for id, n := range all {
		if len(m.rows) >= 4 && n*5 >= len(m.rows)*4 && (len(own) == 0 || own[id] > 0) {
			return id, false
		}
	}
	return 0, false
}

// pattern is the text of a rule that would have saved the owner the fixed
// ones, or "". It has to be a habit: entries of several days, in several
// accounts or of several kinds, since Offbook repeats a choice for the same
// account and kind by itself. The rule may reach nothing else.
func (b *book) pattern(name string, target int64, move, fixed []row, settled []model.Transaction) string {
	days, places := map[string]bool{}, map[string]bool{}
	reached := map[int64]bool{}
	for _, r := range fixed {
		days[r.CreatedAt.UTC().Format("2006-01-02")] = true
		places[digest(r.AccountID, r.AssetID, r.bank.Detailed)] = true
		reached[r.ID] = true
	}
	if len(fixed) < minRepeats || len(days) < minRepeats || len(places) < 2 || len(name) < 4 {
		return ""
	}
	for _, r := range move {
		reached[r.ID] = true
	}
	rule := categorization.Compile([]model.CategorizationRule{{Pattern: name, MatchType: "contains", CategoryID: &target, IsActive: true}})
	hits := 0
	for i := range settled {
		t := &settled[i]
		if _, ok := categorization.Match(rule, t); !ok {
			continue
		}
		if b.filer.Rule(t).RuleID != 0 {
			return ""
		}
		if reached[t.ID] {
			hits++
		} else if value(t.CategoryID) != target || words(merchantName(t)) != words(name) {
			return ""
		}
	}
	if hits < len(reached) {
		return ""
	}
	return strings.TrimSpace(name)
}
