package organize

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// CategorySuggestion proposes a change to the category list. It is only
// shown while accepting it would change something and save.
type CategorySuggestion struct {
	Action           string                   `json:"action"` // rename, move or merge
	CategoryID       int64                    `json:"category_id"`
	ProposedName     string                   `json:"proposed_name,omitempty"`
	ProposedParentID *int64                   `json:"proposed_parent_id,omitempty"`
	TargetID         int64                    `json:"target_id,omitempty"`
	Before           string                   `json:"before"`
	After            string                   `json:"after"`
	Reason           string                   `json:"reason"`
	Examples         []string                 `json:"examples,omitempty"`
	Usage            repository.CategoryUsage `json:"usage"`
}

const (
	maxOutcomes    = 120
	maxSuggestions = 20
)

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
func (s *Service) reviewInput(ctx context.Context, b *book) (categorization.CategoryReviewInput, map[int64]categoryUse, error) {
	var input categorization.CategoryReviewInput
	use, err := s.categoryUse(ctx, b.uid)
	if err != nil {
		return input, nil, err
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
	return input, use, nil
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

// suggestions reads the run's saved proposals against today's categories.
func (s *Service) suggestions(ctx context.Context, uid int64, run *model.ClassificationRun) ([]CategorySuggestion, error) {
	var found []categorization.CategoryReviewSuggestion
	if run.Suggestions == nil || json.Unmarshal([]byte(*run.Suggestions), &found) != nil || len(found) == 0 {
		return nil, nil
	}
	list, err := repository.NewCategoryRepository(s.db).List(ctx, uid)
	if err != nil {
		return nil, err
	}
	use, err := s.categoryUse(ctx, uid)
	if err != nil {
		return nil, err
	}
	all := service.NewCategoryCatalog(list)
	bySlug := newCategories(list).bySlug
	seen := map[int64]bool{}
	var out []CategorySuggestion
	for _, f := range found {
		id := bySlug[f.CategorySlug]
		u := use[id]
		if id == 0 || seen[id] || f.Confidence < s.Threshold || u.CategoryUsage == (repository.CategoryUsage{}) || len(out) == maxSuggestions {
			continue
		}
		v := CategorySuggestion{
			Action: f.Action, CategoryID: id, Before: all.Path(all[id]), Reason: sanitizeReason(f.Reason), Examples: u.examples, Usage: u.CategoryUsage,
		}
		if !v.settle(all, f, bySlug) {
			continue
		}
		seen[id] = true
		out = append(out, v)
	}
	return out, nil
}

// Dismiss drops the change suggested for a category from the owner's run. A new
// analysis may suggest one again.
func (s *Service) Dismiss(ctx context.Context, uid, categoryID int64) error {
	return s.runs.DropSuggestion(ctx, uid, categoryID)
}

// settle works out what accepting the suggestion changes. It reports false
// when that is nothing, or would not save.
func (v *CategorySuggestion) settle(all service.CategoryCatalog, f categorization.CategoryReviewSuggestion, bySlug map[string]int64) bool {
	after := all[v.CategoryID]
	switch v.Action {
	case "rename":
		name, err := all.CheckUpdate(after.ID, f.NewName, after.ParentID)
		if err != nil {
			return false
		}
		after.Name, v.ProposedName = name, name
	case "move":
		after.ParentID = nil
		if f.NewParentSlug != "" {
			parent := bySlug[f.NewParentSlug]
			after.ParentID = &parent
		}
		if _, err := all.CheckUpdate(after.ID, after.Name, after.ParentID); err != nil {
			return false
		}
		v.ProposedParentID = after.ParentID
	case "merge":
		v.TargetID = bySlug[f.TargetSlug]
		if v.TargetID == 0 || all.CheckRemoval(after.ID, &v.TargetID) != nil {
			return false
		}
		after = all[v.TargetID]
	default:
		return false
	}
	v.After = all.Path(after)
	return !strings.EqualFold(v.Before, v.After)
}

func sanitizeReason(s string) string {
	for _, re := range private {
		s = re.ReplaceAllString(s, " ")
	}
	return squash(s)
}
