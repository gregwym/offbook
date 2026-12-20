package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

const (
	repeatBank      = `{"personal_finance_category":{"primary":"GENERAL_SERVICES","detailed":"GENERAL_SERVICES_OTHER_GENERAL_SERVICES","confidence_level":"LOW"}}`
	repeatOtherBank = `{"personal_finance_category":{"primary":"GOVERNMENT_AND_NON_PROFIT","detailed":"GOVERNMENT_AND_NON_PROFIT_TAX_PAYMENT","confidence_level":"LOW"}}`
	repeatHighBank  = `{"personal_finance_category":{"primary":"FOOD_AND_DRINK","detailed":"FOOD_AND_DRINK_GROCERIES","confidence_level":"HIGH"}}`
)

func repeatDay(month, day int) func(*model.Transaction) {
	date := time.Date(2026, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	return func(r *model.Transaction) { r.TransactionDate = date }
}

func repeatAI(category int64) func(*model.Transaction) {
	return func(r *model.Transaction) {
		id := category
		r.CategoryID = &id
		r.CategorizationMethod = new("ai")
		r.ReviewedAt = new(time.Now().UTC().Truncate(time.Second))
	}
}

func repeatReviewed(category int64, method string) func(*model.Transaction) {
	return func(r *model.Transaction) {
		id := category
		r.CategoryID = &id
		r.CategorizationMethod = new(method)
		r.ReviewedAt = new(time.Now().UTC().Truncate(time.Second))
	}
}

func repeatAmount(amount int64) func(*model.Transaction) {
	return func(r *model.Transaction) { r.Amount = decimal.NewFromInt(amount) }
}

func repeatManual(category int64) func(*model.Transaction) {
	return func(r *model.Transaction) {
		id := category
		r.CategoryID = &id
		r.CategorizationMethod = new("manual")
		r.ReviewedAt = nil
	}
}

func repeatRow(t *testing.T, g *gorm.DB, uid, account, category int64, merchantName, day string, raw string, opts ...func(*model.Transaction)) *model.Transaction {
	t.Helper()
	all := []func(*model.Transaction){merchant(merchantName), repeatDay(4, 1), repeatAI(category)}
	all = append(all, opts...)
	// Parse day like 2026-04-02 through a small helper when a full date is needed.
	if len(day) == 10 {
		parsed, err := time.Parse("2006-01-02", day)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, func(r *model.Transaction) { r.TransactionDate = parsed })
	}
	row := mkTxn(t, g, uid, account, all...)
	if raw != "" {
		sourceFor(t, g, row, "bank", raw)
	}
	return row
}

func repeatGroup(t *testing.T, res service.ApplyResult, merchantName string) service.PatternGroup {
	t.Helper()
	var fallback *service.PatternGroup
	for i := range res.Groups {
		g := &res.Groups[i]
		if !strings.EqualFold(g.Merchant, merchantName) {
			continue
		}
		if g.FromID == 0 {
			return *g
		}
		if fallback == nil {
			fallback = g
		}
	}
	if fallback != nil {
		return *fallback
	}
	t.Fatalf("group %q missing from %+v", merchantName, res.Groups)
	return service.PatternGroup{}
}

func repeatUncovered(gs []service.PatternGroup) int {
	total := 0
	for _, g := range gs {
		total += g.Unreviewed
	}
	return total
}

func repeatStillNeedsSearch(gs []service.PatternGroup) int {
	n := 0
	for _, g := range gs {
		if g.Review && g.FromID == 0 && g.NoSuggestion && !g.ChangesCategory {
			n++
		}
	}
	return n
}

func repeatReload(t *testing.T, g *gorm.DB, uid, id int64) *model.Transaction {
	t.Helper()
	row, err := repository.NewTransactionRepository(g).GetByID(context.Background(), uid, id)
	if err != nil {
		t.Fatalf("load row %d: %v", id, err)
	}
	return row
}

