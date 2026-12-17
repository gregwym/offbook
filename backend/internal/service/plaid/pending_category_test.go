package plaid_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

type pendingCategoryEnv struct {
	t            *testing.T
	g            *gorm.DB
	uid          int64
	acct         *model.Account
	svc          *plaidsvc.Service
	organizer    *service.CategorizationRuleService
	itemID       string
	plaidAcctID  string
	requestCount int32
}

func pcResponse(cursor string, added, modified, removed []map[string]any) map[string]any {
	if added == nil {
		added = []map[string]any{}
	}
	if modified == nil {
		modified = []map[string]any{}
	}
	if removed == nil {
		removed = []map[string]any{}
	}
	return map[string]any{"added": added, "modified": modified, "removed": removed, "has_more": false, "request_id": "req", "next_cursor": cursor}
}

func pcTxn(plaidAcctID, id string, amount float64, date, name string, pending bool, pendingID string) map[string]any {
	tx := map[string]any{
		"transaction_id": id, "account_id": plaidAcctID, "amount": amount,
		"iso_currency_code": "USD", "name": name, "merchant_name": name,
		"date": date, "pending": pending,
		"personal_finance_category": map[string]any{
			"primary": "GENERAL_MERCHANDISE", "detailed": "GENERAL_MERCHANDISE_CONVENIENCE_STORES", "confidence_level": "LOW",
		},
	}
	if pendingID != "" {
		tx["pending_transaction_id"] = pendingID
	}
	return tx
}

func newPendingCategoryEnv(t *testing.T, plaidAcctID, itemID string, script func(n int32) map[string]any) *pendingCategoryEnv {
	t.Helper()
	g := openPlaidTestDB(t)
	uid := seedPlaidTestUser(t, g)
	usdID := testutil.LookupUSDAssetID(t, g)
	acct := &model.Account{
		UserID: uid, Name: "Pending Category Checking", InstitutionSlug: "ins_test",
		AccountType: "checking", PrimaryQuoteAssetID: usdID,
		PlaidAccountID: ptr(plaidAcctID), IsActive: true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	env := &pendingCategoryEnv{t: t, g: g, uid: uid, acct: acct, itemID: itemID, plaidAcctID: plaidAcctID}
	t.Cleanup(func() {
		g.Exec("DELETE FROM rule_apply_runs WHERE user_id = ?", uid)
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.TransactionSplit{})
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.Transaction{})
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.CategorizationRule{})
	})
	mux := http.NewServeMux()
	mux.HandleFunc("/transactions/sync", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		n := atomic.AddInt32(&env.requestCount, 1)
		resp := script(n)
		if resp == nil {
			resp = pcResponse("idle", nil, nil, nil)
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
	env.svc = plaidsvc.NewService(client, box, itemRepo, acctRepo, txRepo, repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), piiSvc, nil, g).WithRuleRepo(repository.NewCategorizationRuleRepository(g))
	env.organizer = service.NewCategorizationRuleService(repository.NewCategorizationRuleRepository(g), repository.NewCategoryRepository(g)).
		WithBulkApply(txRepo, g).WithAccounts(acctRepo)
	return env
}

func (e *pendingCategoryEnv) sync() {
	e.t.Helper()
	if _, err := e.svc.SyncTransactions(context.Background(), e.uid, e.itemID); err != nil {
		e.t.Fatalf("sync #%d: %v", atomic.LoadInt32(&e.requestCount), err)
	}
}

func (e *pendingCategoryEnv) rowByPlaidID(plaidID string) *model.Transaction {
	e.t.Helper()
	var row model.Transaction
	if err := e.g.Where("user_id = ? AND plaid_transaction_id = ?", e.uid, plaidID).First(&row).Error; err != nil {
		e.t.Fatalf("load plaid row %s: %v", plaidID, err)
	}
	return &row
}

func (e *pendingCategoryEnv) row(id int64) *model.Transaction {
	e.t.Helper()
	row, err := repository.NewTransactionRepository(e.g).GetByID(context.Background(), e.uid, id)
	if err != nil {
		e.t.Fatalf("load row %d: %v", id, err)
	}
	return row
}

