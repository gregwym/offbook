package repository

import (
	"context"

	"gorm.io/gorm"
)

// PlaidCategory says which category one of Plaid's categories belongs to. The
// list is shared by everyone.
type PlaidCategory struct {
	PlaidPrimary  string
	PlaidDetailed string
	CategoryID    int64
}

// PlaidCategories reads the whole list. A row stays with the category it was
// made for. When that was merged away its live successor counts, so undoing the
// merge brings the old filing back, and when it was deleted the row is left out.
func PlaidCategories(ctx context.Context, db *gorm.DB) ([]PlaidCategory, error) {
	var out []PlaidCategory
	err := db.WithContext(ctx).Raw(`WITH RECURSIVE went AS (
			SELECT m.plaid_primary, m.plaid_detailed, c.id, c.deleted_at, c.replaced_by
			FROM plaid_category_map m JOIN categories c ON c.id = m.category_id
			UNION SELECT w.plaid_primary, w.plaid_detailed, c.id, c.deleted_at, c.replaced_by
			FROM went w JOIN categories c ON w.deleted_at IS NOT NULL AND c.id = w.replaced_by)
		SELECT plaid_primary, plaid_detailed, id AS category_id FROM went WHERE deleted_at IS NULL`).Scan(&out).Error
	return out, err
}
