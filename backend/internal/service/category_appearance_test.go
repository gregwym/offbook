package service_test

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

var hexColor = regexp.MustCompile(`^#[0-9A-F]{6}$`)

func findCategory(t *testing.T, list []model.Category, id int64) model.Category {
	t.Helper()
	for _, c := range list {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("category %d missing from list", id)
	return model.Category{}
}

// #1164: every category has a stable, distinguishable color. New categories
// get one on creation, legacy uncolored rows get one when read, and explicit
// choices always win.
func TestCategoryAppearance_DefaultColorIsStableAndEditable(t *testing.T) {
	ctx := context.Background()
	g := openTestDB(t)
	svc := service.NewCategoryService(g)
	admin := seedTestUser(t, g)
	member := seedMemberUser(t, g)
	stamp := time.Now().UnixNano()
	name := func(label string) string { return fmt.Sprintf("%s %d", label, stamp) }

	parent, err := svc.Create(ctx, admin, service.CreateCategoryInput{Name: name("Appearance Parent")})
	if err != nil {
		t.Fatal(err)
	}
	if parent.Color == nil || !hexColor.MatchString(*parent.Color) || *parent.Color != model.DefaultCategoryColor(parent.ID) {
		t.Fatalf("new top-level color = %v, want default %s", parent.Color, model.DefaultCategoryColor(parent.ID))
	}
	if parent.Icon != nil {
		t.Fatalf("new category icon = %v, want none (Tag)", *parent.Icon)
	}

	t.Run("more than the palette gives siblings distinct colors", func(t *testing.T) {
		siblings := make([]*model.Category, 0, len(model.CategoryColorPalette)+2)
		sameAsParent := 0
		for i := 0; i < len(model.CategoryColorPalette)+2; i++ {
			c, err := svc.Create(ctx, admin, service.CreateCategoryInput{Name: name(fmt.Sprintf("Appearance Child %d", i)), ParentID: &parent.ID})
			if err != nil {
				t.Fatalf("create child %d: %v", i, err)
			}
			siblings = append(siblings, c)
			if c.Color == nil || !hexColor.MatchString(*c.Color) || *c.Color != model.DefaultCategoryColor(c.ID) {
				t.Fatalf("child %d color = %v, want default %s", i, c.Color, model.DefaultCategoryColor(c.ID))
			}
			if i > 0 && *c.Color == *siblings[i-1].Color {
				t.Errorf("adjacent siblings %d and %d share color %s", i-1, i, *c.Color)
			}
			if *c.Color == *parent.Color {
				sameAsParent++
			}
		}
		if sameAsParent == len(siblings) {
			t.Errorf("every child inherited its parent's color %s", *parent.Color)
		}
		// The palette cycles instead of refusing another sibling.
		first, wrapped := *siblings[0].Color, *siblings[len(model.CategoryColorPalette)].Color
		if first != wrapped {
			t.Errorf("palette did not cycle after %d siblings: %s then %s", len(model.CategoryColorPalette), first, wrapped)
		}
	})

	// Legacy rows: one without color or icon, one with an explicit choice.
	empty := ""
	legacyUncolored := &model.Category{Name: name("Legacy Uncolored"), Slug: fmt.Sprintf("legacy-uncolored-%d", stamp)}
	legacyColored := &model.Category{Name: name("Legacy Colored"), Slug: fmt.Sprintf("legacy-colored-%d", stamp), Icon: new("plane"), Color: new("#123456")}
	legacyBlank := &model.Category{Name: name("Legacy Blank Color"), Slug: fmt.Sprintf("legacy-blank-%d", stamp), Color: &empty}
	for _, c := range []*model.Category{legacyUncolored, legacyColored, legacyBlank} {
		if err := g.Create(c).Error; err != nil {
			t.Fatal(err)
		}
		id := c.ID
		t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, id) })
	}

	t.Run("reads fill uncolored rows and keep explicit values", func(t *testing.T) {
		list, err := svc.List(ctx, member)
		if err != nil {
			t.Fatal(err)
		}
		got := findCategory(t, list, legacyUncolored.ID)
		if got.Color == nil || *got.Color != model.DefaultCategoryColor(legacyUncolored.ID) || got.Icon != nil {
			t.Errorf("legacy uncolored = color %v icon %v, want default %s and no icon", got.Color, got.Icon, model.DefaultCategoryColor(legacyUncolored.ID))
		}
		if blank := findCategory(t, list, legacyBlank.ID); blank.Color == nil || *blank.Color != model.DefaultCategoryColor(legacyBlank.ID) {
			t.Errorf("legacy empty color = %v, want default %s", blank.Color, model.DefaultCategoryColor(legacyBlank.ID))
		}
		preset := findCategory(t, list, legacyColored.ID)
		if preset.Color == nil || *preset.Color != "#123456" || preset.Icon == nil || *preset.Icon != "plane" {
			t.Errorf("legacy colored = color %v icon %v, want preset", preset.Color, preset.Icon)
		}
	})

	t.Run("partial updates keep untouched appearance", func(t *testing.T) {
		renamed, err := svc.Update(ctx, admin, legacyColored.ID, service.UpdateCategoryInput{Name: new(name("Legacy Renamed"))})
		if err != nil {
			t.Fatalf("rename: %v", err)
		}
		if renamed.Icon == nil || *renamed.Icon != "plane" || renamed.Color == nil || *renamed.Color != "#123456" {
			t.Errorf("renamed appearance = icon %v color %v", renamed.Icon, renamed.Color)
		}
		var stored model.Category
		if err := g.First(&stored, legacyColored.ID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Icon == nil || *stored.Icon != "plane" || stored.Color == nil || *stored.Color != "#123456" {
			t.Errorf("stored appearance after rename = icon %v color %v", stored.Icon, stored.Color)
		}

		// Renaming and moving an uncolored legacy row leaves its stored color
		// empty; its displayed color still follows its stable ID.
		moved, err := svc.Update(ctx, admin, legacyUncolored.ID, service.UpdateCategoryInput{Name: new(name("Legacy Moved")), SetParent: true, ParentID: &parent.ID})
		if err != nil {
			t.Fatalf("move: %v", err)
		}
		if moved.Color == nil || *moved.Color != model.DefaultCategoryColor(legacyUncolored.ID) {
			t.Errorf("moved uncolored color = %v, want default", moved.Color)
		}
		stored = model.Category{}
		if err := g.First(&stored, legacyUncolored.ID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Color != nil && *stored.Color != "" {
			t.Errorf("rename/move persisted a color %q, want untouched empty", *stored.Color)
		}
	})

	t.Run("icon and color save independently or together", func(t *testing.T) {
		iconOnly, err := svc.Update(ctx, admin, legacyUncolored.ID, service.UpdateCategoryInput{SetIcon: true, Icon: new("car")})
		if err != nil {
			t.Fatalf("icon only: %v", err)
		}
		if iconOnly.Icon == nil || *iconOnly.Icon != "car" || *iconOnly.Color != model.DefaultCategoryColor(legacyUncolored.ID) {
			t.Errorf("icon only = icon %v color %v", iconOnly.Icon, iconOnly.Color)
		}

		colorOnly, err := svc.Update(ctx, admin, legacyUncolored.ID, service.UpdateCategoryInput{SetColor: true, Color: new("#a1b2c3")})
		if err != nil {
			t.Fatalf("color only: %v", err)
		}
		if colorOnly.Icon == nil || *colorOnly.Icon != "car" || colorOnly.Color == nil || *colorOnly.Color != "#A1B2C3" {
			t.Errorf("color only = icon %v color %v, want car and canonical #A1B2C3", colorOnly.Icon, colorOnly.Color)
		}

		both, err := svc.Update(ctx, admin, legacyUncolored.ID, service.UpdateCategoryInput{
			Name: new(name("Legacy Both")), SetParent: true, ParentID: nil, SetIcon: true, Icon: new("zap"), SetColor: true, Color: new("#0d9488"),
		})
		if err != nil {
			t.Fatalf("both: %v", err)
		}
		if both.Icon == nil || *both.Icon != "zap" || both.Color == nil || *both.Color != "#0D9488" || both.ParentID != nil {
			t.Errorf("both = icon %v color %v parent %v", both.Icon, both.Color, both.ParentID)
		}

		// Reload as another member sees the same saved combination.
		list, err := svc.List(ctx, member)
		if err != nil {
			t.Fatal(err)
		}
		reloaded := findCategory(t, list, legacyUncolored.ID)
		if reloaded.Icon == nil || *reloaded.Icon != "zap" || reloaded.Color == nil || *reloaded.Color != "#0D9488" {
			t.Errorf("reloaded = icon %v color %v", reloaded.Icon, reloaded.Color)
		}

		// Clearing an icon falls back to no icon (Tag); clearing a color falls
		// back to the stable default.
		cleared, err := svc.Update(ctx, admin, legacyUncolored.ID, service.UpdateCategoryInput{SetIcon: true, SetColor: true})
		if err != nil {
			t.Fatalf("clear: %v", err)
		}
		if cleared.Icon != nil || cleared.Color == nil || *cleared.Color != model.DefaultCategoryColor(legacyUncolored.ID) {
			t.Errorf("cleared = icon %v color %v, want nil and default", cleared.Icon, cleared.Color)
		}
	})

	t.Run("rejects untrusted icons and malformed colors without changing the row", func(t *testing.T) {
		before, err := svc.Update(ctx, admin, legacyUncolored.ID, service.UpdateCategoryInput{SetIcon: true, Icon: new("gift"), SetColor: true, Color: new("#224466")})
		if err != nil {
			t.Fatal(err)
		}
		for _, icon := range []string{"not-an-icon", "<svg>", "../../evil", "Plane", "car;background:url(x)"} {
			if _, err := svc.Update(ctx, admin, legacyUncolored.ID, service.UpdateCategoryInput{SetIcon: true, Icon: new(icon)}); !errors.Is(err, service.ErrInvalidCategoryIcon) {
				t.Errorf("icon %q err = %v, want ErrInvalidCategoryIcon", icon, err)
			}
		}
		for _, color := range []string{"red", "#fff", "#12345678", "#GGGGGG", "rgb(1,2,3)", "url(https://example.test/x)", "#123456;background:url(x)"} {
			if _, err := svc.Update(ctx, admin, legacyUncolored.ID, service.UpdateCategoryInput{SetColor: true, Color: new(color)}); !errors.Is(err, service.ErrInvalidCategoryColor) {
				t.Errorf("color %q err = %v, want ErrInvalidCategoryColor", color, err)
			}
		}
		after, err := svc.List(ctx, admin)
		if err != nil {
			t.Fatal(err)
		}
		got := findCategory(t, after, legacyUncolored.ID)
		if got.Icon == nil || *got.Icon != *before.Icon || got.Color == nil || *got.Color != *before.Color {
			t.Errorf("rejected input changed row: icon %v color %v, want %s %s", got.Icon, got.Color, *before.Icon, *before.Color)
		}
	})

	t.Run("members cannot edit appearance and protected roles keep their identity", func(t *testing.T) {
		if _, err := svc.Update(ctx, member, legacyUncolored.ID, service.UpdateCategoryInput{SetColor: true, Color: new("#112233")}); !errors.Is(err, service.ErrCategoryAdminRequired) {
			t.Errorf("member color err = %v, want ErrCategoryAdminRequired", err)
		}
		if _, err := svc.Update(ctx, member, legacyUncolored.ID, service.UpdateCategoryInput{SetIcon: true, Icon: new("car")}); !errors.Is(err, service.ErrCategoryAdminRequired) {
			t.Errorf("member icon err = %v, want ErrCategoryAdminRequired", err)
		}
		roleID := categorySlugID(t, g, model.DividendsCategorySlug)
		var roleBefore model.Category
		if err := g.First(&roleBefore, roleID).Error; err != nil {
			t.Fatal(err)
		}
		role, err := svc.Update(ctx, admin, roleID, service.UpdateCategoryInput{SetIcon: true, Icon: new("coins"), SetColor: true, Color: new("#ABCDEF")})
		if err != nil {
			t.Fatalf("edit protected role appearance: %v", err)
		}
		if role.Slug != roleBefore.Slug || role.Name != roleBefore.Name || role.ParentID == nil || roleBefore.ParentID == nil || *role.ParentID != *roleBefore.ParentID {
			t.Errorf("role identity changed: before %+v after %+v", roleBefore, role)
		}
		if role.Icon == nil || *role.Icon != "coins" || role.Color == nil || *role.Color != "#ABCDEF" {
			t.Errorf("role appearance = icon %v color %v", role.Icon, role.Color)
		}
		if _, err := svc.Update(ctx, admin, roleID, service.UpdateCategoryInput{SetParent: true, ParentID: new(int64(1)), SetColor: true, Color: new("#000000")}); !errors.Is(err, service.ErrCategoryRoleProtected) {
			t.Errorf("moving protected role with appearance err = %v, want ErrCategoryRoleProtected", err)
		}
		// Restore the seeded role's original values for other tests.
		t.Cleanup(func() {
			g.Model(&model.Category{}).Where("id = ?", roleID).Updates(map[string]any{"icon": roleBefore.Icon, "color": roleBefore.Color})
		})
	})

	t.Run("same-name children under different parents keep appearance separate", func(t *testing.T) {
		otherParent, err := svc.Create(ctx, admin, service.CreateCategoryInput{Name: name("Appearance Other Parent")})
		if err != nil {
			t.Fatal(err)
		}
		first, err := svc.Create(ctx, admin, service.CreateCategoryInput{Name: name("Shared Child Name"), ParentID: &parent.ID})
		if err != nil {
			t.Fatal(err)
		}
		second, err := svc.Create(ctx, admin, service.CreateCategoryInput{Name: name("Shared Child Name"), ParentID: &otherParent.ID})
		if err != nil {
			t.Fatal(err)
		}
		if first.ID == second.ID || first.ParentID == nil || second.ParentID == nil || *first.ParentID == *second.ParentID {
			t.Fatalf("same-name children collided: first %+v second %+v", first, second)
		}
		if _, err := svc.Update(ctx, admin, first.ID, service.UpdateCategoryInput{SetIcon: true, Icon: new("plane"), SetColor: true, Color: new("#112233")}); err != nil {
			t.Fatal(err)
		}
		list, err := svc.List(ctx, member)
		if err != nil {
			t.Fatal(err)
		}
		updated := findCategory(t, list, first.ID)
		untouched := findCategory(t, list, second.ID)
		if updated.Icon == nil || *updated.Icon != "plane" || updated.Color == nil || *updated.Color != "#112233" {
			t.Errorf("edited child = icon %v color %v", updated.Icon, updated.Color)
		}
		if untouched.Icon != nil || untouched.Color == nil || *untouched.Color != model.DefaultCategoryColor(second.ID) {
			t.Errorf("same-name child in another parent changed: icon %v color %v", untouched.Icon, untouched.Color)
		}
	})

	t.Run("other entry points reuse the same creation and update rules", func(t *testing.T) {
		created, err := svc.Create(ctx, admin, service.CreateCategoryInput{Name: name("Organize Created")})
		if err != nil {
			t.Fatal(err)
		}
		if created.Color == nil || *created.Color != model.DefaultCategoryColor(created.ID) {
			t.Errorf("reused creation color = %v, want default %s", created.Color, model.DefaultCategoryColor(created.ID))
		}
		// Old partial update shapes (name and parent only) do not overwrite appearance.
		if _, err := svc.Update(ctx, admin, legacyColored.ID, service.UpdateCategoryInput{
			Name: new(name("Legacy Legacy")), SetParent: true, ParentID: &parent.ID,
		}); err != nil {
			t.Fatal(err)
		}
		list, err := svc.List(ctx, admin)
		if err != nil {
			t.Fatal(err)
		}
		got := findCategory(t, list, legacyColored.ID)
		if got.Icon == nil || *got.Icon != "plane" || got.Color == nil || *got.Color != "#123456" {
			t.Errorf("partial update lost appearance: icon %v color %v", got.Icon, got.Color)
		}
	})

	t.Run("accepts and saves the landmark icon", func(t *testing.T) {
		created, err := svc.Create(ctx, admin, service.CreateCategoryInput{Name: name("Landmark Bank")})
		if err != nil {
			t.Fatal(err)
		}
		updated, err := svc.Update(ctx, admin, created.ID, service.UpdateCategoryInput{SetIcon: true, Icon: new("landmark")})
		if err != nil {
			t.Fatalf("save landmark icon: %v", err)
		}
		if updated.Icon == nil || *updated.Icon != "landmark" {
			t.Errorf("updated icon = %v, want landmark", updated.Icon)
		}
		var stored model.Category
		if err := g.First(&stored, created.ID).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Icon == nil || *stored.Icon != "landmark" {
			t.Errorf("stored icon = %v, want landmark", stored.Icon)
		}
		list, err := svc.List(ctx, admin)
		if err != nil {
			t.Fatal(err)
		}
		got := findCategory(t, list, created.ID)
		if got.Icon == nil || *got.Icon != "landmark" {
			t.Errorf("listed icon = %v, want landmark", got.Icon)
		}
	})
}
