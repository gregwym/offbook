package service_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/service"
)

const (
	mpOnlineDetail = "GENERAL_MERCHANDISE_ONLINE_MARKETPLACES"
	mpDeptDetail   = "GENERAL_MERCHANDISE_DEPARTMENT_STORES"
)

func mpPurposeRaw(detail string) string {
	return fmt.Sprintf(`{"personal_finance_category":{"primary":"GENERAL_MERCHANDISE","detailed":%q,"confidence_level":"LOW"}}`, detail)
}

// bankSource stores one booked Plaid source revision linked to the ledger row.
// The payload carries the pending flag exactly like the provider response.
func (f *mpFixture) bankSource(t *testing.T, row *model.Transaction, detail, event, reason, outcome, providerID string, at time.Time, pending bool, account int64) plaidsource.Row {
	t.Helper()
	itemID := fmt.Sprintf("item-mp-src-%d-%s-%d", row.ID, providerID, at.UnixNano())
	item := model.PlaidItem{UserID: f.uid, PlaidItemID: itemID, AccessTokenEnc: []byte("fake"), Status: "active"}
	if err := f.db.Create(&item).Error; err != nil {
		t.Fatalf("seed plaid item: %v", err)
	}
	source := plaidsource.Row{
		UserID: f.uid, PlaidItemID: item.ID, TransactionID: &row.ID, Product: "bank",
		Event: event, Reason: reason, Outcome: outcome, ProviderID: providerID,
		AccountID: &account, FirstSeenAt: at, LastSeenAt: at,
	}
	raw := fmt.Sprintf(`{"transaction_id":%q,"pending":%t,"personal_finance_category":{"primary":"GENERAL_MERCHANDISE","detailed":%q,"confidence_level":"LOW"}}`, providerID, pending, detail)
	if err := plaidsource.New(f.db).Save(t.Context(), source, raw, ""); err != nil {
		t.Fatalf("save source row: %v", err)
	}
	var saved plaidsource.Row
	if err := f.db.Where("plaid_item_id = ? AND provider_id = ? AND event = ?", item.ID, providerID, event).Order("id DESC").First(&saved).Error; err != nil {
		t.Fatalf("reload source row: %v", err)
	}
	t.Cleanup(func() {
		_ = repository.NewPIIRepository(f.db).DeleteAll(context.Background(), "plaid_source_row", saved.ID)
		f.db.Exec("DELETE FROM plaid_source_rows WHERE plaid_item_id = ?", item.ID)
		f.db.Unscoped().Delete(&item)
	})
	return saved
}

func (f *mpFixture) reviewedRow(t *testing.T, name string, day int, amount int64, reviewedAt time.Time, opts ...func(*model.Transaction)) *model.Transaction {
	t.Helper()
	id := fmt.Sprintf("ptx-posted-%s-%d-%d", strings.ReplaceAll(name, " ", "-"), day, reviewedAt.UnixNano())
	base := []func(*model.Transaction){
		merchant(name), repeatDay(5, day), repeatAmount(amount),
		withPlaidDefaultCategory(f.shopping),
		func(r *model.Transaction) {
			r.Source = "plaid"
			r.PlaidTransactionID = &id
			reviewed := reviewedAt
			r.ReviewedAt = &reviewed
		},
	}
	return mkTxn(t, f.db, f.uid, f.acct, append(base, opts...)...)
}

// postedReviewedTarget reproduces the linked pending-to-posted path: the row
// was booked while pending, reviewed before the bank posted it, then adopted
// under the posted provider id while keeping the bank parent category.
func (f *mpFixture) postedReviewedTarget(t *testing.T, name string, day int, amount int64, detail string, reviewedAt, pendingAt, postedAt time.Time, opts ...func(*model.Transaction)) *model.Transaction {
	t.Helper()
	row := f.reviewedRow(t, name, day, amount, reviewedAt, opts...)
	pendingID := fmt.Sprintf("ptx-pending-%s-%d-%d", strings.ReplaceAll(name, " ", "-"), day, pendingAt.UnixNano())
	postedID := fmt.Sprintf("ptx-posted-%s-%d-%d", strings.ReplaceAll(name, " ", "-"), day, postedAt.UnixNano())
	f.bankSource(t, row, detail, "added", "", "booked", pendingID, pendingAt, true, row.AccountID)
	f.bankSource(t, row, detail, "added", "replaced_pending", "booked", postedID, postedAt, false, row.AccountID)
	// The bank's removal of the old pending hold is linked to the same ledger
	// row and must neither help nor break the posting evidence.
	f.bankSource(t, row, detail, "removed", "replaced_pending", "removed", pendingID, postedAt, true, row.AccountID)
	return row
}

