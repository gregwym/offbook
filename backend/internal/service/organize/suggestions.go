package organize

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

const maxOutcomes = 120

// categoryUse is what the owner keeps in a category.
type categoryUse struct {
	repository.CategoryUsage
	examples []string
}

func (s *Service) categoryUse(ctx context.Context, uid int64) (map[int64]categoryUse, error) {
	usage, names, err := repository.CategoryUse(ctx, s.db, uid)
	if err != nil {
		return nil, err
	}
	out := map[int64]categoryUse{}
	for id, u := range usage {
		use := categoryUse{CategoryUsage: u}
		for _, name := range names[id] {
			use.examples = addExample(use.examples, sanitize(name))
		}
		out[id] = use
	}
	return out, nil
}

// reviewInput describes the category list, how it is used and what the run
// suggests to do with it.
func (s *Service) reviewInput(ctx context.Context, b *book) (categorization.CategoryReviewInput, error) {
	var input categorization.CategoryReviewInput
	use, err := s.categoryUse(ctx, b.uid)
	if err != nil {
		return input, err
	}
	for _, c := range b.cats.order {
		u := use[c.ID]
		input.Categories = append(input.Categories, categorization.CategoryReviewCategory{
			Slug: c.Slug, Name: c.Name, Parent: b.cats.byID[value(c.ParentID)].Slug, IsSystem: c.IsSystem,
			Usage: categorization.CategoryReviewUsage(u.CategoryUsage), Examples: u.examples,
		})
	}
	outcomes := map[string]*categorization.CategoryReviewOutcome{}
	for _, g := range b.groups {
		proposed := b.name(g.suggested)
		if g.suggested.category == g.from {
			proposed = ""
		}
		current := b.cats.byID[g.from].Name
		if current == "" && proposed == "" {
			continue
		}
		o := categorization.CategoryReviewOutcome{Current: current, Proposed: proposed, Direction: direction(g.first()), Reason: sanitize(g.suggested.reason)}
		key := digest(o)
		if outcomes[key] == nil {
			outcomes[key] = &o
		}
		outcomes[key].Count += len(g.rows)
		if len(outcomes[key].Examples) < 2 {
			outcomes[key].Examples = addExample(outcomes[key].Examples, sanitize(g.merchant))
		}
	}
	for _, o := range outcomes {
		input.Outcomes = append(input.Outcomes, *o)
	}
	slices.SortFunc(input.Outcomes, func(x, y categorization.CategoryReviewOutcome) int {
		return cmp.Or(cmp.Compare(y.Count, x.Count), strings.Compare(x.Current, y.Current),
			strings.Compare(x.Proposed, y.Proposed), strings.Compare(x.Reason, y.Reason))
	})
	input.Outcomes = input.Outcomes[:min(len(input.Outcomes), maxOutcomes)]
	return input, nil
}

// name is how a suggestion reads.
func (b *book) name(s suggestion) string {
	if !s.creates() {
		return b.cats.byID[s.category].Name
	}
	if parent := cmp.Or(s.newParent, b.cats.byID[s.parent].Name); parent != "" {
		return parent + " › " + s.name
	}
	return s.name
}

func sanitizeReason(s string) string {
	for _, re := range private {
		s = re.ReplaceAllString(s, " ")
	}
	return squash(s)
}
