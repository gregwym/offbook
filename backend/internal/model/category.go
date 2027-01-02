package model

import (
	"time"

	"gorm.io/gorm"
)

const (
	ReconciliationCategorySlug = "reconciliation"
	IncomeCategorySlug         = "income"
	TransferCategorySlug       = "transfer"
	FixedAssetsCategorySlug    = "fixed-assets"

	// Trades and splits, and what money earns under Income (ADR 0047).
	InvestmentsCategorySlug     = "investments"
	InvestmentBuysCategorySlug  = "investment-buys"
	InvestmentSellsCategorySlug = "investment-sells"
	StockSplitsCategorySlug     = "stock-splits"
	InterestCategorySlug        = "interest"
	DividendsCategorySlug       = "dividends"
	RewardsCategorySlug         = "rewards"
)

// CategoryColorPalette is the one palette shared by automatic category
// colors, the frontend swatches and the Settings editor. Its order keeps
// adjacent palette entries easy to tell apart.
var CategoryColorPalette = []string{
	"#3B82F6", "#F59E0B", "#10B981", "#8B5CF6", "#EC4899", "#06B6D4",
	"#F97316", "#6366F1", "#84CC16", "#D946EF", "#0EA5E9", "#EF4444",
	"#14B8A6", "#EAB308", "#A855F7", "#F43F5E",
}

// DefaultCategoryColor is the stable display color for an uncolored category.
// It depends only on the category's persistent ID, never on its name, parent
// or position in a list.
func DefaultCategoryColor(id int64) string {
	n := int64(len(CategoryColorPalette))
	i := id % n
	if i < 0 {
		i += n
	}
	return CategoryColorPalette[i]
}

// FillCategoryDisplayColor gives an uncolored category its stable default
// when it is read. A stored color always wins.
func FillCategoryDisplayColor(c *Category) {
	if c == nil || c.Color != nil && *c.Color != "" {
		return
	}
	color := DefaultCategoryColor(c.ID)
	c.Color = &color
}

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

// IsUncountedCategory reports whether cat is neither income nor spending:
// Transfer, Investments, Fixed assets or a direct subcategory of one. It
// matches the SQL function txn_in_uncounted_category. parent is cat's resolved
// parent, nil for a top-level category.
func IsUncountedCategory(cat *Category, parent *Category) bool {
	return inTree(cat, parent, TransferCategorySlug) || inTree(cat, parent, InvestmentsCategorySlug) ||
		inTree(cat, parent, FixedAssetsCategorySlug)
}

// IsFixedAssetsCategory reports whether cat is Fixed assets or one of its
// direct subcategories.
func IsFixedAssetsCategory(cat *Category, parent *Category) bool {
	return inTree(cat, parent, FixedAssetsCategorySlug)
}

// IsIncomeCategory reports whether cat is Income or a direct subcategory. It
// matches the SQL function txn_in_income_category.
func IsIncomeCategory(cat *Category, parent *Category) bool {
	return inTree(cat, parent, IncomeCategorySlug)
}

func inTree(cat, parent *Category, slug string) bool {
	return cat != nil && (cat.Slug == slug || parent != nil && parent.Slug == slug)
}

// IsRoleCategory reports whether deleting or re-parenting this category would
// change accounting behavior. They keep their roles even when an administrator
// renames them.
func (c Category) IsRoleCategory() bool {
	switch c.Slug {
	case IncomeCategorySlug, TransferCategorySlug, FixedAssetsCategorySlug, ReconciliationCategorySlug,
		InvestmentsCategorySlug, InvestmentBuysCategorySlug, InvestmentSellsCategorySlug, StockSplitsCategorySlug,
		InterestCategorySlug, DividendsCategorySlug, RewardsCategorySlug:
		return true
	}
	return false
}
