package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// MaxCategoryName caps a category's name, in characters.
const MaxCategoryName = 60

var (
	ErrInvalidCategoryName   = inputError("category name must be 1-60 characters")
	ErrCategoryNameTaken     = inputError("a category with this name already exists")
	ErrInvalidParent         = inputError("parent must be an existing top-level category")
	ErrCategoryAdminRequired = inputError("only an instance administrator can manage categories")
	ErrCategoryRoleProtected = inputError("this category has an accounting role, so it can be renamed but not deleted or moved")
	ErrCategoryNotFound      = inputError("category not found")
	ErrInvalidReplacement    = inputError("pick another existing category, or Uncategorized")
	ErrInvalidCategoryIcon   = inputError("icon must be one of the built-in category icons")
	ErrInvalidCategoryColor  = inputError("color must be a #RRGGBB hex color")
)

// categoryIcons mirrors the local icon set rendered by the frontend. Only
// these identifiers may be stored; rendering never trusts arbitrary names.
var categoryIcons = map[string]struct{}{
	"arrow-down-to-line": {}, "arrow-left-right": {}, "arrow-up-from-line": {},
	"building": {}, "car": {}, "coins": {}, "dollar-sign": {}, "film": {},
	"fuel": {}, "gift": {}, "graduation-cap": {}, "heart-pulse": {}, "home": {},
	"landmark": {}, "percent": {}, "plane": {}, "receipt": {}, "repeat": {}, "scale": {},
	"shield": {}, "shirt": {}, "shopping-bag": {}, "shopping-cart": {},
	"sparkles": {}, "split": {}, "trending-up": {}, "utensils": {}, "zap": {},
}

var categoryColorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func normalizeCategoryIcon(raw string) (string, error) {
	icon := strings.TrimSpace(raw)
	if icon == "" {
		return "", nil
	}
	if _, ok := categoryIcons[icon]; !ok {
		return "", ErrInvalidCategoryIcon
	}
	return icon, nil
}

func normalizeCategoryColor(raw string) (*string, error) {
	color := strings.TrimSpace(raw)
	if color == "" {
		return nil, nil
	}
	if !categoryColorPattern.MatchString(color) {
		return nil, ErrInvalidCategoryColor
	}
	color = strings.ToUpper(color)
	return &color, nil
}

// CategoryService serves the single instance-wide shared category catalog.
// Every authenticated user may read it and select its categories for their
// own ledger, rules and budgets; only an administrator may change it.
type CategoryService struct {
	db   *gorm.DB
	repo repository.CategoryRepository
}

// NewCategoryService also works inside a transaction: pass tx as db.
func NewCategoryService(db *gorm.DB) *CategoryService {
	return &CategoryService{db: db, repo: repository.NewCategoryRepository(db)}
}

// CreateCategoryInput is a new shared category. ParentID, when set, must be a
// visible top-level category, so the taxonomy stays two levels deep.
type CreateCategoryInput struct {
	Name     string
	ParentID *int64
}

// UpdateCategoryInput patches a shared category. Name changes the display
// label (slug stays stable); SetParent + ParentID moves it, with a nil
// ParentID moving it to the top level. SetIcon/SetColor change appearance:
// a nil pointer (or empty string) clears it back to the default Tag icon or
// stable ID-based color, while an unset flag leaves the stored value alone.
type UpdateCategoryInput struct {
	Name      *string
	SetParent bool
	ParentID  *int64
	SetIcon   bool
	Icon      *string
	SetColor  bool
	Color     *string
}

func (s *CategoryService) requireAdmin(ctx context.Context, userID int64) error {
	ok, err := s.repo.IsAdmin(ctx, userID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCategoryAdminRequired
	}
	return nil
}

func (s *CategoryService) List(ctx context.Context, userID int64) ([]model.Category, error) {
	return s.repo.List(ctx, userID)
}

// change runs one administrator change in a transaction. Changes to the
// catalog wait for each other, so each one is checked against current names.
func (s *CategoryService) change(ctx context.Context, actorID int64, fn func(repo repository.CategoryRepository, all CategoryCatalog) error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		repo := repository.NewCategoryRepository(tx)
		if err := (&CategoryService{db: tx, repo: repo}).requireAdmin(ctx, actorID); err != nil {
			return err
		}
		if err := tx.Exec("LOCK TABLE categories IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
			return err
		}
		cats, err := repo.List(ctx, actorID)
		if err != nil {
			return err
		}
		return fn(repo, NewCategoryCatalog(cats))
	})
}

