package repository

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// categoryCatalogGeneration advances whenever category maintenance changes
// rows that affect cached Plaid PFC mappings. Long-lived Plaid services use it
// to refresh their in-memory map after an admin merge/delete.
var categoryCatalogGeneration atomic.Uint64

// CategoryCatalogGeneration returns the current shared-catalog generation.
func CategoryCatalogGeneration() uint64 { return categoryCatalogGeneration.Load() }

// BumpCategoryCatalogGeneration tells long-lived caches (such as the Plaid
// PFC mapper) to reload category mappings after a committed maintenance edit.
func BumpCategoryCatalogGeneration() { categoryCatalogGeneration.Add(1) }

// CategoryRepository is the instance-wide shared category catalog. Ownership
// no longer scopes reads or writes: every caller sees the same live rows and
// only authorized service paths may maintain them.
type CategoryRepository interface {
	// GetVisible fetches one live shared category. userID is retained for
	// caller compatibility but no longer limits visibility.
	GetVisible(ctx context.Context, userID *int64, id int64) (*model.Category, error)
	// List returns the complete live shared catalog.
	List(ctx context.Context, userID int64) ([]model.Category, error)
	ReconciliationID(ctx context.Context) (int64, error)
	// NameTaken reports whether a live sibling (same parent, case-insensitive
	// name) already uses this name, ignoring exceptID when non-zero.
	NameTaken(ctx context.Context, parentID *int64, name string, exceptID int64) (bool, error)
	Create(ctx context.Context, c *model.Category) error
	// Update sets name, parent and updated_at atomically and invalidates
	// cached global category suggestions that referenced the changed rows.
	Update(ctx context.Context, id int64, name string, parentID *int64) error
	// Usage counts one owner's references to a category. Internal calls use
	// this so another user's ledger never leaks into per-user feature data.
	Usage(ctx context.Context, userID, id int64) (CategoryUsage, error)
	// GlobalUsage counts every reference across the instance for admin review.
	GlobalUsage(ctx context.Context, id int64) (CategoryUsage, error)
	// IsAdmin reports the current persisted administrator flag for an actor.
	IsAdmin(ctx context.Context, userID int64) (bool, error)
	// Reassign moves every reference to from onto to (nil = Uncategorized),
	// across all owners and households, then soft-deletes from. Callers run it
	// inside a db.Transaction; see CategoryService.Delete.
	Reassign(ctx context.Context, from, to *model.Category) (CategoryUsage, error)
}

// CategoryUsage is what references a category: live transactions and split
// lines, live rules and budgets, and its direct subcategories.
type CategoryUsage struct {
	Transactions  int64 `json:"transactions"`
	Splits        int64 `json:"splits"`
	Rules         int64 `json:"rules"`
	Budgets       int64 `json:"budgets"`
	Subcategories int64 `json:"subcategories"`
}

type categoryRepo struct {
	db *gorm.DB
}

func NewCategoryRepository(db *gorm.DB) CategoryRepository {
	return &categoryRepo{db: db}
}

func (r *categoryRepo) IsAdmin(ctx context.Context, userID int64) (bool, error) {
	var ok bool
	err := r.db.WithContext(ctx).Raw(
		"SELECT COALESCE((SELECT is_admin FROM users WHERE id = ? AND deleted_at IS NULL), FALSE)", userID).Scan(&ok).Error
	return ok, err
}