func (e *pendingCategoryEnv) livePlaidRows() []model.Transaction {
	e.t.Helper()
	var rows []model.Transaction
	if err := e.g.Where("user_id = ? AND source = 'plaid'", e.uid).Find(&rows).Error; err != nil {
		e.t.Fatalf("list plaid rows: %v", err)
	}
	return rows
}

func (e *pendingCategoryEnv) ledgerSum() decimal.Decimal {
	e.t.Helper()
	var sum decimal.Decimal
	if err := e.g.Model(&model.Transaction{}).Where("user_id = ? AND account_id = ? AND kind = ?", e.uid, e.acct.ID, model.KindFlow).
		Select("COALESCE(SUM(amount), 0)").Scan(&sum).Error; err != nil {
		e.t.Fatalf("sum ledger: %v", err)
	}
	return sum
}

func (e *pendingCategoryEnv) needsReviewTotal() int64 {
	e.t.Helper()
	_, total, err := repository.NewTransactionRepository(e.g).List(context.Background(), e.uid, repository.TransactionFilter{Reviewed: new(false), Limit: 100})
	if err != nil {
		e.t.Fatalf("list needs review: %v", err)
	}
	return total
}

func (e *pendingCategoryEnv) preview() service.ApplyResult {
	e.t.Helper()
	p, err := e.organizer.Preview(context.Background(), e.uid, "organize")
	if err != nil {
		e.t.Fatalf("organizer preview: %v", err)
	}
	return p
}

func (e *pendingCategoryEnv) groupFor(res service.ApplyResult, merchant string) (service.PatternGroup, bool) {
	for _, g := range res.Groups {
		if strings.EqualFold(g.Merchant, strings.ToUpper(merchant)) {
			return g, true
		}
	}
	return service.PatternGroup{}, false
}

func (e *pendingCategoryEnv) category(slug string) int64 {
	e.t.Helper()
	var c model.Category
	if err := e.g.Where("slug = ?", slug).First(&c).Error; err != nil {
		e.t.Fatalf("load category %q: %v", slug, err)
	}
	return c.ID
}

func (e *pendingCategoryEnv) addRule(pattern string, categoryID int64, amountMin int64) *model.CategorizationRule {
	e.t.Helper()
	v := decimal.NewFromInt(amountMin)
	rule := &model.CategorizationRule{
		UserID: e.uid, Pattern: pattern, MatchType: "contains", AmountMin: &v,
		CategoryID: &categoryID, Priority: 50, IsActive: true,
	}
	if err := e.g.Create(rule).Error; err != nil {
		e.t.Fatalf("seed rule: %v", err)
	}
	return rule
}