// Create adds a shared category.
func (s *CategoryService) Create(ctx context.Context, actorID int64, in CreateCategoryInput) (*model.Category, error) {
	c := &model.Category{UserID: &actorID, ParentID: in.ParentID}
	err := s.change(ctx, actorID, func(repo repository.CategoryRepository, all CategoryCatalog) (err error) {
		if err = all.checkParent(in.ParentID); err != nil {
			return err
		}
		if c.Name, err = all.checkName(in.Name, in.ParentID, 0); err != nil {
			return err
		}
		c.Slug = all.freeSlug(c.Name)
		return repo.Create(ctx, c)
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

// Rename changes a shared category's display name. The slug stays put: it is
// the category's stable role/key, not a display label.
func (s *CategoryService) Rename(ctx context.Context, actorID, id int64, name string) (*model.Category, error) {
	return s.Update(ctx, actorID, id, UpdateCategoryInput{Name: &name})
}

// Update renames, moves and/or restyles a shared category.
func (s *CategoryService) Update(ctx context.Context, actorID, id int64, in UpdateCategoryInput) (*model.Category, error) {
	var c model.Category
	err := s.change(ctx, actorID, func(repo repository.CategoryRepository, all CategoryCatalog) (err error) {
		c = all[id]
		if in.Name != nil {
			c.Name = *in.Name
		}
		if in.SetParent {
			c.ParentID = in.ParentID
		}
		if c.Name, err = all.CheckUpdate(id, c.Name, c.ParentID); err != nil {
			return err
		}
		wasFixedAssets := all.isFixedAssetsTree(all[id])
		change := repository.CategoryUpdate{Name: c.Name, ParentID: c.ParentID}
		if in.SetIcon {
			raw := ""
			if in.Icon != nil {
				raw = *in.Icon
			}
			icon, err := normalizeCategoryIcon(raw)
			if err != nil {
				return err
			}
			if icon == "" {
				c.Icon = nil
			} else {
				c.Icon = &icon
			}
			change.SetIcon, change.Icon = true, c.Icon
		}
		if in.SetColor {
			raw := ""
			if in.Color != nil {
				raw = *in.Color
			}
			color, err := normalizeCategoryColor(raw)
			if err != nil {
				return err
			}
			c.Color = color
			change.SetColor, change.Color = true, color
		}
		if err := repo.Update(ctx, id, change); err != nil {
			return err
		}
		if wasFixedAssets && !all.isFixedAssetsTree(c) {
			if err := repo.ClearFixedAssetLinks(ctx, id); err != nil {
				return err
			}
		}
		model.FillCategoryDisplayColor(&c)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// Usage reports the instance-wide impact of a shared category for the admin
// merge/delete view. Counts only: it never exposes another owner's ledger.
func (s *CategoryService) Usage(ctx context.Context, actorID, id int64) (repository.CategoryUsage, error) {
	if err := s.requireAdmin(ctx, actorID); err != nil {
		return repository.CategoryUsage{}, err
	}
	if err := s.exists(ctx, id); err != nil {
		return repository.CategoryUsage{}, err
	}
	return s.repo.GlobalUsage(ctx, id)
}

// UserUsage is the caller-scoped count used by per-user diagnostics. It does
// not require admin because it never reveals any other owner's references.
func (s *CategoryService) UserUsage(ctx context.Context, userID, id int64) (repository.CategoryUsage, error) {
	if err := s.exists(ctx, id); err != nil {
		return repository.CategoryUsage{}, err
	}
	return s.repo.Usage(ctx, userID, id)
}

// UserUsageCash counts only cash transactions and splits when Investments is not granted.
func (s *CategoryService) UserUsageCash(ctx context.Context, userID, id int64) (repository.CategoryUsage, error) {
	if err := s.exists(ctx, id); err != nil {
		return repository.CategoryUsage{}, err
	}
	return s.repo.Usage(ctx, userID, id, true)
}

func (s *CategoryService) exists(ctx context.Context, id int64) error {
	_, err := s.repo.GetVisible(ctx, nil, id)
	if errors.Is(err, repository.ErrNotFound) {
		return ErrCategoryNotFound
	}
	return err
}

// Delete removes a shared category after moving every reference across the
// instance to replaceWith (nil = Uncategorized).
func (s *CategoryService) Delete(ctx context.Context, actorID, id int64, replaceWith *int64) (repository.CategoryUsage, error) {
	var moved repository.CategoryUsage
	err := s.change(ctx, actorID, func(repo repository.CategoryRepository, all CategoryCatalog) (err error) {
		if err = all.CheckRemoval(id, replaceWith); err != nil {
			return err
		}
		from, to := all[id], (*model.Category)(nil)
		if replaceWith != nil {
			to = new(all[*replaceWith])
		}
		keepFixedAssets := to != nil && all.isFixedAssetsTree(*to)
		moved, err = repo.Reassign(ctx, &from, to, !keepFixedAssets)
		return err
	})
	if err != nil {
		return repository.CategoryUsage{}, err
	}
	return moved, nil
}

// freeSlug derives an unused slug from the name, suffixing -2, -3, … when two
// names slug the same.
func (all CategoryCatalog) freeSlug(name string) string {
	taken := make(map[string]bool, len(all))
	for _, c := range all {
		taken[c.Slug] = true
	}
	base := CategorySlug(name)
	slug := base
	for i := 2; taken[slug]; i++ {
		slug = fmt.Sprintf("%s-%d", base, i)
	}
	return slug
}

// CategorySlug lowercases letters and digits and joins the runs between them
// with "-". A name with none (all emoji) slugs to "category".
func CategorySlug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
			continue
		}
		dash = true
	}
	if b.Len() == 0 {
		return "category"
	}
	return b.String()
}
