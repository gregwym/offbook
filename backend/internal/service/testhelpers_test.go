package service_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/records"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// seedTestUser creates a throwaway user and registers cleanup. The
// cleanup cascades by user_id over every table that carries it — keeps
// integration tests independent regardless of whether the test itself
// remembered to scrub its rows.
func seedTestUser(t testing.TB, g *gorm.DB) int64 {
	t.Helper()
	u := &model.User{
		Email:                  fmt.Sprintf("svc-test-%d-%d@example.test", time.Now().UnixNano(), len(t.Name())),
		PasswordHash:           "x",
		IsAdmin:                true,
		LastScope:              model.ScopePersonal,
		DefaultScope:           model.ScopePersonal,
		PrimaryCurrencyAssetID: testutil.LookupUSDAssetID(t, g),
	}
	if err := g.Create(u).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() {
		// Cascade scrub: child rows first, then the user. None of these
		// tables have ON DELETE CASCADE, so order matters.
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.LoanPayment{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.LoanTerm{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.Transaction{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.Position{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.Budget{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.SavingsGoal{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.CategorizationRule{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.Account{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.Category{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.AIThread{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.Session{})
		g.Unscoped().Delete(&model.User{}, u.ID)
	})
	return u.ID
}

// seedMemberUser creates a non-administrator throwaway user for permission
// tests.
func seedMemberUser(t testing.TB, g *gorm.DB) int64 {
	t.Helper()
	u := &model.User{
		Email:                  fmt.Sprintf("svc-member-%d-%d@example.test", time.Now().UnixNano(), len(t.Name())),
		PasswordHash:           "x",
		IsAdmin:                false,
		LastScope:              model.ScopePersonal,
		DefaultScope:           model.ScopePersonal,
		PrimaryCurrencyAssetID: testutil.LookupUSDAssetID(t, g),
	}
	if err := g.Create(u).Error; err != nil {
		t.Fatalf("seed member user: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.Transaction{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.Position{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.Budget{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.SavingsGoal{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.CategorizationRule{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.Account{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.Category{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.AIThread{})
		g.Unscoped().Where("user_id = ?", u.ID).Delete(&model.Session{})
		g.Unscoped().Delete(&model.User{}, u.ID)
	})
	return u.ID
}

func categorySlugID(t testing.TB, g *gorm.DB, slug string) int64 {
	t.Helper()
	var c model.Category
	if err := g.Where("slug = ?", slug).First(&c).Error; err != nil {
		t.Fatalf("load category %q: %v", slug, err)
	}
	return c.ID
}

// undo takes back a change like the web app and the assistant do.
func undo(t *testing.T, g *gorm.DB, userID, receiptID int64) (restored, kept int) {
	t.Helper()
	out, err := records.New(g, nil).Undo(context.Background(), userID, receiptID, false)
	if err != nil {
		t.Fatalf("undo %d: %v", receiptID, err)
	}
	return len(out.Changes), len(out.Kept)
}
