package service_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/records"
)

// TestCategorizationRuleService_Undo covers #565: a committed bulk
// apply can be reverted to exactly the prior state of every row it changed.
func TestCategorizationRuleService_Undo(t *testing.T) {
	type fixture struct {
		svc                          *service.CategorizationRuleService
		userID, accountID, targetCat int64
		priorCat                     int64
		g                            *gorm.DB
	}
	setup := func(t *testing.T) (fixture, func(...func(*model.Transaction)) *model.Transaction, func(id int64) model.Transaction) {
		svc, userID, accountID, targetCat, g := newRuleApplySvc(t)
		prior := &model.Category{Name: "UndoPrior", Slug: "undo-prior-" + time.Now().Format("150405.000000")}
		if err := g.Create(prior).Error; err != nil {
			t.Fatalf("seed category: %v", err)
		}
		t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, prior.ID) })
		rule := &model.CategorizationRule{
			UserID: userID, Pattern: "UNDOME", MatchType: "contains",
			CategoryID: new(targetCat), RenameMerchant: new("Clean Name"),
			HideMatches: true, AddTags: []string{"bulk"},
			Priority: 10, IsActive: true,
		}
		if err := g.Create(rule).Error; err != nil {
			t.Fatalf("seed rule: %v", err)
		}
		t.Cleanup(func() { g.Unscoped().Delete(&model.CategorizationRule{}, rule.ID) })
		mk := func(opts ...func(*model.Transaction)) *model.Transaction {
			return mkTxn(t, g, userID, accountID, opts...)
		}
		load := func(id int64) model.Transaction {
			var row model.Transaction
			if err := g.First(&row, id).Error; err != nil {
				t.Fatalf("reload %d: %v", id, err)
			}
			return row
		}
		return fixture{svc: svc, userID: userID, accountID: accountID, targetCat: targetCat, priorCat: prior.ID, g: g}, mk, load
	}

	t.Run("restores every action and leaves the amount alone", func(t *testing.T) {
		f, mk, load := setup(t)
		ctx := context.Background()
		row := mk(withDescription("UNDOME coffee"), withPlaidDefaultCategory(f.priorCat), func(tx *model.Transaction) {
			tx.MerchantName = new("RAW MERCHANT")
			tx.Tags = model.Tags{"keep"}
		})
		untouched := mk(withDescription("OTHER row"))
		before := load(row.ID)

		res, err := f.svc.Apply(ctx, f.userID, "")
		if err != nil {
			t.Fatalf("Apply: %v", err)
		}
		if res.Updated != 1 || res.ReceiptID == 0 {
			t.Fatalf("Apply result = %+v, want 1 updated with a receipt", res)
		}
		applied := load(row.ID)
		if applied.HiddenAt == nil || *applied.CategoryID != f.targetCat {
			t.Fatalf("apply did not take effect: %+v", applied)
		}

		runs := lastRuns(t, f.g, f.userID)
		if len(runs) != 1 || runs[0].ID != res.ReceiptID || runs[0].Changed != 1 || runs[0].Origin != model.OriginRules {
			t.Fatalf("LastRuns = %+v", runs)
		}

		if restored, kept := undo(t, f.g, f.userID, res.ReceiptID); restored != 1 || kept != 0 {
			t.Fatalf("restored/kept = %d/%d, want 1/0", restored, kept)
		}
		after := load(row.ID)
		if after.CategoryID == nil || *after.CategoryID != f.priorCat {
			t.Errorf("category = %v, want %d", after.CategoryID, f.priorCat)
		}
		if after.CategorizationMethod == nil || *after.CategorizationMethod != "plaid_default" {
			t.Errorf("method = %v, want plaid_default", after.CategorizationMethod)
		}
		if after.CategorizationRuleID != nil {
			t.Errorf("rule id = %v, want nil", *after.CategorizationRuleID)
		}
		if after.MerchantName == nil || *after.MerchantName != "RAW MERCHANT" {
			t.Errorf("merchant = %v, want RAW MERCHANT", after.MerchantName)
		}
		if after.HiddenAt != nil {
			t.Errorf("hidden = %v, want nil", after.HiddenAt)
		}
		if len(after.Tags) != 1 || after.Tags[0] != "keep" {
			t.Errorf("tags = %v, want [keep]", after.Tags)
		}
		if !after.Amount.Equal(before.Amount) {
			t.Errorf("amount = %s, want %s", after.Amount, before.Amount)
		}
		if got := load(untouched.ID); got.CategoryID != nil || got.HiddenAt != nil {
			t.Errorf("unmatched row changed: %+v", got)
		}
	})

	t.Run("keeps a row edited after the run", func(t *testing.T) {
		f, mk, load := setup(t)
		ctx := context.Background()
		edited := mk(withDescription("UNDOME edited later"))
		plain := mk(withDescription("UNDOME plain"))

		res, err := f.svc.Apply(ctx, f.userID, "")
		if err != nil || res.Updated != 2 {
			t.Fatalf("Apply = %+v, %v", res, err)
		}
		// The user re-categorizes one row by hand after the run.
		row := load(edited.ID)
		row.CategoryID = new(f.priorCat)
		row.CategorizationMethod = new("manual")
		if err := f.g.Save(&row).Error; err != nil {
			t.Fatalf("manual edit: %v", err)
		}

		if restored, kept := undo(t, f.g, f.userID, res.ReceiptID); restored != 1 || kept != 1 {
			t.Fatalf("restored/kept = %d/%d, want 1/1", restored, kept)
		}
		if got := load(edited.ID); got.CategoryID == nil || *got.CategoryID != f.priorCat || got.HiddenAt == nil {
			t.Errorf("edited row was overwritten: %+v", got)
		}
		if got := load(plain.ID); got.CategoryID != nil || got.HiddenAt != nil {
			t.Errorf("plain row not restored: %+v", got)
		}
	})

	t.Run("runs can be undone in any order", func(t *testing.T) {
		f, mk, load := setup(t)
		ctx := context.Background()
		mine := mk(withDescription("UNDOME first"))
		first, err := f.svc.Apply(ctx, f.userID, "")
		if err != nil || first.ReceiptID == 0 {
			t.Fatalf("Apply 1 = %+v, %v", first, err)
		}
		theirs := mk(withDescription("UNDOME second"))
		second, err := f.svc.Apply(ctx, f.userID, "")
		if err != nil || second.ReceiptID == 0 || second.Updated != 1 {
			t.Fatalf("Apply 2 = %+v, %v", second, err)
		}
		// An automatic run afterwards does not take the owner's away.
		if err := f.g.Model(&model.ChangeReceipt{}).Where("id = ?", second.ReceiptID).Update("origin", model.OriginAuto).Error; err != nil {
			t.Fatal(err)
		}
		undoable := func(want ...int64) {
			t.Helper()
			var got []int64
			for _, run := range lastRuns(t, f.g, f.userID) {
				got = append(got, run.ID)
			}
			if !slices.Equal(got, want) {
				t.Errorf("undoable %v; want %v", got, want)
			}
		}
		bulk := model.ChangeReceipt{UserID: f.userID, Origin: model.OriginBulkEdit}
		if err := f.g.Transaction(func(tx *gorm.DB) error {
			if err := repository.OpenReceipt(ctx, tx, &bulk); err != nil {
				return err
			}
			if err := tx.Model(&model.Transaction{}).Where("id = ?", theirs.ID).Update("notes", "by hand").Error; err != nil {
				return err
			}
			_, err := repository.CloseReceipt(ctx, tx, &bulk)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		undoable(bulk.ID, second.ReceiptID, first.ReceiptID)
		undo(t, f.g, f.userID, bulk.ID)
		undo(t, f.g, f.userID, first.ReceiptID)
		if load(mine.ID).CategoryID != nil || load(theirs.ID).CategoryID == nil {
			t.Error("only the rows of the older run come back")
		}
		undoable(second.ReceiptID)
	})

	t.Run("dry run and no-op runs record nothing", func(t *testing.T) {
		f, mk, _ := setup(t)
		ctx := context.Background()
		mk(withDescription("UNDOME dry"))
		preview, err := f.svc.Preview(ctx, f.userID, "")
		if err != nil || preview.ReceiptID != 0 {
			t.Fatalf("Preview = %+v, %v; want no receipt", preview, err)
		}
		if runs := lastRuns(t, f.g, f.userID); len(runs) != 0 {
			t.Fatalf("runs after preview = %+v", runs)
		}
		if _, err := f.svc.Apply(ctx, f.userID, ""); err != nil {
			t.Fatalf("Apply: %v", err)
		}
		again, err := f.svc.Apply(ctx, f.userID, "")
		if err != nil || again.Updated != 0 || again.ReceiptID != 0 {
			t.Fatalf("idempotent re-apply = %+v, %v; want 0 updated, no run", again, err)
		}
	})
}

func lastRuns(t *testing.T, g *gorm.DB, userID int64) []records.Run {
	t.Helper()
	runs, err := records.New(g, nil).LastRuns(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return runs
}