// #977: pending -> posted keeps one row for both same-ID updates and linked
// replacements, including a row acknowledged while pending. Once posted it
// can still receive a category decision or suggestion from the real organizer
// preview without duplicates, repeated charges or overwritten manual choices.
func TestPendingCategorySameIDReviewedAndRepeatedSync(t *testing.T) {
	const acctID, itemID = "pacct-pc-1", "item-pc-1"
	posted := func() map[string]any {
		return pcTxn(acctID, "pc-same-1", 32.00, "2026-06-02", "JUNIPER FERRY", false, "")
	}
	env := newPendingCategoryEnv(t, acctID, itemID, func(n int32) map[string]any {
		switch n {
		case 1:
			return pcResponse("c1", []map[string]any{pcTxn(acctID, "pc-same-1", 31.00, "2026-06-01", "JUNIPER FERRY", true, "")}, nil, nil)
		case 2:
			return pcResponse("c2", nil, []map[string]any{posted()}, nil)
		default:
			return pcResponse("c3", nil, []map[string]any{posted()}, nil)
		}
	})

	env.sync()
	pending := env.rowByPlaidID("pc-same-1")
	if !pending.Pending || pending.CategoryID != nil || pending.CategorizationMethod != nil || pending.ReviewedAt != nil {
		t.Fatalf("pending row state: %+v", pending)
	}
	pendingID := pending.ID
	// Review-only acknowledgement while pending, never categorized.
	p1 := env.preview()
	ackGroup, ok := env.groupFor(p1, "JUNIPER FERRY")
	if !ok || !ackGroup.ReviewOnly || ackGroup.Status != "Pending" || ackGroup.FromID != 0 || ackGroup.Unreviewed != 1 {
		t.Fatalf("pending review-only group: %+v groups=%+v", ackGroup, p1.Groups)
	}
	ackResult, err := env.organizer.Organize(context.Background(), env.uid, false, service.PatternRequest{Selected: []string{ackGroup.Key}})
	if err != nil || ackResult.MarkedReviewed != 1 || ackResult.Recategorized != 0 {
		t.Fatalf("review-only acknowledge while pending: %+v %v", ackResult, err)
	}
	ackRow := env.row(pendingID)
	if ackRow.ReviewedAt == nil || ackRow.CategoryID != nil || !ackRow.Pending {
		t.Fatalf("review-only acknowledged pending row: %+v", ackRow)
	}
	reviewedAt := *ackRow.ReviewedAt

	env.sync()
	got := env.rowByPlaidID("pc-same-1")
	if got.ID != pendingID || got.Pending || !got.Amount.Equal(decimal.NewFromInt(-32)) {
		t.Fatalf("same-ID posting must keep one posted row: %+v", got)
	}
	if got.CategoryID != nil || got.CategorizationMethod != nil || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
		t.Fatalf("reviewed-but-uncategorized state after same-ID posting: %+v", got)
	}
	if rows := env.livePlaidRows(); len(rows) != 1 || !env.ledgerSum().Equal(decimal.NewFromInt(-32)) {
		t.Fatalf("live rows=%d sum=%s, want one row and -32", len(rows), env.ledgerSum())
	}

	p := env.preview()
	g, ok := env.groupFor(p, "JUNIPER FERRY")
	if !ok || !g.Review || g.ReviewOnly || g.FromID != 0 || g.To != "Uncategorized" || g.Count != 1 || g.Unreviewed != 0 || !g.NoSuggestion {
		t.Fatalf("posted reviewed row must be a category decision in organizer, got %+v groups=%+v", g, p.Groups)
	}
	groceries := env.category("groceries")
	res, err := env.organizer.Organize(context.Background(), env.uid, false, service.PatternRequest{
		Selected: []string{g.Key}, Choices: map[string]int64{g.Key: groceries},
	})
	if err != nil || res.Updated != 1 || res.Recategorized != 1 || res.MarkedReviewed != 0 {
		t.Fatalf("apply category to posted acknowledged row: %+v %v", res, err)
	}
	got = env.row(pendingID)
	if valueInt64PC(got.CategoryID) != groceries || valueStringPC(got.CategorizationMethod) != "manual" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
		t.Fatalf("manual category on posted acknowledged row: %+v", got)
	}

	// Repeated sync is idempotent and never overwrites the explicit choice.
	env.sync()
	got = env.row(pendingID)
	if got.Pending || valueInt64PC(got.CategoryID) != groceries || valueStringPC(got.CategorizationMethod) != "manual" ||
		got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) || !got.Amount.Equal(decimal.NewFromInt(-32)) {
		t.Fatalf("repeat sync changed posted row: %+v", got)
	}
	if rows := env.livePlaidRows(); len(rows) != 1 || !env.ledgerSum().Equal(decimal.NewFromInt(-32)) {
		t.Fatalf("after repeat: live rows=%d sum=%s, want one row and -32", len(rows), env.ledgerSum())
	}
	if next := env.preview(); len(next.Groups) != 0 || next.Inbox == nil || next.Inbox.Total != 0 {
		t.Fatalf("categorized row reopened after repeat sync: %+v", next)
	}
}

