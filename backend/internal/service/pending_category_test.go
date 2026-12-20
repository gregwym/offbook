package service_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// #977: an uncategorized pending purchase is waiting for the bank, not for a
// category decision or a model run. Leaving it unchecked must not write it or
// block other rows; once the bank posts it, a row that was only marked
// reviewed returns to the organizer for a category without another AI request.
func TestOrganizePendingCategory(t *testing.T) {
	for _, sample := range []string{"Alder Ferry", "Cinder Books"} {
		t.Run(sample, func(t *testing.T) {
			_, uid, account, _, db := newRuleApplySvc(t)
			ctx := t.Context()
			txs := repository.NewTransactionRepository(db)
			groceries := categorySlugID(t, db, "groceries")
			shopping := categorySlugID(t, db, "shopping")
			fake := &fakeCategorizer{}
			svc, _ := patternsForTest(t, db, uid, fake)
			day := func(d int) time.Time { return time.Date(2026, 5, d, 0, 0, 0, 0, time.UTC) }
			pending := mkTxn(t, db, uid, account, merchant(sample), func(r *model.Transaction) {
				r.Source, r.Amount, r.Pending, r.TransactionDate = "plaid", decimal.NewFromInt(-23), true, day(1)
			})
			sourceFor(t, db, pending, "bank", repeatBank)
			posted := mkTxn(t, db, uid, account, merchant(sample+" Posted"), func(r *model.Transaction) {
				r.Source, r.Amount, r.TransactionDate = "plaid", decimal.NewFromInt(-17), day(2)
			})
			sourceFor(t, db, posted, "bank", repeatBank)
			split := mkTxn(t, db, uid, account, merchant(sample+" Split"), withPlaidDefaultCategory(groceries), func(r *model.Transaction) {
				r.Source, r.Amount, r.TransactionDate = "plaid", decimal.NewFromInt(-10), day(3)
				r.Tags = model.Tags{"trip"}
			})
			sourceFor(t, db, split, "bank", repeatBank)
			if err := txs.ReplaceSplits(ctx, uid, split.ID, []model.TransactionSplit{
				{CategoryID: &groceries, Amount: decimal.NewFromInt(-4)},
				{Amount: decimal.NewFromInt(-6)},
			}); err != nil {
				t.Fatalf("seed split row: %v", err)
			}
			load := func(id int64) *model.Transaction {
				t.Helper()
				row, err := txs.GetByID(ctx, uid, id)
				if err != nil {
					t.Fatalf("load row %d: %v", id, err)
				}
				return row
			}
			groupFor := func(res service.ApplyResult, name string) service.PatternGroup {
				t.Helper()
				var fallback service.PatternGroup
				found := false
				for _, g := range res.Groups {
					if strings.EqualFold(g.Merchant, name) {
						fallback = g
						found = true
						if !g.ReviewOnly {
							return g
						}
					}
				}
				if !found {
					t.Fatalf("group %q missing from %+v", name, res.Groups)
				}
				return fallback
			}
			p, err := svc.Preview(ctx, uid, "organize")
			if err != nil || p.Inbox == nil || p.Inbox.Total != 3 || len(p.Groups) != 3 || fake.calls != 0 {
				t.Fatalf("preview inbox=%+v groups=%+v calls=%d err=%v", p.Inbox, p.Groups, fake.calls, err)
			}
			pendingBefore, postedBefore, splitBefore := load(pending.ID), load(posted.ID), load(split.ID)
			pendingGroup := groupFor(p, sample)
			if !pendingGroup.Review || pendingGroup.ReviewOnly || !pendingGroup.Pending || pendingGroup.FromID != 0 ||
				pendingGroup.From != "Uncategorized" || pendingGroup.Unreviewed != 1 || pendingGroup.ChangesCategory || pendingGroup.Create {
				t.Fatalf("pending uncategorized group should be an analyzable pending decision: %+v", pendingGroup)
			}
			splitGroup := groupFor(p, sample+" Split")
			if !splitGroup.Review || !splitGroup.ReviewOnly || splitGroup.Status != "Split" || splitGroup.FromID != groceries {
				t.Fatalf("split group = %+v", splitGroup)
			}
			postedGroup := groupFor(p, sample+" Posted")
			if !postedGroup.Review || postedGroup.ReviewOnly || postedGroup.FromID != 0 || postedGroup.Unreviewed != 1 {
				t.Fatalf("posted uncategorized group = %+v", postedGroup)
			}
			if res, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{}}); err != nil || res.Updated != 0 || res.RunID != nil {
				t.Fatalf("empty selection wrote rows: %+v %v", res, err)
			}
			if got := load(pending.ID); got.ReviewedAt != nil || got.CategoryID != nil || !got.UpdatedAt.Equal(pendingBefore.UpdatedAt) {
				t.Fatalf("empty selection changed pending row: %+v", got)
			}
			// Choosing a category for a pending purchase is explicit and survives posting.
			if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{
				Selected: []string{pendingGroup.Key}, Choices: map[string]int64{pendingGroup.Key: shopping},
			}); err != nil {
				t.Fatal(err)
			}
			categorized := load(pending.ID)
			if categorized.CategoryID == nil || *categorized.CategoryID != shopping || categorized.CategorizationMethod == nil ||
				*categorized.CategorizationMethod != "manual" || categorized.ReviewedAt == nil || !categorized.Pending {
				t.Fatalf("explicit pending choice not saved: %+v", categorized)
			}
			// Other groups remain independent.
			resPosted, err := svc.Organize(ctx, uid, false, service.PatternRequest{
				Selected: []string{postedGroup.Key}, Choices: map[string]int64{postedGroup.Key: shopping},
			})
			if err != nil || resPosted.Updated != 1 || resPosted.Recategorized != 1 {
				t.Fatalf("categorize posted row: %+v %v", resPosted, err)
			}
			// Split protection: review-only apply keeps category, tags and split lines.
			sameSplits := func(want, got *model.Transaction) {
				t.Helper()
				if len(got.Splits) != len(want.Splits) {
					t.Fatalf("splits changed: want %+v got %+v", want.Splits, got.Splits)
				}
				for i := range want.Splits {
					if got.Splits[i].ID != want.Splits[i].ID || !got.Splits[i].Amount.Equal(want.Splits[i].Amount) {
						t.Fatalf("split %d changed: want %+v got %+v", i, want.Splits[i], got.Splits[i])
					}
				}
			}
			sameSplits(splitBefore, load(split.ID))
			resSplit, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{splitGroup.Key}})
			if err != nil || resSplit.MarkedReviewed != 1 || resSplit.Recategorized != 0 || resSplit.Tagged != 0 {
				t.Fatalf("review-only split apply: %+v %v", resSplit, err)
			}
			afterSplit := load(split.ID)
			if afterSplit.ReviewedAt == nil || valueInt64(afterSplit.CategoryID) != groceries || valueString(afterSplit.CategorizationMethod) != "plaid_default" ||
				len(afterSplit.Tags) != 1 || afterSplit.Tags[0] != "trip" {
				t.Fatalf("review-only split apply changed split fields: %+v", afterSplit)
			}
			sameSplits(splitBefore, afterSplit)
			_ = postedBefore
			if fake.calls != 0 {
				t.Fatalf("manual and preview paths called model %d times", fake.calls)
			}

			// A pending purchase without a category suggestion is not silently
			// marked reviewed; it needs an explicit choice.
			_, uid2, account2, _, db2 := newRuleApplySvc(t)
			fake2 := &fakeCategorizer{}
			svc2, _ := patternsForTest(t, db2, uid2, fake2)
			pending2 := mkTxn(t, db2, uid2, account2, merchant("Silent Pending"), func(r *model.Transaction) {
				r.Source, r.Amount, r.Pending, r.TransactionDate = "plaid", decimal.NewFromInt(-18), true, day(1)
			})
			sourceFor(t, db2, pending2, "bank", repeatBank)
			p2, err := svc2.Preview(ctx, uid2, "organize")
			if err != nil || len(p2.Groups) != 1 {
				t.Fatal(p2, err)
			}
			var selection *service.OrganizeSelectionError
			if _, err := svc2.Organize(ctx, uid2, false, service.PatternRequest{Selected: []string{p2.Groups[0].Key}}); !errors.As(err, &selection) || !strings.Contains(selection.Error(), "SILENT PENDING") {
				t.Fatalf("no-suggestion pending selected without choice must be a selection error: %v", err)
			}
			got2 := repeatReload(t, db2, uid2, pending2.ID)
			if got2.ReviewedAt != nil || got2.CategoryID != nil || !got2.Pending {
				t.Fatalf("refused pending selection changed row: %+v", got2)
			}
			if err := db2.Exec("UPDATE transactions SET pending = false WHERE id = ?", pending2.ID).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := svc2.Organize(ctx, uid2, false, service.PatternRequest{Selected: []string{p2.Groups[0].Key}}); !errors.Is(err, service.ErrPatternChanged) {
				t.Fatalf("stale pending key after posting accepted: %v", err)
			}
			if fake2.calls != 0 {
				t.Fatalf("pending preview/manual paths called model %d times", fake2.calls)
			}
		})
	}
}

