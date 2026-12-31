package repository_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// At production scale (the production log read 2,008 rows per call), the
// category tree is checked once per category by an uncorrelated subplan, not
// once per ledger row (#1301).
func TestManualChoicesAtProductionScale(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	uid := seedTestUser(t, g)
	usd := lookupUSDAssetID(t, g)
	acct := &model.Account{UserID: uid, Name: "manual-choices-scale", InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD", PrimaryQuoteAssetID: usd, IsActive: true}
	if err := g.Create(acct).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, acct.ID)
	})
	var transferRoot int64
	if err := g.Raw("SELECT id FROM categories WHERE slug = 'transfer' AND deleted_at IS NULL LIMIT 1").Scan(&transferRoot).Error; err != nil || transferRoot == 0 {
		t.Fatalf("transfer category: id=%d err=%v", transferRoot, err)
	}
	tag := time.Now().UnixNano()
	mk := func(name, slug string, parent *int64) int64 {
		c := &model.Category{Name: name, Slug: slug, ParentID: parent}
		if err := g.Create(c).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, c.ID) })
		return c.ID
	}
	var cats []int64
	for i := 0; i < 20; i++ {
		cats = append(cats, mk(fmt.Sprintf("Scale Spend %d", i), fmt.Sprintf("scale-spend-%d-%d", tag, i), nil))
	}
	for i := 0; i < 4; i++ {
		cats = append(cats, mk(fmt.Sprintf("Scale Transfer %d", i), fmt.Sprintf("scale-transfer-%d-%d", tag, i), &transferRoot))
	}
	// 2,408 manual rows over 24 categories: 2,008 spending rows and 400
	// Transfer rows, the number of rows production's ManualChoices returned.
	rows := make([]model.Transaction, 2408)
	day := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	for i := range rows {
		method := "manual"
		rows[i] = model.Transaction{
			UserID: uid, AccountID: acct.ID, AssetID: usd, Kind: model.KindFlow,
			Amount: decimal.RequireFromString(fmt.Sprintf("-%d.00", 1+i%90)), TransactionDate: day,
			Source: "manual", CategoryID: &cats[i%len(cats)], CategorizationMethod: &method,
		}
	}
	if err := g.Session(&gorm.Session{SkipHooks: true}).CreateInBatches(&rows, 500).Error; err != nil {
		t.Fatal(err)
	}
	rec := &queryLog{}
	out, err := repository.ManualChoices(ctx, g.Session(&gorm.Session{Logger: rec}), repository.Accounts(acct.ID))
	if err != nil {
		t.Fatal(err)
	}
	sqls := rec.snapshot()
	if len(out) != 2008 || len(sqls) != 1 {
		t.Fatalf("rows=%d statements=%d, want 2008 and 1", len(out), len(sqls))
	}
	if !strings.Contains(sqls[0], "txn_in_uncounted_category(id)") || strings.Contains(sqls[0], "txn_in_uncounted_category(transactions.category_id)") {
		t.Errorf("ManualChoices SQL still checks the tree per row: %s", sqls[0])
	}
	var plan []string
	if err := g.Raw("EXPLAIN (ANALYZE, BUFFERS) " + sqls[0]).Scan(&plan).Error; err != nil {
		t.Fatal(err)
	}
	text := strings.Join(plan, "\n")
	if !strings.Contains(text, "SubPlan 1") {
		t.Errorf("ManualChoices plan has no once-per-category subplan:\n%s", text)
	}
	for _, line := range plan {
		if strings.Contains(line, "txn_in_uncounted_category") && strings.Contains(line, "loops=2008") {
			t.Errorf("function still runs once per ledger row: %s", line)
		}
	}
	for _, line := range plan {
		if strings.Contains(line, "Execution Time") || strings.Contains(line, "Filter:") {
			t.Log(line)
		}
	}
}