// #975: a posted, unreviewed expense with consistent prior reviewed history
// gets an unchecked suggestion instead of a blank required search.
func TestOrganizeRepeatCategory(t *testing.T) {
	_, uid, account, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	sub := categorySlugID(t, db, "subscriptions")
	shopping := categorySlugID(t, db, "shopping")
	fake := &fakeCategorizer{}
	var svc *service.CategorizationRuleService
	svc, _ = patternsForTest(t, db, uid, fake)

	old := repeatRow(t, db, uid, account, sub, "Vault Ledger", "2026-04-02", repeatBank,
		repeatAmount(-12), repeatReviewed(sub, "ai"))
	target := mkTxn(t, db, uid, account, merchant("Vault Ledger"), repeatDay(5, 2), repeatAmount(-17))
	sourceFor(t, db, target, "bank", repeatBank)
	// Two other unreviewed rows in the same book already have trusted bank
	// mappings, so only the target ever needed a manual category search.
	mkFirst := mkTxn(t, db, uid, account, merchant("Market One"), repeatDay(5, 3), repeatAmount(-21))
	sourceFor(t, db, mkFirst, "bank", repeatHighBank)
	mkSecond := mkTxn(t, db, uid, account, merchant("Market Two"), repeatDay(5, 4), repeatAmount(-22))
	sourceFor(t, db, mkSecond, "bank", repeatHighBank)

	original := repeatReload(t, db, uid, old.ID)
	checkOld := func() {
		t.Helper()
		got := repeatReload(t, db, uid, old.ID)
		if got.CategoryID == nil || *got.CategoryID != sub || got.CategorizationMethod == nil || *got.CategorizationMethod != "ai" ||
			got.ReviewedAt == nil || !got.ReviewedAt.Equal(*original.ReviewedAt) || !got.Amount.Equal(original.Amount) {
			t.Fatalf("reviewed prior record changed: %+v", got)
		}
	}

	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil || p.Inbox == nil || p.Inbox.Total != 3 || len(p.Groups) != 3 || repeatUncovered(p.Groups) != 3 {
		t.Fatalf("preview must keep the three-row coverage: %+v %v", p, err)
	}
	if got := repeatStillNeedsSearch(p.Groups); got != 0 {
		t.Fatalf("target should no longer need a manual search, still need: %d groups %+v", got, p.Groups)
	}
	g := repeatGroup(t, p, "Vault Ledger")
	if !g.Review || g.NoSuggestion || !g.ChangesCategory || g.FromID != 0 || g.To != "Subscriptions" ||
		g.Count != 1 || g.Unreviewed != 1 || g.Reliable {
		t.Fatalf("history suggestion must be reviewable and unchecked by default: %+v", g)
	}
	if !strings.Contains(g.Reason, "1 earlier reviewed purchase") || strings.Contains(strings.ToLower(g.Reason), "ai") {
		t.Fatalf("reason must identify history, not a model judgement: %q", g.Reason)
	}
	if fake.calls != 0 {
		t.Fatalf("preview must not call the model: %d", fake.calls)
	}
	checkOld()

	// Applying without ticking the suggestion changes nothing.
	unticked, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{}})
	if err != nil || unticked.Updated != 0 || unticked.RunID != nil {
		t.Fatalf("empty selection wrote rows: %+v %v", unticked, err)
	}
	if got := repeatReload(t, db, uid, target.ID); got.CategoryID != nil || got.CategorizationMethod != nil || got.ReviewedAt != nil {
		t.Fatalf("unticked target changed: %+v", got)
	}
	checkOld()

	// Explicitly ticking the suggestion applies it as the owner's pick.
	key := repeatGroup(t, p, "Vault Ledger").Key
	applied, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{key}})
	if err != nil || applied.Updated != 1 || applied.MarkedReviewed != 1 || applied.Recategorized != 1 || applied.RunID == nil {
		t.Fatalf("apply suggestion: %+v %v", applied, err)
	}
	got := repeatReload(t, db, uid, target.ID)
	if got.CategoryID == nil || *got.CategoryID != sub || got.CategorizationMethod == nil || *got.CategorizationMethod != "manual" || got.ReviewedAt == nil {
		t.Fatalf("applied suggestion: %+v", got)
	}
	checkOld()

	undo, err := svc.UndoApply(ctx, uid, *applied.RunID)
	if err != nil || undo.RowsRestored == nil || *undo.RowsRestored != 1 {
		t.Fatalf("undo: %+v %v", undo, err)
	}
	if got := repeatReload(t, db, uid, target.ID); got.CategoryID != nil || got.CategorizationMethod != nil || got.ReviewedAt != nil {
		t.Fatalf("undo did not restore target: %+v", got)
	}
	checkOld()

	// Reopening recalculates the same suggestion and lets the owner change it.
	again, err := svc.Preview(ctx, uid, "organize")
	if err != nil || again.Inbox.Total != 3 {
		t.Fatalf("reopen: %+v %v", again, err)
	}
	next := repeatGroup(t, again, "Vault Ledger")
	if next.To != "Subscriptions" || !next.Review || next.NoSuggestion {
		t.Fatalf("reopened suggestion: %+v", next)
	}
	changed, err := svc.Organize(ctx, uid, false, service.PatternRequest{
		Selected: []string{next.Key},
		Choices:  map[string]int64{next.Key: shopping},
	})
	if err != nil || changed.Updated != 1 || changed.RunID == nil {
		t.Fatalf("change suggestion: %+v %v", changed, err)
	}
	if got := repeatReload(t, db, uid, target.ID); got.CategoryID == nil || *got.CategoryID != shopping || *got.CategorizationMethod != "manual" || got.ReviewedAt == nil {
		t.Fatalf("changed suggestion: %+v", got)
	}
	checkOld()
	if _, err := svc.UndoApply(ctx, uid, *changed.RunID); err != nil {
		t.Fatalf("undo changed: %v", err)
	}
	if got := repeatReload(t, db, uid, target.ID); got.CategoryID != nil || got.ReviewedAt != nil {
		t.Fatalf("undo changed failed: %+v", got)
	}
}