func mpNeedsReviewCount(t *testing.T, f *mpFixture) int64 {
	t.Helper()
	_, total, err := repository.NewTransactionRepository(f.db).List(t.Context(), f.uid, repository.TransactionFilter{Reviewed: new(false), Limit: 100})
	if err != nil {
		t.Fatalf("list Needs review: %v", err)
	}
	return total
}

func mpMerchantGroups(t *testing.T, res service.ApplyResult, name string) []service.PatternGroup {
	t.Helper()
	var matches []service.PatternGroup
	for _, g := range res.Groups {
		if strings.EqualFold(g.Merchant, name) {
			matches = append(matches, g)
		}
	}
	return matches
}

func mpAddThreeUnreviewedNeedsReview(t *testing.T, f *mpFixture) []*model.Transaction {
	t.Helper()
	return []*model.Transaction{
		f.target(t, "Market One", 3, -21, repeatHighBank),
		f.target(t, "Market Two", 4, -22, repeatHighBank),
		f.target(t, "Market Three", 5, -23, repeatHighBank),
	}
}

// #976 supplement: a posted purchase that was reviewed while pending, still
// carries the bank parent default, and has one earlier manual choice for this
// exact purpose must start preselected in the explicit organizer without
// rewriting its review timestamp or adding a Needs review row.
func TestOrganizeMerchantPurposePendingReviewed(t *testing.T) {
	ctx := t.Context()
	f := newMPFixture(t)
	reviewedAt := time.Date(2026, time.May, 2, 9, 0, 0, 0, time.UTC)
	pendingAt := reviewedAt.Add(-2 * time.Hour)
	postedAt := reviewedAt.Add(18 * time.Hour)

	histOnline := f.manual(t, "Tessera Market", "2026-04-01", f.child, mpPurposeRaw(mpOnlineDetail))
	histDept := f.manual(t, "Tessera Market", "2026-04-02", f.groceries, mpPurposeRaw(mpDeptDetail))
	target := f.postedReviewedTarget(t, "Tessera Market", 2, -17, mpOnlineDetail, reviewedAt, pendingAt, postedAt)
	others := mpAddThreeUnreviewedNeedsReview(t, f)

	if got := mpNeedsReviewCount(t, f); got != 3 {
		t.Fatalf("Needs review before preview = %d, want 3", got)
	}
	originalTarget := repeatReload(t, f.db, f.uid, target.ID)
	originalHistOnline := repeatReload(t, f.db, f.uid, histOnline.ID)
	originalHistDept := repeatReload(t, f.db, f.uid, histDept.ID)
	originalOthers := make([]*model.Transaction, len(others))
	for i, row := range others {
		originalOthers[i] = repeatReload(t, f.db, f.uid, row.ID)
	}
	cacheBefore := repeatCacheRows(t, f.db, f.uid)
	reloadTarget := func() *model.Transaction { return repeatReload(t, f.db, f.uid, target.ID) }
	checkOthers := func(stage string) {
		t.Helper()
		for i, row := range originalOthers {
			mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, row.ID), row, stage+" other")
			_ = i
		}
	}
	checkHistories := func() {
		t.Helper()
		mpCheckHistories(t, f, originalHistOnline, originalHistDept)
	}

	p, err := f.svc.Preview(ctx, f.uid, "organize")
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if got := mpNeedsReviewCount(t, f); got != 3 {
		t.Fatalf("Needs review after preview = %d, want 3", got)
	}
	if p.Inbox == nil || p.Inbox.Total != 3 || len(p.Groups) != 4 {
		t.Fatalf("coverage changed: inbox=%+v groups=%+v", p.Inbox, p.Groups)
	}
	if got := mpNeedsTick(p.Groups); got != 0 {
		t.Fatalf("preview needs manual tick on %d groups, want 0: %+v", got, p.Groups)
	}
	g := mpGroup(t, p, "Tessera Market")
	if g.Review || g.NoSuggestion || g.ReviewOnly || !g.ChangesCategory || g.FromID != f.shopping || g.To != "Marketplace Finds" ||
		g.Count != 1 || g.Unreviewed != 0 || g.Reason != "Rules and previous choices" || g.MarksReviewed {
		t.Fatalf("reviewed-while-pending target must be preselected with the history reason: %+v", g)
	}
	if strings.Contains(strings.ToLower(g.Reason), "mixed") || strings.Contains(strings.ToLower(g.Reason), "no reliable") {
		t.Fatalf("history reason is not truthful: %q", g.Reason)
	}
	if p.RunID != nil || p.MarkedReviewed != 3 {
		t.Fatalf("preview must not write or mark the reviewed target: %+v", p)
	}
	mpCheckUnchanged(t, reloadTarget(), originalTarget, "preview")
	checkHistories()
	checkOthers("preview")
	mpCheckCache(t, f, cacheBefore, "preview")

	// Repeated preview recalculates the same preselection and writes nothing.
	repeated, err := f.svc.Preview(ctx, f.uid, "organize")
	if err != nil {
		t.Fatalf("repeated preview: %v", err)
	}
	again := mpGroup(t, repeated, "Tessera Market")
	if again.Review || again.NoSuggestion || !again.ChangesCategory || again.To != "Marketplace Finds" || again.Reason != "Rules and previous choices" || again.Key != g.Key {
		t.Fatalf("repeated preview changed preselection: %+v vs %+v", again, g)
	}
	if repeated.Inbox == nil || repeated.Inbox.Total != 3 || len(repeated.Groups) != 4 || mpNeedsTick(repeated.Groups) != 0 {
		t.Fatalf("repeated preview changed coverage: %+v", repeated)
	}
	mpCheckUnchanged(t, reloadTarget(), originalTarget, "repeated preview")
	checkHistories()
	checkOthers("repeated preview")
	mpCheckCache(t, f, cacheBefore, "repeated preview")

	// Unticking skips everything, including the reviewed target.
	skipped, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Selected: []string{}})
	if err != nil || skipped.Updated != 0 || skipped.RunID != nil {
		t.Fatalf("unticked apply wrote rows: %+v %v", skipped, err)
	}
	mpCheckUnchanged(t, reloadTarget(), originalTarget, "unticked apply")
	checkHistories()
	checkOthers("unticked apply")
	mpCheckCache(t, f, cacheBefore, "unticked apply")

	// Explicitly applying the preselected target changes only that row and
	// keeps its original review timestamp.
	applied, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Selected: []string{g.Key}})
	if err != nil || applied.Updated != 1 || applied.Recategorized != 1 || applied.MarkedReviewed != 0 || applied.Tagged != 0 || applied.RunID == nil {
		t.Fatalf("apply preselected reviewed target: %+v %v", applied, err)
	}
	got := reloadTarget()
	if got.CategoryID == nil || *got.CategoryID != f.child || got.CategorizationMethod == nil || *got.CategorizationMethod != "history" ||
		got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) || !got.Amount.Equal(originalTarget.Amount) {
		t.Fatalf("applied target: %+v", got)
	}
	checkHistories()
	checkOthers("apply")
	if got := mpNeedsReviewCount(t, f); got != 3 {
		t.Fatalf("Needs review after apply = %d, want 3", got)
	}
	mpCheckCache(t, f, cacheBefore, "apply")

	// Reopening after applying drops the settled target from the organizer.
	afterApply, err := f.svc.Preview(ctx, f.uid, "organize")
	if err != nil || afterApply.Inbox == nil || afterApply.Inbox.Total != 3 || mpNeedsTick(afterApply.Groups) != 0 {
		t.Fatalf("reopen after apply: %+v %v", afterApply, err)
	}
	for _, gr := range afterApply.Groups {
		if strings.EqualFold(gr.Merchant, "Tessera Market") {
			t.Fatalf("settled target still offered: %+v", gr)
		}
	}

	// Undo restores the exact reviewed bank-default row.
	undo, err := f.svc.UndoApply(ctx, f.uid, *applied.RunID)
	if err != nil || undo.RowsRestored == nil || *undo.RowsRestored != 1 {
		t.Fatalf("undo: %+v %v", undo, err)
	}
	restored := reloadTarget()
	if restored.CategoryID == nil || *restored.CategoryID != f.shopping ||
		restored.CategorizationMethod == nil || *restored.CategorizationMethod != "plaid_default" ||
		restored.ReviewedAt == nil || !restored.ReviewedAt.Equal(reviewedAt) || !restored.Amount.Equal(originalTarget.Amount) {
		t.Fatalf("undo did not restore target: got=%+v want=%+v", restored, originalTarget)
	}
	checkHistories()
	checkOthers("undo")

	// Reopening after undo recalculates the same preselectable suggestion.
	reopened, err := f.svc.Preview(ctx, f.uid, "organize")
	if err != nil {
		t.Fatalf("reopen after undo: %v", err)
	}
	if reopened.Inbox == nil || reopened.Inbox.Total != 3 || len(reopened.Groups) != 4 || mpNeedsTick(reopened.Groups) != 0 {
		t.Fatalf("reopen after undo coverage: %+v", reopened)
	}
	next := mpGroup(t, reopened, "Tessera Market")
	if next.Review || next.NoSuggestion || !next.ChangesCategory || next.FromID != f.shopping || next.To != "Marketplace Finds" || next.Reason != "Rules and previous choices" {
		t.Fatalf("reopened preselection changed: %+v", next)
	}
	mpCheckUnchanged(t, reloadTarget(), restored, "reopen after undo")
	checkHistories()
	checkOthers("reopen after undo")
	mpCheckCache(t, f, cacheBefore, "reopen after undo")
}

