package service_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// systemCategoryID returns a seeded system category (migration 000002).
func systemCategoryID(t *testing.T, slug string) int64 {
	t.Helper()
	g := openTestDB(t)
	var c model.Category
	if err := g.Where("slug = ?", slug).First(&c).Error; err != nil {
		t.Fatalf("system category %q: %v", slug, err)
	}
	return c.ID
}

// TestCategoryService_CreateRename covers the shared catalog: administrators
// create and rename categories seen by every account, names stay unique among
// siblings, and ordinary members cannot maintain the catalog.
func TestCategoryService_CreateRename(t *testing.T) {
	ctx := context.Background()
	g := openTestDB(t)
	svc := service.NewCategoryService(repository.NewCategoryRepository(g)).WithDB(g)
	alice := seedTestUser(t, g)
	bob := seedTestUser(t, g)
	member := seedMemberUser(t, g)
	food := systemCategoryID(t, "food-and-dining")
	t.Cleanup(func() { g.Exec("UPDATE categories SET name = 'Food & Dining' WHERE id = ?", food) })

	coffee, err := svc.Create(ctx, alice, service.CreateCategoryInput{Name: "  Coffee   shops ", ParentID: &food})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if coffee.Name != "Coffee shops" || coffee.Slug != "coffee-shops" || coffee.UserID == nil || *coffee.UserID != alice || coffee.ParentID == nil || *coffee.ParentID != food || coffee.IsSystem {
		t.Fatalf("created = %+v", coffee)
	}

	t.Run("listed for every account", func(t *testing.T) {
		mine, _ := svc.List(ctx, alice)
		theirs, _ := svc.List(ctx, bob)
		plain, _ := svc.List(ctx, member)
		if !hasCategory(mine, coffee.ID) || !hasCategory(theirs, coffee.ID) || !hasCategory(plain, coffee.ID) {
			t.Error("shared category missing from another account's list")
		}
	})

	t.Run("same name under another parent stays separate", func(t *testing.T) {
		other, err := svc.Create(ctx, bob, service.CreateCategoryInput{Name: "Coffee shops"})
		if err != nil {
			t.Fatalf("bob Create under another parent: %v", err)
		}
		if other.ID == coffee.ID || other.ParentID != nil || other.Name != "Coffee shops" || other.Slug == coffee.Slug {
			t.Fatalf("distinct same-name category = %+v", other)
		}
		if _, err := svc.Create(ctx, alice, service.CreateCategoryInput{Name: "coffee SHOPS"}); !errors.Is(err, service.ErrCategoryNameTaken) {
			t.Fatalf("duplicate sibling err = %v, want ErrCategoryNameTaken", err)
		}
	})

	t.Run("slug collision gets a suffix", func(t *testing.T) {
		c, err := svc.Create(ctx, alice, service.CreateCategoryInput{Name: "Coffee-shops!"})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		if !strings.HasPrefix(c.Slug, "coffee-shops") || c.Slug == coffee.Slug {
			t.Errorf("slug = %q, want a unique coffee-shops suffix", c.Slug)
		}
	})

	errCases := []struct {
		name  string
		actor int64
		in    service.CreateCategoryInput
		want  error
	}{
		{"blank name", alice, service.CreateCategoryInput{Name: "   "}, service.ErrInvalidCategoryName},
		{"name too long", alice, service.CreateCategoryInput{Name: strings.Repeat("é", 61)}, service.ErrInvalidCategoryName},
		{"duplicate sibling any case", alice, service.CreateCategoryInput{Name: "COFFEE SHOPS", ParentID: &food}, service.ErrCategoryNameTaken},
		{"duplicate of a system category", alice, service.CreateCategoryInput{Name: "groceries"}, service.ErrCategoryNameTaken},
		{"parent is a child category", alice, service.CreateCategoryInput{Name: "Espresso", ParentID: &coffee.ID}, service.ErrInvalidParent},
		{"parent does not exist", alice, service.CreateCategoryInput{Name: "Espresso", ParentID: new(int64(-1))}, service.ErrInvalidParent},
		{"ordinary member create", member, service.CreateCategoryInput{Name: "Member only"}, service.ErrCategoryAdminRequired},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.Create(ctx, tc.actor, tc.in); !errors.Is(err, tc.want) {
				t.Fatalf("Create err = %v, want %v", err, tc.want)
			}
		})
	}

	t.Run("another administrator can use the shared parent", func(t *testing.T) {
		bobs, err := svc.Create(ctx, bob, service.CreateCategoryInput{Name: "Bob only"})
		if err != nil {
			t.Fatalf("bob Create: %v", err)
		}
		child, err := svc.Create(ctx, alice, service.CreateCategoryInput{Name: "Under Bob", ParentID: &bobs.ID})
		if err != nil || child.ParentID == nil || *child.ParentID != bobs.ID {
			t.Fatalf("child under shared parent=%+v err=%v", child, err)
		}
		if _, err := svc.Rename(ctx, member, bobs.ID, "Mine now"); !errors.Is(err, service.ErrCategoryAdminRequired) {
			t.Fatalf("member rename err = %v, want ErrCategoryAdminRequired", err)
		}
	})

	t.Run("rename keeps the slug and can rename defaults", func(t *testing.T) {
		c, err := svc.Rename(ctx, alice, coffee.ID, "Coffee")
		if err != nil {
			t.Fatalf("Rename: %v", err)
		}
		if c.Name != "Coffee" || c.Slug != "coffee-shops" {
			t.Errorf("renamed = %q/%q", c.Name, c.Slug)
		}
		if _, err := svc.Rename(ctx, alice, coffee.ID, "coffee"); err != nil {
			t.Errorf("case-only rename: %v", err)
		}
		renamedDefault, err := svc.Rename(ctx, alice, food, "Eating")
		if err != nil || renamedDefault.Name != "Eating" || renamedDefault.Slug != "food-and-dining" {
			t.Fatalf("default rename=%+v err=%v", renamedDefault, err)
		}
		if _, err := svc.Rename(ctx, alice, food, "Food & Dining"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("rename errors", func(t *testing.T) {
		if _, err := svc.Rename(ctx, member, food, "Eating"); !errors.Is(err, service.ErrCategoryAdminRequired) {
			t.Errorf("member rename err = %v, want ErrCategoryAdminRequired", err)
		}
		sibling, err := svc.Create(ctx, alice, service.CreateCategoryInput{Name: "Coffee sibling", ParentID: &food})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Rename(ctx, alice, sibling.ID, "Coffee"); !errors.Is(err, service.ErrCategoryNameTaken) {
			t.Errorf("dup sibling rename err = %v, want ErrCategoryNameTaken", err)
		}
		if _, err := svc.Rename(ctx, alice, coffee.ID, "Travel"); err != nil {
			t.Errorf("same name under another parent should be allowed: %v", err)
		}
		if _, err := svc.Rename(ctx, alice, coffee.ID, ""); !errors.Is(err, service.ErrInvalidCategoryName) {
			t.Errorf("blank rename err = %v, want ErrInvalidCategoryName", err)
		}
	})
}

func TestCategoryService_UpdateMoveAndRoles(t *testing.T) {
	ctx := context.Background()
	g := openTestDB(t)
	svc := service.NewCategoryService(repository.NewCategoryRepository(g)).WithDB(g)
	admin := seedTestUser(t, g)
	member := seedMemberUser(t, g)
	food := systemCategoryID(t, "food-and-dining")
	transport := systemCategoryID(t, "transportation")
	transferID := systemCategoryID(t, "transfer")
	t.Cleanup(func() { g.Exec("UPDATE categories SET name = 'Transfer' WHERE id = ?", transferID) })

	root, err := svc.Create(ctx, admin, service.CreateCategoryInput{Name: "Move Root"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := svc.Create(ctx, admin, service.CreateCategoryInput{Name: "Move Child", ParentID: &root.ID})
	if err != nil {
		t.Fatal(err)
	}
	other, err := svc.Create(ctx, admin, service.CreateCategoryInput{Name: "Move Other"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(ctx, member, root.ID, service.UpdateCategoryInput{SetParent: true, ParentID: &food}); !errors.Is(err, service.ErrCategoryAdminRequired) {
		t.Fatalf("member move err = %v, want ErrCategoryAdminRequired", err)
	}
	if _, err := svc.Update(ctx, admin, root.ID, service.UpdateCategoryInput{SetParent: true, ParentID: &food}); !errors.Is(err, service.ErrInvalidParent) {
		t.Fatalf("moving a parent with children err = %v, want ErrInvalidParent", err)
	}
	moved, err := svc.Update(ctx, admin, child.ID, service.UpdateCategoryInput{SetParent: true})
	if err != nil || moved.ParentID != nil {
		t.Fatalf("move child to top=%+v err=%v", moved, err)
	}
	moved, err = svc.Update(ctx, admin, child.ID, service.UpdateCategoryInput{SetParent: true, ParentID: &transport})
	if err != nil || moved.ParentID == nil || *moved.ParentID != transport {
		t.Fatalf("move child under transport=%+v err=%v", moved, err)
	}
	moved, err = svc.Update(ctx, admin, other.ID, service.UpdateCategoryInput{SetParent: true, ParentID: &root.ID})
	if err != nil || moved.ParentID == nil || *moved.ParentID != root.ID {
		t.Fatalf("move top-level to child=%+v err=%v", moved, err)
	}
	if _, err := svc.Update(ctx, admin, transferID, service.UpdateCategoryInput{SetParent: true, ParentID: &food}); !errors.Is(err, service.ErrCategoryRoleProtected) {
		t.Fatalf("role move err = %v, want ErrCategoryRoleProtected", err)
	}
	if _, err := svc.Update(ctx, admin, child.ID, service.UpdateCategoryInput{SetParent: true, ParentID: &child.ID}); !errors.Is(err, service.ErrInvalidParent) {
		t.Fatalf("self parent err = %v, want ErrInvalidParent", err)
	}
	if _, err := svc.Update(ctx, admin, child.ID, service.UpdateCategoryInput{SetParent: true, ParentID: &other.ID}); !errors.Is(err, service.ErrInvalidParent) {
		t.Fatalf("move under a child err = %v, want ErrInvalidParent", err)
	}
	renamed, err := svc.Rename(ctx, admin, transferID, "Money moves")
	if err != nil || renamed.Slug != "transfer" || renamed.Name != "Money moves" {
		t.Fatalf("rename role=%+v err=%v", renamed, err)
	}
	if _, err := svc.Rename(ctx, admin, transferID, "Transfer"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Delete(ctx, admin, transferID, nil); !errors.Is(err, service.ErrCategoryRoleProtected) {
		t.Fatalf("delete transfer role err = %v, want ErrCategoryRoleProtected", err)
	}
	if _, err := svc.Delete(ctx, admin, systemCategoryID(t, "income"), nil); !errors.Is(err, service.ErrCategoryRoleProtected) {
		t.Fatalf("delete income role err = %v", err)
	}
	if _, err := svc.Delete(ctx, admin, systemCategoryID(t, "reconciliation"), nil); !errors.Is(err, service.ErrCategoryRoleProtected) {
		t.Fatalf("delete reconciliation role err = %v, want ErrCategoryRoleProtected", err)
	}
}

// TestCategoryOwnership_WritePaths: any account may select any existing shared
// category for its own transactions, splits, rules and personal or household
// budgets, while unknown ids are still rejected.
func TestCategoryOwnership_WritePaths(t *testing.T) {
	ctx := context.Background()
	svc, userID, accountID, _, g := newTxSvc(t)
	catRepo := repository.NewCategoryRepository(g)
	catSvc := service.NewCategoryService(catRepo).WithDB(g)
	other := seedTestUser(t, g)
	member := seedMemberUser(t, g)
	// Registered last so it runs first: transactions reference the categories.
	t.Cleanup(func() { g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Transaction{}) })

	mine, err := catSvc.Create(ctx, userID, service.CreateCategoryInput{Name: "Shared Pets"})
	if err != nil {
		t.Fatalf("create shared: %v", err)
	}
	theirs, err := catSvc.Create(ctx, other, service.CreateCategoryInput{Name: "Shared Therapy"})
	if err != nil {
		t.Fatalf("create other shared: %v", err)
	}

	create := func(cat int64) error {
		_, err := svc.Create(ctx, userID, service.CreateTransactionInput{
			AccountID: accountID, CategoryID: &cat, Amount: decimal.NewFromInt(-12),
			Description: new("Vet"), TransactionDate: time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC), Source: "manual",
		})
		return err
	}
	t.Run("transaction create accepts shared categories", func(t *testing.T) {
		if err := create(mine.ID); err != nil {
			t.Errorf("shared category: %v", err)
		}
		if err := create(theirs.ID); err != nil {
			t.Errorf("legacy other-owner shared category: %v", err)
		}
		if err := create(999_999_999); !errors.Is(err, service.ErrInvalidCategory) {
			t.Errorf("unknown category err = %v, want ErrInvalidCategory", err)
		}
	})

	row := mkTxn(t, g, userID, accountID)
	t.Run("transaction update and bulk undo accept shared categories", func(t *testing.T) {
		if _, err := svc.Update(ctx, userID, row.ID, service.UpdateTransactionInput{CategoryID: &theirs.ID}); err != nil {
			t.Errorf("shared update: %v", err)
		}
		if _, err := svc.Update(ctx, userID, row.ID, service.UpdateTransactionInput{CategoryID: new(int64(999_999_999))}); !errors.Is(err, service.ErrInvalidCategory) {
			t.Errorf("unknown update err = %v, want ErrInvalidCategory", err)
		}
	})

	t.Run("rules", func(t *testing.T) {
		rules := service.NewCategorizationRuleService(repository.NewCategorizationRuleRepository(g), catRepo)
		if _, err := rules.Create(ctx, member, service.CreateRuleInput{Pattern: "VET", MatchType: "contains", CategoryID: &theirs.ID}); err != nil {
			t.Errorf("shared category rule for member: %v", err)
		}
		if _, err := rules.Create(ctx, member, service.CreateRuleInput{Pattern: "VET", MatchType: "contains", CategoryID: new(int64(999_999_999))}); !errors.Is(err, service.ErrUnknownCategory) {
			t.Errorf("unknown category rule err = %v, want ErrUnknownCategory", err)
		}
	})

	t.Run("personal and household budgets accept shared categories", func(t *testing.T) {
		budgets := service.NewBudgetService(repository.NewBudgetRepository(g), catRepo)
		hh := &model.Household{Name: "Shared category budget house"}
		if err := g.Create(hh).Error; err != nil {
			t.Fatalf("seed household: %v", err)
		}
		t.Cleanup(func() {
			g.Unscoped().Where("household_id = ?", hh.ID).Delete(&model.Budget{})
			g.Unscoped().Delete(&model.Household{}, hh.ID)
		})
		in := func(cat int64) service.CreateBudgetInput {
			return service.CreateBudgetInput{CategoryID: cat, Period: "monthly", Amount: decimal.NewFromInt(100)}
		}
		if _, err := budgets.Create(ctx, repository.UserOwner(member), in(theirs.ID)); err != nil {
			t.Errorf("personal budget shared category for member: %v", err)
		}
		if _, err := budgets.Create(ctx, repository.HouseholdOwner(hh.ID), in(mine.ID)); err != nil {
			t.Errorf("household budget on shared custom category: %v", err)
		}
		if _, err := budgets.Create(ctx, repository.HouseholdOwner(hh.ID), in(999_999_999)); !errors.Is(err, service.ErrUnknownCategory) {
			t.Errorf("unknown household budget category err = %v, want ErrUnknownCategory", err)
		}
	})
}

func hasCategory(cs []model.Category, id int64) bool {
	for _, c := range cs {
		if c.ID == id {
			return true
		}
	}
	return false
}

func TestCategoryMaintenance_NonAdminOrganizeCannotCreate(t *testing.T) {
	ctx := context.Background()
	_, _, _, _, g := newRuleApplySvc(t)
	member := seedMemberUser(t, g)
	usd := testutil.LookupUSDAssetID(t, g)
	acct := &model.Account{UserID: member, Name: "Member Organize", InstitutionSlug: "fixture", AccountType: "checking", PrimaryQuoteAssetID: usd, IsActive: true}
	if err := g.Create(acct).Error; err != nil {
		t.Fatal(err)
	}
	fake := &fakeCategorizer{respond: func(in []categorization.Candidate) []categorization.Verdict {
		out := make([]categorization.Verdict, 0, len(in))
		for _, c := range in {
			out = append(out, categorization.Verdict{Ref: c.Ref, NewName: "Nebula New", Parent: "food-and-dining", Confidence: .95, Reason: "synthetic", AnalyzedCount: 1})
		}
		return out
	}}
	svc, _ := patternsForTest(t, g, member, fake)
	for _, name := range []string{"Nebula Shop", "Nebula Cafe"} {
		row := mkTxn(t, g, member, acct.ID, merchant(name), withDescription(name), func(r *model.Transaction) {
			r.Amount = decimal.NewFromInt(-15)
			r.TransactionDate = time.Now().UTC().UTC().AddDate(0, 0, -1)
		})
		sourceFor(t, g, row, "bank", `{"personal_finance_category":{"primary":"GENERAL_SERVICES","detailed":"GENERAL_SERVICES_OTHER_GENERAL_SERVICES","confidence_level":"LOW"}}`)
	}
	preview, err := svc.Organize(ctx, member, true, service.PatternRequest{})
	if err != nil || preview.PendingPatterns == 0 || preview.AnalysisKey == "" {
		t.Fatalf("preview=%+v err=%v", preview, err)
	}
	analyzed, err := svc.Organize(ctx, member, true, service.PatternRequest{Analyze: true, AnalysisKey: preview.AnalysisKey})
	if err != nil {
		t.Fatalf("analyze: %v", err)
	}
	var createGroup *service.PatternGroup
	for i := range analyzed.Groups {
		if analyzed.Groups[i].Create {
			createGroup = &analyzed.Groups[i]
		}
	}
	if createGroup == nil {
		t.Fatalf("analysis produced no new-category proposal: %+v", analyzed.Groups)
	}
	before := 0
	if err := g.Raw("SELECT count(*) FROM categories WHERE name = ? AND deleted_at IS NULL", "Nebula New").Scan(&before).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Organize(ctx, member, false, service.PatternRequest{Selected: []string{createGroup.Key}}); !errors.As(err, new(*service.OrganizeSelectionError)) || !strings.Contains(err.Error(), service.ErrCategoryAdminRequired.Error()) {
		t.Fatalf("non-admin organize create err=%v want a refusal explaining the admin requirement", err)
	}
	var after int
	if err := g.Raw("SELECT count(*) FROM categories WHERE name = ? AND deleted_at IS NULL", "Nebula New").Scan(&after).Error; err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("non-admin organize created category: %d -> %d", before, after)
	}
}
