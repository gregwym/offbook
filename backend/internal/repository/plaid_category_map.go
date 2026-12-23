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

// PlaidCategories reads the whole list.
func PlaidCategories(ctx context.Context, db *gorm.DB) ([]PlaidCategory, error) {
	var out []PlaidCategory
	err := db.WithContext(ctx).Table("plaid_category_map").Select("plaid_primary, plaid_detailed, category_id").Find(&out).Error
	return out, err
}
