package organize

import (
	"context"
	"errors"
	"slices"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/household"
)

// BudgetMove is what an improvement does to the budgets: transactions leave
// the one named From for the one named To. An empty name is no budget.
type BudgetMove struct {
	Household bool   `json:"household,omitempty"`
	From      string `json:"from,omitempty"`
	To        string `json:"to,omitempty"`
	// Added means that both had a budget for the same period, so the limit of
	// From is added to that of To.
	Added bool `json:"added,omitempty"`
	// Existing means the spending already in To moves from From to To.
	Existing bool `json:"existing,omitempty"`
}

// plan is the active budgets of the owner or of their household.
type plan struct {
	book      repository.Book
	household bool
	// periods are the periods a category has a budget for.
	periods map[int64][]string
}

func (s *Service) plans(ctx context.Context, b *book) ([]plan, error) {
	out := []plan{{book: repository.PersonalBook(b.uid)}}
	shared, err := household.NewService(s.db, "").Book(ctx, b.uid)
	switch {
	case err == nil:
		out = append(out, plan{book: shared, household: true})
	case !errors.Is(err, service.ErrNoHousehold):
		return nil, err
	}
	for i := range out {
		list, err := repository.NewBudgetRepository(s.db).List(ctx, out[i].book.Plans)
		if err != nil {
			return nil, err
		}
		out[i].periods = map[int64][]string{}
		for _, v := range list {
			if v.IsActive {
				out[i].periods[v.CategoryID] = append(out[i].periods[v.CategoryID], v.Period)
			}
		}
	}
	return out, nil
}

// of is the category whose budget counts another one: its own, or that of the
// category above it. It is 0 without a budget.
func (p plan) of(c model.Category) int64 {
	id := service.BudgetGroup(c, len(p.periods[c.ID]) > 0)
	if len(p.periods[id]) == 0 {
		return 0
	}
	return id
}

// leaves lists the categories that rows this plan counts are in now. A
// household counts every account that is shared, whether or not its
// transactions may be read by name.
func (p plan) leaves(rows []row) []int64 {
	var out []int64
	for _, r := range rows {
		if id := value(r.CategoryID); p.book.Counts(r.AccountID) && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// refiled says which budgets count rows that go to another category.
func (b *book) refiled(plans []plan, rows []row, to model.Category) []BudgetMove {
	var out []BudgetMove
	for _, p := range plans {
		for _, id := range p.leaves(rows) {
			out = b.passes(out, p, p.of(b.cats.byID[id]), p.of(to))
		}
	}
	return out
}

// changed says which budgets count a category's transactions after it moves
// or merges. The category's own budget goes along with it.
func (b *book) changed(plans []plan, v Improvement, rows []row) []BudgetMove {
	c := b.cats.byID[v.CategoryID]
	var out []BudgetMove
	for _, p := range plans {
		own := p.periods[c.ID]
		used := len(p.leaves(rows)) > 0 || p.household && v.Others > 0
		switch {
		case v.Kind == mergeCategory && len(own) > 0:
			out = append(out, BudgetMove{
				Household: p.household, From: v.Subject, To: v.Target,
				Added: slices.ContainsFunc(own, func(period string) bool { return slices.Contains(p.periods[v.TargetID], period) }),
			})
			target := b.cats.byID[v.TargetID]
			if before := p.of(target); before != target.ID {
				from := ""
				if before != 0 {
					from = b.catalog.Path(b.cats.byID[before])
				}
				out = append(out, BudgetMove{
					Household: p.household, From: from, To: v.Target, Existing: true,
				})
			}
		case v.Kind == mergeCategory && used:
			out = b.passes(out, p, p.of(c), p.of(b.cats.byID[v.TargetID]))
		case v.Kind == moveCategory && used:
			after := c
			after.ParentID = v.parent
			out = b.passes(out, p, p.of(c), p.of(after))
		}
	}
	return out
}

func (b *book) passes(out []BudgetMove, p plan, from, to int64) []BudgetMove {
	name := func(id int64) string {
		if id == 0 {
			return ""
		}
		return b.catalog.Path(b.cats.byID[id])
	}
	move := BudgetMove{Household: p.household, From: name(from), To: name(to)}
	if from == to || slices.Contains(out, move) {
		return out
	}
	return append(out, move)
}
