package service

import (
	"strings"
	"unicode/utf8"

	"github.com/gregwym/offbook/backend/internal/model"
)

// CategoryCatalog is the live category list, by ID. Settings, Organize and AI
// suggestions check a change with the same rules, so a suggestion the owner
// accepts always saves.
type CategoryCatalog map[int64]model.Category

func NewCategoryCatalog(cats []model.Category) CategoryCatalog {
	out := make(CategoryCatalog, len(cats))
	for _, c := range cats {
		out[c.ID] = c
	}
	return out
}

// checkName returns the cleaned name when it is free among its siblings.
// except is the category being renamed, or 0.
func (all CategoryCatalog) checkName(name string, parentID *int64, except int64) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" || utf8.RuneCountInString(name) > MaxCategoryName {
		return "", ErrInvalidCategoryName
	}
	for _, c := range all {
		if c.ID != except && value(c.ParentID) == value(parentID) && strings.EqualFold(c.Name, name) {
			return "", ErrCategoryNameTaken
		}
	}
	return name, nil
}

// checkParent allows two levels: a parent is itself top-level.
func (all CategoryCatalog) checkParent(parentID *int64) error {
	if parentID == nil {
		return nil
	}
	if p, ok := all[*parentID]; !ok || p.ParentID != nil {
		return ErrInvalidParent
	}
	return nil
}

// CheckUpdate validates renaming and/or moving a category and returns the
// cleaned name.
func (all CategoryCatalog) CheckUpdate(id int64, name string, parentID *int64) (string, error) {
	c, ok := all[id]
	if !ok {
		return "", ErrCategoryNotFound
	}
	if value(parentID) != value(c.ParentID) && c.IsRoleCategory() {
		return "", ErrCategoryRoleProtected
	}
	if parentID != nil && value(parentID) != value(c.ParentID) {
		if err := all.checkParent(parentID); err != nil || *parentID == id {
			return "", ErrInvalidParent
		}
		for _, child := range all {
			if value(child.ParentID) == id {
				return "", ErrInvalidParent
			}
		}
	}
	return all.checkName(name, parentID, id)
}

// CheckRemoval validates deleting a category and moving everything in it to
// replaceWith (nil = Uncategorized).
func (all CategoryCatalog) CheckRemoval(id int64, replaceWith *int64) error {
	c, ok := all[id]
	if !ok {
		return ErrCategoryNotFound
	}
	if c.IsRoleCategory() {
		return ErrCategoryRoleProtected
	}
	if replaceWith != nil {
		if _, ok := all[*replaceWith]; !ok || *replaceWith == id {
			return ErrInvalidReplacement
		}
	}
	return nil
}

// isFixedAssetsTree reports whether c is Fixed assets or one of its direct
// children, the categories whose payments may point at an asset (#1243).
func (all CategoryCatalog) isFixedAssetsTree(c model.Category) bool {
	if c.Slug == model.FixedAssetsCategorySlug {
		return true
	}
	p, ok := all[value(c.ParentID)]
	return ok && p.Slug == model.FixedAssetsCategorySlug
}

// Path is the category's display name with its parent.
func (all CategoryCatalog) Path(c model.Category) string {
	if p, ok := all[value(c.ParentID)]; ok {
		return p.Name + " › " + c.Name
	}
	return c.Name
}
