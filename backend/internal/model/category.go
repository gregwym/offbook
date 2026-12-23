package model

import (
	"time"

	"gorm.io/gorm"
)

const (
	ReconciliationCategorySlug = "reconciliation"
	IncomeCategorySlug         = "income"
	TransferCategorySlug       = "transfer"

	// Fixed categories for investment activity (ADR 0047).
	InvestmentsCategorySlug     = "investments"
	InvestmentBuysCategorySlug  = "investment-buys"
	InvestmentSellsCategorySlug = "investment-sells"
	DividendsCategorySlug       = "dividends"
)

type Category struct {
	ID int64 `gorm:"primaryKey" json:"id"`
	// UserID is legacy provenance from the pre-shared catalog. Every live
	// category is instance-wide now; reads and writes never scope by this
	// column. New shared categories leave it NULL. Kept nullable so a
	// rollback to the previous schema can restore legacy ownership.
	UserID *int64 `json:"user_id,omitempty"`
	// ParentID groups one level of subcategories under a top-level category.
	ParentID *int64 `json:"parent_id,omitempty"`
	Name     string `gorm:"not null" json:"name"`
	// Slug is the stable role/API key. Renaming changes Name, not Slug.
	Slug      string         `gorm:"not null" json:"slug"`
	Icon      *string        `json:"icon,omitempty"`
	Color     *string        `json:"color,omitempty"`
	IsSystem  bool           `gorm:"not null;default:false" json:"is_system"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`

	Parent   *Category  `gorm:"foreignKey:ParentID" json:"-"`
	Children []Category `gorm:"foreignKey:ParentID" json:"-"`
}

func (Category) TableName() string { return "categories" }

// IsReconciliationCategory identifies the protected reconciliation role by
// its stable slug, independent of display name or creator.
func (c Category) IsReconciliationCategory() bool {
	return c.Slug == ReconciliationCategorySlug
}

// IsUncountedCategory reports whether cat is neither income nor spending: money
// moved between accounts, or swapped for a holding. It matches the SQL function
// txn_in_uncounted_category. parent is cat's resolved parent, nil for a
// top-level category.
func IsUncountedCategory(cat *Category, parent *Category) bool {
	if cat == nil {
		return false
	}
	switch cat.Slug {
	case TransferCategorySlug, InvestmentBuysCategorySlug, InvestmentSellsCategorySlug:
		return true
	}
	return parent != nil && parent.Slug == TransferCategorySlug
}

// IsIncomeCategory reports whether cat is Income, Investments or a direct
// subcategory of either, except buys and sells. It matches the SQL function
// txn_in_income_category.
func IsIncomeCategory(cat *Category, parent *Category) bool {
	if cat == nil || IsUncountedCategory(cat, parent) {
		return false
	}
	income := func(c *Category) bool { return c.Slug == IncomeCategorySlug || c.Slug == InvestmentsCategorySlug }
	return income(cat) || parent != nil && income(parent)
}

// IsRoleCategory reports whether deleting or re-parenting this category would
// change accounting behavior. They keep their roles even when an administrator
// renames them.
func (c Category) IsRoleCategory() bool {
	switch c.Slug {
	case IncomeCategorySlug, TransferCategorySlug, ReconciliationCategorySlug,
		InvestmentsCategorySlug, InvestmentBuysCategorySlug, InvestmentSellsCategorySlug, DividendsCategorySlug:
		return true
	}
	return false
}