func TestPendingCategoryLinkedIDReviewedFromOrganizer(t *testing.T) {
	const acctID, itemID = "pacct-pc-2", "item-pc-2"
	env := newPendingCategoryEnv(t, acctID, itemID, func(n int32) map[string]any {
		switch n {
		case 1:
			return pcResponse("c1", []map[string]any{pcTxn(acctID, "pc-hold-2", 45.00, "2026-06-03", "MARIGOLD PRESS", true, "")}, nil, nil)
		case 2:
			return pcResponse("c2", []map[string]any{pcTxn(acctID, "pc-post-2", 47.00, "2026-06-04", "MARIGOLD PRESS", false, "pc-hold-2")},
				nil, []map[string]any{{"transaction_id": "pc-hold-2"}})
		default:
			return pcResponse("c3", nil, []map[string]any{pcTxn(acctID, "pc-post-2", 47.00, "2026-06-04", "MARIGOLD PRESS", false, "pc-hold-2")}, nil)
		}
	})
	env.sync()
	pending := env.rowByPlaidID("pc-hold-2")
	pendingID := pending.ID
	p1 := env.preview()
	pendingGroup, ok := env.groupFor(p1, "MARIGOLD PRESS")
	if !ok || !pendingGroup.ReviewOnly || pendingGroup.Status != "Pending" || pendingGroup.FromID != 0 || pendingGroup.Unreviewed != 1 {
		t.Fatalf("pending review-only group: %+v groups=%+v", pendingGroup, p1.Groups)
	}
	mark, err := env.organizer.Organize(context.Background(), env.uid, false, service.PatternRequest{Selected: []string{pendingGroup.Key}})
	if err != nil || mark.MarkedReviewed != 1 || mark.Recategorized != 0 {
		t.Fatalf("review-only apply while pending: %+v %v", mark, err)
	}
	ack := env.row(pendingID)
	if ack.ReviewedAt == nil || ack.CategoryID != nil || !ack.Pending {
		t.Fatalf("acknowledged pending row: %+v", ack)
	}
	ackTime := *ack.ReviewedAt

	env.sync()
	posted := env.rowByPlaidID("pc-post-2")
	if posted.ID != pendingID || posted.Pending || !posted.Amount.Equal(decimal.NewFromInt(-47)) {
		t.Fatalf("linked posting did not adopt pending row: %+v", posted)
	}
	if posted.CategoryID != nil || posted.CategorizationMethod != nil || posted.ReviewedAt == nil || !posted.ReviewedAt.Equal(ackTime) {
		t.Fatalf("linked posting changed acknowledgement: %+v", posted)
	}
	if rows := env.livePlaidRows(); len(rows) != 1 || !env.ledgerSum().Equal(decimal.NewFromInt(-47)) {
		t.Fatalf("live rows=%d sum=%s, want one row and -47", len(rows), env.ledgerSum())
	}

	p2 := env.preview()
	g, ok := env.groupFor(p2, "MARIGOLD PRESS")
	if !ok || !g.Review || g.ReviewOnly || g.FromID != 0 || g.From != "Uncategorized" || g.To != "Uncategorized" || g.Unreviewed != 0 || g.Count != 1 {
		t.Fatalf("linked posted acknowledged row missing from organizer decision: %+v groups=%+v", g, p2.Groups)
	}
	shopping := env.category("shopping")
	res, err := env.organizer.Organize(context.Background(), env.uid, false, service.PatternRequest{
		Selected: []string{g.Key}, Choices: map[string]int64{g.Key: shopping},
	})
	if err != nil || res.Updated != 1 || res.Recategorized != 1 || res.MarkedReviewed != 0 {
		t.Fatalf("choose category after linked posting: %+v %v", res, err)
	}
	got := env.row(pendingID)
	if valueInt64PC(got.CategoryID) != shopping || valueStringPC(got.CategorizationMethod) != "manual" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(ackTime) {
		t.Fatalf("linked posted row after choice: %+v", got)
	}

	env.sync()
	got = env.row(pendingID)
	if valueInt64PC(got.CategoryID) != shopping || valueStringPC(got.CategorizationMethod) != "manual" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(ackTime) {
		t.Fatalf("repeat sync overwrote linked posted choice: %+v", got)
	}
	if rows := env.livePlaidRows(); len(rows) != 1 || !env.ledgerSum().Equal(decimal.NewFromInt(-47)) {
		t.Fatalf("after repeat: live rows=%d sum=%s, want one row and -47", len(rows), env.ledgerSum())
	}
}

