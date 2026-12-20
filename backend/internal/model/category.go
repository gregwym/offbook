package model

import (
	"strings"
	"time"

	"gorm.io/gorm"
)

const (
	ReconciliationCategorySlug = "reconciliation"
	IncomeCategorySlug         = "income"
	TransferCategorySlug       = "transfer"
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

// IsIncomeCategory reports whether cat is the Income category itself or a
// direct subcategory of Income. parent is cat's resolved parent, nil for a
// top-level category.
func IsIncomeCategory(cat *Category, parent *Category) bool {
	if cat == nil {
		return false
	}
	if strings.EqualFold(cat.Slug, IncomeCategorySlug) {
		return true
	}
	return parent != nil && strings.EqualFold(parent.Slug, IncomeCategorySlug)
}

// IsRoleCategory reports whether deleting or re-parenting this category would
// change accounting behavior: income, transfer and reconciliation keep their
// roles even when an administrator renames them.
func (c Category) IsRoleCategory() bool {
	switch c.Slug {
	case IncomeCategorySlug, TransferCategorySlug, ReconciliationCategorySlug:
		return true
	}
	return false
}
