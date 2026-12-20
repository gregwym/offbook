package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// MaxCategoryName caps a category's name, in characters.
const MaxCategoryName = 60

var (
	ErrInvalidCategoryName   = errors.New("category name must be 1-60 characters")
	ErrCategoryNameTaken     = errors.New("a category with this name already exists")
	ErrInvalidParent         = errors.New("parent must be an existing top-level category")
	ErrCategoryReadOnly      = errors.New("built-in categories can't be renamed or deleted")
	ErrCategoryAdminRequired = errors.New("only an instance administrator can manage categories")
	ErrCategoryRoleProtected = errors.New("income, transfer and reconciliation categories keep their accounting role and can't be deleted or moved")
	ErrCategoryNotFound      = errors.New("category not found")
	ErrInvalidReplacement    = errors.New("pick another existing category, or Uncategorized")
)

// CategoryService serves the single instance-wide shared category catalog.
// Every authenticated user may read it and select its categories for their
// own ledger, rules and budgets; only an administrator whose current database
// record has IsAdmin may create, rename, move, merge or delete entries.
type CategoryService struct {
	repo  repository.CategoryRepository
	db    *gorm.DB
	users repository.UserRepository
}

// WithDB enables transactional Update/Delete and automatically wires the
// user repository used for administrator checks when not set explicitly.
func (s *CategoryService) WithDB(db *gorm.DB) *CategoryService {
	s.db = db
	if s.users == nil {
		s.users = repository.NewUserRepository(db)
	}
	return s
}

func (s *CategoryService) WithUsers(users repository.UserRepository) *CategoryService {
	s.users = users
	return s
}

func NewCategoryService(repo repository.CategoryRepository) *CategoryService {
	return &CategoryService{repo: repo}
}

func (s *CategoryService) requireAdmin(ctx context.Context, userID int64) error {
	if s.users == nil {
		ok, err := s.repo.IsAdmin(ctx, userID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrCategoryAdminRequired
		}
		return nil
	}
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrCategoryAdminRequired
		}
		return err
	}
	if !u.IsAdmin {
		return ErrCategoryAdminRequired
	}
	return nil
}

func (s *CategoryService) List(ctx context.Context, userID int64) ([]model.Category, error) {
	return s.repo.List(ctx, userID)
}

// CreateCategoryInput is a new shared category. ParentID, when set, must be a
// visible top-level category, so the taxonomy stays two levels deep.
type CreateCategoryInput struct {
	Name     string
	ParentID *int64
}

// UpdateCategoryInput patches a shared category. Name changes the display
// label (slug stays stable); SetParent + ParentID moves it, with a nil
// ParentID moving it to the top level.
type UpdateCategoryInput struct {
	Name      *string
	SetParent bool
	ParentID  *int64
}

// Create adds a shared category. Only administrators may call it.
func (s *CategoryService) Create(ctx context.Context, actorID int64, in CreateCategoryInput) (*model.Category, error) {
	if err := s.requireAdmin(ctx, actorID); err != nil {
		return nil, err
	}
	if in.ParentID != nil {
		p, err := s.repo.GetVisible(ctx, nil, *in.ParentID)
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return nil, ErrInvalidParent
			}
			return nil, err
		}
		if p.ParentID != nil {
			return nil, ErrInvalidParent
		}
	}
	name, err := s.checkName(ctx, s.repo, in.ParentID, in.Name, 0)
	if err != nil {
		return nil, err
	}
	slug, err := s.freeSlug(ctx, s.repo, name)
	if err != nil {
		return nil, err
	}
	c := &model.Category{UserID: &actorID, ParentID: in.ParentID, Name: name, Slug: slug}
	if err := s.repo.Create(ctx, c); err != nil {
		if isUniqueViolation(err) {
			return nil, ErrCategoryNameTaken
		}
		return nil, fmt.Errorf("create category: %w", err)
	}
	return c, nil
}

// Rename changes a shared category's display name. The slug stays put: it is
// the category's stable role/key, not a display label.
func (s *CategoryService) Rename(ctx context.Context, actorID, id int64, name string) (*model.Category, error) {
	return s.Update(ctx, actorID, id, UpdateCategoryInput{Name: &name})
}

