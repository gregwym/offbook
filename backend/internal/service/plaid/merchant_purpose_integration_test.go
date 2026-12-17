package plaid_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

func seedPlaidPurposeHistory(t *testing.T, g *gorm.DB, uid, acctID, assetID int64, name, detailed string, category int64) *model.Transaction {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	merchantName := name
	row := &model.Transaction{
		UserID: uid, AccountID: acctID, AssetID: assetID, MerchantName: &merchantName,
		Amount: decimal.NewFromInt(-12), TransactionDate: time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
		Source: "plaid", CategoryID: &category, CategorizationMethod: new("manual"), ReviewedAt: &now,
	}
	if err := g.Create(row).Error; err != nil {
		t.Fatalf("seed history row: %v", err)
	}
	providerID := fmt.Sprintf("item-mp-hist-%d", row.ID)
	item := model.PlaidItem{UserID: uid, PlaidItemID: providerID, AccessTokenEnc: []byte("fake"), Status: "active"}
	if err := g.Create(&item).Error; err != nil {
		t.Fatalf("seed history item: %v", err)
	}
	raw := fmt.Sprintf(`{"personal_finance_category":{"primary":"GENERAL_MERCHANDISE","detailed":"%s","confidence_level":"LOW"}}`, detailed)
	source := plaidsource.Row{
		UserID: uid, PlaidItemID: item.ID, TransactionID: &row.ID, Product: "bank",
		Event: "added", ProviderID: providerID, Outcome: "booked",
		FirstSeenAt: now, LastSeenAt: now, AccountID: &acctID,
	}
	if err := plaidsource.New(g).Save(t.Context(), source, raw, ""); err != nil {
		t.Fatalf("seed history source: %v", err)
	}
	t.Cleanup(func() {
		_ = repository.NewPIIRepository(g).DeleteAll(context.Background(), "plaid_source_row", source.ID)
		g.Unscoped().Delete(&item)
	})
	return row
}

func plaidPurposeTxn(id string, amount float64, date string, pending bool, pendingID, name, detailed string) map[string]any {
	tx := map[string]any{
		"transaction_id": id, "account_id": "pacct-mp-1", "amount": amount,
		"iso_currency_code": "USD", "name": name, "merchant_name": "Tessera Market",
		"date": date, "pending": pending,
		"personal_finance_category": map[string]any{
			"primary": "GENERAL_MERCHANDISE", "detailed": detailed, "confidence_level": "LOW",
		},
	}
	if pendingID != "" {
		tx["pending_transaction_id"] = pendingID
	}
	return tx
}

