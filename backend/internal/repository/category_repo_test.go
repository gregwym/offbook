package repository_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// seedCategory inserts a legacy user-created category (user_id non-nil) and
// registers cleanup. Returns the new category id.
func seedCategory(t *testing.T, g *gorm.DB, userID int64, slug string) int64 {
	t.Helper()
	c := &model.Category{
		UserID: &userID,
		Name:   slug,
		Slug:   slug,
	}
	if err := g.Create(c).Error; err != nil {
		t.Fatalf("seed category: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, c.ID) })
	return c.ID
}

// TestCategoryRepo_ListSharedCatalog asserts List returns the single shared
// catalog: seeded rows plus every legacy/custom category, never scoped to the
// caller's user_id. GetVisible resolves any live shared category.
func TestCategoryRepo_ListSharedCatalog(t *testing.T) {
	g := openTestDB(t)
	repo := repository.NewCategoryRepository(g)
	ctx := context.Background()

	userA := seedTestUser(t, g)
	userB := seedTestUser(t, g)
	stamp := time.Now().UnixNano()
	catA := seedCategory(t, g, userA, fmt.Sprintf("cat-a-%d", stamp))
	catB := seedCategory(t, g, userB, fmt.Sprintf("cat-b-%d", stamp))

	listA, err := repo.List(ctx, userA)
	if err != nil {
		t.Fatalf("List(A): %v", err)
	}

	var sawA, sawB, sawSystem bool
	for _, c := range listA {
		switch {
		case c.ID == catA:
			sawA = true
		case c.ID == catB:
			sawB = true
		case c.Slug == "groceries":
			sawSystem = true
		}
	}
	if !sawA || !sawB {
		t.Fatalf("shared list missing categories: sawA=%v sawB=%v", sawA, sawB)
	}
	if !sawSystem {
		t.Error("List missing seeded groceries category")
	}
	if got, err := repo.GetVisible(ctx, &userA, catB); err != nil || got.ID != catB {
		t.Fatalf("GetVisible(catB as A)=%+v err=%v", got, err)
	}
}
