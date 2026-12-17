package plaid_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

// #976: a purchase reviewed while pending that posts through a linked
// replacement and keeps its bank parent default is still an ordinary posted
// expense for the explicit organizer. Earlier manual choices for the exact
// bank purpose preselect it, repeated syncs keep that evidence, and an
// explicit organizer choice or manual edit still wins.
func TestPendingPostedMerchantPurposeReviewedBankDefault(t *testing.T) {
	g := openPlaidTestDB(t)
	uid := seedPlaidTestUser(t, g)
	t.Cleanup(func() {
		g.Exec("DELETE FROM rule_apply_changes WHERE run_id IN (SELECT id FROM rule_apply_runs WHERE user_id = ?)", uid)
		g.Exec("DELETE FROM rule_apply_runs WHERE user_id = ?", uid)
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.Transaction{})
	})
	unique := time.Now().UnixNano()
	plaidAcctID := fmt.Sprintf("pacct-mp-reviewed-%d", unique)
	itemID := fmt.Sprintf("item-mp-reviewed-%d", unique)
	acct := &model.Account{
		UserID: uid, Name: "Reviewed Purpose Checking", InstitutionSlug: "ins_test",
		AccountType: "checking", PlaidAccountID: ptr(plaidAcctID), IsActive: true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	if err := g.First(acct, acct.ID).Error; err != nil {
		t.Fatalf("reload account: %v", err)
	}

	var shopping, groceries model.Category
	if err := g.Where("slug = ?", "shopping").First(&shopping).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Where("slug = ?", "groceries").First(&groceries).Error; err != nil {
		t.Fatal(err)
	}
	child := &model.Category{
		UserID: &uid, Name: "Marketplace Finds", Slug: fmt.Sprintf("mp-plaid-reviewed-%d", time.Now().UnixNano()),
		ParentID: &shopping.ID,
	}
	if err := g.Create(child).Error; err != nil {
		t.Fatalf("seed child category: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, child.ID) })

	const online = "GENERAL_MERCHANDISE_ONLINE_MARKETPLACES"
	pendingID, postedID := fmt.Sprintf("ptx-mp-reviewed-hold-%d", unique), fmt.Sprintf("ptx-mp-reviewed-posted-%d", unique)
	reviewedTxn := func(id string, amount float64, date string, pending bool, pendingTxnID string) map[string]any {
		tx := map[string]any{
			"transaction_id": id, "account_id": plaidAcctID, "amount": amount,
			"iso_currency_code": "USD", "name": "TESSERA MARKET", "merchant_name": "Tessera Market",
			"date": date, "pending": pending,
			"personal_finance_category": map[string]any{
				"primary": "GENERAL_MERCHANDISE", "detailed": online, "confidence_level": "LOW",
			},
		}
		if pendingTxnID != "" {
			tx["pending_transaction_id"] = pendingTxnID
		}
		return tx
	}
	var calls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/transactions/sync", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"added": []any{}, "modified": []any{}, "removed": []any{}, "has_more": false, "request_id": "req"}
		switch atomic.AddInt32(&calls, 1) {
		case 1:
			resp["added"] = []any{reviewedTxn(pendingID, 18.55, "2026-12-15", true, "")}
			resp["next_cursor"] = "c1"
		case 2:
			resp["removed"] = []any{map[string]any{"transaction_id": pendingID, "account_id": plaidAcctID}}
			resp["added"] = []any{reviewedTxn(postedID, 18.55, "2026-12-16", false, pendingID)}
			resp["next_cursor"] = "c2"
		case 3:
			resp["modified"] = []any{reviewedTxn(postedID, 18.55, "2026-12-16", false, pendingID)}
			resp["next_cursor"] = "c3"
		case 4:
			resp["modified"] = []any{reviewedTxn(postedID, 18.55, "2026-12-16", false, pendingID)}
			resp["next_cursor"] = "c4"
		default:
			resp["next_cursor"] = "c4"
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
	box, _ := crypto.NewSecretBox(newTestKey())
	itemRepo := repository.NewPlaidItemRepository(g)
	acctRepo := repository.NewAccountRepository(g)
	txRepo := repository.NewTransactionRepository(g)
	piiSvc := service.NewPIIService(repository.NewPIIRepository(g), service.NewAccountService(g, acctRepo, repository.NewAssetRepository(g), repository.NewPositionRepository(g)))
	enc, _ := box.Encrypt([]byte("access-sandbox-fake"))
	if err := itemRepo.Create(context.Background(), &model.PlaidItem{
		UserID: uid, PlaidItemID: itemID, AccessTokenEnc: enc, Status: "active",
	}); err != nil {
		t.Fatalf("seed item: %v", err)
	}
	mapper, err := plaidsvc.NewCategoryMapper(context.Background(), repository.NewPlaidCategoryMapRepository(g))
	if err != nil {
		t.Fatalf("mapper: %v", err)
	}
	svc := plaidsvc.NewService(client, box, itemRepo, acctRepo, txRepo, repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), piiSvc, mapper, g)
	organizer := service.NewCategorizationRuleService(repository.NewCategorizationRuleRepository(g), repository.NewCategoryRepository(g)).
		WithBulkApply(txRepo, g).WithAccounts(acctRepo)
	ctx := t.Context()

	syncNow := func(stage string) {
		t.Helper()
		res, err := svc.SyncTransactions(ctx, uid, itemID)
		if err != nil || res.Failed != 0 {
			var errs []model.PlaidSyncError
			g.Where("user_id = ?", uid).Find(&errs)
			t.Fatalf("sync %s: %+v err=%v errors=%+v", stage, res, err, errs)
		}
	}
	rowByPlaidID := func(id string) *model.Transaction {
		t.Helper()
		var row model.Transaction
		if err := g.Where("user_id = ? AND plaid_transaction_id = ?", uid, id).First(&row).Error; err != nil {
			t.Fatalf("load %s: %v", id, err)
		}
		return &row
	}
	reload := func(id int64) *model.Transaction {
		t.Helper()
		row, err := txRepo.GetByID(ctx, uid, id)
		if err != nil {
			t.Fatalf("reload %d: %v", id, err)
		}
		return row
	}
	previewGroup := func(stage string) service.ApplyResult {
		t.Helper()
		p, err := organizer.Preview(ctx, uid, "organize")
		if err != nil {
			t.Fatalf("preview %s: %v", stage, err)
		}
		return p
	}
	groupFor := func(res service.ApplyResult) service.PatternGroup {
		t.Helper()
		var found []service.PatternGroup
		for _, gr := range res.Groups {
			if strings.EqualFold(gr.Merchant, "TESSERA MARKET") {
				found = append(found, gr)
			}
		}
		if len(found) != 1 {
			t.Fatalf("Tessera Market groups = %d, want 1: %+v", len(found), res.Groups)
		}
		return found[0]
	}
	needsReview := func() int64 {
		t.Helper()
		_, total, err := txRepo.List(ctx, uid, repository.TransactionFilter{Reviewed: new(false), Limit: 100})
		if err != nil {
			t.Fatalf("list Needs review: %v", err)
		}
		return total
	}

	// First sync books the pending hold with the bank parent default and no review.
	syncNow("pending")
	pending := rowByPlaidID(pendingID)
	if !pending.Pending || pending.CategoryID == nil || *pending.CategoryID != shopping.ID ||
		pending.CategorizationMethod == nil || *pending.CategorizationMethod != "plaid_default" || pending.ReviewedAt != nil {
		t.Fatalf("pending hold state: %+v", pending)
	}
	pendingRowID := pending.ID
	// Earlier manual choices for the same purpose exist while the hold is
	// awaiting the bank. They are not applied to a pending row during sync.
	seedPlaidPurposeHistory(t, g, uid, acct.ID, acct.PrimaryQuoteAssetID, "Tessera Market", "GENERAL_MERCHANDISE_ONLINE_MARKETPLACES", child.ID)
	seedPlaidPurposeHistory(t, g, uid, acct.ID, acct.PrimaryQuoteAssetID, "Tessera Market", "GENERAL_MERCHANDISE_DEPARTMENT_STORES", groceries.ID)
	reviewedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	pendingSeen := reviewedAt.Add(-time.Hour)
	if err := g.Exec("UPDATE plaid_source_rows SET first_seen_at = ?, last_seen_at = ? WHERE user_id = ? AND transaction_id = ? AND provider_id = ? AND event = 'added'",
		pendingSeen, pendingSeen, uid, pendingRowID, pendingID).Error; err != nil {
		t.Fatalf("adjust pending source timing: %v", err)
	}
	// The owner reviewed the hold before the bank posted it. Review metadata
	// does not change the transaction's updated_at.
	if err := g.Model(&model.Transaction{}).Where("id = ?", pendingRowID).UpdateColumn("reviewed_at", reviewedAt).Error; err != nil {
		t.Fatalf("review pending hold: %v", err)
	}

	// The bank replaces the pending id with the posted id; the held row keeps
	// its bank parent default and the original review timestamp.
	syncNow("posted")
	posted := rowByPlaidID(postedID)
	if posted.ID != pendingRowID || posted.Pending || posted.CategoryID == nil || *posted.CategoryID != shopping.ID ||
		posted.CategorizationMethod == nil || *posted.CategorizationMethod != "plaid_default" ||
		posted.ReviewedAt == nil || !posted.ReviewedAt.Equal(reviewedAt) || !posted.Amount.Equal(decimal.RequireFromString("-18.55")) {
		var catName, method string
		if posted.CategoryID != nil {
			g.Table("categories").Where("id = ?", *posted.CategoryID).Pluck("name", &catName)
		}
		if posted.CategorizationMethod != nil {
			method = *posted.CategorizationMethod
		}
		t.Fatalf("posted adopted row: cat=%v(%s) method=%s reviewed=%v wantReviewed=%v row=%+v", posted.CategoryID, catName, method, posted.ReviewedAt, reviewedAt, posted)
	}
	if got := needsReview(); got != 0 {
		t.Fatalf("Needs review after posting = %d, want 0", got)
	}

	p := previewGroup("posted")
	if p.Inbox == nil || p.Inbox.Total != 0 {
		t.Fatalf("preview inbox changed: %+v", p.Inbox)
	}
	gx := groupFor(p)
	if gx.Review || gx.NoSuggestion || gx.ReviewOnly || !gx.ChangesCategory || gx.FromID != shopping.ID || gx.To != "Marketplace Finds" ||
		gx.Count != 1 || gx.Unreviewed != 0 || gx.Reason != "Rules and previous choices" || gx.MarksReviewed {
		t.Fatalf("reviewed-while-pending posted row must preselect from exact history: %+v", gx)
	}
	if got := reload(pendingRowID); got.CategoryID == nil || *got.CategoryID != shopping.ID || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
		t.Fatalf("preview changed posted row: %+v", got)
	}

	// A repeated sync with the same posted payload must keep the first posted
	// observation, not treat the later sighting as the transition.
	syncNow("repeated")
	againRow := rowByPlaidID(postedID)
	if againRow.ID != pendingRowID || againRow.Pending || againRow.CategoryID == nil || *againRow.CategoryID != shopping.ID ||
		againRow.CategorizationMethod == nil || *againRow.CategorizationMethod != "plaid_default" ||
		againRow.ReviewedAt == nil || !againRow.ReviewedAt.Equal(reviewedAt) {
		t.Fatalf("repeated sync changed posted row: %+v", againRow)
	}
	repeatedPreview := previewGroup("repeated")
	again := groupFor(repeatedPreview)
	if again.Review || again.To != "Marketplace Finds" || again.FromID != shopping.ID || again.Reason != "Rules and previous choices" || again.Key != gx.Key {
		t.Fatalf("repeated sync changed preselection: %+v vs %+v", again, gx)
	}
	if repeatedPreview.Inbox == nil || repeatedPreview.Inbox.Total != 0 || needsReview() != 0 {
		t.Fatalf("repeated sync changed review counts: %+v needs=%d", repeatedPreview.Inbox, needsReview())
	}

	// Applying the organizer suggestion changes only the category decision and
	// preserves the original review timestamp; undo restores the bank default.
	applied, err := organizer.Organize(ctx, uid, false, service.PatternRequest{Selected: []string{gx.Key}})
	if err != nil || applied.Updated != 1 || applied.Recategorized != 1 || applied.MarkedReviewed != 0 || applied.RunID == nil {
		t.Fatalf("apply organizer suggestion: %+v %v", applied, err)
	}
	chosen := reload(pendingRowID)
	if chosen.CategoryID == nil || *chosen.CategoryID != child.ID || chosen.CategorizationMethod == nil || *chosen.CategorizationMethod != "history" ||
		chosen.ReviewedAt == nil || !chosen.ReviewedAt.Equal(reviewedAt) {
		t.Fatalf("applied posted row: %+v", chosen)
	}
	if undo, err := organizer.UndoApply(ctx, uid, *applied.RunID); err != nil || undo.RowsRestored == nil || *undo.RowsRestored != 1 {
		t.Fatalf("undo organizer suggestion: %+v %v", undo, err)
	}
	restored := reload(pendingRowID)
	if restored.CategoryID == nil || *restored.CategoryID != shopping.ID || restored.CategorizationMethod == nil || *restored.CategorizationMethod != "plaid_default" ||
		restored.ReviewedAt == nil || !restored.ReviewedAt.Equal(reviewedAt) {
		t.Fatalf("undo did not restore posted row: %+v", restored)
	}

	// An explicit manual choice survives the next modified sync.
	manualAt := time.Now().UTC().Truncate(time.Second)
	if err := g.Model(&model.Transaction{}).Where("id = ?", pendingRowID).Updates(map[string]any{
		"category_id": groceries.ID, "categorization_method": "manual", "categorization_rule_id": nil, "reviewed_at": manualAt,
	}).Error; err != nil {
		t.Fatalf("manual edit posted row: %v", err)
	}
	syncNow("after manual")
	afterManual := rowByPlaidID(postedID)
	if afterManual.ID != pendingRowID || afterManual.CategoryID == nil || *afterManual.CategoryID != groceries.ID ||
		afterManual.CategorizationMethod == nil || *afterManual.CategorizationMethod != "manual" ||
		afterManual.ReviewedAt == nil || !afterManual.ReviewedAt.Equal(manualAt) {
		t.Fatalf("manual choice overwritten by sync: %+v", afterManual)
	}
}