func TestPendingCategoryUnreviewedPostsToDecision(t *testing.T) {
	const acctID, itemID = "pacct-pc-3", "item-pc-3"
	env := newPendingCategoryEnv(t, acctID, itemID, func(n int32) map[string]any {
		switch n {
		case 1:
			return pcResponse("c1", []map[string]any{pcTxn(acctID, "pc-hold-3", 52.00, "2026-06-05", "COPPER FINCH", true, "")}, nil, nil)
		case 2:
			return pcResponse("c2", []map[string]any{pcTxn(acctID, "pc-post-3", 54.00, "2026-06-06", "COPPER FINCH", false, "pc-hold-3")},
				nil, []map[string]any{{"transaction_id": "pc-hold-3"}})
		default:
			return pcResponse("c3", nil, []map[string]any{pcTxn(acctID, "pc-post-3", 54.00, "2026-06-06", "COPPER FINCH", false, "pc-hold-3")}, nil)
		}
	})
	env.sync()
	pending := env.rowByPlaidID("pc-hold-3")
	pendingID := pending.ID
	if pending.ReviewedAt != nil || pending.CategoryID != nil || !pending.Pending {
		t.Fatalf("unreviewed pending row: %+v", pending)
	}
	// Leaving the pending review-only row unchecked writes nothing.
	p1 := env.preview()
	g1, ok := env.groupFor(p1, "COPPER FINCH")
	if !ok || !g1.ReviewOnly || g1.Status != "Pending" || g1.Unreviewed != 1 {
		t.Fatalf("pending group before posting: %+v", g1)
	}
	if res, err := env.organizer.Organize(context.Background(), env.uid, false, service.PatternRequest{Selected: []string{}}); err != nil || res.Updated != 0 || res.RunID != nil {
		t.Fatalf("leaving pending unchecked wrote rows: %+v %v", res, err)
	}

	env.sync()
	posted := env.rowByPlaidID("pc-post-3")
	if posted.ID != pendingID || posted.Pending || posted.ReviewedAt != nil || posted.CategoryID != nil {
		t.Fatalf("unreviewed linked posting state: %+v", posted)
	}
	if total := env.needsReviewTotal(); total != 1 {
		t.Fatalf("unreviewed posted row Needs review total = %d, want 1", total)
	}
	p2 := env.preview()
	g2, ok := env.groupFor(p2, "COPPER FINCH")
	if !ok || !g2.Review || g2.ReviewOnly || g2.FromID != 0 || g2.Unreviewed != 1 || g2.Count != 1 {
		t.Fatalf("unreviewed posted row preview group: %+v groups=%+v", g2, p2.Groups)
	}
	groceries := env.category("groceries")
	res, err := env.organizer.Organize(context.Background(), env.uid, false, service.PatternRequest{
		Selected: []string{g2.Key}, Choices: map[string]int64{g2.Key: groceries},
	})
	if err != nil || res.MarkedReviewed != 1 || res.Recategorized != 1 || res.Updated != 1 {
		t.Fatalf("decide unreviewed posted row: %+v %v", res, err)
	}
	got := env.row(pendingID)
	if valueInt64PC(got.CategoryID) != groceries || valueStringPC(got.CategorizationMethod) != "manual" || got.ReviewedAt == nil {
		t.Fatalf("unreviewed posted row after choice: %+v", got)
	}
	env.sync()
	if rows := env.livePlaidRows(); len(rows) != 1 || !env.ledgerSum().Equal(decimal.NewFromInt(-54)) {
		t.Fatalf("after repeat: live rows=%d sum=%s, want one row and -54", len(rows), env.ledgerSum())
	}
	if got := env.row(pendingID); valueInt64PC(got.CategoryID) != groceries || valueStringPC(got.CategorizationMethod) != "manual" {
		t.Fatalf("repeat sync overwrote unreviewed-posted choice: %+v", got)
	}
}

