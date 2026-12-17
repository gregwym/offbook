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
			sameSplits := func(want, got *model.Transaction) {
				t.Helper()
				if len(got.Splits) != len(want.Splits) {
					t.Fatalf("row %d splits changed: want %+v got %+v", want.ID, want.Splits, got.Splits)
				}
				for i := range want.Splits {
					if got.Splits[i].ID != want.Splits[i].ID || valueInt64(got.Splits[i].CategoryID) != valueInt64(want.Splits[i].CategoryID) ||
						!got.Splits[i].Amount.Equal(want.Splits[i].Amount) {
						t.Fatalf("row %d split %d changed: want %+v got %+v", want.ID, i, want.Splits, got.Splits)
					}
				}
			}
			needsReview := func() int64 {
				t.Helper()
				_, total, err := txs.List(ctx, uid, repository.TransactionFilter{Reviewed: new(false), Limit: 100})
				if err != nil {
					t.Fatalf("list Needs review: %v", err)
				}
				return total
			}
			groupFor := func(res service.ApplyResult, name string) service.PatternGroup {
				t.Helper()
				for _, g := range res.Groups {
					if strings.EqualFold(g.Merchant, strings.ToUpper(name)) {
						return g
					}
				}
				t.Fatalf("group %q missing from %+v", name, res.Groups)
				return service.PatternGroup{}
			}

			if before := needsReview(); before != 3 {
				t.Fatalf("Needs review before preview = %d, want 3", before)
			}
			pendingBefore, postedBefore, splitBefore := load(pending.ID), load(posted.ID), load(split.ID)
			p, err := svc.Preview(ctx, uid, "organize")
			if err != nil {
				t.Fatalf("preview: %v", err)
			}
			if after := needsReview(); after != 3 {
				t.Fatalf("Needs review after preview = %d, want 3", after)
			}
			if p.Inbox == nil || p.Inbox.Total != 3 || len(p.Groups) != 3 {
				t.Fatalf("want full inbox coverage of 3 rows, got inbox=%+v groups=%+v", p.Inbox, p.Groups)
			}
			if fake.calls != 0 {
				t.Fatalf("preview called the model %d times, want 0", fake.calls)
			}
			// Preview never writes any of the three rows.
			if got := load(pending.ID); !got.UpdatedAt.Equal(pendingBefore.UpdatedAt) || got.ReviewedAt != nil || got.CategoryID != nil || !got.Pending {
				t.Fatalf("preview changed pending row: before=%+v after=%+v", pendingBefore, got)
			}
			if got := load(posted.ID); !got.UpdatedAt.Equal(postedBefore.UpdatedAt) || got.ReviewedAt != nil || got.CategoryID != nil || got.Pending {
				t.Fatalf("preview changed posted row: before=%+v after=%+v", postedBefore, got)
			}
			if got := load(split.ID); !got.UpdatedAt.Equal(splitBefore.UpdatedAt) || got.ReviewedAt != nil || valueInt64(got.CategoryID) != groceries || len(got.Splits) != 2 {
				t.Fatalf("preview changed split row: before=%+v after=%+v", splitBefore, got)
			}
			sameSplits(splitBefore, load(split.ID))

			pendingGroup := groupFor(p, sample)
			if !pendingGroup.Review || !pendingGroup.ReviewOnly || pendingGroup.Status != "Pending" || pendingGroup.FromID != 0 ||
				pendingGroup.From != "Uncategorized" || pendingGroup.To != "Uncategorized" || pendingGroup.Count != 1 || pendingGroup.Unreviewed != 1 ||
				!pendingGroup.MarksReviewed || pendingGroup.ChangesCategory || pendingGroup.ChangesTags || pendingGroup.Create {
				t.Fatalf("pending uncategorized group = %+v, want an explicit review-only Pending row", pendingGroup)
			}
			splitGroup := groupFor(p, sample+" Split")
			if !splitGroup.Review || !splitGroup.ReviewOnly || splitGroup.Status != "Split" || splitGroup.FromID != groceries || splitGroup.Unreviewed != 1 {
				t.Fatalf("split group = %+v", splitGroup)
			}
			postedGroup := groupFor(p, sample+" Posted")
			if !postedGroup.Review || postedGroup.ReviewOnly || postedGroup.FromID != 0 || postedGroup.Unreviewed != 1 {
				t.Fatalf("posted uncategorized group = %+v, want a normal decision", postedGroup)
			}
			// Defaults never preselect a review group, so leaving the pending
			// row unchecked needs zero ticks and writes nothing.
			for _, g := range p.Groups {
				if !g.Review {
					t.Fatalf("review group preselected by default: %+v", g)
				}
			}
			if res, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{}}); err != nil || res.Updated != 0 || res.MarkedReviewed != 0 || res.RunID != nil {
				t.Fatalf("empty selection wrote rows: %+v %v", res, err)
			}
			if got := load(pending.ID); got.ReviewedAt != nil || got.CategoryID != nil || !got.Pending || !got.UpdatedAt.Equal(pendingBefore.UpdatedAt) {
				t.Fatalf("empty selection changed pending row: %+v", got)
			}

			// Other rows can be handled without ticking the pending row.
			resPosted, err := svc.Organize(ctx, uid, false, service.PatternRequest{
				Selected: []string{postedGroup.Key}, Choices: map[string]int64{postedGroup.Key: shopping},
			})
			if err != nil || resPosted.Updated != 1 || resPosted.Recategorized != 1 || resPosted.MarkedReviewed != 1 {
				t.Fatalf("categorize posted row: %+v %v", resPosted, err)
			}
			if got := load(pending.ID); got.ReviewedAt != nil || got.CategoryID != nil || !got.Pending || !got.UpdatedAt.Equal(pendingBefore.UpdatedAt) {
				t.Fatalf("handling another group changed pending row: %+v", got)
			}
			if fake.calls != 0 {
				t.Fatalf("manual choice called the model %d times, want 0", fake.calls)
			}

			// Explicit review-only acknowledgement stays reviewed and uncategorized.
			resPending, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{pendingGroup.Key}})
			if err != nil || resPending.MarkedReviewed != 1 || resPending.Recategorized != 0 || resPending.Tagged != 0 || resPending.RunID == nil {
				t.Fatalf("review-only pending apply: %+v %v", resPending, err)
			}
			ack := load(pending.ID)
			if ack.ReviewedAt == nil || ack.CategoryID != nil || ack.CategorizationMethod != nil || !ack.Pending {
				t.Fatalf("review-only pending apply changed more than review: %+v", ack)
			}
			// A reused old preview key is refused and leaves the row untouched.
			ackSnapshot := load(pending.ID)
			if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{pendingGroup.Key}}); !errors.Is(err, service.ErrPatternChanged) {
				t.Fatalf("reused pending key: want ErrPatternChanged, got %v", err)
			}
			if got := load(pending.ID); !got.UpdatedAt.Equal(ackSnapshot.UpdatedAt) || got.ReviewedAt == nil || got.CategoryID != nil {
				t.Fatalf("reused key changed pending row: %+v", got)
			}

			// Bank posting clears pending without clearing the earlier review
			// acknowledgement. The organizer offers a category again without a
			// model request.
			if err := db.Model(&model.Transaction{}).Where("id = ?", pending.ID).Updates(map[string]any{
				"pending": false, "amount": decimal.NewFromInt(-24), "transaction_date": day(4),
			}).Error; err != nil {
				t.Fatalf("simulate posting: %v", err)
			}
			postedAgain := load(pending.ID)
			if postedAgain.Pending || postedAgain.ReviewedAt == nil || postedAgain.CategoryID != nil {
				t.Fatalf("posted acknowledgement state: %+v", postedAgain)
			}
			p2, err := svc.Preview(ctx, uid, "organize")
			if err != nil || p2.Inbox == nil || p2.PendingPatterns != 0 || fake.calls != 0 {
				t.Fatalf("preview after posting: %+v err=%v calls=%d", p2, err, fake.calls)
			}
			if len(p2.Groups) != 2 {
				t.Fatalf("want split and posted-acknowledgement groups, got %+v", p2.Groups)
			}
			reopened := groupFor(p2, sample)
			if reopened.Key == pendingGroup.Key || !reopened.Review || reopened.ReviewOnly || reopened.FromID != 0 || reopened.To != "Uncategorized" ||
				reopened.Count != 1 || reopened.Unreviewed != 0 || !reopened.NoSuggestion || reopened.Create || reopened.ChangesCategory {
				t.Fatalf("posted acknowledged row must return as a category decision: %+v", reopened)
			}
			if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{pendingGroup.Key}}); !errors.Is(err, service.ErrPatternChanged) {
				t.Fatalf("stale pending key after posting: want ErrPatternChanged, got %v", err)
			}
			if got := load(pending.ID); got.CategoryID != nil || got.ReviewedAt == nil || got.Pending {
				t.Fatalf("stale key after posting changed row: %+v", got)
			}
			resReopened, err := svc.Organize(ctx, uid, false, service.PatternRequest{
				Selected: []string{reopened.Key}, Choices: map[string]int64{reopened.Key: groceries},
			})
			if err != nil || resReopened.Updated != 1 || resReopened.Recategorized != 1 || resReopened.MarkedReviewed != 0 {
				t.Fatalf("categorize posted acknowledged row: %+v %v", resReopened, err)
			}
			categorized := load(pending.ID)
			if valueInt64(categorized.CategoryID) != groceries || valueString(categorized.CategorizationMethod) != "manual" ||
				categorized.ReviewedAt == nil || categorized.Pending || !categorized.Amount.Equal(decimal.NewFromInt(-24)) {
				t.Fatalf("posted acknowledged row after explicit choice: %+v", categorized)
			}
			if fake.calls != 0 {
				t.Fatalf("posts, previews and explicit choices called the model %d times, want 0", fake.calls)
			}

			// Split protection: review-only apply keeps category, tags and split lines.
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
		})
	}
}

