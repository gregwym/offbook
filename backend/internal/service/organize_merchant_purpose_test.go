package service_test

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

const (
	mpOnlineBank     = `{"personal_finance_category":{"primary":"GENERAL_MERCHANDISE","detailed":"GENERAL_MERCHANDISE_ONLINE_MARKETPLACES","confidence_level":"LOW"}}`
	mpDepartmentBank = `{"personal_finance_category":{"primary":"GENERAL_MERCHANDISE","detailed":"GENERAL_MERCHANDISE_DEPARTMENT_STORES","confidence_level":"LOW"}}`
	mpTransferBank   = `{"personal_finance_category":{"primary":"TRANSFER_OUT","detailed":"TRANSFER_OUT_ACCOUNT_TRANSFER","confidence_level":"LOW"}}`
)

type mpFixture struct {
	svc                        *service.CategorizationRuleService
	db                         *gorm.DB
	uid, acct                  int64
	fake                       *fakeCategorizer
	shopping, groceries, child int64
}

func newMPFixture(t *testing.T) *mpFixture {
	t.Helper()
	_, uid, acct, _, db := newRuleApplySvc(t)
	fake := &fakeCategorizer{}
	svc, _ := patternsForTest(t, db, uid, fake)
	shopping := categorySlugID(t, db, "shopping")
	groceries := categorySlugID(t, db, "groceries")
	child := &model.Category{
		UserID:   &uid,
		Name:     "Marketplace Finds",
		Slug:     fmt.Sprintf("mp-marketplace-finds-%d", time.Now().UnixNano()),
		ParentID: &shopping,
	}
	if err := db.Create(child).Error; err != nil {
		t.Fatalf("seed child category: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&model.Category{}, child.ID) })
	return &mpFixture{svc: svc, db: db, uid: uid, acct: acct, fake: fake, shopping: shopping, groceries: groceries, child: child.ID}
}

func (f *mpFixture) history(t *testing.T, name, date string, cat int64, raw, method string, opts ...func(*model.Transaction)) *model.Transaction {
	t.Helper()
	base := []func(*model.Transaction){repeatAmount(-12), repeatReviewed(cat, method)}
	return repeatRow(t, f.db, f.uid, f.acct, cat, name, date, raw, append(base, opts...)...)
}

func (f *mpFixture) manual(t *testing.T, name, date string, cat int64, raw string, opts ...func(*model.Transaction)) *model.Transaction {
	t.Helper()
	return f.history(t, name, date, cat, raw, "manual", opts...)
}

func (f *mpFixture) ai(t *testing.T, name, date string, cat int64, raw string, opts ...func(*model.Transaction)) *model.Transaction {
	t.Helper()
	return f.history(t, name, date, cat, raw, "ai", opts...)
}

func (f *mpFixture) target(t *testing.T, name string, day int, amount int64, raw string, opts ...func(*model.Transaction)) *model.Transaction {
	t.Helper()
	base := []func(*model.Transaction){merchant(name), repeatDay(5, day), repeatAmount(amount)}
	row := mkTxn(t, f.db, f.uid, f.acct, append(base, opts...)...)
	if raw != "" {
		sourceFor(t, f.db, row, "bank", raw)
	}
	return row
}

func mpGroup(t *testing.T, res service.ApplyResult, name string) service.PatternGroup {
	t.Helper()
	var matches []service.PatternGroup
	for _, g := range res.Groups {
		if strings.EqualFold(g.Merchant, name) {
			matches = append(matches, g)
		}
	}
	if len(matches) != 1 {
		t.Fatalf("merchant %q groups = %d, want 1 in %+v", name, len(matches), res.Groups)
	}
	return matches[0]
}

func mpNeedsTick(groups []service.PatternGroup) int {
	n := 0
	for _, g := range groups {
		if g.Review && !g.ReviewOnly {
			n++
		}
	}
	return n
}

func mpCheckCache(t *testing.T, f *mpFixture, before map[string]model.AICategorizationVerdict, stage string) {
	t.Helper()
	if f.fake.calls != 0 {
		t.Fatalf("%s: model calls = %d, want 0", stage, f.fake.calls)
	}
	after := repeatCacheRows(t, f.db, f.uid)
	if len(before) == 0 && len(after) == 0 {
		return
	}
	if len(before) == 0 && len(after) != 0 {
		t.Fatalf("%s: cache gained rows: %+v", stage, after)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("%s: cache changed: before=%+v after=%+v", stage, before, after)
	}
}

func mpCheckHistories(t *testing.T, f *mpFixture, rows ...*model.Transaction) {
	t.Helper()
	for _, row := range rows {
		got := repeatReload(t, f.db, f.uid, row.ID)
		if got.CategoryID == nil || row.CategoryID == nil || *got.CategoryID != *row.CategoryID ||
			got.CategorizationMethod == nil || row.CategorizationMethod == nil || *got.CategorizationMethod != *row.CategorizationMethod ||
			(got.ReviewedAt == nil) != (row.ReviewedAt == nil) || got.ReviewedAt != nil && !got.ReviewedAt.Equal(*row.ReviewedAt) ||
			!got.Amount.Equal(row.Amount) || got.UpdatedAt != row.UpdatedAt {
			t.Fatalf("history row %d changed: got=%+v want=%+v", row.ID, got, row)
		}
	}
}

func mpCheckUnchanged(t *testing.T, got *model.Transaction, before *model.Transaction, stage string) {
	t.Helper()
	if (got.CategoryID == nil) != (before.CategoryID == nil) || got.CategoryID != nil && *got.CategoryID != *before.CategoryID ||
		(got.CategorizationMethod == nil) != (before.CategorizationMethod == nil) || got.CategorizationMethod != nil && *got.CategorizationMethod != *before.CategorizationMethod ||
		(got.ReviewedAt == nil) != (before.ReviewedAt == nil) || got.ReviewedAt != nil && !got.ReviewedAt.Equal(*before.ReviewedAt) ||
		!got.Amount.Equal(before.Amount) || got.UpdatedAt != before.UpdatedAt {
		t.Fatalf("%s: row %d changed: got=%+v want=%+v", stage, before.ID, got, before)
	}
}

// #976: another purpose of the same merchant must not make an unambiguous
// personal choice for this purchase type ask the owner again.
func TestOrganizeMerchantPurpose(t *testing.T) {
	ctx := t.Context()
	f := newMPFixture(t)
	// Two reviewed manual purchases of the fictional marketplace: online
	// marketplaces is a child of Shopping, department stores is Groceries.
	histOnline := f.manual(t, "Tessera Market", "2026-04-01", f.child, mpOnlineBank)
	histDepartment := f.manual(t, "Tessera Market", "2026-04-02", f.groceries, mpDepartmentBank)
	// The current purchase still carries only the bank parent (Shopping).
	target := f.target(t, "Tessera Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
	// Two other unreviewed rows keep the original three-row inbox fixture:
	// trusted bank mappings cover them without a manual choice.
	otherOne := f.target(t, "Market One", 3, -21, repeatHighBank)
	otherTwo := f.target(t, "Market Two", 4, -22, repeatHighBank)
	_ = otherOne
	_ = otherTwo

	originalTarget := repeatReload(t, f.db, f.uid, target.ID)
	originalHistOnline := repeatReload(t, f.db, f.uid, histOnline.ID)
	originalHistDepartment := repeatReload(t, f.db, f.uid, histDepartment.ID)
	cacheBefore := repeatCacheRows(t, f.db, f.uid)

	reloadTarget := func() *model.Transaction { return repeatReload(t, f.db, f.uid, target.ID) }
	checkHistories := func() {
		t.Helper()
		mpCheckHistories(t, f, originalHistOnline, originalHistDepartment)
	}

	p, err := f.svc.Preview(ctx, f.uid, "organize")
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if p.Inbox == nil || p.Inbox.Total != 3 || len(p.Groups) != 3 || repeatUncovered(p.Groups) != 3 {
		t.Fatalf("three-row coverage changed: inbox=%+v groups=%+v", p.Inbox, p.Groups)
	}
	if got := mpNeedsTick(p.Groups); got != 0 {
		t.Fatalf("preview needs manual tick on %d groups, want 0: %+v", got, p.Groups)
	}
	g := mpGroup(t, p, "Tessera Market")
	if g.Review || g.NoSuggestion || !g.ChangesCategory || g.FromID != f.shopping || g.To != "Marketplace Finds" ||
		g.Count != 1 || g.Unreviewed != 1 || g.Reason != "Rules and previous choices" || !g.MarksReviewed {
		t.Fatalf("unique same-purpose choice must be ready and preselected with a history reason: %+v", g)
	}
	if strings.Contains(strings.ToLower(g.Reason), "mixed") || strings.Contains(strings.ToLower(g.Reason), "no reliable") {
		t.Fatalf("history reason is not truthful: %q", g.Reason)
	}
	if p.RunID != nil || p.Updated != 3 || p.Recategorized != 3 || p.MarkedReviewed != 3 {
		t.Fatalf("preview must report the ready three-row work without a run: %+v", p)
	}
	mpCheckUnchanged(t, reloadTarget(), originalTarget, "preview")
	checkHistories()
	mpCheckCache(t, f, cacheBefore, "preview")

	// A repeated preview recalculates the same preselection and writes nothing.
	repeated, err := f.svc.Preview(ctx, f.uid, "organize")
	if err != nil {
		t.Fatalf("repeated preview: %v", err)
	}
	if again := mpGroup(t, repeated, "Tessera Market"); again.Review || again.NoSuggestion || !again.ChangesCategory || again.To != "Marketplace Finds" || again.Reason != "Rules and previous choices" || again.Key != g.Key {
		t.Fatalf("repeated preview changed preselection: %+v vs %+v", again, g)
	}
	if repeated.Inbox == nil || repeated.Inbox.Total != 3 || len(repeated.Groups) != 3 || repeatUncovered(repeated.Groups) != 3 {
		t.Fatalf("repeated preview changed coverage: %+v", repeated)
	}
	mpCheckUnchanged(t, reloadTarget(), originalTarget, "repeated preview")
	checkHistories()
	mpCheckCache(t, f, cacheBefore, "repeated preview")

	// Unticking the preselected group skips it; nothing is written.
	skipped, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Selected: []string{}})
	if err != nil || skipped.Updated != 0 || skipped.RunID != nil {
		t.Fatalf("unticked apply wrote rows: %+v %v", skipped, err)
	}
	mpCheckUnchanged(t, reloadTarget(), originalTarget, "unticked apply")
	checkHistories()
	mpCheckCache(t, f, cacheBefore, "unticked apply")

	// Explicitly keeping the preselected match applies it as history.
	applied, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Selected: []string{g.Key}})
	if err != nil || applied.Updated != 1 || applied.Recategorized != 1 || applied.MarkedReviewed != 1 || applied.RunID == nil {
		t.Fatalf("apply preselected match: %+v %v", applied, err)
	}
	got := reloadTarget()
	if got.CategoryID == nil || *got.CategoryID != f.child || got.CategorizationMethod == nil || *got.CategorizationMethod != "history" ||
		got.ReviewedAt == nil || !got.Amount.Equal(originalTarget.Amount) {
		t.Fatalf("applied target: %+v", got)
	}
	checkHistories()
	mpCheckCache(t, f, cacheBefore, "apply")

	// Reopening after applying drops the settled target from the inbox.
	afterApply, err := f.svc.Preview(ctx, f.uid, "organize")
	if err != nil || afterApply.Inbox == nil || afterApply.Inbox.Total != 2 {
		t.Fatalf("reopen after apply: %+v %v", afterApply, err)
	}
	for _, gr := range afterApply.Groups {
		if strings.EqualFold(gr.Merchant, "Tessera Market") {
			t.Fatalf("settled target still offered: %+v", gr)
		}
	}

	// Undo restores the target and keeps the reviewed history rows untouched.
	undo, err := f.svc.UndoApply(ctx, f.uid, *applied.RunID)
	if err != nil || undo.RowsRestored == nil || *undo.RowsRestored != 1 {
		t.Fatalf("undo: %+v %v", undo, err)
	}
	restored := repeatReload(t, f.db, f.uid, target.ID)
	if restored.CategoryID == nil || originalTarget.CategoryID == nil || *restored.CategoryID != *originalTarget.CategoryID ||
		restored.CategorizationMethod == nil || originalTarget.CategorizationMethod == nil || *restored.CategorizationMethod != *originalTarget.CategorizationMethod ||
		restored.ReviewedAt != nil || !restored.Amount.Equal(originalTarget.Amount) {
		t.Fatalf("undo did not restore target: got=%+v want=%+v", restored, originalTarget)
	}
	checkHistories()

	// Reopening after undo recalculates the same preselectable suggestion.
	reopened, err := f.svc.Preview(ctx, f.uid, "organize")
	if err != nil {
		t.Fatalf("reopen after undo: %v", err)
	}
	if reopened.Inbox == nil || reopened.Inbox.Total != 3 || len(reopened.Groups) != 3 || repeatUncovered(reopened.Groups) != 3 {
		t.Fatalf("reopen after undo coverage: %+v", reopened)
	}
	next := mpGroup(t, reopened, "Tessera Market")
	if next.Review || next.NoSuggestion || !next.ChangesCategory || next.FromID != f.shopping || next.To != "Marketplace Finds" || next.Reason != "Rules and previous choices" {
		t.Fatalf("reopened preselection changed: %+v", next)
	}
	mpCheckUnchanged(t, reloadTarget(), restored, "reopen after undo")
	checkHistories()
	mpCheckCache(t, f, cacheBefore, "reopen after undo")
}