// #976: the Plaid import and pending-to-posted paths already key manual
// choices by the exact bank purpose. Another purpose of the same merchant
// must not block a fresh import, adoption, repeat sync or a manual override.
func TestPlaidSyncMerchantPurpose(t *testing.T) {
	g := openPlaidTestDB(t)
	uid := seedPlaidTestUser(t, g)
	const plaidAcctID = "pacct-mp-1"
	const itemID = "item-mp-1"
	acct := &model.Account{
		UserID: uid, Name: "Purpose Checking", InstitutionSlug: "ins_test",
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
		UserID: &uid, Name: "Marketplace Finds", Slug: fmt.Sprintf("mp-plaid-finds-%d", time.Now().UnixNano()),
		ParentID: &shopping.ID,
	}
	if err := g.Create(child).Error; err != nil {
		t.Fatalf("seed child category: %v", err)
	}
	t.Cleanup(func() { g.Delete(&model.Category{}, child.ID) })
	// Two manual choices for the same fictional marketplace under different
	// bank purposes: online marketplaces (child) and department stores (Groceries).
	seedPlaidPurposeHistory(t, g, uid, acct.ID, acct.PrimaryQuoteAssetID, "Tessera Market", "GENERAL_MERCHANDISE_ONLINE_MARKETPLACES", child.ID)
	seedPlaidPurposeHistory(t, g, uid, acct.ID, acct.PrimaryQuoteAssetID, "Tessera Market", "GENERAL_MERCHANDISE_DEPARTMENT_STORES", groceries.ID)

	const online = "GENERAL_MERCHANDISE_ONLINE_MARKETPLACES"
	var calls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/transactions/sync", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"added": []any{}, "modified": []any{}, "removed": []any{}, "has_more": false, "request_id": "req"}
		switch atomic.AddInt32(&calls, 1) {
		case 1:
			resp["added"] = []any{plaidPurposeTxn("ptx-mp-fresh", 17.00, "2026-05-02", false, "", "TESSERA MARKET", online)}
			resp["next_cursor"] = "c1"
		case 2:
			resp["added"] = []any{plaidPurposeTxn("ptx-mp-hold", 23.00, "2026-05-03", true, "", "TESSERA MARKET", online)}
			resp["next_cursor"] = "c2"
		case 3:
			resp["removed"] = []any{map[string]any{"transaction_id": "ptx-mp-hold", "account_id": plaidAcctID}}
			resp["added"] = []any{plaidPurposeTxn("ptx-mp-posted", 24.00, "2026-05-04", false, "ptx-mp-hold", "TESSERA MARKET", online)}
			resp["next_cursor"] = "c3"
		case 4:
			resp["modified"] = []any{
				plaidPurposeTxn("ptx-mp-fresh", 17.00, "2026-05-02", false, "", "TESSERA MARKET #2", online),
				plaidPurposeTxn("ptx-mp-posted", 24.00, "2026-05-05", false, "ptx-mp-hold", "TESSERA MARKET #2", online),
			}
			resp["next_cursor"] = "c4"
		case 5:
			resp["modified"] = []any{
				plaidPurposeTxn("ptx-mp-fresh", 17.00, "2026-05-02", false, "", "TESSERA MARKET #3", online),
				plaidPurposeTxn("ptx-mp-posted", 24.00, "2026-05-05", false, "ptx-mp-hold", "TESSERA MARKET #3", online),
			}
			resp["next_cursor"] = "c5"
		default:
			resp["next_cursor"] = "c5"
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
	ctx := t.Context()

	byPlaidID := func(id string) *model.Transaction {
		t.Helper()
		var row model.Transaction
		if err := g.Where("user_id = ? AND plaid_transaction_id = ?", uid, id).First(&row).Error; err != nil {
			t.Fatalf("load %s: %v", id, err)
		}
		return &row
	}
	liveForItem := func() int64 {
		t.Helper()
		var n int64
		if err := g.Model(&model.Transaction{}).Where("user_id = ? AND plaid_transaction_id IN ?", uid,
			[]string{"ptx-mp-fresh", "ptx-mp-hold", "ptx-mp-posted"}).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	checkHistory := func(row *model.Transaction, stage string) {
		t.Helper()
		if row.CategoryID == nil || *row.CategoryID != child.ID || row.CategorizationMethod == nil || *row.CategorizationMethod != "history" || row.ReviewedAt == nil {
			t.Fatalf("%s: exact manual choice not applied: %+v", stage, row)
		}
	}

	// Fresh posted import inherits the exact purpose's manual child.
	if _, err := svc.SyncTransactions(ctx, uid, itemID); err != nil {
		t.Fatalf("sync fresh: %v", err)
	}
	fresh := byPlaidID("ptx-mp-fresh")
	if fresh.Pending || !fresh.Amount.Equal(decimal.NewFromInt(-17)) {
		t.Fatalf("fresh row: %+v", fresh)
	}
	checkHistory(fresh, "fresh import")
	freshID := fresh.ID

	// A pending row is held, then posted with the same id adopted.
	if _, err := svc.SyncTransactions(ctx, uid, itemID); err != nil {
		t.Fatalf("sync pending: %v", err)
	}
	hold := byPlaidID("ptx-mp-hold")
	if !hold.Pending || !hold.Amount.Equal(decimal.NewFromInt(-23)) {
		t.Fatalf("pending row: %+v", hold)
	}
	holdID := hold.ID

	if _, err := svc.SyncTransactions(ctx, uid, itemID); err != nil {
		t.Fatalf("sync posted: %v", err)
	}
	posted := byPlaidID("ptx-mp-posted")
	if posted.ID != holdID || posted.Pending || !posted.Amount.Equal(decimal.NewFromInt(-24)) {
		t.Fatalf("posted row did not adopt pending: %+v", posted)
	}
	checkHistory(posted, "pending to posted")
	if liveForItem() != 2 {
		t.Fatalf("live synced rows = %d, want 2", liveForItem())
	}
	// The pre-existing fresh row was not rewritten by another row's pending posting.
	checkHistory(byPlaidID("ptx-mp-fresh"), "fresh after pending posted")
	postedID := posted.ID

	// Repeated modified sync keeps the inherited history and stays idempotent.
	if _, err := svc.SyncTransactions(ctx, uid, itemID); err != nil {
		t.Fatalf("repeat sync: %v", err)
	}
	if got := byPlaidID("ptx-mp-fresh"); got.ID != freshID || !got.Amount.Equal(decimal.NewFromInt(-17)) {
		t.Fatalf("fresh after repeat sync: %+v", got)
	}
	checkHistory(byPlaidID("ptx-mp-fresh"), "fresh repeat sync")
	if got := byPlaidID("ptx-mp-posted"); got.ID != postedID || !got.Amount.Equal(decimal.NewFromInt(-24)) {
		t.Fatalf("posted after repeat sync: %+v", got)
	}
	checkHistory(byPlaidID("ptx-mp-posted"), "posted repeat sync")
	if liveForItem() != 2 {
		t.Fatalf("live synced rows after repeat = %d, want 2", liveForItem())
	}

	// A manual reclassification survives later modified syncs; the other row keeps history.
	manualAt := time.Now().UTC().Truncate(time.Second)
	if err := g.Model(&model.Transaction{}).Where("id = ?", freshID).Updates(map[string]any{
		"category_id": groceries.ID, "categorization_method": "manual", "categorization_rule_id": nil, "reviewed_at": manualAt,
	}).Error; err != nil {
		t.Fatalf("manual edit: %v", err)
	}
	if _, err := svc.SyncTransactions(ctx, uid, itemID); err != nil {
		t.Fatalf("sync after manual edit: %v", err)
	}
	edited := byPlaidID("ptx-mp-fresh")
	if edited.CategoryID == nil || *edited.CategoryID != groceries.ID || edited.CategorizationMethod == nil || *edited.CategorizationMethod != "manual" ||
		edited.ReviewedAt == nil || !edited.ReviewedAt.Equal(manualAt) {
		t.Fatalf("manual choice overwritten: %+v", edited)
	}
	checkHistory(byPlaidID("ptx-mp-posted"), "posted after sibling manual edit")
	if liveForItem() != 2 {
		t.Fatalf("live synced rows after manual edit sync = %d, want 2", liveForItem())
	}
}