// Update renames and/or moves a shared category in one transaction, with an
// administrator check against the current user record.
func (s *CategoryService) Update(ctx context.Context, actorID, id int64, in UpdateCategoryInput) (*model.Category, error) {
	if err := s.requireAdmin(ctx, actorID); err != nil {
		return nil, err
	}
	if s.db == nil {
		c, err := s.repo.GetVisible(ctx, nil, id)
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return nil, ErrCategoryNotFound
			}
			return nil, err
		}
		return s.applyUpdate(ctx, s.repo, c, in)
	}
	var out *model.Category
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked int64
		if err := tx.Raw("SELECT id FROM categories WHERE id = ? AND deleted_at IS NULL FOR UPDATE", id).Scan(&locked).Error; err != nil {
			return err
		}
		if locked == 0 {
			return ErrCategoryNotFound
		}
		repo := repository.NewCategoryRepository(tx)
		c, err := repo.GetVisible(ctx, nil, id)
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return ErrCategoryNotFound
			}
			return err
		}
		out, err = s.applyUpdate(ctx, repo, c, in)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrCategoryNotFound) || errors.Is(err, ErrCategoryAdminRequired) ||
			errors.Is(err, ErrCategoryNameTaken) || errors.Is(err, ErrInvalidCategoryName) ||
			errors.Is(err, ErrInvalidParent) || errors.Is(err, ErrCategoryRoleProtected) {
			return nil, err
		}
		return nil, fmt.Errorf("update category: %w", err)
	}
	return out, nil
}

func (s *CategoryService) applyUpdate(ctx context.Context, repo repository.CategoryRepository, c *model.Category, in UpdateCategoryInput) (*model.Category, error) {
	newParent := c.ParentID
	if in.SetParent {
		newParent = in.ParentID
		if newParent != nil {
			if *newParent == c.ID {
				return nil, ErrInvalidParent
			}
			p, err := repo.GetVisible(ctx, nil, *newParent)
			if err != nil {
				if errors.Is(err, repository.ErrNotFound) {
					return nil, ErrInvalidParent
				}
				return nil, err
			}
			if p.ParentID != nil {
				return nil, ErrInvalidParent
			}
			if c.IsRoleCategory() {
				return nil, ErrCategoryRoleProtected
			}
			// The taxonomy is two levels deep: a category that still groups
			// subcategories cannot move under another parent.
			if c.ParentID == nil {
				taken, err := repoHasChildren(ctx, repo, c.ID)
				if err != nil {
					return nil, err
				}
				if taken {
					return nil, ErrInvalidParent
				}
			}
		}
	}
	name := c.Name
	if in.Name != nil {
		clean, err := s.checkName(ctx, repo, newParent, *in.Name, c.ID)
		if err != nil {
			return nil, err
		}
		name = clean
	} else if parentChanged(c.ParentID, newParent) {
		taken, err := repo.NameTaken(ctx, newParent, name, c.ID)
		if err != nil {
			return nil, err
		}
		if taken {
			return nil, ErrCategoryNameTaken
		}
	}
	if err := repo.Update(ctx, c.ID, name, newParent); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrCategoryNotFound
		}
		if isUniqueViolation(err) {
			return nil, ErrCategoryNameTaken
		}
		return nil, err
	}
	c.Name = name
	c.ParentID = newParent
	return c, nil
}

func parentChanged(a, b *int64) bool {
	if a == nil || b == nil {
		return a != b
	}
	return *a != *b
}

func repoHasChildren(ctx context.Context, repo repository.CategoryRepository, id int64) (bool, error) {
	// List is the shared live list; checking the one-row query avoids
	// changing the repository interface for a small validation.
	cats, err := repo.List(ctx, 0)
	if err != nil {
		return false, err
	}
	for i := range cats {
		if cats[i].ParentID != nil && *cats[i].ParentID == id && cats[i].ID != id {
			return true, nil
		}
	}
	return false, nil
}

// Usage reports the instance-wide impact of a shared category for the admin
// merge/delete view. Counts only: it never exposes another owner's ledger.
func (s *CategoryService) Usage(ctx context.Context, actorID, id int64) (repository.CategoryUsage, error) {
	if err := s.requireAdmin(ctx, actorID); err != nil {
		return repository.CategoryUsage{}, err
	}
	if _, err := s.repo.GetVisible(ctx, nil, id); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return repository.CategoryUsage{}, ErrCategoryNotFound
		}
		return repository.CategoryUsage{}, err
	}
	return s.repo.GlobalUsage(ctx, id)
}

// UserUsage is the caller-scoped count used by per-user diagnostics. It does
// not require admin because it never reveals any other owner's references.
func (s *CategoryService) UserUsage(ctx context.Context, userID, id int64) (repository.CategoryUsage, error) {
	if _, err := s.repo.GetVisible(ctx, nil, id); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return repository.CategoryUsage{}, ErrCategoryNotFound
		}
		return repository.CategoryUsage{}, err
	}
	return s.repo.Usage(ctx, userID, id)
}