func TestOrganizeRepeatCategoryBoundaries(t *testing.T) {
	ctx := context.Background()

	t.Run("same key conflict", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub, shop := categorySlugID(t, db, "subscriptions"), categorySlugID(t, db, "shopping")
		repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-01", repeatBank, repeatReviewed(sub, "ai"))
		repeatRow(t, db, uid, acct, shop, "Vault Ledger", "2026-04-02", repeatBank, repeatReviewed(shop, "ai"))
		target := mkTxn(t, db, uid, acct, merchant("Vault Ledger"), repeatDay(5, 2))
		sourceFor(t, db, target, "bank", repeatBank)
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := repeatGroup(t, p, "Vault Ledger")
		if !g.Review || !g.NoSuggestion || g.ChangesCategory || g.To != "Uncategorized" || !strings.Contains(g.Reason, "different categories") {
			t.Fatalf("conflict must not guess: %+v", g)
		}
		var selection *service.OrganizeSelectionError
		if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{g.Key}}); !errors.As(err, &selection) || !strings.Contains(selection.Error(), "VAULT LEDGER") {
			t.Fatalf("conflict without a choice must be a selection error: %v", err)
		}
		if got := repeatReload(t, db, uid, target.ID); got.CategoryID != nil || got.ReviewedAt != nil {
			t.Fatalf("conflict changed target: %+v", got)
		}
	})

	t.Run("no history and no category", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub := categorySlugID(t, db, "subscriptions")
		// A reviewed row with no category is not an expense classification.
		repeatRow(t, db, uid, acct, sub, "No Category", "2026-04-01", repeatBank, func(r *model.Transaction) {
			r.CategoryID = nil
			r.CategorizationMethod = nil
			r.ReviewedAt = new(time.Now().UTC())
		})
		target := mkTxn(t, db, uid, acct, merchant("No Category"), repeatDay(5, 2))
		sourceFor(t, db, target, "bank", repeatBank)
		fresh := mkTxn(t, db, uid, acct, merchant("Fresh Merchant"), repeatDay(5, 2))
		sourceFor(t, db, fresh, "bank", repeatBank)
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"No Category", "Fresh Merchant"} {
			g := repeatGroup(t, p, name)
			if !g.Review || !g.NoSuggestion || g.ChangesCategory || g.Reason != "No reliable match" {
				t.Fatalf("%s: want honest no suggestion, got %+v", name, g)
			}
		}
	})

	t.Run("different purpose", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub := categorySlugID(t, db, "subscriptions")
		// Different bank purpose.
		repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-01", repeatOtherBank, repeatReviewed(sub, "ai"))
		target := mkTxn(t, db, uid, acct, merchant("Vault Ledger"), repeatDay(5, 2))
		sourceFor(t, db, target, "bank", repeatBank)
		// A prior bank purpose cannot match an unreported purpose either way.
		repeatRow(t, db, uid, acct, sub, "Cash Purpose", "2026-04-01", repeatBank, repeatReviewed(sub, "ai"))
		cashTarget := mkTxn(t, db, uid, acct, merchant("Cash Purpose"), repeatDay(5, 2))
		sourceFor(t, db, cashTarget, "bank", "")
		// Two missing bank details do not establish a shared purpose.
		repeatRow(t, db, uid, acct, sub, "Unknown Purpose", "2026-04-01", "{}")
		unknownTarget := mkTxn(t, db, uid, acct, merchant("Unknown Purpose"), repeatDay(5, 2))
		sourceFor(t, db, unknownTarget, "bank", "{}")
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"Vault Ledger", "Cash Purpose", "Unknown Purpose"} {
			g := repeatGroup(t, p, name)
			if !g.Review || !g.NoSuggestion || g.ChangesCategory {
				t.Fatalf("%s inherited a different purpose: %+v", name, g)
			}
		}
	})

	t.Run("different user account asset", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub := categorySlugID(t, db, "subscriptions")
		// Same merchant on another user's account.
		otherUser := seedTestUser(t, db)
		otherUserAcct := seedAccount(t, db, otherUser)
		repeatRow(t, db, otherUser, otherUserAcct, sub, "Vault Ledger", "2026-04-01", repeatBank, repeatReviewed(sub, "ai"))
		// Same user, another account.
		second := seedAccount(t, db, uid)
		repeatRow(t, db, uid, second, sub, "Vault Ledger", "2026-04-02", repeatBank, repeatReviewed(sub, "ai"))
		// Same user and account, another currency asset.
		eurRow := repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-03", repeatBank, repeatReviewed(sub, "ai"))
		var eur int64
		if err := db.Table("assets").Where("symbol = ? AND kind = ?", "EUR", "fiat").Pluck("id", &eur).Error; err != nil || eur == 0 {
			t.Fatalf("EUR asset: %d %v", eur, err)
		}
		if err := db.Model(eurRow).Update("asset_id", eur).Error; err != nil {
			t.Fatal(err)
		}
		target := mkTxn(t, db, uid, acct, merchant("Vault Ledger"), repeatDay(5, 2))
		sourceFor(t, db, target, "bank", repeatBank)
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := repeatGroup(t, p, "Vault Ledger")
		if !g.Review || !g.NoSuggestion || g.ChangesCategory || g.Count != 1 {
			t.Fatalf("cross-user, cross-account or cross-currency history leaked: %+v", g)
		}
	})

	t.Run("refunds", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub := categorySlugID(t, db, "subscriptions")
		// A reviewed credit is not a prior expense.
		repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-01", repeatBank,
			repeatAmount(19), repeatReviewed(sub, "ai"))
		target := mkTxn(t, db, uid, acct, merchant("Vault Ledger"), repeatDay(5, 2), repeatAmount(-17))
		sourceFor(t, db, target, "bank", repeatBank)
		// A credit target cannot use a prior debit either.
		repeatRow(t, db, uid, acct, sub, "Refund Target", "2026-04-01", repeatBank, repeatReviewed(sub, "ai"))
		credit := mkTxn(t, db, uid, acct, merchant("Refund Target"), repeatDay(5, 2), repeatAmount(17))
		sourceFor(t, db, credit, "bank", repeatBank)
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"Vault Ledger", "Refund Target"} {
			g := repeatGroup(t, p, name)
			if !g.Review || !g.NoSuggestion || g.ChangesCategory {
				t.Fatalf("%s refund inherited a suggestion: %+v", name, g)
			}
		}
	})

	t.Run("transfers", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub, transfer := categorySlugID(t, db, "subscriptions"), categorySlugID(t, db, "transfer")
		// Reviewed Transfer category, flagged transfer and transfer-bank rows.
		repeatRow(t, db, uid, acct, transfer, "Vault Ledger", "2026-04-01", repeatBank,
			func(r *model.Transaction) { r.ReviewedAt = new(time.Now().UTC()) })
		repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-02", repeatBank,
			func(r *model.Transaction) { r.IsTransfer = true; r.ReviewedAt = new(time.Now().UTC()) })
		repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-03",
			`{"personal_finance_category":{"primary":"TRANSFER_OUT","detailed":"TRANSFER_OUT_ACCOUNT_TRANSFER","confidence_level":"LOW"}}`,
			repeatReviewed(sub, "ai"))
		target := mkTxn(t, db, uid, acct, merchant("Vault Ledger"), repeatDay(5, 2))
		sourceFor(t, db, target, "bank", repeatBank)
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := repeatGroup(t, p, "Vault Ledger")
		if !g.Review || !g.NoSuggestion || g.ChangesCategory || g.To != "Uncategorized" {
			t.Fatalf("transfer history leaked: %+v", g)
		}
		// An uncategorized transfer target never gets a history suggestion.
		transferTarget := mkTxn(t, db, uid, acct, merchant("Move Money"), repeatDay(5, 2))
		sourceFor(t, db, transferTarget, "bank", `{"personal_finance_category":{"primary":"TRANSFER_OUT","detailed":"TRANSFER_OUT_ACCOUNT_TRANSFER","confidence_level":"HIGH"}}`)
		p2, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		for _, g2 := range p2.Groups {
			if g2.Merchant == "MOVE MONEY" && (g2.To == "Subscriptions" || strings.Contains(g2.Reason, "earlier reviewed")) {
				t.Fatalf("transfer target received history: %+v", g2)
			}
		}
	})

	t.Run("pending and split", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub := categorySlugID(t, db, "subscriptions")
		txs := repository.NewTransactionRepository(db)
		repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-01", repeatBank,
			func(r *model.Transaction) { r.Pending = true; r.ReviewedAt = new(time.Now().UTC()) })
		splitOld := repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-02", repeatBank, repeatReviewed(sub, "ai"))
		if err := txs.ReplaceSplits(ctx, uid, splitOld.ID, []model.TransactionSplit{
			{CategoryID: &sub, Amount: decimal.NewFromInt(-4)}, {CategoryID: &sub, Amount: decimal.NewFromInt(-6)},
		}); err != nil {
			t.Fatal(err)
		}
		target := mkTxn(t, db, uid, acct, merchant("Vault Ledger"), repeatDay(5, 2))
		sourceFor(t, db, target, "bank", repeatBank)
		// Pending and split targets remain review-only.
		mkTxn(t, db, uid, acct, merchant("Pending Target"), repeatDay(5, 2), func(r *model.Transaction) { r.Pending = true })
		splitTarget := mkTxn(t, db, uid, acct, merchant("Split Target"), repeatDay(5, 2))
		if err := txs.ReplaceSplits(ctx, uid, splitTarget.ID, []model.TransactionSplit{{Amount: decimal.NewFromInt(-10)}}); err != nil {
			t.Fatal(err)
		}
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := repeatGroup(t, p, "Vault Ledger")
		if !g.Review || !g.NoSuggestion || g.ChangesCategory {
			t.Fatalf("pending or split history leaked: %+v", g)
		}
		pendingTarget := repeatGroup(t, p, "Pending Target")
		if !pendingTarget.Review || !pendingTarget.NoSuggestion || pendingTarget.ChangesCategory || !pendingTarget.Pending {
			t.Fatalf("pending target must not receive history proof: %+v", pendingTarget)
		}
		splitTargetGroup := repeatGroup(t, p, "Split Target")
		if !splitTargetGroup.ReviewOnly || !splitTargetGroup.Review || splitTargetGroup.ChangesCategory || !splitTargetGroup.NoSuggestion {
			t.Fatalf("Split Target should stay review-only: %+v", splitTargetGroup)
		}
	})

	t.Run("invalid category", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub := categorySlugID(t, db, "subscriptions")
		oldCat := &model.Category{UserID: &uid, Name: "Old Vault Plan", Slug: fmt.Sprintf("old-vault-plan-%d", time.Now().UnixNano())}
		if err := db.Create(oldCat).Error; err != nil {
			t.Fatal(err)
		}
		repeatRow(t, db, uid, acct, oldCat.ID, "Vault Ledger", "2026-04-01", repeatBank, repeatReviewed(oldCat.ID, "ai"))
		if err := db.Delete(&model.Category{}, oldCat.ID).Error; err != nil {
			t.Fatal(err)
		}
		target := mkTxn(t, db, uid, acct, merchant("Vault Ledger"), repeatDay(5, 2))
		sourceFor(t, db, target, "bank", repeatBank)
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := repeatGroup(t, p, "Vault Ledger")
		if !g.Review || !g.NoSuggestion || g.ChangesCategory {
			t.Fatalf("deleted category counted as history: %+v", g)
		}
		// A still-valid reviewed row is used; the deleted one creates no conflict.
		repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-03", repeatBank, repeatReviewed(sub, "ai"))
		p, err = svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g = repeatGroup(t, p, "Vault Ledger")
		if !g.Review || g.NoSuggestion || g.To != "Subscriptions" || !strings.Contains(g.Reason, "1 earlier reviewed purchase") {
			t.Fatalf("valid category alongside deleted one: %+v", g)
		}
	})

	t.Run("rule and manual priority", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub, shop, groceries := categorySlugID(t, db, "subscriptions"), categorySlugID(t, db, "shopping"), categorySlugID(t, db, "groceries")

		// An active rule wins for its row.
		repeatRow(t, db, uid, acct, sub, "Ruled Vault", "2026-04-01", repeatBank, repeatReviewed(sub, "ai"))
		rule := model.CategorizationRule{UserID: uid, Pattern: "RULED VAULT", MatchType: "contains", CategoryID: &shop, IsActive: true}
		if err := db.Create(&rule).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Unscoped().Delete(&model.CategorizationRule{}, rule.ID) })
		ruledTarget := mkTxn(t, db, uid, acct, merchant("Ruled Vault"), repeatDay(5, 2))
		sourceFor(t, db, ruledTarget, "bank", repeatBank)

		// A prior manual choice overrides an AI history row.
		repeatRow(t, db, uid, acct, shop, "Manual Vault", "2026-04-01", repeatBank, repeatReviewed(shop, "manual"))
		repeatRow(t, db, uid, acct, sub, "Manual Vault", "2026-04-02", repeatBank, repeatReviewed(sub, "ai"))
		manualTarget := mkTxn(t, db, uid, acct, merchant("Manual Vault"), repeatDay(5, 2))
		sourceFor(t, db, manualTarget, "bank", repeatBank)

		// Conflicting manual choices stay a conflict even with agreeing AI history.
		repeatRow(t, db, uid, acct, shop, "Conflict Vault", "2026-04-01", repeatBank, repeatManual(shop))
		repeatRow(t, db, uid, acct, groceries, "Conflict Vault", "2026-04-02", repeatBank, repeatManual(groceries))
		repeatRow(t, db, uid, acct, sub, "Conflict Vault", "2026-04-03", repeatBank, repeatReviewed(sub, "ai"))
		conflictTarget := mkTxn(t, db, uid, acct, merchant("Conflict Vault"), repeatDay(5, 2))
		sourceFor(t, db, conflictTarget, "bank", repeatBank)

		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		if g := repeatGroup(t, p, "Ruled Vault"); g.Review || g.To != "Shopping" || strings.Contains(g.Reason, "earlier reviewed") {
			t.Fatalf("rule did not win: %+v", g)
		}
		if g := repeatGroup(t, p, "Manual Vault"); g.Review || g.To != "Shopping" || g.NoSuggestion || strings.Contains(g.Reason, "earlier reviewed") {
			t.Fatalf("manual choice did not win: %+v", g)
		}
		if g := repeatGroup(t, p, "Conflict Vault"); !g.Review || g.ChangesCategory || !strings.Contains(g.Reason, "previous categories") || strings.Contains(g.Reason, "earlier reviewed") {
			t.Fatalf("manual conflict was overwritten: %+v", g)
		}
		// Default apply of the rule/manual groups uses their own provenance.
		if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{}); err != nil {
			t.Fatal(err)
		}
		if got := repeatReload(t, db, uid, ruledTarget.ID); got.CategoryID == nil || *got.CategoryID != shop || got.CategorizationMethod == nil || *got.CategorizationMethod != "rule" {
			t.Fatalf("rule apply: %+v", got)
		}
		if got := repeatReload(t, db, uid, manualTarget.ID); got.CategoryID == nil || *got.CategoryID != shop || got.CategorizationMethod == nil || *got.CategorizationMethod != "history" {
			t.Fatalf("manual apply: %+v", got)
		}
		if got := repeatReload(t, db, uid, conflictTarget.ID); got.CategoryID != nil || got.ReviewedAt != nil {
			t.Fatalf("manual conflict changed: %+v", got)
		}
	})

	t.Run("future transaction is not evidence", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub := categorySlugID(t, db, "subscriptions")
		target := mkTxn(t, db, uid, acct, merchant("Vault Ledger"), repeatDay(5, 2))
		sourceFor(t, db, target, "bank", repeatBank)
		later := repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-06-02", repeatBank, repeatReviewed(sub, "ai"))
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		if g := repeatGroup(t, p, "Vault Ledger"); !g.NoSuggestion || g.ChangesCategory {
			t.Fatalf("future reviewed row proved target: %+v", g)
		}
		// Same date at a higher id is also not prior evidence.
		if err := db.Model(later).Update("transaction_date", target.TransactionDate).Error; err != nil {
			t.Fatal(err)
		}
		p, err = svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		if g := repeatGroup(t, p, "Vault Ledger"); !g.NoSuggestion || g.ChangesCategory {
			t.Fatalf("same-day later id proved target: %+v", g)
		}
		// Once the same reviewed row is earlier, it becomes evidence.
		if err := db.Model(later).Update("transaction_date", target.TransactionDate.AddDate(0, 0, -1)).Error; err != nil {
			t.Fatal(err)
		}
		p, err = svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		if g := repeatGroup(t, p, "Vault Ledger"); g.NoSuggestion || g.To != "Subscriptions" || !strings.Contains(g.Reason, "1 earlier reviewed purchase") {
			t.Fatalf("earlier reviewed row did not prove target: %+v", g)
		}
	})

	t.Run("dismissed record preserved", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub := categorySlugID(t, db, "subscriptions")
		repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-01", repeatBank, repeatReviewed(sub, "ai"))
		target := mkTxn(t, db, uid, acct, merchant("Vault Ledger"), repeatDay(5, 2))
		sourceFor(t, db, target, "bank", repeatBank)
		if err := svc.DismissAllForTest(ctx, uid); err != nil {
			t.Fatal(err)
		}
		before := repeatCacheRows(t, db, uid)
		if len(before) == 0 {
			t.Fatal("fixture dismissal missing")
		}
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := repeatGroup(t, p, "Vault Ledger")
		if !g.Review || g.NoSuggestion || g.To != "Subscriptions" || !strings.Contains(g.Reason, "earlier reviewed") {
			t.Fatalf("dismissed group lost history suggestion state: %+v", g)
		}
		after := repeatCacheRows(t, db, uid)
		for key, row := range before {
			if _, ok := after[key]; !ok || after[key].Pattern == nil || row.Pattern == nil || *after[key].Pattern != *row.Pattern {
				t.Fatalf("preview removed or changed dismissal %s", key)
			}
		}
		// Applying without selecting never writes a dismissed history suggestion.
		res, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{}})
		if err != nil || res.Updated != 0 {
			t.Fatalf("dismissed group written without selection: %+v %v", res, err)
		}
		if got := repeatReload(t, db, uid, target.ID); got.CategoryID != nil || got.ReviewedAt != nil {
			t.Fatalf("dismissed target changed: %+v", got)
		}
	})

	t.Run("review state changes", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub := categorySlugID(t, db, "subscriptions")
		prior := repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-01", repeatBank, func(r *model.Transaction) {
			r.ReviewedAt = nil
		})
		target := mkTxn(t, db, uid, acct, merchant("Vault Ledger"), repeatDay(5, 2))
		sourceFor(t, db, target, "bank", repeatBank)
		preview := func() service.PatternGroup {
			t.Helper()
			p, err := svc.Preview(ctx, uid, "organize")
			if err != nil {
				t.Fatal(err)
			}
			return repeatGroup(t, p, "Vault Ledger")
		}
		if g := preview(); !g.NoSuggestion || g.ChangesCategory {
			t.Fatalf("unreviewed prior row taught history: %+v", g)
		}
		if err := db.Model(prior).Update("reviewed_at", time.Now().UTC()).Error; err != nil {
			t.Fatal(err)
		}
		if g := preview(); g.NoSuggestion || g.To != "Subscriptions" || !strings.Contains(g.Reason, "1 earlier reviewed purchase") {
			t.Fatalf("reviewing prior row did not enable history: %+v", g)
		}
		if err := db.Model(prior).Update("reviewed_at", nil).Error; err != nil {
			t.Fatal(err)
		}
		if g := preview(); !g.NoSuggestion || g.ChangesCategory {
			t.Fatalf("unreviewing prior row kept history: %+v", g)
		}
		// With reviewed history present, a reviewed uncategorized target still
		// stays out of the organizer and keeps its old state.
		if err := db.Model(prior).Update("reviewed_at", time.Now().UTC()).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&model.Transaction{}).Where("user_id=? AND id=?", uid, target.ID).Update("reviewed_at", time.Now().UTC()).Error; err != nil {
			t.Fatal(err)
		}
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range p.Groups {
			if strings.EqualFold(g.Merchant, "Vault Ledger") && strings.HasPrefix(g.Sample, "2026-05-02") {
				t.Fatalf("reviewed target still offered: %+v", g)
			}
		}
		if got := repeatReload(t, db, uid, target.ID); got.CategoryID != nil || got.ReviewedAt == nil {
			t.Fatalf("reviewed target changed: %+v", got)
		}
	})

	t.Run("reopen and stale preview", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub, shop, groceries := categorySlugID(t, db, "subscriptions"), categorySlugID(t, db, "shopping"), categorySlugID(t, db, "groceries")
		old := repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-01", repeatBank, repeatReviewed(sub, "ai"))
		target := mkTxn(t, db, uid, acct, merchant("Vault Ledger"), repeatDay(5, 2))
		sourceFor(t, db, target, "bank", repeatBank)
		first, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g1 := repeatGroup(t, first, "Vault Ledger")
		if g1.To != "Subscriptions" || !strings.Contains(g1.Reason, "1 earlier reviewed purchase") {
			t.Fatalf("first suggestion: %+v", g1)
		}
		// The prior classification changes before the owner applies the old selection.
		if err := db.Model(old).Update("category_id", shop).Error; err != nil {
			t.Fatal(err)
		}
		second, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g2 := repeatGroup(t, second, "Vault Ledger")
		if g2.To != "Shopping" || g2.Key == g1.Key {
			t.Fatalf("reopen did not recalculate: %+v vs %+v", g1, g2)
		}
		if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{g1.Key}, Choices: map[string]int64{g1.Key: sub}}); !errors.Is(err, service.ErrPatternChanged) {
			t.Fatalf("stale suggestion applied: %v", err)
		}
		if got := repeatReload(t, db, uid, target.ID); got.CategoryID != nil || got.ReviewedAt != nil {
			t.Fatalf("stale suggestion wrote target: %+v", got)
		}
		// Adding agreeing evidence changes the key and the source count.
		repeatRow(t, db, uid, acct, shop, "Vault Ledger", "2026-04-03", repeatBank, repeatReviewed(shop, "ai"))
		third, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g3 := repeatGroup(t, third, "Vault Ledger")
		if g3.To != "Shopping" || !strings.Contains(g3.Reason, "2 earlier reviewed purchases") || g3.Key == g2.Key {
			t.Fatalf("new agreeing evidence not in key/reason: %+v", g3)
		}
		if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{g2.Key}, Choices: map[string]int64{g2.Key: shop}}); !errors.Is(err, service.ErrPatternChanged) {
			t.Fatalf("preview without the new evidence applied: %v", err)
		}
		// A new conflict invalidates the old suggestion and never guesses.
		repeatRow(t, db, uid, acct, groceries, "Vault Ledger", "2026-04-04", repeatBank, repeatReviewed(groceries, "ai"))
		fourth, err := svc.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g4 := repeatGroup(t, fourth, "Vault Ledger")
		if !g4.NoSuggestion || g4.ChangesCategory || !strings.Contains(g4.Reason, "different categories") {
			t.Fatalf("conflict after reopen: %+v", g4)
		}
		if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{g3.Key}, Choices: map[string]int64{g3.Key: shop}}); !errors.Is(err, service.ErrPatternChanged) {
			t.Fatalf("stale selection applied after conflict: %v", err)
		}
		// Reviewed history rows stayed as they were.
		if got := repeatReload(t, db, uid, old.ID); *got.CategoryID != shop || *got.CategorizationMethod != "ai" || got.ReviewedAt == nil {
			t.Fatalf("reviewed prior record changed: %+v", got)
		}
		if got := repeatReload(t, db, uid, target.ID); got.CategoryID != nil || got.ReviewedAt != nil {
			t.Fatalf("target changed by rejected previews: %+v", got)
		}
	})

	t.Run("daily and import unaffected", func(t *testing.T) {
		_, uid, acct, _, db := newRuleApplySvc(t)
		fake := &fakeCategorizer{}
		var svc *service.CategorizationRuleService
		svc, _ = patternsForTest(t, db, uid, fake)
		sub := categorySlugID(t, db, "subscriptions")
		repeatRow(t, db, uid, acct, sub, "Vault Ledger", "2026-04-01", repeatBank, repeatReviewed(sub, "ai"))
		target := mkTxn(t, db, uid, acct, merchant("Vault Ledger"), repeatDay(5, 2))
		sourceFor(t, db, target, "bank", repeatBank)
		daily, err := svc.Daily(ctx, uid, new(0))
		if err != nil || daily.Updated != 0 || fake.calls != 0 {
			t.Fatalf("daily used history or made calls: %+v %v calls=%d", daily, err, fake.calls)
		}
		if got := repeatReload(t, db, uid, target.ID); got.CategoryID != nil || got.ReviewedAt != nil {
			t.Fatalf("daily applied history: %+v", got)
		}
		row := model.Transaction{AccountID: acct, AssetID: target.AssetID, MerchantName: new("Vault Ledger"),
			Amount: decimal.NewFromInt(-17), Source: "plaid", TransactionDate: target.TransactionDate}
		o := service.ImportOrganizer(ctx, db, uid)
		o.FinishBankImport(&row, "GENERAL_SERVICES", "GENERAL_SERVICES_OTHER_GENERAL_SERVICES", "LOW")
		if row.CategoryID != nil || row.ReviewedAt != nil || row.CategorizationMethod != nil {
			t.Fatalf("import inherited AI-reviewed history: %+v", row)
		}
		repeatRow(t, db, uid, acct, sub, "Manual Ledger", "2026-04-01", repeatBank, repeatManual(sub))
		manualRow := model.Transaction{AccountID: acct, AssetID: target.AssetID, MerchantName: new("Manual Ledger"),
			Amount: decimal.NewFromInt(-17), Source: "plaid", TransactionDate: target.TransactionDate}
		service.ImportOrganizer(ctx, db, uid).FinishBankImport(&manualRow, "GENERAL_SERVICES", "GENERAL_SERVICES_OTHER_GENERAL_SERVICES", "LOW")
		if manualRow.CategoryID == nil || *manualRow.CategoryID != sub {
			t.Fatalf("manual choice import regressed: %+v", manualRow)
		}
	})
}