func TestOrganizePendingCategorySeparateReviews(t *testing.T) {
	for _, first := range []string{"pending", "already posted"} {
		t.Run(first+" first", func(t *testing.T) {
			_, uid, account, _, db := newRuleApplySvc(t)
			ctx := t.Context()
			fake := &fakeCategorizer{}
			svc, _ := patternsForTest(t, db, uid, fake)
			// Same merchant and bank evidence, but only the pending row
			// is acknowledged through Organize. Exercise both scan orders.
			purchase := func(pending bool) *model.Transaction {
				row := mkTxn(t, db, uid, account, merchant("Harbor Books"), func(r *model.Transaction) {
					r.Source, r.Pending = "plaid", pending
					if !pending {
						r.ReviewedAt = new(time.Now().UTC())
					}
				})
				sourceFor(t, db, row, "bank", repeatBank)
				return row
			}
			pending, other := purchase(first == "pending"), purchase(first != "pending")
			if !pending.Pending {
				pending, other = other, pending
			}
			before, err := svc.Preview(ctx, uid, "organize")
			if err != nil || len(before.Groups) != 1 || !before.Groups[0].ReviewOnly {
				t.Fatalf("expected just the pending review: %+v %v", before.Groups, err)
			}
			if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{before.Groups[0].Key}}); err != nil {
				t.Fatal(err)
			}
			if err := db.Model(pending).Update("pending", false).Error; err != nil {
				t.Fatal(err)
			}
			after, err := svc.Preview(ctx, uid, "organize")
			if err != nil || len(after.Groups) != 1 || after.Groups[0].Count != 1 || after.Groups[0].ReviewOnly {
				t.Fatalf("expected a category decision for the newly posted row alone: %+v %v", after.Groups, err)
			}
			if _, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: after.AnalysisKey}); err != nil {
				t.Fatal(err)
			}
			if len(fake.candidates) != 1 || len(fake.candidates[0]) != 1 || fake.candidates[0][0].Count != 1 {
				t.Fatalf("only the independently reviewed purchase belongs in analysis: %+v", fake.candidates)
			}
			key := after.Groups[0].Key
			category := categorySlugID(t, db, "shopping")
			res, err := svc.Organize(ctx, uid, false, service.PatternRequest{
				Selected: []string{key}, Choices: map[string]int64{key: category},
			})
			if err != nil || res.Updated != 1 || res.Recategorized != 1 {
				t.Fatalf("apply category: %+v %v", res, err)
			}
			txs := repository.NewTransactionRepository(db)
			for id, want := range map[int64]int64{pending.ID: category, other.ID: 0} {
				row, err := txs.GetByID(ctx, uid, id)
				if err != nil || row.ReviewedAt == nil || valueInt64(row.CategoryID) != want {
					t.Fatalf("row %d: want reviewed with category %d, got %+v %v", id, want, row, err)
				}
			}
		})
	}
}