// Delete merges/removes a shared category after moving every reference across
// the instance to replaceWith (nil = Uncategorized), in one transaction. The
// income, transfer and reconciliation roles can be renamed but never removed.
func (s *CategoryService) Delete(ctx context.Context, actorID, id int64, replaceWith *int64) (repository.CategoryUsage, error) {
	if err := s.requireAdmin(ctx, actorID); err != nil {
		return repository.CategoryUsage{}, err
	}
	if s.db == nil {
		c, err := s.repo.GetVisible(ctx, nil, id)
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return repository.CategoryUsage{}, ErrCategoryNotFound
			}
			return repository.CategoryUsage{}, err
		}
		if c.IsRoleCategory() {
			return repository.CategoryUsage{}, ErrCategoryRoleProtected
		}
		var to *model.Category
		if replaceWith != nil {
			if *replaceWith == id {
				return repository.CategoryUsage{}, ErrInvalidReplacement
			}
			to, err = s.repo.GetVisible(ctx, nil, *replaceWith)
			if err != nil {
				if errors.Is(err, repository.ErrNotFound) {
					return repository.CategoryUsage{}, ErrInvalidReplacement
				}
				return repository.CategoryUsage{}, err
			}
		}
		moved, err := s.repo.Reassign(ctx, c, to)
		if err == nil {
			repository.BumpCategoryCatalogGeneration()
		}
		return moved, err
	}
	var moved repository.CategoryUsage
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		repo := repository.NewCategoryRepository(tx)
		// Lock the row so a concurrent delete or merge of the same category
		// waits, then re-reads it as deleted.
		var locked int64
		if err := tx.Raw("SELECT id FROM categories WHERE id = ? AND deleted_at IS NULL FOR UPDATE", id).Scan(&locked).Error; err != nil {
			return err
		}
		if locked == 0 {
			return ErrCategoryNotFound
		}
		from, err := repo.GetVisible(ctx, nil, id)
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return ErrCategoryNotFound
			}
			return err
		}
		if from.IsRoleCategory() {
			return ErrCategoryRoleProtected
		}
		var to *model.Category
		if replaceWith != nil {
			if *replaceWith == id {
				return ErrInvalidReplacement
			}
			c, err := repo.GetVisible(ctx, nil, *replaceWith)
			if err != nil {
				if errors.Is(err, repository.ErrNotFound) {
					return ErrInvalidReplacement
				}
				return err
			}
			to = c
		}
		moved, err = repo.Reassign(ctx, from, to)
		return err
	})
	if err == nil {
		repository.BumpCategoryCatalogGeneration()
	}
	if err != nil {
		var empty repository.CategoryUsage
		if errors.Is(err, ErrCategoryNotFound) || errors.Is(err, ErrCategoryAdminRequired) ||
			errors.Is(err, ErrCategoryReadOnly) || errors.Is(err, ErrCategoryRoleProtected) ||
			errors.Is(err, ErrInvalidReplacement) {
			return empty, err
		}
		return empty, fmt.Errorf("delete category: %w", err)
	}
	return moved, nil
}

func (s *CategoryService) checkName(ctx context.Context, repo repository.CategoryRepository, parentID *int64, name string, exceptID int64) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" || utf8.RuneCountInString(name) > MaxCategoryName {
		return "", ErrInvalidCategoryName
	}
	taken, err := repo.NameTaken(ctx, parentID, name, exceptID)
	if err != nil {
		return "", err
	}
	if taken {
		return "", ErrCategoryNameTaken
	}
	return name, nil
}

// freeSlug derives a slug from the name that is free in the instance-wide
// namespace, suffixing -2, -3, … when two names slug the same.
func (s *CategoryService) freeSlug(ctx context.Context, repo repository.CategoryRepository, name string) (string, error) {
	base := slugify(name)
	for i := 1; i <= 50; i++ {
		slug := base
		if i > 1 {
			slug = fmt.Sprintf("%s-%d", base, i)
		}
		taken, err := repo.SlugTaken(ctx, slug)
		if err != nil {
			return "", err
		}
		if !taken {
			return slug, nil
		}
	}
	return "", ErrCategoryNameTaken
}

// slugify lowercases letters and digits and joins the runs between them
// with "-". A name with none (all emoji) slugs to "category".
func slugify(name string) string {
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