func TestPendingCategoryPostedGetsRuleSuggestion(t *testing.T) {
	const acctID, itemID = "pacct-pc-4", "item-pc-4"
	env := newPendingCategoryEnv(t, acctID, itemID, func(n int32) map[string]any {
		switch n {
		case 1:
			return pcResponse("c1", []map[string]any{pcTxn(acctID, "pc-same-4", 28.00, "2026-06-07", "SABLE QUAY", true, "")}, nil, nil)
		default:
			return pcResponse("c2", nil, []map[string]any{pcTxn(acctID, "pc-same-4", 29.00, "2026-06-08", "SABLE QUAY", false, "")}, nil)
		}
	})
	env.sync()
	pending := env.rowByPlaidID("pc-same-4")
	pendingID := pending.ID
	p1 := env.preview()
	ackGroup, ok := env.groupFor(p1, "SABLE QUAY")
	if !ok || !ackGroup.ReviewOnly || ackGroup.Status != "Pending" || ackGroup.FromID != 0 {
		t.Fatalf("pending review-only group: %+v groups=%+v", ackGroup, p1.Groups)
	}
	ackResult, err := env.organizer.Organize(context.Background(), env.uid, false, service.PatternRequest{Selected: []string{ackGroup.Key}})
	if err != nil || ackResult.MarkedReviewed != 1 || ackResult.Recategorized != 0 {
		t.Fatalf("review-only acknowledge while pending: %+v %v", ackResult, err)
	}
	ackRow := env.row(pendingID)
	if ackRow.ReviewedAt == nil || ackRow.CategoryID != nil || !ackRow.Pending {
		t.Fatalf("review-only acknowledged pending row: %+v", ackRow)
	}
	reviewedAt := *ackRow.ReviewedAt
	env.sync()
	got := env.rowByPlaidID("pc-same-4")
	if got.ID != pendingID || got.Pending || got.CategoryID != nil || got.CategorizationMethod != nil || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
		t.Fatalf("posted acknowledged row state: %+v", got)
	}

	// A rule added later is a ready suggestion in the real organizer preview,
	// not an automatic overwrite before the owner applies it.
	groceries := env.category("groceries")
	env.addRule("SABLE QUAY", groceries, 0)
	p := env.preview()
	g, ok := env.groupFor(p, "SABLE QUAY")
	if !ok || g.Review || g.ReviewOnly || g.FromID != 0 || g.To != "Groceries" || !g.ChangesCategory || g.Count != 1 || g.Unreviewed != 0 {
		t.Fatalf("rule suggestion group for posted acknowledged row: %+v groups=%+v", g, p.Groups)
	}
	if got := env.row(pendingID); got.CategoryID != nil {
		t.Fatalf("preview wrote suggestion into ledger: %+v", got)
	}
	res, err := env.organizer.Organize(context.Background(), env.uid, false, service.PatternRequest{Selected: []string{g.Key}})
	if err != nil || res.Updated != 1 || res.Recategorized != 1 || res.MarkedReviewed != 0 {
		t.Fatalf("apply rule suggestion: %+v %v", res, err)
	}
	got = env.row(pendingID)
	if valueInt64PC(got.CategoryID) != groceries || valueStringPC(got.CategorizationMethod) != "rule" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(reviewedAt) {
		t.Fatalf("posted acknowledged row after rule suggestion: %+v", got)
	}
	if rows := env.livePlaidRows(); len(rows) != 1 || !env.ledgerSum().Equal(decimal.NewFromInt(-29)) {
		t.Fatalf("live rows=%d sum=%s, want one row and -29", len(rows), env.ledgerSum())
	}
}

