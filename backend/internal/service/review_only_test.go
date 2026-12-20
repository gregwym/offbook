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

func TestOrganizeReviewOnly_UnidentifiedRows(t *testing.T) {
	_, uid, account, _, db := newTransferFixture(t)
	svc, _ := patternsForTest(t, db, uid, &fakeCategorizer{})
	for range 2 {
		mkTxn(t, db, uid, account, func(r *model.Transaction) { r.Pending = true })
	}
	p, err := svc.Preview(t.Context(), uid, "organize")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Groups) != 2 || p.Groups[0].Key == p.Groups[1].Key {
		t.Fatalf("unnamed rows must remain independently selectable: %+v", p.Groups)
	}
	for _, g := range p.Groups {
		if !g.ReviewOnly || g.Merchant != "Unidentified" {
			t.Fatalf("want review-only label without a transaction ID, got %q", g.Merchant)
		}
	}
}

func TestOrganizeReviewOnly(t *testing.T) {
	_, uid, account, _, db := newTransferFixture(t)
	ctx := t.Context()
	txs := repository.NewTransactionRepository(db)
	groceries := categorySlugID(t, db, "groceries")
	shopping := categorySlugID(t, db, "shopping")
	fake := &fakeCategorizer{}
	svc, _ := patternsForTest(t, db, uid, fake)

	pending := mkTxn(t, db, uid, account, merchant("Late Pending"), func(r *model.Transaction) {
		r.Amount = decimal.NewFromInt(-31)
		r.Pending = true
		r.HiddenAt = new(time.Now().UTC())
	})
	split := mkTxn(t, db, uid, account, merchant("Split Cafe"), withPlaidDefaultCategory(groceries), func(r *model.Transaction) {
		r.Amount = decimal.NewFromInt(-10)
		r.Tags = model.Tags{"trip"}
	})
	if err := txs.ReplaceSplits(ctx, uid, split.ID, []model.TransactionSplit{
		{CategoryID: &groceries, Amount: decimal.NewFromInt(-4)},
		{Amount: decimal.NewFromInt(-6)},
	}); err != nil {
		t.Fatalf("seed split row: %v", err)
	}
	both := mkTxn(t, db, uid, account, merchant("Both Pending Split"), func(r *model.Transaction) {
		r.Amount = decimal.NewFromInt(-20)
		r.Pending = true
	})
	if err := txs.ReplaceSplits(ctx, uid, both.ID, []model.TransactionSplit{
		{Amount: decimal.NewFromInt(-8)},
		{Amount: decimal.NewFromInt(-12)},
	}); err != nil {
		t.Fatalf("seed pending and split row: %v", err)
	}

	otherUser := seedTestUser(t, db)
	otherAccount := &model.Account{
		UserID: otherUser, Name: "ReviewOnly-Other-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD",
	}
	if err := db.Create(otherAccount).Error; err != nil {
		t.Fatalf("seed other account: %v", err)
	}
	otherRow := mkTxn(t, db, otherUser, otherAccount.ID, merchant("Other Pending"), func(r *model.Transaction) {
		r.Pending = true
	})

	unreviewed := func(id int64) *model.Transaction {
		t.Helper()
		row, err := txs.GetByID(ctx, uid, id)
		if err != nil {
			t.Fatalf("load row %d: %v", id, err)
		}
		if row.ReviewedAt != nil {
			t.Fatalf("row %d is already reviewed: %+v", id, row)
		}
		return row
	}
	sameSplits := func(want, got *model.Transaction) {
		t.Helper()
		if len(got.Splits) != len(want.Splits) {
			t.Fatalf("row %d splits changed: want %+v got %+v", want.ID, want.Splits, got.Splits)
		}
		for i := range want.Splits {
			if got.Splits[i].ID != want.Splits[i].ID || got.Splits[i].CategoryID == nil != (want.Splits[i].CategoryID == nil) ||
				valueInt64(got.Splits[i].CategoryID) != valueInt64(want.Splits[i].CategoryID) ||
				!got.Splits[i].Amount.Equal(want.Splits[i].Amount) {
				t.Fatalf("row %d split %d changed: want %+v got %+v", want.ID, i, want.Splits, got.Splits)
			}
		}
	}

	baseline := map[int64]*model.Transaction{
		pending.ID: unreviewed(pending.ID),
		split.ID:   unreviewed(split.ID),
		both.ID:    unreviewed(both.ID),
	}

	p, err := svc.Preview(ctx, uid, "organize")
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if p.Inbox == nil || p.Inbox.Total != 3 || p.PendingPatterns != 0 || fake.calls != 0 {
		t.Fatalf("want 3 unreviewed review-only rows, no pending analysis and no calls, got inbox=%+v pending=%d calls=%d", p.Inbox, p.PendingPatterns, fake.calls)
	}
	if len(p.Groups) != 3 {
		t.Fatalf("want 3 review-only groups, got %+v", p.Groups)
	}
	byMerchant := map[string]service.PatternGroup{}
	for _, g := range p.Groups {
		byMerchant[g.Merchant] = g
		if !g.Review || !g.ReviewOnly || !g.MarksReviewed || !g.NoSuggestion || g.ChangesCategory || g.ChangesTags || g.Create || g.CanKeep {
			t.Fatalf("want an explicit review-only decision, got %+v", g)
		}
		if g.Count != 1 || g.Unreviewed != 1 {
			t.Fatalf("unexpected review-only group counts: %+v", g)
		}
	}
	checkGroup := func(merchant, status, from string, fromID int64) service.PatternGroup {
		t.Helper()
		g, ok := byMerchant[merchant]
		if !ok {
			t.Fatalf("review-only group for %q missing from preview %+v", merchant, p.Groups)
		}
		if g.Status != status || g.From != from || g.To != from || g.FromID != fromID {
			t.Fatalf("group %q: want status %q and category %q (%d), got %+v", merchant, status, from, fromID, g)
		}
		return g
	}
	keyPending := checkGroup("LATE PENDING", "Pending · Hidden", "Uncategorized", 0).Key
	keySplit := checkGroup("SPLIT CAFE", "Split", "Groceries", groceries).Key
	keyBoth := checkGroup("BOTH PENDING SPLIT", "Pending · Split", "Uncategorized", 0).Key
	if keyPending == "" || keySplit == "" || keyBoth == "" || keyPending == keySplit || keyPending == keyBoth || keySplit == keyBoth {
		t.Fatalf("review-only keys must be distinct: %q %q %q", keyPending, keySplit, keyBoth)
	}

	// Review-only groups never enter the model request, daily pass or billing.
	attempt, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
	if err != nil || fake.calls != 0 || attempt.PendingPatterns != 0 || attempt.SavedPatterns != 0 {
		t.Fatalf("preview analysis must not send review-only rows: calls=%d result=%+v err=%v", fake.calls, attempt, err)
	}
	budget := 5
	daily, err := svc.Daily(ctx, uid, &budget)
	if err != nil || daily.Updated != 0 || daily.Calls != 0 || fake.calls != 0 {
		t.Fatalf("daily pass must ignore review-only rows: calls=%d fake=%d result=%+v err=%v", daily.Calls, fake.calls, daily, err)
	}

	// Defaults select nothing and leave every row untouched.
	var defaults []string
	for _, g := range p.Groups {
		if !g.Review {
			defaults = append(defaults, g.Key)
		}
	}
	if len(defaults) != 0 {
		t.Fatalf("review-only groups must default unchecked, got defaults %v", defaults)
	}
	res, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: defaults})
	if err != nil || res.Updated != 0 || res.MarkedReviewed != 0 || res.RunID != nil {
		t.Fatalf("default apply must not touch review-only rows: %+v %v", res, err)
	}
	for id, row := range baseline {
		before := unreviewed(id)
		if !before.UpdatedAt.Equal(row.UpdatedAt) {
			t.Fatalf("default apply changed row %d updated_at: %v -> %v", id, row.UpdatedAt, before.UpdatedAt)
		}
	}

	// Review-only groups refuse forged category choices and drafts.
	for _, tc := range []struct {
		name    string
		choices map[string]int64
		creates map[string]service.PatternCategory
	}{
		{name: "category choice", choices: map[string]int64{keyPending: shopping}},
		{name: "zero choice", choices: map[string]int64{keyPending: 0}},
		{name: "new category", creates: map[string]service.PatternCategory{keyPending: {Name: "Forged"}}},
	} {
		if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{
			Selected: []string{keyPending}, Choices: tc.choices, Creates: tc.creates,
		}); !errors.As(err, new(*service.OrganizeSelectionError)) {
			t.Fatalf("%s: want OrganizeSelectionError, got %v", tc.name, err)
		}
		got := unreviewed(pending.ID)
		if got.CategoryID != nil || got.CategorizationMethod != nil {
			t.Fatalf("%s: forged request changed row %d: %+v", tc.name, pending.ID, got)
		}
	}
	var forged int64
	if err := db.Model(&model.Category{}).Where("user_id = ? AND name = ?", uid, "Forged").Count(&forged).Error; err != nil || forged != 0 {
		t.Fatalf("forged category was created: count=%d err=%v", forged, err)
	}

	// Another user cannot see or settle these rows with a stolen key.
	pOther, err := svc.Preview(ctx, otherUser, "organize")
	if err != nil || pOther.Inbox == nil || pOther.Inbox.Total != 1 || len(pOther.Groups) != 1 || pOther.Groups[0].Merchant != "OTHER PENDING" {
		t.Fatalf("other user preview leaked rows: %+v %v", pOther, err)
	}
	if _, err := svc.Organize(ctx, otherUser, false, service.PatternRequest{Selected: []string{keyPending}}); !errors.Is(err, service.ErrPatternChanged) {
		t.Fatalf("other user with stolen key: want ErrPatternChanged, got %v", err)
	}
	unreviewed(pending.ID)
	if gotOther, err := txs.GetByID(ctx, otherUser, otherRow.ID); err != nil || gotOther.ReviewedAt != nil {
		t.Fatalf("stolen key changed other user row: %+v %v", gotOther, err)
	}

	// A changed row state invalidates the preview key.
	prior := unreviewed(pending.ID)
	if err := db.Exec("UPDATE transactions SET updated_at = updated_at - interval '1 microsecond' WHERE id = ?", pending.ID).Error; err != nil {
		t.Fatalf("age pending snapshot: %v", err)
	}
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{keyPending}}); !errors.Is(err, service.ErrPatternChanged) {
		t.Fatalf("stale review-only key: want ErrPatternChanged, got %v", err)
	}
	unreviewed(pending.ID)
	p, err = svc.Preview(ctx, uid, "organize")
	if err != nil {
		t.Fatalf("preview after stale attempt: %v", err)
	}
	oldKey := keyPending
	keyPending = ""
	for _, g := range p.Groups {
		if strings.EqualFold(g.Merchant, "LATE PENDING") {
			keyPending = g.Key
		}
	}
	if keyPending == "" || keyPending == oldKey || p.Inbox == nil || p.Inbox.Total != 3 {
		t.Fatalf("preview after stale attempt: old=%q new=%q groups=%+v", oldKey, keyPending, p.Groups)
	}

	// Explicitly reviewing an uncategorized pending row only marks it reviewed.
	markAndUndo := func(id int64, key string) service.ApplyResult {
		t.Helper()
		result, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{key}})
		if err != nil || result.MarkedReviewed != 1 || result.Updated != 1 || result.Recategorized != 0 || result.Tagged != 0 || result.RunID == nil {
			t.Fatalf("review-only apply for row %d: %+v %v", id, result, err)
		}
		return result
	}
	pendingBefore := unreviewed(pending.ID)
	resPending := markAndUndo(pending.ID, keyPending)
	afterPending, err := txs.GetByID(ctx, uid, pending.ID)
	if err != nil || afterPending.ReviewedAt == nil {
		t.Fatalf("pending row not reviewed: %+v %v", afterPending, err)
	}
	if afterPending.CategoryID != nil || afterPending.CategorizationMethod != nil || !afterPending.Pending ||
		!afterPending.Amount.Equal(pendingBefore.Amount) || !afterPending.UpdatedAt.After(prior.UpdatedAt) {
		t.Fatalf("review-only apply changed pending row beyond review: before=%+v after=%+v", pendingBefore, afterPending)
	}
	sameSplits(pendingBefore, afterPending)
	if _, err := svc.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{keyPending}}); !errors.Is(err, service.ErrPatternChanged) {
		t.Fatalf("reused review-only key: want ErrPatternChanged, got %v", err)
	}
	undo, err := svc.UndoApply(ctx, uid, *resPending.RunID)
	if err != nil || undo.RowsRestored == nil || *undo.RowsRestored != 1 {
		t.Fatalf("undo review-only pending: %+v %v", undo, err)
	}
	restoredPending := unreviewed(pending.ID)
	if restoredPending.CategoryID != nil || restoredPending.CategorizationMethod != nil || !restoredPending.Pending ||
		!restoredPending.Amount.Equal(pendingBefore.Amount) {
		t.Fatalf("undo changed pending row beyond review: %+v", restoredPending)
	}

	// Explicit review of a split row preserves category, method, tags and splits.
	p, err = svc.Preview(ctx, uid, "organize")
	if err != nil {
		t.Fatalf("preview before split: %v", err)
	}
	keySplit = ""
	for _, g := range p.Groups {
		if strings.EqualFold(g.Merchant, "SPLIT CAFE") {
			keySplit = g.Key
		}
	}
	if keySplit == "" {
		t.Fatal("split review-only group disappeared")
	}
	splitBefore := unreviewed(split.ID)
	resSplit := markAndUndo(split.ID, keySplit)
	afterSplit, err := txs.GetByID(ctx, uid, split.ID)
	if err != nil || afterSplit.ReviewedAt == nil {
		t.Fatalf("split row not reviewed: %+v %v", afterSplit, err)
	}
	if valueInt64(afterSplit.CategoryID) != groceries || valueString(afterSplit.CategorizationMethod) != "plaid_default" ||
		len(afterSplit.Tags) != 1 || afterSplit.Tags[0] != "trip" || afterSplit.Pending ||
		!afterSplit.Amount.Equal(splitBefore.Amount) {
		t.Fatalf("review-only apply changed split row fields: before=%+v after=%+v", splitBefore, afterSplit)
	}
	sameSplits(splitBefore, afterSplit)
	undo, err = svc.UndoApply(ctx, uid, *resSplit.RunID)
	if err != nil || undo.RowsRestored == nil || *undo.RowsRestored != 1 {
		t.Fatalf("undo review-only split: %+v %v", undo, err)
	}
	restoredSplit := unreviewed(split.ID)
	if valueInt64(restoredSplit.CategoryID) != groceries || valueString(restoredSplit.CategorizationMethod) != "plaid_default" ||
		len(restoredSplit.Tags) != 1 || restoredSplit.Tags[0] != "trip" {
		t.Fatalf("undo changed split row fields: %+v", restoredSplit)
	}
	sameSplits(splitBefore, restoredSplit)

	// A row that is both pending and split belongs to one group and settles once.
	p, err = svc.Preview(ctx, uid, "organize")
	if err != nil {
		t.Fatalf("preview before combined row: %v", err)
	}
	if p.Inbox == nil || p.Inbox.Total != 3 || len(p.Groups) != 3 {
		t.Fatalf("combined pending and split row should appear once: %+v", p)
	}
	keyBoth = ""
	for _, g := range p.Groups {
		if strings.EqualFold(g.Merchant, "BOTH PENDING SPLIT") {
			keyBoth = g.Key
		}
	}
	if keyBoth == "" {
		t.Fatal("combined pending and split group disappeared")
	}
	bothBefore := unreviewed(both.ID)
	resBoth := markAndUndo(both.ID, keyBoth)
	afterBoth, err := txs.GetByID(ctx, uid, both.ID)
	if err != nil || afterBoth.ReviewedAt == nil {
		t.Fatalf("combined row not reviewed: %+v %v", afterBoth, err)
	}
	if afterBoth.CategoryID != nil || afterBoth.CategorizationMethod != nil || !afterBoth.Pending ||
		!afterBoth.Amount.Equal(bothBefore.Amount) {
		t.Fatalf("review-only apply changed combined row fields: before=%+v after=%+v", bothBefore, afterBoth)
	}
	sameSplits(bothBefore, afterBoth)
	undo, err = svc.UndoApply(ctx, uid, *resBoth.RunID)
	if err != nil || undo.RowsRestored == nil || *undo.RowsRestored != 1 {
		t.Fatalf("undo combined row: %+v %v", undo, err)
	}
	restoredBoth := unreviewed(both.ID)
	if restoredBoth.CategoryID != nil || restoredBoth.CategorizationMethod != nil || !restoredBoth.Pending {
		t.Fatalf("undo changed combined row fields: %+v", restoredBoth)
	}
	sameSplits(bothBefore, restoredBoth)

	if fake.calls != 0 {
		t.Fatalf("review-only previews, applies, undo and daily pass must not call the categorizer, got %d calls", fake.calls)
	}
}