func TestOrganizeMerchantPurposeBoundaries(t *testing.T) {
	ctx := t.Context()

	t.Run("different purposes keep their own exact choices", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "Tessera Market", "2026-04-01", f.child, mpOnlineBank)
		f.manual(t, "Tessera Market", "2026-04-02", f.groceries, mpDepartmentBank)
		online := f.target(t, "Tessera Market", 2, -17, mpOnlineBank)
		department := f.target(t, "Tessera Market", 3, -19, mpDepartmentBank)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		if p.Inbox == nil || p.Inbox.Total != 2 || len(p.Groups) != 2 || repeatUncovered(p.Groups) != 2 || mpNeedsTick(p.Groups) != 0 {
			t.Fatalf("two purposes should be ready without manual ticks: %+v", p)
		}
		var onlineGroup, departmentGroup service.PatternGroup
		for _, g := range p.Groups {
			if g.Sample[:10] == "2026-05-02" {
				onlineGroup = g
			} else {
				departmentGroup = g
			}
		}
		if onlineGroup.Review || onlineGroup.To != "Marketplace Finds" || onlineGroup.FromID != 0 || onlineGroup.ChangesCategory != true {
			t.Fatalf("online purpose: %+v", onlineGroup)
		}
		if departmentGroup.Review || departmentGroup.To != "Groceries" || departmentGroup.FromID != 0 || departmentGroup.ChangesCategory != true {
			t.Fatalf("department purpose: %+v", departmentGroup)
		}
		res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Selected: []string{onlineGroup.Key, departmentGroup.Key}})
		if err != nil || res.Updated != 2 || res.RunID == nil {
			t.Fatalf("apply two purposes: %+v %v", res, err)
		}
		if got := repeatReload(t, f.db, f.uid, online.ID); got.CategoryID == nil || *got.CategoryID != f.child || *got.CategorizationMethod != "history" || got.ReviewedAt == nil {
			t.Fatalf("online target: %+v", got)
		}
		if got := repeatReload(t, f.db, f.uid, department.ID); got.CategoryID == nil || *got.CategoryID != f.groceries || *got.CategorizationMethod != "history" || got.ReviewedAt == nil {
			t.Fatalf("department target: %+v", got)
		}
		if f.fake.calls != 0 || len(repeatCacheRows(t, f.db, f.uid)) != 0 {
			t.Fatalf("unexpected model calls/cache: %d", f.fake.calls)
		}
	})

	t.Run("same purpose conflict is not guessed", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "Conflict Market", "2026-04-01", f.child, mpOnlineBank)
		f.manual(t, "Conflict Market", "2026-04-02", f.groceries, mpOnlineBank)
		f.manual(t, "Conflict Market", "2026-04-03", f.groceries, mpDepartmentBank)
		target := f.target(t, "Conflict Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
		before := repeatReload(t, f.db, f.uid, target.ID)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := mpGroup(t, p, "Conflict Market")
		if !g.Review || g.NoSuggestion || g.ChangesCategory || g.FromID != f.shopping || g.To != "Shopping" ||
			!strings.Contains(strings.ToLower(g.Reason), "previous categories") {
			t.Fatalf("same-purpose conflict must stay a choice: %+v", g)
		}
		if mpNeedsTick(p.Groups) != 1 {
			t.Fatalf("conflict should still need an explicit choice: %+v", p.Groups)
		}
		res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{})
		if err != nil || res.Updated != 0 || res.RunID != nil {
			t.Fatalf("default apply touched conflict: %+v %v", res, err)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "conflict")
		if f.fake.calls != 0 || len(repeatCacheRows(t, f.db, f.uid)) != 0 {
			t.Fatalf("unexpected model calls/cache: %d", f.fake.calls)
		}
		// The owner can still resolve the conflict explicitly.
		picked, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Selected: []string{g.Key}, Choices: map[string]int64{g.Key: f.child}})
		if err != nil || picked.Updated != 1 || picked.RunID == nil {
			t.Fatalf("explicit conflict choice: %+v %v", picked, err)
		}
		if got := repeatReload(t, f.db, f.uid, target.ID); got.CategoryID == nil || *got.CategoryID != f.child || *got.CategorizationMethod != "manual" || got.ReviewedAt == nil {
			t.Fatalf("explicit conflict result: %+v", got)
		}
	})

	t.Run("same name other account asset direction", func(t *testing.T) {
		t.Run("account", func(t *testing.T) {
			f := newMPFixture(t)
			second := seedAccount(t, f.db, f.uid)
			repeatRow(t, f.db, f.uid, second, f.child, "Other Account Market", "2026-04-01", mpOnlineBank, repeatAmount(-12), repeatReviewed(f.child, "manual"))
			target := f.target(t, "Other Account Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
			before := repeatReload(t, f.db, f.uid, target.ID)
			p, err := f.svc.Preview(ctx, f.uid, "organize")
			if err != nil {
				t.Fatal(err)
			}
			g := mpGroup(t, p, "Other Account Market")
			if !g.Review || !g.NoSuggestion || g.ChangesCategory || g.FromID != f.shopping || g.To != "Shopping" {
				t.Fatalf("other account history leaked: %+v", g)
			}
			if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 {
				t.Fatalf("default apply wrote: %+v %v", res, err)
			}
			mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "other account")
		})

		t.Run("asset", func(t *testing.T) {
			f := newMPFixture(t)
			hist := f.manual(t, "Other Asset Market", "2026-04-01", f.child, mpOnlineBank)
			var eur int64
			if err := f.db.Table("assets").Where("symbol = ? AND kind = ?", "EUR", "fiat").Pluck("id", &eur).Error; err != nil || eur == 0 {
				t.Fatalf("EUR asset: %d %v", eur, err)
			}
			if err := f.db.Model(hist).Update("asset_id", eur).Error; err != nil {
				t.Fatal(err)
			}
			target := f.target(t, "Other Asset Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
			p, err := f.svc.Preview(ctx, f.uid, "organize")
			if err != nil {
				t.Fatal(err)
			}
			g := mpGroup(t, p, "Other Asset Market")
			if !g.Review || !g.NoSuggestion || g.ChangesCategory || g.FromID != f.shopping || g.To != "Shopping" {
				t.Fatalf("other asset history leaked: %+v", g)
			}
			if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 {
				t.Fatalf("default apply wrote: %+v %v", res, err)
			}
			if got := repeatReload(t, f.db, f.uid, target.ID); got.CategoryID == nil || *got.CategoryID != f.shopping || got.ReviewedAt != nil {
				t.Fatalf("other asset target changed: %+v", got)
			}
		})

		t.Run("direction", func(t *testing.T) {
			f := newMPFixture(t)
			f.manual(t, "Refund Market", "2026-04-01", f.child, mpOnlineBank, repeatAmount(19))
			target := f.target(t, "Refund Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
			before := repeatReload(t, f.db, f.uid, target.ID)
			p, err := f.svc.Preview(ctx, f.uid, "organize")
			if err != nil {
				t.Fatal(err)
			}
			g := mpGroup(t, p, "Refund Market")
			if !g.Review || !g.NoSuggestion || g.ChangesCategory || g.FromID != f.shopping || g.To != "Shopping" {
				t.Fatalf("opposite direction choice leaked: %+v", g)
			}
			if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 {
				t.Fatalf("default apply wrote: %+v %v", res, err)
			}
			mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "direction")
		})
	})

	t.Run("missing purpose does not match", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "Missing Target Purpose", "2026-04-01", f.child, mpOnlineBank)
		missingTarget := f.target(t, "Missing Target Purpose", 2, -17, "{}")
		f.manual(t, "Missing History Purpose", "2026-04-01", f.child, "")
		missingHistory := f.target(t, "Missing History Purpose", 2, -17, mpOnlineBank)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"Missing Target Purpose", "Missing History Purpose"} {
			g := mpGroup(t, p, name)
			if !g.Review || !g.NoSuggestion || g.ChangesCategory || g.To != "Uncategorized" {
				t.Fatalf("%s inherited without a shared known purpose: %+v", name, g)
			}
		}
		if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
			t.Fatalf("default apply wrote: %+v %v", res, err)
		}
		for _, id := range []int64{missingTarget.ID, missingHistory.ID} {
			got := repeatReload(t, f.db, f.uid, id)
			if got.CategoryID != nil || got.ReviewedAt != nil || got.CategorizationMethod != nil {
				t.Fatalf("row %d changed: %+v", id, got)
			}
		}
	})

	t.Run("later history does not prove an earlier target", func(t *testing.T) {
		f := newMPFixture(t)
		// A different-purpose manual choice from April, the May 2 target, and
		// the only matching manual child recorded after it on May 3.
		f.manual(t, "Tessera Market", "2026-04-02", f.groceries, mpDepartmentBank)
		target := f.target(t, "Tessera Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
		later := f.manual(t, "Tessera Market", "2026-05-03", f.child, mpOnlineBank)
		before := repeatReload(t, f.db, f.uid, target.ID)
		laterBefore := repeatReload(t, f.db, f.uid, later.ID)
		cacheBefore := repeatCacheRows(t, f.db, f.uid)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := mpGroup(t, p, "Tessera Market")
		if !g.Review || g.FromID != f.shopping || !strings.Contains(strings.ToLower(g.Reason), "mixed uses") {
			t.Fatalf("only a later manual choice must not preselect the target: %+v", g)
		}
		if mpNeedsTick(p.Groups) != 1 {
			t.Fatalf("later history should leave one manual tick: %+v", p.Groups)
		}
		if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
			t.Fatalf("default apply used a later manual choice: %+v %v", res, err)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "later history target")
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, later.ID), laterBefore, "later history row")
		mpCheckCache(t, f, cacheBefore, "later history")
	})

	t.Run("multi-target earliest date with larger id", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "Order Market", "2026-04-02", f.groceries, mpDepartmentBank)
		// Both targets share one group. The first inserted row is later (May 5)
		// than the second (May 1), so the earliest target has the larger id.
		laterTarget := f.target(t, "Order Market", 5, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
		earlierTarget := f.target(t, "Order Market", 1, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
		laterHistory := f.manual(t, "Order Market", "2026-05-03", f.child, mpOnlineBank)
		laterBefore := repeatReload(t, f.db, f.uid, laterTarget.ID)
		earlierBefore := repeatReload(t, f.db, f.uid, earlierTarget.ID)
		historyBefore := repeatReload(t, f.db, f.uid, laterHistory.ID)
		cacheBefore := repeatCacheRows(t, f.db, f.uid)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := mpGroup(t, p, "Order Market")
		if g.Count != 2 || g.Review != true || g.FromID != f.shopping || !strings.Contains(strings.ToLower(g.Reason), "mixed uses") {
			t.Fatalf("history later than the earliest target must not preselect the group: %+v", g)
		}
		if mpNeedsTick(p.Groups) != 1 {
			t.Fatalf("multi-target group should need one manual tick: %+v", p.Groups)
		}
		if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
			t.Fatalf("default apply used history later than the earliest target: %+v %v", res, err)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, laterTarget.ID), laterBefore, "multi-target later row")
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, earlierTarget.ID), earlierBefore, "multi-target earliest row")
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, laterHistory.ID), historyBefore, "multi-target history row")
		mpCheckCache(t, f, cacheBefore, "multi-target later history")
	})

	t.Run("same day history uses id order", func(t *testing.T) {
		t.Run("earlier id proves", func(t *testing.T) {
			f := newMPFixture(t)
			f.manual(t, "Same Day Market", "2026-04-02", f.groceries, mpDepartmentBank)
			f.manual(t, "Same Day Market", "2026-05-02", f.child, mpOnlineBank)
			f.target(t, "Same Day Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
			p, err := f.svc.Preview(ctx, f.uid, "organize")
			if err != nil {
				t.Fatal(err)
			}
			g := mpGroup(t, p, "Same Day Market")
			if g.Review || g.NoSuggestion || !g.ChangesCategory || g.FromID != f.shopping || g.To != "Marketplace Finds" ||
				g.Reason != "Rules and previous choices" {
				t.Fatalf("earlier same-day manual choice should preselect: %+v", g)
			}
			if mpNeedsTick(p.Groups) != 0 {
				t.Fatalf("earlier same-day history needs a tick: %+v", p.Groups)
			}
		})

		t.Run("later id does not prove", func(t *testing.T) {
			f := newMPFixture(t)
			f.manual(t, "Same Day Later Market", "2026-04-02", f.groceries, mpDepartmentBank)
			target := f.target(t, "Same Day Later Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
			f.manual(t, "Same Day Later Market", "2026-05-02", f.child, mpOnlineBank)
			before := repeatReload(t, f.db, f.uid, target.ID)
			cacheBefore := repeatCacheRows(t, f.db, f.uid)
			p, err := f.svc.Preview(ctx, f.uid, "organize")
			if err != nil {
				t.Fatal(err)
			}
			g := mpGroup(t, p, "Same Day Later Market")
			if !g.Review || g.FromID != f.shopping || !strings.Contains(strings.ToLower(g.Reason), "mixed uses") {
				t.Fatalf("later same-day manual choice must not preselect: %+v", g)
			}
			if mpNeedsTick(p.Groups) != 1 {
				t.Fatalf("later same-day history should leave one manual tick: %+v", p.Groups)
			}
			if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
				t.Fatalf("default apply used later same-day history: %+v %v", res, err)
			}
			mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "later same-day target")
			mpCheckCache(t, f, cacheBefore, "later same-day history")
		})
	})

	t.Run("both missing purpose with mixed merchant stays explicit", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "No Detail Market", "2026-04-01", f.child, mpOnlineBank)
		f.manual(t, "No Detail Market", "2026-04-02", f.groceries, mpDepartmentBank)
		f.manual(t, "No Detail Market", "2026-04-03", f.child, "{}")
		target := f.target(t, "No Detail Market", 2, -17, "{}", withPlaidDefaultCategory(f.shopping))
		before := repeatReload(t, f.db, f.uid, target.ID)
		cacheBefore := repeatCacheRows(t, f.db, f.uid)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := mpGroup(t, p, "No Detail Market")
		if !g.Review || g.FromID != f.shopping || !strings.Contains(strings.ToLower(g.Reason), "mixed uses") {
			t.Fatalf("missing purpose on both sides must stay a manual organizer choice: %+v", g)
		}
		if mpNeedsTick(p.Groups) != 1 {
			t.Fatalf("missing-purpose mixed target should need one manual tick: %+v", p.Groups)
		}
		if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
			t.Fatalf("default apply wrote missing-purpose mixed target: %+v %v", res, err)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "missing-purpose mixed target")
		mpCheckCache(t, f, cacheBefore, "missing-purpose mixed target")
	})

	t.Run("only AI history stays an unchecked suggestion", func(t *testing.T) {
		f := newMPFixture(t)
		f.ai(t, "Reviewed Only Market", "2026-04-01", f.child, mpOnlineBank)
		f.ai(t, "Reviewed Only Market", "2026-04-02", f.groceries, mpDepartmentBank)
		target := f.target(t, "Reviewed Only Market", 2, -17, mpOnlineBank)
		before := repeatReload(t, f.db, f.uid, target.ID)
		cacheBefore := repeatCacheRows(t, f.db, f.uid)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := mpGroup(t, p, "Reviewed Only Market")
		if !g.Review || g.NoSuggestion || !g.ChangesCategory || g.FromID != 0 || g.To != "Marketplace Finds" ||
			!strings.Contains(strings.ToLower(g.Reason), "earlier reviewed purchase") {
			t.Fatalf("AI history should keep the #975 unchecked suggestion: %+v", g)
		}
		if p.Inbox == nil || p.Inbox.Total != 1 {
			t.Fatalf("AI history preview state: %+v", p)
		}
		if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
			t.Fatalf("default apply wrote AI history suggestion: %+v %v", res, err)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "AI history")
		mpCheckCache(t, f, cacheBefore, "AI history")
	})

	t.Run("rules and manual edits win", func(t *testing.T) {
		t.Run("rule", func(t *testing.T) {
			f := newMPFixture(t)
			f.manual(t, "Rule Wins Market", "2026-04-01", f.child, mpOnlineBank)
			f.manual(t, "Rule Wins Market", "2026-04-02", f.groceries, mpDepartmentBank)
			rule := model.CategorizationRule{UserID: f.uid, Pattern: "Rule Wins Market", MatchType: "contains", CategoryID: &f.groceries, IsActive: true}
			if err := f.db.Create(&rule).Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { f.db.Unscoped().Delete(&model.CategorizationRule{}, rule.ID) })
			target := f.target(t, "Rule Wins Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
			p, err := f.svc.Preview(ctx, f.uid, "organize")
			if err != nil {
				t.Fatal(err)
			}
			g := mpGroup(t, p, "Rule Wins Market")
			if g.Review || g.To != "Groceries" {
				t.Fatalf("rule did not win: %+v", g)
			}
			if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 1 {
				t.Fatalf("apply rule: %+v %v", res, err)
			}
			got := repeatReload(t, f.db, f.uid, target.ID)
			if got.CategoryID == nil || *got.CategoryID != f.groceries || got.CategorizationMethod == nil || *got.CategorizationMethod != "rule" ||
				got.CategorizationRuleID == nil || *got.CategorizationRuleID != rule.ID {
				t.Fatalf("rule result: %+v", got)
			}
		})

		t.Run("manual target", func(t *testing.T) {
			f := newMPFixture(t)
			f.manual(t, "Owner Edit Market", "2026-04-01", f.child, mpOnlineBank)
			f.manual(t, "Owner Edit Market", "2026-04-02", f.groceries, mpDepartmentBank)
			target := f.target(t, "Owner Edit Market", 2, -17, mpOnlineBank, withManualCategory(f.groceries))
			p, err := f.svc.Preview(ctx, f.uid, "organize")
			if err != nil {
				t.Fatal(err)
			}
			g := mpGroup(t, p, "Owner Edit Market")
			if g.Review || g.ChangesCategory || g.To != "Groceries" || g.FromID != f.groceries {
				t.Fatalf("manual target must keep its category: %+v", g)
			}
			if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 1 || res.Recategorized != 0 {
				t.Fatalf("apply manual target: %+v %v", res, err)
			}
			got := repeatReload(t, f.db, f.uid, target.ID)
			if got.CategoryID == nil || *got.CategoryID != f.groceries || got.CategorizationMethod == nil || *got.CategorizationMethod != "manual" || got.ReviewedAt == nil {
				t.Fatalf("manual edit overwritten: %+v", got)
			}
		})
	})

	t.Run("cross user history does not leak", func(t *testing.T) {
		f := newMPFixture(t)
		otherUser := seedTestUser(t, f.db)
		otherAcct := seedAccount(t, f.db, otherUser)
		repeatRow(t, f.db, otherUser, otherAcct, f.child, "Cross User Market", "2026-04-01", mpOnlineBank, repeatAmount(-12), repeatReviewed(f.child, "manual"))
		target := f.target(t, "Cross User Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
		before := repeatReload(t, f.db, f.uid, target.ID)
		cacheBefore := repeatCacheRows(t, f.db, f.uid)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		if p.Inbox == nil || p.Inbox.Total != 1 || len(p.Groups) != 1 {
			t.Fatalf("cross-user fixtures entered the current preview: %+v", p)
		}
		g := mpGroup(t, p, "Cross User Market")
		if !g.Review || !g.NoSuggestion || g.ChangesCategory || g.FromID != f.shopping || g.To != "Shopping" {
			t.Fatalf("other user's manual choice leaked: %+v", g)
		}
		if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
			t.Fatalf("default apply wrote: %+v %v", res, err)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "cross user")
		mpCheckCache(t, f, cacheBefore, "cross user")
	})

	t.Run("pending stays review only and is not proof", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "Pending Target Market", "2026-04-01", f.child, mpOnlineBank)
		f.manual(t, "Pending Target Market", "2026-04-02", f.groceries, mpDepartmentBank)
		pending := f.target(t, "Pending Target Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping), func(r *model.Transaction) { r.Pending = true })
		f.manual(t, "Pending History Market", "2026-04-01", f.child, mpOnlineBank, func(r *model.Transaction) { r.Pending = true })
		posted := f.target(t, "Pending History Market", 2, -17, mpOnlineBank)
		pendingBefore := repeatReload(t, f.db, f.uid, pending.ID)
		postedBefore := repeatReload(t, f.db, f.uid, posted.ID)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		gotPending := mpGroup(t, p, "Pending Target Market")
		if !gotPending.Review || !gotPending.ReviewOnly || gotPending.Status != "Pending" || !gotPending.NoSuggestion || gotPending.ChangesCategory || gotPending.To == "Marketplace Finds" {
			t.Fatalf("pending target should stay review-only: %+v", gotPending)
		}
		gotPosted := mpGroup(t, p, "Pending History Market")
		if !gotPosted.Review || !gotPosted.NoSuggestion || gotPosted.ChangesCategory || gotPosted.To != "Uncategorized" {
			t.Fatalf("pending history proved a posted row: %+v", gotPosted)
		}
		if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
			t.Fatalf("default apply wrote pending fixture: %+v %v", res, err)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, pending.ID), pendingBefore, "pending target")
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, posted.ID), postedBefore, "posted target")
	})

	t.Run("split stays review only", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "Split Market", "2026-04-01", f.child, mpOnlineBank)
		f.manual(t, "Split Market", "2026-04-02", f.groceries, mpDepartmentBank)
		target := f.target(t, "Split Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
		txs := repository.NewTransactionRepository(f.db)
		if err := txs.ReplaceSplits(ctx, f.uid, target.ID, []model.TransactionSplit{
			{CategoryID: &f.groceries, Amount: decimal.NewFromInt(-5)},
			{CategoryID: &f.groceries, Amount: decimal.NewFromInt(-12)},
		}); err != nil {
			t.Fatal(err)
		}
		before := repeatReload(t, f.db, f.uid, target.ID)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := mpGroup(t, p, "Split Market")
		if !g.Review || !g.ReviewOnly || g.Status != "Split" || !g.NoSuggestion || g.ChangesCategory || g.To == "Marketplace Finds" {
			t.Fatalf("split target should stay review-only: %+v", g)
		}
		if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
			t.Fatalf("default apply wrote split fixture: %+v %v", res, err)
		}
		got := repeatReload(t, f.db, f.uid, target.ID)
		mpCheckUnchanged(t, got, before, "split target")
		if len(got.Splits) != 2 {
			t.Fatalf("split rows changed: %+v", got.Splits)
		}
	})

	t.Run("transfer and refund protections", func(t *testing.T) {
		t.Run("transfer", func(t *testing.T) {
			f := newMPFixture(t)
			f.manual(t, "Transfer Market", "2026-04-01", f.child, mpTransferBank)
			target := f.target(t, "Transfer Market", 2, -17, mpTransferBank)
			p, err := f.svc.Preview(ctx, f.uid, "organize")
			if err != nil {
				t.Fatal(err)
			}
			g := mpGroup(t, p, "Transfer Market")
			if g.To != "Transfer" || g.To == "Marketplace Finds" {
				t.Fatalf("transfer inherited a manual purchase category: %+v", g)
			}
			if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil {
				t.Fatalf("apply transfer: %+v %v", res, err)
			}
			got := repeatReload(t, f.db, f.uid, target.ID)
			if got.CategoryID != nil && *got.CategoryID == f.child {
				t.Fatalf("transfer target got history child: %+v", got)
			}
		})

		t.Run("refund", func(t *testing.T) {
			f := newMPFixture(t)
			f.manual(t, "Store Refund", "2026-04-01", f.child, mpOnlineBank)
			f.manual(t, "Store Refund", "2026-04-02", f.groceries, mpDepartmentBank)
			target := f.target(t, "Store Refund", 2, 17, mpOnlineBank)
			before := repeatReload(t, f.db, f.uid, target.ID)
			p, err := f.svc.Preview(ctx, f.uid, "organize")
			if err != nil {
				t.Fatal(err)
			}
			g := mpGroup(t, p, "Store Refund")
			if !g.Review || !g.NoSuggestion || g.ChangesCategory || g.To != "Uncategorized" {
				t.Fatalf("refund inherited debit history: %+v", g)
			}
			if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
				t.Fatalf("default apply wrote refund fixture: %+v %v", res, err)
			}
			mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "refund")
		})
	})

	t.Run("daily and imports unchanged", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "Tessera Market", "2026-04-01", f.child, mpOnlineBank)
		f.manual(t, "Tessera Market", "2026-04-02", f.groceries, mpDepartmentBank)
		target := f.target(t, "Tessera Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
		sibling := f.target(t, "Tessera Market", 3, -19, mpDepartmentBank, withPlaidDefaultCategory(f.shopping))
		before := repeatReload(t, f.db, f.uid, target.ID)
		siblingBefore := repeatReload(t, f.db, f.uid, sibling.ID)
		daily, err := f.svc.Daily(ctx, f.uid, new(0))
		if err != nil || daily.Updated != 0 || daily.RunID != nil || f.fake.calls != 0 {
			t.Fatalf("daily changed: %+v %v calls=%d", daily, err, f.fake.calls)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "daily")
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, sibling.ID), siblingBefore, "daily sibling")
		// A fresh bank import already inherits the exact purpose's manual choice.
		fresh := model.Transaction{
			AccountID: f.acct, AssetID: target.AssetID, MerchantName: new("Tessera Market"),
			Amount: decimal.NewFromInt(-17), Source: "plaid", TransactionDate: target.TransactionDate,
		}
		service.ImportOrganizer(ctx, f.db, f.uid).FinishBankImport(&fresh, "GENERAL_MERCHANDISE", "GENERAL_MERCHANDISE_ONLINE_MARKETPLACES", "LOW")
		if fresh.CategoryID == nil || *fresh.CategoryID != f.child || fresh.CategorizationMethod == nil || *fresh.CategorizationMethod != "history" || fresh.ReviewedAt == nil {
			t.Fatalf("fresh import lost exact manual choice: %+v", fresh)
		}
	})

	t.Run("dismissed record stays opt-in", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "Dismissed Market", "2026-04-01", f.child, mpOnlineBank)
		f.manual(t, "Dismissed Market", "2026-04-02", f.groceries, mpDepartmentBank)
		target := f.target(t, "Dismissed Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
		before := repeatReload(t, f.db, f.uid, target.ID)
		if err := f.svc.DismissAllForTest(ctx, f.uid); err != nil {
			t.Fatal(err)
		}
		cacheBefore := repeatCacheRows(t, f.db, f.uid)
		if len(cacheBefore) == 0 {
			t.Fatal("fixture dismissal missing")
		}
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := mpGroup(t, p, "Dismissed Market")
		if !g.Review || g.NoSuggestion || !g.ChangesCategory || g.To != "Marketplace Finds" {
			t.Fatalf("dismissed record must stay opt-in: %+v", g)
		}
		mpCheckCache(t, f, cacheBefore, "dismissed preview")
		if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
			t.Fatalf("default apply wrote dismissed record: %+v %v", res, err)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "dismissed apply")
	})

	t.Run("reviewed target is not rewritten", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "Reviewed Market", "2026-04-01", f.child, mpOnlineBank)
		f.manual(t, "Reviewed Market", "2026-04-02", f.groceries, mpDepartmentBank)
		reviewedAt := time.Now().UTC().Truncate(time.Second)
		target := f.target(t, "Reviewed Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping), func(r *model.Transaction) {
			r.ReviewedAt = &reviewedAt
		})
		before := repeatReload(t, f.db, f.uid, target.ID)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := mpGroup(t, p, "Reviewed Market")
		if !g.Review {
			t.Fatalf("reviewed target became auto-ready: %+v", g)
		}
		if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
			t.Fatalf("default apply rewrote reviewed target: %+v %v", res, err)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "reviewed target")
	})

	t.Run("stale preview key rejects old history", func(t *testing.T) {
		f := newMPFixture(t)
		hist := f.manual(t, "Changing History Market", "2026-04-01", f.child, mpOnlineBank)
		f.manual(t, "Changing History Market", "2026-04-02", f.groceries, mpDepartmentBank)
		target := f.target(t, "Changing History Market", 2, -17, mpOnlineBank, withPlaidDefaultCategory(f.shopping))
		before := repeatReload(t, f.db, f.uid, target.ID)
		first, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		firstGroup := mpGroup(t, first, "Changing History Market")
		if firstGroup.Review || firstGroup.To != "Marketplace Finds" {
			t.Fatalf("first preview: %+v", firstGroup)
		}
		if err := f.db.Model(hist).Update("category_id", f.groceries).Error; err != nil {
			t.Fatal(err)
		}
		second, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		secondGroup := mpGroup(t, second, "Changing History Market")
		if secondGroup.Review || secondGroup.To != "Groceries" || secondGroup.Key == firstGroup.Key {
			t.Fatalf("reopen did not recalculate from history: %+v vs %+v", secondGroup, firstGroup)
		}
		if _, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Selected: []string{firstGroup.Key}, Choices: map[string]int64{firstGroup.Key: f.child}}); !errors.Is(err, service.ErrPatternChanged) {
			t.Fatalf("stale history preview applied: %v", err)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "stale preview")
	})
}