func repeatVerdicts(in []categorization.Candidate, slug string, confidence float64) []categorization.Verdict {
	out := make([]categorization.Verdict, 0, len(in))
	for _, c := range in {
		out = append(out, categorization.Verdict{Ref: c.Ref, CategorySlug: slug, Confidence: confidence, Reason: "fixture"})
	}
	return out
}

func repeatAssertRequests(t *testing.T, f *fakeCategorizer, wantCalls, wantPatterns int) {
	t.Helper()
	if f.calls != wantCalls || len(f.candidates) != wantCalls {
		t.Fatalf("model calls = %d, want %d", f.calls, wantCalls)
	}
	if wantCalls == 0 {
		return
	}
	for call, candidates := range f.candidates {
		if len(candidates) != wantPatterns {
			t.Fatalf("call %d sent %d patterns, want %d", call, len(candidates), wantPatterns)
		}
		// History is local only: the request carries the same merchant
		// projection and nothing about earlier categories or rows.
		raw, err := json.Marshal(candidates)
		if err != nil {
			t.Fatal(err)
		}
		body := strings.ToLower(string(raw))
		for _, needle := range []string{"subscriptions", "shopping", "earlier", "history", "reviewed"} {
			if strings.Contains(body, needle) {
				t.Fatalf("call %d request contains %q: %s", call, needle, raw)
			}
		}
		merchants := map[string]bool{}
		for i, c := range candidates {
			if c.Ref != i || c.Count != 1 || c.AmountSign != categorization.AmountSignDebit || c.Current != "" || c.Bank != "" || c.MerchantName == nil {
				t.Fatalf("call %d candidate %d changed: %+v", call, i, c)
			}
			merchants[*c.MerchantName] = true
		}
		if !merchants["Vault Ledger"] || !merchants["Doubt Ledger"] {
			t.Fatalf("call %d candidates: %+v", call, candidates)
		}
	}
}
