package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// resolveSelection turns the owner's submission for one group into the row
// changes to save, or returns why it cannot be saved. The submission is final:
// suggestions, review state and report limitations only shape defaults and
// unattended writes, so the only refusals are for input that has no meaning.
func (b *patternBook) resolveSelection(g *pattern, req PatternRequest) string {
	draft, creates := req.Creates[g.Key]
	choice := req.Choices[g.Key]
	switch {
	case creates && choice != 0:
		return "choose a category or a new category, not both"
	case g.MarkOnly && (creates || choice != 0):
		return "split transactions keep a category on each part"
	case creates:
		return b.resolveNewCategory(g, draft)
	case choice != 0:
		if !slices.ContainsFunc(b.picks, func(o categorization.CategoryOption) bool { return o.ID == choice }) {
			return "chosen category is not available"
		}
		g.Create = false
		if g.CanKeep && choice == g.FromID {
			// Confirm the review, not a new merchant preference.
			g.Review = false
			g.markReviewed()
			return ""
		}
		g.Review = true
		for i := range g.rows {
			setCategory(&g.rows[i].after, choice, "manual")
		}
		return ""
	case g.ReviewOnly:
		g.markReviewed()
		return ""
	case g.Review && !g.Create && (g.NoSuggestion || g.rows[0].after.CategoryID == nil):
		return "choose a category for this group"
	}
	return ""
}

func (b *patternBook) resolveNewCategory(g *pattern, draft PatternCategory) string {
	name := strings.Join(strings.Fields(draft.Name), " ")
	parentName := strings.Join(strings.Fields(draft.ParentName), " ")
	switch {
	case name == "":
		return "new category name is required"
	case utf8.RuneCountInString(name) > MaxCategoryName:
		return "new category name is too long"
	case draft.ParentID != nil && parentName != "":
		return "new category parent is ambiguous"
	case utf8.RuneCountInString(parentName) > MaxCategoryName:
		return "parent category name is too long"
	case strings.EqualFold(parentName, name):
		return "parent category must differ from the new category"
	}
	g.Create, g.Review, g.To = true, true, name
	g.parentID, g.newParent, g.ParentNew = draft.ParentID, "", false
	if parentName != "" {
		if id, ok := b.findCategoryByName(parentName); ok {
			g.parentID, g.Parent = &id, b.cats[id].Name
		} else {
			g.newParent, g.ParentNew, g.Parent = parentName, true, parentName
		}
	}
	if g.parentID != nil && !b.canParent(*g.parentID) {
		return "chosen parent category cannot be used as a parent"
	}
	return ""
}

func (g *pattern) markReviewed() {
	now := time.Now().UTC().Truncate(time.Microsecond)
	for i := range g.rows {
		r := &g.rows[i]
		r.after, r.changedRule = r.before, false
		r.after.ReviewedAt = &now
	}
}

// newCategories creates each category a submission names once, and records it
// on the run so undo can remove it.
type newCategories struct {
	run *model.RuleApplyRun
	ids map[string]int64
}

// category creates the group's new category, and its new parent, inside a
// savepoint: a refused name leaves the other groups' changes intact.
func (n *newCategories) category(ctx context.Context, tx *gorm.DB, uid int64, g *pattern) (int64, error) {
	var id int64
	ids := map[string]int64{}
	var order []int64
	err := tx.Transaction(func(tx *gorm.DB) error {
		svc := NewCategoryService(repository.NewCategoryRepository(tx)).WithUsers(repository.NewUserRepository(tx))
		ensure := func(name string, parent *int64) (int64, error) {
			key := digest(strings.ToLower(name), value(parent))
			if id := n.ids[key]; id != 0 {
				return id, nil
			}
			c, err := svc.Create(ctx, uid, CreateCategoryInput{Name: name, ParentID: parent})
			if err != nil {
				return 0, err
			}
			ids[key] = c.ID
			order = append(order, c.ID)
			return c.ID, nil
		}
		parent := g.parentID
		if g.newParent != "" {
			root, err := ensure(g.newParent, nil)
			if err != nil {
				return err
			}
			parent = &root
		}
		var err error
		id, err = ensure(g.To, parent)
		return err
	})
	if err != nil {
		return 0, err
	}
	for key, created := range ids {
		n.ids[key] = created
	}
	n.run.CreatedCategories = append(n.run.CreatedCategories, order...)
	return id, nil
}

// categoryRefusal explains a category the catalog will not create. Any other
// failure returns "" and fails the whole submission.
func categoryRefusal(err error) string {
	for _, known := range []error{ErrInvalidCategoryName, ErrCategoryNameTaken, ErrInvalidParent, ErrCategoryAdminRequired} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return ""
}