func TestOrganizeUnreadableAnalysis(t *testing.T) {
	_, uid, account, _, db := newRuleApplySvc(t)
	ctx := t.Context()
	txs := repository.NewTransactionRepository(db)
	fake := &fakeCategorizer{respond: groceryAnswer}
	svc, _ := patternsForTest(t, db, uid, fake)
	row := mkTxn(t, db, uid, account, merchant("Broken Cache"))
	if err := svc.SaveUnreadableAnalysisForTest(ctx, uid, "BROKEN CACHE"); err != nil {
		t.Fatalf("seed unreadable analysis: %v", err)
	}

	check := func(stage string, wantPending int) service.ApplyResult {
		t.Helper()
		p, err := svc.Preview(ctx, uid, "organize")
		if err != nil || len(p.Groups) != 1 || p.PendingPatterns != wantPending || p.Inbox == nil || p.Inbox.Total != 1 {
			t.Fatalf("%s: preview=%+v err=%v", stage, p, err)
		}
		return p
	}
	p := check("invalid cache", 0)
	g := p.Groups[0]
	if !g.Review || g.ReviewOnly || !g.NoSuggestion || g.Create || g.To != "Uncategorized" || g.From != "Uncategorized" || g.ChangesCategory {
		t.Fatalf("unreadable analysis must be no suggestion and keep manual choice open, got %+v", g)
	}
	attempt, err := svc.Organize(ctx, uid, true, service.PatternRequest{Analyze: true, AnalysisKey: p.AnalysisKey})
	if err != nil || fake.calls != 0 || attempt.SavedPatterns != 0 || attempt.PendingPatterns != 0 {
		t.Fatalf("unreadable cache must not trigger an automatic paid retry: calls=%d result=%+v err=%v", fake.calls, attempt, err)
	}
	check("repeated preview", 0)
	if fake.calls != 0 {
		t.Fatalf("repeated preview called the model: %d", fake.calls)
	}

	rescan, err := svc.Organize(ctx, uid, true, service.PatternRequest{Reanalyze: true})
	if err != nil || rescan.PendingPatterns != 1 || rescan.ReanalyzeSince == nil || fake.calls != 0 {
		t.Fatalf("explicit re-analysis preview: %+v err=%v calls=%d", rescan, err, fake.calls)
	}
	analyzed, err := svc.Organize(ctx, uid, true, service.PatternRequest{
		Reanalyze: true, Since: rescan.ReanalyzeSince, Analyze: true, AnalysisKey: rescan.AnalysisKey,
	})
	if err != nil || fake.calls != 1 || analyzed.SavedPatterns != 1 || analyzed.PendingPatterns != 0 {
		t.Fatalf("explicit re-analysis: calls=%d result=%+v err=%v", fake.calls, analyzed, err)
	}
	after, err := txs.GetByID(ctx, uid, row.ID)
	if err != nil || after.ReviewedAt != nil || after.CategoryID != nil {
		t.Fatalf("preview analysis must not change the ledger row: %+v %v", after, err)
	}
}