func TestPendingCategoryManualChoicePreserved(t *testing.T) {
	for _, tc := range []struct {
		name string
		// linked uses removed + added with pending_transaction_id; same uses
		// a modified entry with the pending transaction ID.
		linked bool
	}{
		{name: "same_id", linked: false},
		{name: "linked_id", linked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			acctID, itemID := "pacct-pc-5-"+tc.name, "item-pc-5-"+tc.name
			pendingID := "pc-hold-5-" + tc.name
			postedID := pendingID
			if tc.linked {
				postedID = "pc-post-5-" + tc.name
			}
			env := newPendingCategoryEnv(t, acctID, itemID, func(n int32) map[string]any {
				if n == 1 {
					return pcResponse("c1", []map[string]any{pcTxn(acctID, pendingID, 22.00, "2026-06-09", "BASIL MARKET", true, "")}, nil, nil)
				}
				if !tc.linked {
					return pcResponse("c2", nil, []map[string]any{pcTxn(acctID, postedID, 24.00, "2026-06-10", "BASIL MARKET", false, "")}, nil)
				}
				if n == 2 {
					return pcResponse("c2", []map[string]any{pcTxn(acctID, postedID, 24.00, "2026-06-10", "BASIL MARKET", false, pendingID)},
						nil, []map[string]any{{"transaction_id": pendingID}})
				}
				return pcResponse("c3", nil, []map[string]any{pcTxn(acctID, postedID, 24.00, "2026-06-10", "BASIL MARKET", false, pendingID)}, nil)
			})
			// The rule only matches the posted amount, so the pending row starts uncategorized.
			travel := env.category("travel")
			env.addRule("BASIL MARKET", travel, 23)
			env.sync()
			pending := env.rowByPlaidID(pendingID)
			if !pending.Pending || pending.CategoryID != nil {
				t.Fatalf("pending row should start uncategorized: %+v", pending)
			}
			localID := pending.ID
			if dec, _ := decimal.NewFromString("-22"); !pending.Amount.Equal(dec) {
				t.Fatalf("pending amount = %s", pending.Amount)
			}
			// The owner picks a category from the existing transaction editor while waiting.
			groceries := env.category("groceries")
			now := time.Now().UTC().Truncate(time.Second)
			if err := env.g.Model(&model.Transaction{}).Where("id = ?", localID).Updates(map[string]any{
				"category_id": groceries, "categorization_method": "manual", "categorization_rule_id": nil, "reviewed_at": now,
			}).Error; err != nil {
				t.Fatalf("manual edit pending row: %v", err)
			}
			env.sync()
			got := env.rowByPlaidID(postedID)
			if got.ID != localID || got.Pending || !got.Amount.Equal(decimal.NewFromInt(-24)) {
				t.Fatalf("posting did not adopt row: %+v", got)
			}
			if valueInt64PC(got.CategoryID) != groceries || valueStringPC(got.CategorizationMethod) != "manual" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(now) {
				t.Fatalf("manual choice overwritten on posting: %+v", got)
			}
			if rows := env.livePlaidRows(); len(rows) != 1 || !env.ledgerSum().Equal(decimal.NewFromInt(-24)) {
				t.Fatalf("live rows=%d sum=%s, want one row and -24", len(rows), env.ledgerSum())
			}
			if next := env.preview(); len(next.Groups) != 0 {
				t.Fatalf("manual choice reopened in organizer: %+v", next.Groups)
			}
			env.sync()
			got = env.row(localID)
			if valueInt64PC(got.CategoryID) != groceries || valueStringPC(got.CategorizationMethod) != "manual" || got.ReviewedAt == nil || !got.ReviewedAt.Equal(now) {
				t.Fatalf("repeat sync overwrote manual choice: %+v", got)
			}
			if rows := env.livePlaidRows(); len(rows) != 1 || !env.ledgerSum().Equal(decimal.NewFromInt(-24)) {
				t.Fatalf("after repeat: live rows=%d sum=%s, want one row and -24", len(rows), env.ledgerSum())
			}
		})
	}
}