func (r *categoryRepo) GetVisible(ctx context.Context, _ *int64, id int64) (*model.Category, error) {
	var c model.Category
	if err := r.db.WithContext(ctx).First(&c, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

func (r *categoryRepo) List(ctx context.Context, _ int64) ([]model.Category, error) {
	var out []model.Category
	if err := r.db.WithContext(ctx).Order("name ASC, id ASC").Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func reconciliationCategory(db *gorm.DB) *gorm.DB {
	return db.Model(&model.Category{}).Select("id").
		Where("slug = ? AND deleted_at IS NULL", model.ReconciliationCategorySlug)
}

func (r *categoryRepo) ReconciliationID(ctx context.Context) (int64, error) {
	var category model.Category
	err := reconciliationCategory(r.db.WithContext(ctx)).Take(&category).Error
	return category.ID, err
}

func (r *categoryRepo) NameTaken(ctx context.Context, parentID *int64, name string, exceptID int64) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&model.Category{}).
		Where("parent_id IS NOT DISTINCT FROM ? AND lower(name) = ? AND id <> ?",
			parentID, strings.ToLower(name), exceptID).
		Count(&n).Error
	return n > 0, err
}

func (r *categoryRepo) Create(ctx context.Context, c *model.Category) error {
	return r.db.WithContext(ctx).Create(c).Error
}

func (r *categoryRepo) Update(ctx context.Context, id int64, name string, parentID *int64) error {
	res := r.db.WithContext(ctx).Model(&model.Category{}).
		Where("id = ?", id).
		Updates(map[string]any{"name": name, "parent_id": parentID, "updated_at": gorm.Expr("now()")})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *categoryRepo) Usage(ctx context.Context, userID, id int64) (CategoryUsage, error) {
	var u CategoryUsage
	err := r.db.WithContext(ctx).Raw(`
		SELECT
		  (SELECT count(*) FROM transactions
		    WHERE user_id = @u AND category_id = @c AND deleted_at IS NULL) AS transactions,
		  (SELECT count(*) FROM transaction_splits s JOIN transactions t ON t.id = s.transaction_id
		    WHERE s.user_id = @u AND s.category_id = @c AND t.deleted_at IS NULL) AS splits,
		  (SELECT count(*) FROM categorization_rules
		    WHERE user_id = @u AND category_id = @c AND deleted_at IS NULL) AS rules,
		  (SELECT count(*) FROM budgets
		    WHERE user_id = @u AND category_id = @c AND deleted_at IS NULL) AS budgets,
		  (SELECT count(*) FROM categories
		    WHERE parent_id = @c AND deleted_at IS NULL) AS subcategories`,
		map[string]any{"u": userID, "c": id}).Scan(&u).Error
	return u, err
}

func (r *categoryRepo) GlobalUsage(ctx context.Context, id int64) (CategoryUsage, error) {
	var u CategoryUsage
	err := r.db.WithContext(ctx).Raw(`
		SELECT
		  (SELECT count(*) FROM transactions
		    WHERE category_id = @c AND deleted_at IS NULL) AS transactions,
		  (SELECT count(*) FROM transaction_splits s JOIN transactions t ON t.id = s.transaction_id
		    WHERE s.category_id = @c AND t.deleted_at IS NULL) AS splits,
		  (SELECT count(*) FROM categorization_rules
		    WHERE category_id = @c AND deleted_at IS NULL) AS rules,
		  (SELECT count(*) FROM budgets
		    WHERE category_id = @c AND deleted_at IS NULL) AS budgets,
		  (SELECT count(*) FROM categories
		    WHERE parent_id = @c AND deleted_at IS NULL) AS subcategories`,
		map[string]any{"c": id}).Scan(&u).Error
	return u, err
}

func (r *categoryRepo) Reassign(ctx context.Context, from, to *model.Category) (CategoryUsage, error) {
	db := r.db.WithContext(ctx)
	usage, err := r.GlobalUsage(ctx, from.ID)
	if err != nil {
		return usage, err
	}
	var toID *int64
	if to != nil {
		toID = &to.ID
	}
	args := map[string]any{"from": from.ID, "to": toID}
	steps := []string{
		// Transactions, soft-deleted ones included so a restore can't point
		// at a deleted category. Moving to another category keeps each row's
		// categorization_method and rule: the rule moves with it below.
		// Moving to Uncategorized clears the provenance with the category.
		`UPDATE transactions SET category_id = @to, updated_at = now(),
		   categorization_method = CASE WHEN CAST(@to AS bigint) IS NULL THEN NULL ELSE categorization_method END,
		   categorization_rule_id = CASE WHEN CAST(@to AS bigint) IS NULL THEN NULL ELSE categorization_rule_id END
		 WHERE category_id = @from`,
		`UPDATE transaction_splits SET category_id = @to WHERE category_id = @from`,
		// The rules-run Undo log restores prev_category_id; keep it pointing
		// at a live category (or NULL when the category goes away).
		`UPDATE rule_apply_changes c SET prev_category_id = @to
		   FROM rule_apply_runs r
		  WHERE r.id = c.run_id AND c.prev_category_id = @from`,
		// A rule whose only action was this category has nothing left to do
		// once it goes to Uncategorized: turn it off rather than delete it.
		`UPDATE categorization_rules SET category_id = @to, updated_at = now(),
		   is_active = is_active AND (CAST(@to AS bigint) IS NOT NULL
		     OR coalesce(rename_merchant, '') <> '' OR hide_matches OR mark_reviewed
		     OR cardinality(add_tags) > 0)
		 WHERE category_id = @from`,
		// Runs that created this category must not try to delete a replaced
		// category on Undo; the target may predate the run.
		`UPDATE rule_apply_runs
		    SET created_categories = array_remove(created_categories, CAST(@from AS bigint))
		  WHERE CAST(@from AS bigint) = ANY(created_categories)`,
	}
	if to == nil {
		// Budgets keep their history rows but stop being live budgets.
		steps = append(steps,
			`DELETE FROM classification_answers WHERE category_id = @from`,
			`DELETE FROM plaid_category_map WHERE category_id = @from`,
			`UPDATE budgets SET deleted_at = now(), updated_at = now()
			  WHERE category_id = @from AND deleted_at IS NULL`)
	} else {
		steps = append(steps,
			`UPDATE classification_answers SET category_id = @to WHERE category_id = @from`,
			`UPDATE plaid_category_map SET category_id = @to WHERE category_id = @from`,
			// An active budget whose period the target already budgets for the
			// same owner adds its amount to the target's and is retired; the
			// rest move over. The target's limit history (#580) gains the same
			// amount in every period, so past months stay consistent.
			`UPDATE budget_amounts h SET amount = h.amount + a.amount, updated_at = now()
			   FROM budgets a, budgets b
			  WHERE h.budget_id = b.id
			    AND a.category_id = @from AND a.deleted_at IS NULL AND a.is_active
			    AND b.category_id = @to AND b.deleted_at IS NULL AND b.is_active
			    AND b.period = a.period
			    AND ((a.user_id IS NOT NULL AND a.user_id = b.user_id AND b.household_id IS NULL)
			      OR (a.household_id IS NOT NULL AND a.household_id = b.household_id AND b.user_id IS NULL))`,
			`UPDATE budgets b SET amount = b.amount + a.amount, updated_at = now()
			   FROM budgets a
			  WHERE a.category_id = @from AND a.deleted_at IS NULL AND a.is_active
			    AND b.category_id = @to AND b.deleted_at IS NULL AND b.is_active
			    AND b.period = a.period
			    AND ((a.user_id IS NOT NULL AND a.user_id = b.user_id AND b.household_id IS NULL)
			      OR (a.household_id IS NOT NULL AND a.household_id = b.household_id AND b.user_id IS NULL))`,
			`UPDATE budgets a SET deleted_at = now(), updated_at = now()
			  WHERE a.category_id = @from AND a.deleted_at IS NULL AND a.is_active
			    AND EXISTS (SELECT 1 FROM budgets b
			                 WHERE b.category_id = @to AND b.deleted_at IS NULL
			                   AND b.is_active AND b.period = a.period
			                   AND ((a.user_id IS NOT NULL AND a.user_id = b.user_id AND b.household_id IS NULL)
			                     OR (a.household_id IS NOT NULL AND a.household_id = b.household_id AND b.user_id IS NULL)))`,
			`UPDATE budgets SET category_id = @to, updated_at = now()
			  WHERE category_id = @from`)
	}
	// Subcategories go under the target when it can be a group (top-level,
	// or about to be: a subcategory of from); otherwise they become
	// top-level. The target itself never becomes its own child.
	targetTop := to != nil && (to.ParentID == nil || *to.ParentID == from.ID)
	args["top"] = targetTop
	steps = append(steps,
		`UPDATE categories SET updated_at = now(),
		   parent_id = CASE WHEN @top AND id <> CAST(@to AS bigint) THEN CAST(@to AS bigint) ELSE NULL END
		 WHERE parent_id = @from AND deleted_at IS NULL`,
		`UPDATE categories SET deleted_at = now(), updated_at = now()
		  WHERE id = @from AND deleted_at IS NULL`)
	for _, q := range steps {
		if err := db.Exec(q, args).Error; err != nil {
			return usage, err
		}
	}
	return usage, nil
}

// CategoryUse counts one user's references to every category, with the names
// of its most recent transactions.
func CategoryUse(ctx context.Context, db *gorm.DB, uid int64) (map[int64]CategoryUsage, map[int64][]string, error) {
	var counts []struct {
		ID int64
		CategoryUsage
	}
	if err := db.WithContext(ctx).Raw(`
		SELECT c.id,
		  (SELECT count(*) FROM transactions WHERE user_id = @u AND category_id = c.id AND deleted_at IS NULL) AS transactions,
		  (SELECT count(*) FROM transaction_splits s JOIN transactions t ON t.id = s.transaction_id
		    WHERE s.user_id = @u AND s.category_id = c.id AND t.deleted_at IS NULL) AS splits,
		  (SELECT count(*) FROM categorization_rules WHERE user_id = @u AND category_id = c.id AND deleted_at IS NULL) AS rules,
		  (SELECT count(*) FROM budgets WHERE user_id = @u AND category_id = c.id AND deleted_at IS NULL) AS budgets,
		  (SELECT count(*) FROM categories k WHERE k.parent_id = c.id AND k.deleted_at IS NULL) AS subcategories
		FROM categories c WHERE c.deleted_at IS NULL`, map[string]any{"u": uid}).Scan(&counts).Error; err != nil {
		return nil, nil, err
	}
	usage := make(map[int64]CategoryUsage, len(counts))
	for _, c := range counts {
		usage[c.ID] = c.CategoryUsage
	}
	var recent []struct {
		CategoryID int64
		Name       string
	}
	err := db.WithContext(ctx).Raw(`
		SELECT category_id, name FROM (
		  SELECT category_id, COALESCE(NULLIF(TRIM(description_clean), ''), NULLIF(TRIM(description), ''), TRIM(merchant_name)) AS name,
		    row_number() OVER (PARTITION BY category_id ORDER BY transaction_date DESC, id DESC) AS n
		  FROM transactions WHERE user_id = ? AND category_id IS NOT NULL AND deleted_at IS NULL
		) t WHERE n <= 8 AND name <> '' ORDER BY category_id, n`, uid).Scan(&recent).Error
	names := map[int64][]string{}
	for _, r := range recent {
		names[r.CategoryID] = append(names[r.CategoryID], r.Name)
	}
	return usage, names, err
}
