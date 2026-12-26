package repository

import (
	"context"

	"gorm.io/gorm"
)

// Successors says which live category stands for each category: itself, or the
// one it was merged into. One that was deleted is left out. What refers to a
// category without being the owner's own record, such as the bank's categories
// and the model's answers, keeps its reference and is read through this, so
// undoing a merge gives it back.
func Successors(ctx context.Context, db *gorm.DB) (map[int64]int64, error) {
	var rows []struct{ Was, ID int64 }
	err := db.WithContext(ctx).Raw(`WITH RECURSIVE went AS (
			SELECT id AS was, id, deleted_at, replaced_by FROM categories
			UNION SELECT w.was, c.id, c.deleted_at, c.replaced_by
			FROM went w JOIN categories c ON w.deleted_at IS NOT NULL AND c.id = w.replaced_by)
		SELECT was, id FROM went WHERE deleted_at IS NULL`).Scan(&rows).Error
	out := make(map[int64]int64, len(rows))
	for _, r := range rows {
		out[r.Was] = r.ID
	}
	return out, err
}

// PlaidCategory says which category one of Plaid's categories belongs to. The
// list is shared by everyone.
type PlaidCategory struct {
	PlaidPrimary  string
	PlaidDetailed string
	CategoryID    int64
}

// PlaidCategories reads the whole list with the categories that are live now.
func PlaidCategories(ctx context.Context, db *gorm.DB) ([]PlaidCategory, error) {
	live, err := Successors(ctx, db)
	if err != nil {
		return nil, err
	}
	var rows, out []PlaidCategory
	if err := db.WithContext(ctx).Raw("SELECT plaid_primary, plaid_detailed, category_id FROM plaid_category_map").Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.CategoryID = live[r.CategoryID]; r.CategoryID != 0 {
			out = append(out, r)
		}
	}
	return out, nil
}