func TestPendingCategorySplitProtected(t *testing.T) {
	const acctID, itemID = "pacct-pc-6", "item-pc-6"
	env := newPendingCategoryEnv(t, acctID, itemID, func(n int32) map[string]any {
		switch n {
		case 1:
			return pcResponse("c1", []map[string]any{pcTxn(acctID, "pc-hold-6", 50.00, "2026-06-11", "WILLOW DINER", true, "")}, nil, nil)
		case 2:
			return pcResponse("c2", []map[string]any{pcTxn(acctID, "pc-post-6", 52.00, "2026-06-12", "WILLOW DINER", false, "pc-hold-6")},
				nil, []map[string]any{{"transaction_id": "pc-hold-6"}})
		default:
			return pcResponse("c3", nil, []map[string]any{pcTxn(acctID, "pc-post-6", 52.00, "2026-06-12", "WILLOW DINER", false, "pc-hold-6")}, nil)
		}
	})
	// A rule for the posted amount must not run on a split row.
	travel := env.category("travel")
	env.addRule("WILLOW DINER", travel, 51)
	env.sync()
	pending := env.rowByPlaidID("pc-hold-6")
	localID := pending.ID
	groceries := env.category("groceries")
	txs := repository.NewTransactionRepository(env.g)
	if err := txs.ReplaceSplits(context.Background(), env.uid, localID, []model.TransactionSplit{
		{CategoryID: &groceries, Amount: decimal.NewFromInt(-20)},
		{CategoryID: &groceries, Amount: decimal.NewFromInt(-30)},
	}); err != nil {
		t.Fatalf("seed splits: %v", err)
	}
	before := env.row(localID)
	if len(before.Splits) != 2 {
		t.Fatalf("split fixture: %+v", before.Splits)
	}
	p1 := env.preview()
	g1, ok := env.groupFor(p1, "WILLOW DINER")
	if !ok || !g1.ReviewOnly || g1.Status != "Pending · Split" || g1.FromID != 0 || g1.Unreviewed != 1 {
		t.Fatalf("pending split preview group: %+v groups=%+v", g1, p1.Groups)
	}

	env.sync()
	postedRow := env.rowByPlaidID("pc-post-6")
	if postedRow.ID != localID || postedRow.Pending || !postedRow.Amount.Equal(decimal.NewFromInt(-52)) {
		t.Fatalf("linked posting did not adopt split row: %+v", postedRow)
	}
	posted := env.row(localID)
	if len(posted.Splits) != 2 {
		t.Fatalf("split lines lost on posting: %+v", posted.Splits)
	}
	for i, want := range []struct {
		amount   int64
		category int64
	}{{-20, groceries}, {-30, groceries}} {
		gotSplit := posted.Splits[i]
		if valueInt64PC(gotSplit.CategoryID) != want.category || !gotSplit.Amount.Equal(decimal.NewFromInt(want.amount)) {
			t.Fatalf("split %d changed: want -%d category %d, got %+v", i, -want.amount, want.category, gotSplit)
		}
	}
	if posted.CategoryID != nil || posted.CategorizationMethod != nil {
		t.Fatalf("rule/mapping applied to a split row: %+v", posted)
	}
	if rows := env.livePlaidRows(); len(rows) != 1 || !env.ledgerSum().Equal(decimal.NewFromInt(-52)) {
		t.Fatalf("live rows=%d sum=%s, want one row and -52", len(rows), env.ledgerSum())
	}
	p2 := env.preview()
	g2, ok := env.groupFor(p2, "WILLOW DINER")
	if !ok || !g2.ReviewOnly || g2.Status != "Split" || g2.Unreviewed != 1 || g2.FromID != 0 {
		t.Fatalf("posted split preview group: %+v groups=%+v", g2, p2.Groups)
	}
	mark, err := env.organizer.Organize(context.Background(), env.uid, false, service.PatternRequest{Selected: []string{g2.Key}})
	if err != nil || mark.MarkedReviewed != 1 || mark.Recategorized != 0 {
		t.Fatalf("review-only apply for posted split row: %+v %v", mark, err)
	}
	after := env.row(localID)
	if after.ReviewedAt == nil || after.CategoryID != nil || after.CategorizationMethod != nil || len(after.Splits) != 2 {
		t.Fatalf("review-only apply changed posted split row: %+v", after)
	}
	for i, want := range []struct {
		amount   int64
		category int64
	}{{-20, groceries}, {-30, groceries}} {
		gotSplit := after.Splits[i]
		if valueInt64PC(gotSplit.CategoryID) != want.category || !gotSplit.Amount.Equal(decimal.NewFromInt(want.amount)) {
			t.Fatalf("split %d changed after review-only apply: %+v", i, gotSplit)
		}
	}
	env.sync()
	if rows := env.livePlaidRows(); len(rows) != 1 || !env.ledgerSum().Equal(decimal.NewFromInt(-52)) {
		t.Fatalf("after repeat: live rows=%d sum=%s, want one row and -52", len(rows), env.ledgerSum())
	}
	afterRepeat := env.row(localID)
	if len(afterRepeat.Splits) != 2 || afterRepeat.ReviewedAt == nil || afterRepeat.CategoryID != nil {
		t.Fatalf("repeat sync changed posted split row: %+v", afterRepeat)
	}
}

func valueInt64PC(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

func valueStringPC(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}