func TestOrganizePendingCategorySeparateReviews(t *testing.T) {
	for _, first := range []string{"pending", "already reviewed"} {
		t.Run(first+" first", func(t *testing.T) {
			_, uid, account, _, db := newRuleApplySvc(t)
			ctx := t.Context()
			fake := &fakeCategorizer{respond: groceryAnswer}
			svc, _ := patternsForTest(t, db, uid, fake)
			purchase := func(pending, reviewed bool) *model.Transaction {
				row := mkTxn(t, db, uid, account, merchant("Harbor Books"), func(r *model.Transaction) {
					r.Source, r.Pending = "plaid", pending
					if reviewed {
						r.ReviewedAt = new(time.Now().UTC())
					}
				})
				sourceFor(t, db, row, "bank", repeatBank)
				return row
			}
			var pending, other *model.Transaction
			if first == "pending" {
				pending = purchase(true, false)
				other = purchase(false, true)
			} else {
				other = purchase(false, true)
				pending = purchase(true, false)
			}
			otherBefore := repeatReload(t, db, uid, other.ID)
			p, err := svc.Preview(ctx, uid, "organize")
			if err != nil || len(p.Groups) != 1 || p.Groups[0].ReviewOnly || !p.Groups[0].Pending || p.PendingPatterns != 1 {
				t.Fatalf("expected only the pending analyzable purchase: %+v %v", p, err)
			}
			analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
			if err != nil {
				t.Fatal(err)
			}
			if len(fake.candidates) != 1 || len(fake.candidates[0]) != 1 || fake.candidates[0][0].Count != 1 {
				t.Fatalf("only the pending purchase belongs in active analysis: %+v", fake.candidates)
			}
			if len(analyzed.Groups) != 1 {
				t.Fatalf("analyzed groups: %+v", analyzed.Groups)
			}
			key := analyzed.Groups[0].Key
			category := categorySlugID(t, db, "groceries")
			res, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{key}})
			if err != nil || res.Updated != 1 || res.Recategorized != 1 {
				t.Fatalf("apply pending category: %+v %v", res, err)
			}
			txs := repository.NewTransactionRepository(db)
			got, err := txs.GetByID(ctx, uid, pending.ID)
			if err != nil || got.ReviewedAt == nil || valueInt64(got.CategoryID) != category {
				t.Fatalf("pending row: %+v %v", got, err)
			}
			otherAfter, err := txs.GetByID(ctx, uid, other.ID)
			if err != nil {
				t.Fatal(err)
			}
			mpCheckUnchanged(t, otherAfter, otherBefore, "independently reviewed purchase")
			if valueInt64(otherAfter.CategoryID) != valueInt64(otherBefore.CategoryID) || otherAfter.ReviewedAt == nil {
				t.Fatalf("independently reviewed row changed: %+v", otherAfter)
			}
		})
	}
}
