package organize

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

const (
	// A category the owner made is given time before it counts as unused.
	unusedCategoryAfter = 90 * 24 * time.Hour
	// A tag can be for something that comes once a year.
	unusedTagAfter = 365 * 24 * time.Hour
	// barely is how many transactions something unused has at most.
	barely = 2
	// maxReviewed is how many of the model's suggestions are shown.
	maxReviewed = 20
)

// categoryImprovements finds categories that say the same thing twice or
// that nobody uses.
func (s *Service) categoryImprovements(ctx context.Context, b *book, state model.SuggestionReview) ([]Improvement, error) {
	use, err := s.categoryUse(ctx, b.uid)
	if err != nil {
		return nil, err
	}
	everyone, err := repository.CategoryReach(ctx, s.db)
	if err != nil {
		return nil, err
	}
	others, err := repository.CategoryUseByOthers(ctx, s.db, b.uid)
	if err != nil {
		return nil, err
	}
	plans, err := s.plans(ctx, b)
	if err != nil {
		return nil, err
	}
	hidden, err := s.runs.HiddenAccountsOf(ctx, b.uid)
	if err != nil {
		return nil, err
	}
	l := lists{b: b, use: use, everyone: everyone, others: others, hidden: hidden, now: s.now()}
	run := proposed(b.run)
	list := l.reviewed(run, s.Threshold, true)
	list = append(list, l.sameName()...)
	list = append(list, l.reviewed(read(state.Overlaps), s.Threshold, false)...)
	list = append(list, l.unused()...)
	seen := map[int64]bool{}
	var out []Improvement
	for _, v := range list {
		if seen[v.CategoryID] {
			continue
		}
		seen[v.CategoryID] = true
		rows, err := s.inCategory(ctx, b.uid, v.CategoryID)
		if err != nil {
			return nil, err
		}
		all := everyone[v.CategoryID]
		v.Others = others[v.CategoryID].Transactions + others[v.CategoryID].Splits
		v.size = int(use[v.CategoryID].Transactions)
		if v.Kind == moveCategory || v.Kind == mergeCategory {
			v.Impact, v.BudgetMoves = b.moves(rows, v.Target), b.changed(plans, v, rows)
		}
		if v.Kind == mergeCategory {
			v.Rules, v.Budgets = all.Rules, all.Budgets
		}
		v.show(rows, len(rows))
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) inCategory(ctx context.Context, uid, category int64) ([]row, error) {
	found, err := s.reviews.InCategory(ctx, uid, category)
	if err != nil {
		return nil, err
	}
	for i := range found {
		found[i].CategoryID = &category
	}
	return s.describe(ctx, uid, found)
}

// lists is what the category list is judged by.
type lists struct {
	b   *book
	use map[int64]categoryUse
	// everyone counts the use of all members, who share the list, with hidden
	// accounts: what a removal would really change. others leaves the owner out.
	everyone, others map[int64]repository.CategoryUsage
	// hidden are the owner's hidden accounts.
	hidden []int64
	now    time.Time
}

// seen is how many transactions of a category the members see.
func (l lists) seen(category int64) int64 {
	return l.use[category].Transactions + l.others[category].Transactions
}

func (l lists) merge(from, to model.Category, reason string) (Improvement, bool) {
	// Merged into Transfer, spending would drop out of reports. Merging a
	// group would move everything under it as well.
	if l.everyone[from.ID].Subcategories > 0 || l.b.catalog.CheckRemoval(from.ID, &to.ID) != nil || l.b.cats.uncounted(from.ID) != l.b.cats.uncounted(to.ID) {
		return Improvement{}, false
	}
	return Improvement{
		Key: fmt.Sprintf("merge:%d:%d", min(from.ID, to.ID), max(from.ID, to.ID)), Kind: mergeCategory, Reason: reason,
		Subject: l.b.catalog.Path(from), Target: l.b.catalog.Path(to), CategoryID: from.ID, TargetID: to.ID,
	}, true
}

// sameName finds two categories with one name in different places.
func (l lists) sameName() []Improvement {
	byName := map[string][]model.Category{}
	var order []string
	for _, c := range l.b.cats.order {
		key := nameKey(c.Name)
		// Every group can have its own Other.
		if !named(c.Name) || slices.Contains([]string{"other", "misc", "miscellaneou", "general"}, key) {
			continue
		}
		if byName[key] == nil {
			order = append(order, key)
		}
		byName[key] = append(byName[key], c)
	}
	var out []Improvement
	for _, key := range order {
		same := byName[key]
		slices.SortStableFunc(same, func(x, y model.Category) int {
			return cmp.Or(cmp.Compare(boolInt(y.IsRoleCategory()), boolInt(x.IsRoleCategory())),
				cmp.Compare(l.seen(y.ID), l.seen(x.ID)), cmp.Compare(x.ID, y.ID))
		})
		for _, c := range same[1:] {
			// Money in and money out can share a name, such as Interest.
			if l.income(c) != l.income(same[0]) {
				continue
			}
			if v, ok := l.merge(c, same[0], "Same name in two places"); ok {
				out = append(out, v)
			}
		}
	}
	return out
}

func (l lists) income(c model.Category) bool {
	parent := l.b.catalog[value(c.ParentID)]
	return model.IsIncomeCategory(&c, &parent)
}

// unused finds categories the owner made and then hardly used.
func (l lists) unused() []Improvement {
	var out []Improvement
	for _, c := range l.b.cats.order {
		u := l.everyone[c.ID]
		if c.IsSystem || c.IsRoleCategory() || l.now.Sub(c.CreatedAt) < unusedCategoryAfter ||
			u.Transactions > barely || u.Splits+u.Rules+u.Budgets+u.Subcategories > 0 {
			continue
		}
		v := Improvement{Kind: removeCategory, Subject: l.b.catalog.Path(c), CategoryID: c.ID, Reason: "Nothing is in it"}
		if u.Transactions > 0 {
			parent, ok := l.b.cats.byID[value(c.ParentID)]
			if !ok {
				continue
			}
			since := count(int(u.Transactions), "transaction") + " since " + c.CreatedAt.Format("January 2006")
			if v, ok = l.merge(c, parent, since); !ok {
				continue
			}
		}
		v.Key = fmt.Sprintf("unused:%d", c.ID)
		out = append(out, v)
	}
	return out
}

// reviewed reads the model's suggestions against today's categories. asked
// ones come from the owner's analysis. By itself Offbook only takes up
// overlaps.
func (l lists) reviewed(found []proposal, threshold float64, asked bool) []Improvement {
	seen := map[int64]bool{}
	var out []Improvement
	for _, f := range found {
		c, ok := l.b.cats.byID[l.b.cats.bySlug[f.CategorySlug]]
		if !ok || seen[c.ID] || f.Confidence < threshold || l.use[c.ID].CategoryUsage == (repository.CategoryUsage{}) ||
			!asked && f.Action != mergeCategory || len(out) == maxReviewed || l.hiddenSince(f) {
			continue
		}
		v, ok := l.settle(c, f.CategoryReviewSuggestion)
		if !ok {
			continue
		}
		v.asked, seen[c.ID] = asked, true
		out = append(out, v)
	}
	return out
}

// hiddenSince reports whether the model saw an account for f that is hidden
// now.
func (l lists) hiddenSince(f proposal) bool {
	return slices.ContainsFunc(l.hidden, func(id int64) bool { return !slices.Contains(f.Hidden, id) })
}

// settle works out what accepting the model's suggestion changes. It reports
// false when that is nothing, or would not save.
func (l lists) settle(c model.Category, f categorization.CategoryReviewSuggestion) (Improvement, bool) {
	after, all := c, l.b.catalog
	v := Improvement{
		Key: fmt.Sprintf("%s:%d", f.Action, c.ID), Kind: f.Action, Subject: all.Path(c), CategoryID: c.ID, Reason: sanitizeReason(f.Reason),
	}
	switch f.Action {
	case renameCategory:
		name, err := all.CheckUpdate(c.ID, f.NewName, c.ParentID)
		if err != nil {
			return v, false
		}
		after.Name, v.name = name, name
	case moveCategory:
		after.ParentID = nil
		if f.NewParentSlug != "" {
			after.ParentID = new(l.b.cats.bySlug[f.NewParentSlug])
		}
		if _, err := all.CheckUpdate(c.ID, c.Name, after.ParentID); err != nil {
			return v, false
		}
		parent := all[value(after.ParentID)]
		if l.b.cats.uncounted(c.ID) != model.IsUncountedCategory(&after, &parent) {
			return v, false
		}
		v.parent = after.ParentID
	case mergeCategory:
		return l.merge(c, l.b.cats.byID[l.b.cats.bySlug[f.TargetSlug]], v.Reason)
	default:
		return v, false
	}
	v.Target = all.Path(after)
	return v, !strings.EqualFold(v.Subject, v.Target)
}

// tagImprovements finds one tag in several spellings, and tags that did not
// catch on.
func (s *Service) tagImprovements(ctx context.Context, b *book) ([]Improvement, error) {
	tags, err := s.reviews.Tags(ctx, b.uid)
	if err != nil {
		return nil, err
	}
	first := map[string]string{}
	var out []Improvement
	for _, t := range tags {
		if !named(t.Name) {
			continue
		}
		v := Improvement{Subject: t.Name, size: t.Count, from: t.Name}
		key := nameKey(t.Name)
		switch known := first[key]; {
		case known != "":
			v.Kind, v.Target, v.to, v.Reason = mergeTag, known, known, "Two spellings of one tag"
		case t.Count <= barely && t.Rules == 0 && s.now().Sub(t.Last) > unusedTagAfter:
			v.Kind, v.Reason = removeTag, "Last used in "+t.Last.Format("January 2006")
			first[key] = t.Name
		default:
			first[key] = t.Name
			continue
		}
		v.Key = v.Kind + ":" + t.Name
		found, err := s.reviews.Tagged(ctx, b.uid, t.Name)
		if err != nil {
			return nil, err
		}
		rows, err := s.describe(ctx, b.uid, found)
		if err != nil {
			return nil, err
		}
		v.show(rows, len(rows))
		out = append(out, v)
	}
	// A spelling that goes into another one is not removed as well.
	return slices.DeleteFunc(out, func(v Improvement) bool {
		return v.Kind == removeTag && slices.ContainsFunc(out, func(o Improvement) bool { return o.to == v.from })
	}), nil
}

// named reports whether a name has letters or digits to compare. The key of
// one that is all symbols says nothing.
func named(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) })
}