func TestOrganizeMerchantPurposePendingReviewedBoundaries(t *testing.T) {
	ctx := t.Context()
	reviewedAt := time.Date(2026, time.May, 2, 9, 0, 0, 0, time.UTC)
	pendingAt := reviewedAt.Add(-2 * time.Hour)
	postedAt := reviewedAt.Add(18 * time.Hour)

	t.Run("review after posting is not proof", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "Late Review Market", "2026-04-01", f.child, mpPurposeRaw(mpOnlineDetail))
		f.manual(t, "Late Review Market", "2026-04-02", f.groceries, mpPurposeRaw(mpDeptDetail))
		lateReviewed := postedAt.Add(time.Hour)
		target := f.postedReviewedTarget(t, "Late Review Market", 2, -17, mpOnlineDetail, lateReviewed, pendingAt, postedAt)
		before := repeatReload(t, f.db, f.uid, target.ID)
		cacheBefore := repeatCacheRows(t, f.db, f.uid)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := mpGroup(t, p, "Late Review Market")
		if !g.Review || g.FromID != f.shopping || !strings.Contains(strings.ToLower(g.Reason), "mixed uses") {
			t.Fatalf("review after posting must keep the explicit choice: %+v", g)
		}
		if mpNeedsTick(p.Groups) != 1 {
			t.Fatalf("review after posting should leave one manual tick: %+v", p.Groups)
		}
		if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
			t.Fatalf("default apply used a post-posting review: %+v %v", res, err)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "late review target")
		mpCheckCache(t, f, cacheBefore, "late review")
	})

	t.Run("review before pending was observed is not proof", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "Early Review Market", "2026-04-01", f.child, mpPurposeRaw(mpOnlineDetail))
		f.manual(t, "Early Review Market", "2026-04-02", f.groceries, mpPurposeRaw(mpDeptDetail))
		target := f.postedReviewedTarget(t, "Early Review Market", 2, -17, mpOnlineDetail, pendingAt.Add(-time.Minute), pendingAt, postedAt)
		before := repeatReload(t, f.db, f.uid, target.ID)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := mpGroup(t, p, "Early Review Market")
		if !g.Review || g.FromID != f.shopping {
			t.Fatalf("review before pending observation must stay a choice: %+v", g)
		}
		if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 {
			t.Fatalf("default apply used early review: %+v %v", res, err)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "early review target")
	})

	t.Run("insufficient source evidence stays protected", func(t *testing.T) {
		cases := []struct {
			name  string
			build func(t *testing.T, f *mpFixture) *model.Transaction
		}{
			{
				name: "only posted source",
				build: func(t *testing.T, f *mpFixture) *model.Transaction {
					row := f.reviewedRow(t, "Only Posted Market", 2, -17, reviewedAt)
					f.bankSource(t, row, mpOnlineDetail, "added", "replaced_pending", "booked", "ptx-only-posted", postedAt, false, row.AccountID)
					return row
				},
			},
			{
				name: "only pending source",
				build: func(t *testing.T, f *mpFixture) *model.Transaction {
					row := f.reviewedRow(t, "Only Pending Market", 2, -17, reviewedAt)
					f.bankSource(t, row, mpOnlineDetail, "added", "", "booked", "ptx-only-pending", pendingAt, true, row.AccountID)
					return row
				},
			},
			{
				name: "payload omits pending flag",
				build: func(t *testing.T, f *mpFixture) *model.Transaction {
					row := f.reviewedRow(t, "Missing Flag Market", 2, -17, reviewedAt)
					item := model.PlaidItem{UserID: f.uid, PlaidItemID: fmt.Sprintf("item-mp-noflag-%d", time.Now().UnixNano()), AccessTokenEnc: []byte("fake"), Status: "active"}
					if err := f.db.Create(&item).Error; err != nil {
						t.Fatal(err)
					}
					for _, pendingAtLocal := range []time.Time{pendingAt, postedAt} {
						src := plaidsource.Row{UserID: f.uid, PlaidItemID: item.ID, TransactionID: &row.ID, Product: "bank", Event: "added",
							ProviderID: fmt.Sprintf("ptx-noflag-%d", pendingAtLocal.Unix()), Outcome: "booked", AccountID: &row.AccountID,
							FirstSeenAt: pendingAtLocal, LastSeenAt: pendingAtLocal}
						if pendingAtLocal.Equal(postedAt) {
							src.Reason = "replaced_pending"
						}
						if err := plaidsource.New(f.db).Save(t.Context(), src, mpPurposeRaw(mpOnlineDetail), ""); err != nil {
							t.Fatal(err)
						}
					}
					t.Cleanup(func() {
						f.db.Exec("DELETE FROM plaid_source_rows WHERE plaid_item_id = ?", item.ID)
						f.db.Unscoped().Delete(&item)
					})
					return row
				},
			},
			{
				name: "source linked to another account",
				build: func(t *testing.T, f *mpFixture) *model.Transaction {
					row := f.reviewedRow(t, "Other Account Source Market", 2, -17, reviewedAt)
					other := seedAccount(t, f.db, f.uid)
					f.bankSource(t, row, mpOnlineDetail, "added", "", "booked", "ptx-wrong-acct-pending", pendingAt, true, other)
					f.bankSource(t, row, mpOnlineDetail, "added", "replaced_pending", "booked", "ptx-wrong-acct-posted", postedAt, false, other)
					return row
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := newMPFixture(t)
				target := tc.build(t, f)
				name := valueString(target.MerchantName)
				f.manual(t, name, "2026-04-01", f.child, mpPurposeRaw(mpOnlineDetail))
				f.manual(t, name, "2026-04-02", f.groceries, mpPurposeRaw(mpDeptDetail))
				before := repeatReload(t, f.db, f.uid, target.ID)
				cacheBefore := repeatCacheRows(t, f.db, f.uid)
				p, err := f.svc.Preview(ctx, f.uid, "organize")
				if err != nil {
					t.Fatal(err)
				}
				g := mpGroup(t, p, name)
				if !g.Review {
					t.Fatalf("insufficient evidence must not preselect the target: %+v", g)
				}
				if mpNeedsTick(p.Groups) != 1 {
					t.Fatalf("insufficient evidence should leave one manual tick: %+v", p.Groups)
				}
				if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
					t.Fatalf("default apply used insufficient evidence: %+v %v", res, err)
				}
				mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, tc.name)
				mpCheckCache(t, f, cacheBefore, tc.name)
			})
		}
	})

	t.Run("explicit organizer acknowledgement stays protected", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "Acknowledged Market", "2026-04-01", f.child, mpPurposeRaw(mpOnlineDetail))
		f.manual(t, "Acknowledged Market", "2026-04-02", f.groceries, mpPurposeRaw(mpDeptDetail))
		pendingID := "ptx-ack-pending"
		postedID := "ptx-ack-posted"
		row := mkTxn(t, f.db, f.uid, f.acct, merchant("Acknowledged Market"), repeatDay(5, 2), repeatAmount(-17), withPlaidDefaultCategory(f.shopping), func(r *model.Transaction) {
			r.Source = "plaid"
			r.Pending = true
			r.PlaidTransactionID = &pendingID
		})
		f.bankSource(t, row, mpOnlineDetail, "added", "", "booked", pendingID, pendingAt, true, row.AccountID)
		first, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		var ackKey string
		for _, g := range first.Groups {
			if strings.EqualFold(g.Merchant, "Acknowledged Market") {
				if !g.ReviewOnly || g.Status != "Pending" {
					t.Fatalf("pending categorized row should be review-only: %+v", g)
				}
				ackKey = g.Key
			}
		}
		if ackKey == "" {
			t.Fatalf("pending acknowledgement group missing: %+v", first.Groups)
		}
		if _, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Selected: []string{ackKey}}); err != nil {
			t.Fatalf("explicit pending acknowledgement: %v", err)
		}
		// The bank posts later; the row keeps the organizer review timestamp,
		// which happened between pending and posting, but the owner already
		// made an explicit review decision through Organize.
		if err := f.db.Model(&model.Transaction{}).Where("id = ?", row.ID).Updates(map[string]any{
			"pending": false, "plaid_transaction_id": postedID, "reviewed_at": reviewedAt,
		}).Error; err != nil {
			t.Fatal(err)
		}
		f.bankSource(t, row, mpOnlineDetail, "added", "replaced_pending", "booked", postedID, postedAt, false, row.AccountID)
		t.Run("only the owner can read posting and retention evidence", func(t *testing.T) {
			ids := []int64{row.ID}
			for _, uid := range []int64{f.uid, seedTestUser(t, f.db)} {
				posting, err := repository.PendingPostingEvidence(ctx, f.db, uid, ids)
				if err != nil {
					t.Fatal(err)
				}
				retained, err := repository.OrganizerRetainedReview(ctx, f.db, uid, ids)
				if err != nil {
					t.Fatal(err)
				}
				if uid != f.uid {
					if len(posting) != 0 || len(retained) != 0 {
						t.Fatal("another user could read organizer evidence")
					}
					continue
				}
				ev := posting[row.ID]
				if !ev.FirstPending.Equal(pendingAt) || !ev.FirstPosted.Equal(postedAt) || !retained[row.ID] {
					t.Fatal("missing owner posting or retention evidence")
				}
			}
		})
		before := repeatReload(t, f.db, f.uid, row.ID)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := mpGroup(t, p, "Acknowledged Market")
		if !g.Review || g.FromID != f.shopping {
			t.Fatalf("explicit organizer acknowledgement must stay a manual choice: %+v", g)
		}
		if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 {
			t.Fatalf("default apply rewrote acknowledged target: %+v %v", res, err)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, row.ID), before, "acknowledged target")
	})

	t.Run("dismissed record stays opt-in", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "Dismissed Reviewed Market", "2026-04-01", f.child, mpPurposeRaw(mpOnlineDetail))
		f.manual(t, "Dismissed Reviewed Market", "2026-04-02", f.groceries, mpPurposeRaw(mpDeptDetail))
		target := f.postedReviewedTarget(t, "Dismissed Reviewed Market", 2, -17, mpOnlineDetail, reviewedAt, pendingAt, postedAt)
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
		g := mpGroup(t, p, "Dismissed Reviewed Market")
		if !g.Review || !g.ChangesCategory || g.To != "Marketplace Finds" {
			t.Fatalf("dismissed reviewed target must stay opt-in: %+v", g)
		}
		if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
			t.Fatalf("default apply wrote dismissed reviewed target: %+v %v", res, err)
		}
		mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "dismissed reviewed target")
		mpCheckCache(t, f, cacheBefore, "dismissed reviewed")
	})

	t.Run("history conflict and missing earlier proof stay explicit", func(t *testing.T) {
		t.Run("same purpose conflict", func(t *testing.T) {
			f := newMPFixture(t)
			f.manual(t, "Conflict Reviewed Market", "2026-04-01", f.child, mpPurposeRaw(mpOnlineDetail))
			f.manual(t, "Conflict Reviewed Market", "2026-04-02", f.groceries, mpPurposeRaw(mpOnlineDetail))
			f.manual(t, "Conflict Reviewed Market", "2026-04-03", f.groceries, mpPurposeRaw(mpDeptDetail))
			target := f.postedReviewedTarget(t, "Conflict Reviewed Market", 2, -17, mpOnlineDetail, reviewedAt, pendingAt, postedAt)
			before := repeatReload(t, f.db, f.uid, target.ID)
			cacheBefore := repeatCacheRows(t, f.db, f.uid)
			p, err := f.svc.Preview(ctx, f.uid, "organize")
			if err != nil {
				t.Fatal(err)
			}
			// A reviewed row with no new evidence keeps its existing protection:
			// it is either absent from the organizer or left as an explicit review.
			for _, g := range mpMerchantGroups(t, p, "Conflict Reviewed Market") {
				if !g.Review || g.To == "Marketplace Finds" && !g.ReviewOnly {
					t.Fatalf("same-purpose conflict was guessed: %+v", g)
				}
			}
			if mpNeedsTick(p.Groups) > 1 {
				t.Fatalf("same-purpose conflict should not add preselected rows: %+v", p.Groups)
			}
			if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 || res.RunID != nil {
				t.Fatalf("default apply guessed conflict: %+v %v", res, err)
			}
			mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "conflict reviewed target")
			mpCheckCache(t, f, cacheBefore, "conflict reviewed")
		})

		t.Run("only later manual choice", func(t *testing.T) {
			f := newMPFixture(t)
			f.manual(t, "Later Reviewed Market", "2026-04-02", f.groceries, mpPurposeRaw(mpDeptDetail))
			target := f.postedReviewedTarget(t, "Later Reviewed Market", 2, -17, mpOnlineDetail, reviewedAt, pendingAt, postedAt)
			f.manual(t, "Later Reviewed Market", "2026-05-03", f.child, mpPurposeRaw(mpOnlineDetail))
			before := repeatReload(t, f.db, f.uid, target.ID)
			p, err := f.svc.Preview(ctx, f.uid, "organize")
			if err != nil {
				t.Fatal(err)
			}
			g := mpGroup(t, p, "Later Reviewed Market")
			if !g.Review || g.FromID != f.shopping {
				t.Fatalf("later manual choice must not preselect an earlier reviewed target: %+v", g)
			}
			if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 {
				t.Fatalf("default apply used later history: %+v %v", res, err)
			}
			mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "later reviewed target")
		})

		t.Run("only AI history", func(t *testing.T) {
			f := newMPFixture(t)
			f.ai(t, "AI Reviewed Market", "2026-04-01", f.child, mpPurposeRaw(mpOnlineDetail))
			f.ai(t, "AI Reviewed Market", "2026-04-02", f.groceries, mpPurposeRaw(mpDeptDetail))
			target := f.postedReviewedTarget(t, "AI Reviewed Market", 2, -17, mpOnlineDetail, reviewedAt, pendingAt, postedAt)
			before := repeatReload(t, f.db, f.uid, target.ID)
			p, err := f.svc.Preview(ctx, f.uid, "organize")
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range mpMerchantGroups(t, p, "AI Reviewed Market") {
				if !g.Review || g.To == "Marketplace Finds" && !g.ReviewOnly {
					t.Fatalf("AI-only history must not preselect a reviewed target: %+v", g)
				}
			}
			if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 {
				t.Fatalf("default apply used AI history: %+v %v", res, err)
			}
			mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "AI reviewed target")
		})
	})

	t.Run("manual rule split transfer refund protections", func(t *testing.T) {
		t.Run("manual target", func(t *testing.T) {
			f := newMPFixture(t)
			f.manual(t, "Owner Reviewed Market", "2026-04-01", f.child, mpPurposeRaw(mpOnlineDetail))
			f.manual(t, "Owner Reviewed Market", "2026-04-02", f.groceries, mpPurposeRaw(mpDeptDetail))
			target := f.postedReviewedTarget(t, "Owner Reviewed Market", 2, -17, mpOnlineDetail, reviewedAt, pendingAt, postedAt, withManualCategory(f.groceries))
			before := repeatReload(t, f.db, f.uid, target.ID)
			p, err := f.svc.Preview(ctx, f.uid, "organize")
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range mpMerchantGroups(t, p, "Owner Reviewed Market") {
				if !g.ChangesCategory && g.To == "Groceries" {
					continue
				}
				if g.To == "Marketplace Finds" || g.FromID == f.shopping {
					t.Fatalf("manual reviewed target offered history change: %+v", g)
				}
			}
			if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Selected: []string{}}); err != nil || res.Updated != 0 {
				t.Fatalf("manual target changed: %+v %v", res, err)
			}
			mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "manual reviewed target")
		})

		t.Run("rule target", func(t *testing.T) {
			f := newMPFixture(t)
			f.manual(t, "Rule Reviewed Market", "2026-04-01", f.child, mpPurposeRaw(mpOnlineDetail))
			f.manual(t, "Rule Reviewed Market", "2026-04-02", f.groceries, mpPurposeRaw(mpDeptDetail))
			rule := model.CategorizationRule{UserID: f.uid, Pattern: "Rule Reviewed Market", MatchType: "contains", CategoryID: &f.groceries, IsActive: true}
			if err := f.db.Create(&rule).Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { f.db.Unscoped().Delete(&model.CategorizationRule{}, rule.ID) })
			target := f.postedReviewedTarget(t, "Rule Reviewed Market", 2, -17, mpOnlineDetail, reviewedAt, pendingAt, postedAt,
				withManualCategory(f.groceries), func(r *model.Transaction) {
					method := "rule"
					r.CategorizationMethod = &method
					r.CategorizationRuleID = &rule.ID
				})
			before := repeatReload(t, f.db, f.uid, target.ID)
			if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Selected: []string{}}); err != nil || res.Updated != 0 {
				t.Fatalf("rule target changed: %+v %v", res, err)
			}
			mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "rule reviewed target")
		})

		t.Run("split target", func(t *testing.T) {
			f := newMPFixture(t)
			f.manual(t, "Split Reviewed Market", "2026-04-01", f.child, mpPurposeRaw(mpOnlineDetail))
			f.manual(t, "Split Reviewed Market", "2026-04-02", f.groceries, mpPurposeRaw(mpDeptDetail))
			target := f.postedReviewedTarget(t, "Split Reviewed Market", 2, -17, mpOnlineDetail, reviewedAt, pendingAt, postedAt)
			if err := repository.NewTransactionRepository(f.db).ReplaceSplits(ctx, f.uid, target.ID, []model.TransactionSplit{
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
			if groups := mpMerchantGroups(t, p, "Split Reviewed Market"); len(groups) != 0 {
				t.Fatalf("reviewed split row must keep protected absence: %+v", groups)
			}
			if res, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{}); err != nil || res.Updated != 0 {
				t.Fatalf("split reviewed target changed: %+v %v", res, err)
			}
			mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, target.ID), before, "split reviewed target")
		})
	})

	t.Run("different eligibility peers in both orders", func(t *testing.T) {
		for _, qualifyingFirst := range []bool{true, false} {
			name := "nonqual first"
			if qualifyingFirst {
				name = "qualifying first"
			}
			t.Run(name, func(t *testing.T) {
				f := newMPFixture(t)
				f.manual(t, "Mixed Eligibility Market", "2026-04-01", f.child, mpPurposeRaw(mpOnlineDetail))
				f.manual(t, "Mixed Eligibility Market", "2026-04-02", f.groceries, mpPurposeRaw(mpDeptDetail))
				makeQual := func() *model.Transaction {
					return f.postedReviewedTarget(t, "Mixed Eligibility Market", 2, -17, mpOnlineDetail, reviewedAt, pendingAt, postedAt)
				}
				makeNonQual := func() *model.Transaction {
					return f.postedReviewedTarget(t, "Mixed Eligibility Market", 2, -19, mpOnlineDetail, postedAt.Add(time.Hour), pendingAt, postedAt)
				}
				var qual, nonQual *model.Transaction
				if qualifyingFirst {
					qual, nonQual = makeQual(), makeNonQual()
				} else {
					nonQual, qual = makeNonQual(), makeQual()
				}
				qualBefore := repeatReload(t, f.db, f.uid, qual.ID)
				nonQualBefore := repeatReload(t, f.db, f.uid, nonQual.ID)
				cacheBefore := repeatCacheRows(t, f.db, f.uid)
				p, err := f.svc.Preview(ctx, f.uid, "organize")
				if err != nil {
					t.Fatal(err)
				}
				groups := mpMerchantGroups(t, p, "Mixed Eligibility Market")
				if len(groups) != 2 {
					t.Fatalf("different eligibility peers must stay separate: %+v", groups)
				}
				var qualGroup, nonQualGroup service.PatternGroup
				for _, g := range groups {
					if !g.Review {
						qualGroup = g
					} else {
						nonQualGroup = g
					}
				}
				if qualGroup.Key == "" || qualGroup.To != "Marketplace Finds" || !qualGroup.ChangesCategory || qualGroup.FromID != f.shopping ||
					qualGroup.Reason != "Rules and previous choices" || qualGroup.Count != 1 || qualGroup.Unreviewed != 0 {
					t.Fatalf("qualifying peer group wrong: %+v", qualGroup)
				}
				if nonQualGroup.Key == "" || nonQualGroup.FromID != f.shopping || nonQualGroup.Count != 1 || nonQualGroup.Unreviewed != 0 {
					t.Fatalf("non-qualifying peer group wrong: %+v", nonQualGroup)
				}
				if mpNeedsTick(p.Groups) != 1 {
					t.Fatalf("only non-qualifying peer should need a tick: %+v", p.Groups)
				}
				mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, qual.ID), qualBefore, "qualifying peer preview")
				mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, nonQual.ID), nonQualBefore, "non-qualifying peer preview")
				mpCheckCache(t, f, cacheBefore, "different eligibility preview")

				applied, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Selected: []string{qualGroup.Key}})
				if err != nil || applied.Updated != 1 || applied.Recategorized != 1 || applied.MarkedReviewed != 0 || applied.RunID == nil {
					t.Fatalf("apply only qualifying peer: %+v %v", applied, err)
				}
				got := repeatReload(t, f.db, f.uid, qual.ID)
				if got.CategoryID == nil || *got.CategoryID != f.child || got.CategorizationMethod == nil || *got.CategorizationMethod != "history" ||
					got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
					t.Fatalf("qualifying peer result: %+v", got)
				}
				mpCheckUnchanged(t, repeatReload(t, f.db, f.uid, nonQual.ID), nonQualBefore, "non-qualifying peer after apply")
			})
		}
	})

	t.Run("another merchant preselects and applies", func(t *testing.T) {
		f := newMPFixture(t)
		f.manual(t, "Cinder Books", "2026-04-01", f.child, mpPurposeRaw(mpOnlineDetail))
		f.manual(t, "Cinder Books", "2026-04-02", f.groceries, mpPurposeRaw(mpDeptDetail))
		target := f.postedReviewedTarget(t, "Cinder Books", 2, -17, mpOnlineDetail, reviewedAt, pendingAt, postedAt)
		original := repeatReload(t, f.db, f.uid, target.ID)
		p, err := f.svc.Preview(ctx, f.uid, "organize")
		if err != nil {
			t.Fatal(err)
		}
		g := mpGroup(t, p, "Cinder Books")
		if g.Review || g.To != "Marketplace Finds" || g.FromID != f.shopping || g.Reason != "Rules and previous choices" {
			t.Fatalf("another merchant was not preselected: %+v", g)
		}
		applied, err := f.svc.Organize(ctx, f.uid, false, service.PatternRequest{Selected: []string{g.Key}})
		if err != nil || applied.Updated != 1 || applied.RunID == nil {
			t.Fatalf("apply another merchant: %+v %v", applied, err)
		}
		got := repeatReload(t, f.db, f.uid, target.ID)
		if got.CategoryID == nil || *got.CategoryID != f.child || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
			t.Fatalf("another merchant applied result: %+v", got)
		}
		if _, err := f.svc.UndoApply(ctx, f.uid, *applied.RunID); err != nil {
			t.Fatalf("undo another merchant: %v", err)
		}
		restored := repeatReload(t, f.db, f.uid, target.ID)
		if restored.CategoryID == nil || *restored.CategoryID != f.shopping ||
			restored.CategorizationMethod == nil || *restored.CategorizationMethod != "plaid_default" ||
			restored.ReviewedAt == nil || !restored.ReviewedAt.Equal(*original.ReviewedAt) || !restored.Amount.Equal(original.Amount) {
			t.Fatalf("another merchant undo did not restore target: got=%+v want=%+v", restored, original)
		}
	})
}
