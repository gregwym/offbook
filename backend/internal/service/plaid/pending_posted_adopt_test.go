package plaid_test

import (
	"context"
	"encoding/json"
	"maps"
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

// Plaid often delivers pending→posted as remove(pending id) + add(posted id,
// pending_transaction_id=pending id). The posted row must adopt the pending
// row so notes, review state and splits survive, with no duplicate.
func pendingPostingFixture(t *testing.T) (*gorm.DB, int64, *model.Account, *plaidsvc.Service) {
	t.Helper()
	g := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, g)

	const plaidAcctID = "pacct-adopt-1"
	acct := &model.Account{
		UserID: userID, Name: "Adopt Checking", InstitutionSlug: "ins_test",
		AccountType: "checking", Currency: "USD",
		PlaidAccountID: &[]string{plaidAcctID}[0], IsActive: true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.TransactionSplit{})
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.Transaction{})
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.CategorizationRule{})
		g.Unscoped().Delete(&model.Account{}, acct.ID)
	})

	var calls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/transactions/sync", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"added": []any{}, "modified": []any{}, "removed": []any{}, "has_more": false, "request_id": "r"}
		switch n := atomic.AddInt32(&calls, 1); n {
		case 1:
			resp["added"] = []map[string]any{{
				"transaction_id": "ptx-pending", "account_id": plaidAcctID, "amount": 40.00,
				"iso_currency_code": "USD", "name": "Corner Cafe", "date": "2026-10-10", "pending": true,
			}}
			resp["next_cursor"] = "c1"
		case 2:
			resp["added"] = []map[string]any{{
				"transaction_id": "ptx-posted", "pending_transaction_id": "ptx-pending", "account_id": plaidAcctID,
				"amount": 46.00, "iso_currency_code": "USD", "name": "Corner Cafe", "date": "2026-10-11", "pending": false,
			}}
			resp["removed"] = []map[string]any{{"transaction_id": "ptx-pending"}}
			resp["next_cursor"] = "c2"
		case 4, 5, 6, 7, 8, 9:
			event := "modified"
			if n == 4 {
				event = "added"
			}
			amount := 46
			if n == 6 {
				amount = 47
			}
			posted := map[string]any{
				"transaction_id": "ptx-posted", "pending_transaction_id": "ptx-pending", "account_id": plaidAcctID,
				"amount": amount, "iso_currency_code": "USD", "name": "Corner Cafe", "date": "2026-10-11", "pending": false,
				"original_description": "fixture bank text",
			}
			resp[event] = []map[string]any{posted}
			if n >= 8 {
				correction := maps.Clone(posted)
				correction["amount"] = 47
				if n == 9 {
					delete(posted, "original_description")
				}
				resp[event] = []map[string]any{correction, posted}
			}
			resp["next_cursor"] = "later"
		case 10:
			resp["modified"] = []map[string]any{{
				"transaction_id": "ptx-posted", "account_id": plaidAcctID, "amount": 48,
				"iso_currency_code": "USD", "name": "Corner Cafe", "date": "2026-10-11", "pending": false,
			}}
			resp["has_more"] = true
			resp["next_cursor"] = "correction"
		case 11:
			resp["removed"] = []map[string]any{{"transaction_id": "ptx-posted", "account_id": plaidAcctID}}
			resp["next_cursor"] = "cancelled"
		default:
			resp["next_cursor"] = "c2"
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
		UserID: userID, PlaidItemID: "item-adopt-1", AccessTokenEnc: enc, Status: "active",
	}); err != nil {
		t.Fatalf("seed item: %v", err)
	}
	svc := plaidsvc.NewService(client, box, itemRepo, acctRepo, txRepo, repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), piiSvc, nil, g)

	return g, userID, acct, svc
}

func TestService_SyncTransactions_PostedAdoptsPendingFirstRule(t *testing.T) {
	g, uid, _, svc := pendingPostingFixture(t)
	var cat model.Category
	if err := g.Where("slug = ?", "groceries").First(&cat).Error; err != nil {
		t.Fatal(err)
	}
	rule := model.CategorizationRule{UserID: uid, Pattern: "Corner Cafe", MatchType: "contains", AmountMin: new(decimal.NewFromInt(45)), CategoryID: &cat.ID, AddTags: model.Tags{"cafe"}, IsActive: true}
	if err := g.Create(&rule).Error; err != nil {
		t.Fatal(err)
	}
	svc.WithRuleRepo(repository.NewCategorizationRuleRepository(g))
	var id int64
	for i := range 3 {
		if _, err := svc.SyncTransactions(t.Context(), uid, "item-adopt-1"); err != nil {
			t.Fatal(err)
		}
		var rows []model.Transaction
		if err := g.Where("user_id=? AND source='plaid'", uid).Find(&rows).Error; err != nil || len(rows) != 1 {
			t.Fatalf("sync %d: %d rows, %v", i, len(rows), err)
		}
		row := rows[0]
		if i == 0 {
			if !row.Pending || row.CategoryID != nil || row.ReviewedAt != nil || len(row.Tags) != 0 {
				t.Fatal("pending matched the rule too early")
			}
			id = row.ID
			continue
		}
		if row.ID != id || row.Pending || !row.Amount.Equal(decimal.NewFromInt(-46)) ||
			row.CategoryID == nil || *row.CategoryID != cat.ID ||
			row.CategorizationRuleID == nil || *row.CategorizationRuleID != rule.ID ||
			row.ReviewedAt == nil || len(row.Tags) != 1 || row.Tags[0] != "cafe" {
			t.Fatalf("posted sync %d: id=%d amount=%s category=%v review=%v tags=%v", i, row.ID, row.Amount, row.CategoryID, row.ReviewedAt, row.Tags)
		}
	}
}

func TestService_SyncTransactions_PostedAdoptsPendingRow(t *testing.T) {
	g, userID, acct, svc := pendingPostingFixture(t)
	if _, err := svc.SyncTransactions(context.Background(), userID, "item-adopt-1"); err != nil {
		t.Fatalf("sync #1: %v", err)
	}

	// User edits the pending row: category, note, reviewed, hidden, and a
	// two-way split.
	var pending model.Transaction
	if err := g.Where("user_id = ? AND plaid_transaction_id = ?", userID, "ptx-pending").First(&pending).Error; err != nil {
		t.Fatalf("fetch pending: %v", err)
	}
	if !pending.Pending {
		t.Fatal("pending = false after syncing a Plaid pending row (#513)")
	}
	var cat model.Category
	if err := g.Where("slug = ?", "groceries").First(&cat).Error; err != nil {
		t.Fatalf("seeded category: %v", err)
	}
	now := time.Now().UTC()
	note := "team lunch"
	if err := g.Model(&model.Transaction{}).Where("id = ?", pending.ID).
		Updates(map[string]any{
			"tags": model.Tags{"team"}, "notes": note, "reviewed_at": now, "hidden_at": now,
			"category_id": cat.ID, "categorization_method": "manual",
		}).Error; err != nil {
		t.Fatalf("edit pending: %v", err)
	}
	for _, amt := range []string{"-25", "-15"} {
		d, _ := decimal.NewFromString(amt)
		if err := g.Create(&model.TransactionSplit{TransactionID: pending.ID, UserID: userID, Amount: d}).Error; err != nil {
			t.Fatalf("seed split: %v", err)
		}
	}

	if _, err := svc.SyncTransactions(context.Background(), userID, "item-adopt-1"); err != nil {
		t.Fatalf("sync #2: %v", err)
	}

	var rows []model.Transaction
	if err := g.Where("user_id = ? AND source = 'plaid'", userID).Find(&rows).Error; err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("live plaid rows = %d, want 1 (adopted, no duplicate)", len(rows))
	}
	got := rows[0]
	if got.ID != pending.ID {
		t.Errorf("row id = %d, want adopted pending id %d", got.ID, pending.ID)
	}
	if got.PlaidTransactionID == nil || *got.PlaidTransactionID != "ptx-posted" {
		t.Errorf("plaid_transaction_id = %v, want ptx-posted", got.PlaidTransactionID)
	}
	if !got.Amount.Equal(decimal.NewFromInt(-46)) {
		t.Errorf("amount = %s, want -46 (bank-posted)", got.Amount)
	}
	if len(got.Tags) != 1 || got.Tags[0] != "team" {
		t.Errorf("tags after posting: %v", got.Tags)
	}
	if got.Notes == nil || *got.Notes != note {
		t.Errorf("notes = %v, want preserved", got.Notes)
	}
	if got.ReviewedAt == nil {
		t.Error("reviewed_at lost across pending→posted")
	}
	if got.Pending {
		t.Error("pending still true after the posted replacement adopted the row (#513)")
	}
	if got.CategoryID == nil || *got.CategoryID != cat.ID {
		t.Errorf("category_id = %v, want user's pick %d preserved", got.CategoryID, cat.ID)
	}
	if got.HiddenAt == nil {
		t.Error("hidden_at lost across pending→posted")
	}
	// Exactly-once financial effect: the ledger holds the posted amount once.
	var sum decimal.Decimal
	if err := g.Model(&model.Transaction{}).Where("user_id = ? AND account_id = ?", userID, acct.ID).
		Select("COALESCE(SUM(amount), 0)").Scan(&sum).Error; err != nil {
		t.Fatalf("sum: %v", err)
	}
	if !sum.Equal(decimal.RequireFromString("-46")) {
		t.Errorf("ledger sum = %s, want exactly -46 (no pending+posted double count)", sum)
	}
	var nSplits int64
	g.Model(&model.TransactionSplit{}).Where("transaction_id = ?", got.ID).Count(&nSplits)
	if nSplits != 2 {
		t.Errorf("splits = %d, want 2 preserved", nSplits)
	}

	// Third sync is a no-op (idempotent).
	if _, err := svc.SyncTransactions(context.Background(), userID, "item-adopt-1"); err != nil {
		t.Fatalf("sync #3: %v", err)
	}
	var n int64
	g.Model(&model.Transaction{}).Where("user_id = ? AND source = 'plaid'", userID).Count(&n)
	if n != 1 {
		t.Errorf("rows after idempotent resync = %d, want 1", n)
	}
	for i, want := range []int64{-46, -46, -47, -46, -46, -46} {
		result, err := svc.SyncTransactions(t.Context(), userID, "item-adopt-1")
		if err != nil {
			t.Fatal(err)
		}
		if i >= 4 && result.Modified != 2 {
			t.Fatalf("sync %d: expected both corrections, got %d", i+4, result.Modified)
		}
		var stored model.Transaction
		if err := g.First(&stored, got.ID).Error; err != nil || !stored.Amount.Equal(decimal.NewFromInt(want)) {
			t.Fatalf("sync %d: %v, amount %s", i+4, err, stored.Amount)
		}
		var sources []plaidsource.Row
		if err := g.Where("user_id = ? AND provider_id = ?", userID, "ptx-posted").Order("id").Find(&sources).Error; err != nil {
			t.Fatal(err)
		}
		if i < 2 {
			if !stored.UpdatedAt.Equal(got.UpdatedAt) || len(sources) != 1 || sources[0].Reason != "replaced_pending" {
				t.Fatalf("description only changed the booking or its evidence on sync %d", i+4)
			}
			text, err := repository.NewPIIRepository(g).Get(t.Context(), "plaid_source_row", sources[0].ID, "original_description")
			if err != nil || text != "fixture bank text" {
				t.Fatal("missing bank text on existing source")
			}
		} else if len(sources) != 2 {
			t.Fatalf("amount correction produced %d revisions", len(sources))
		} else if i >= 4 {
			replay, err := plaidsource.New(g).Replay(t.Context(), userID, acct.ID, "2026-10-11", "2026-10-11")
			if err != nil || len(replay) != 2 || replay[0].ID != sources[0].ID || replay[1].Event != "removed" || replay[1].ProviderID != "ptx-pending" {
				t.Fatalf("sync %d: replay lost the return to the initial amount: %v", i+4, err)
			}
		}
	}
	t.Run("correction then cancellation on the next page", func(t *testing.T) {
		result, err := svc.SyncTransactions(t.Context(), userID, "item-adopt-1")
		if err != nil {
			t.Fatal(err)
		}
		if result.Modified != 1 || result.Removed != 1 {
			t.Fatalf("modified=%d removed=%d, want one each", result.Modified, result.Removed)
		}
		var cancelled model.Transaction
		if err := g.Unscoped().First(&cancelled, got.ID).Error; err != nil {
			t.Fatal(err)
		}
		if !cancelled.DeletedAt.Valid || !cancelled.Amount.Equal(decimal.NewFromInt(-48)) {
			t.Fatalf("deleted=%v amount=%s, want cancelled after correction", cancelled.DeletedAt.Valid, cancelled.Amount)
		}
		replay, err := plaidsource.New(g).Replay(t.Context(), userID, acct.ID, "2026-10-11", "2026-10-11")
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range replay {
			if row.ProviderID == "ptx-posted" {
				if row.Event != "removed" || row.Outcome != "removed" {
					t.Fatalf("replay selected %s/%s, want removed/removed", row.Event, row.Outcome)
				}
				return
			}
		}
		t.Fatal("missing cancellation in replay")
	})
}

// #690: Plaid can remove the pending ID in one drain and add its posted
// replacement in a later one. The soft-deleted pending row must still be
// adopted, brought back live under the posted ID, with every user edit kept
// and the posted amount counted exactly once.
func TestService_SyncTransactions_PostedAdoptsPendingRemovedInEarlierSync(t *testing.T) {
	g := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, g)

	const plaidAcctID = "pacct-adopt-2"
	acct := &model.Account{
		UserID: userID, Name: "Adopt Later Checking", InstitutionSlug: "ins_test",
		AccountType: "checking", Currency: "USD",
		PlaidAccountID: &[]string{plaidAcctID}[0], IsActive: true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.TransactionSplit{})
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, acct.ID)
	})

	var calls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/transactions/sync", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"added": []any{}, "modified": []any{}, "removed": []any{}, "has_more": false, "request_id": "r"}
		switch atomic.AddInt32(&calls, 1) {
		case 1:
			resp["added"] = []map[string]any{{
				"transaction_id": "ptx2-pending", "account_id": plaidAcctID, "amount": 40.00,
				"iso_currency_code": "USD", "name": "Corner Cafe", "date": "2026-10-10", "pending": true,
			}}
			resp["next_cursor"] = "c1"
		case 2:
			resp["removed"] = []map[string]any{{"transaction_id": "ptx2-pending"}}
			resp["next_cursor"] = "c2"
		case 3:
			resp["added"] = []map[string]any{{
				"transaction_id": "ptx2-posted", "pending_transaction_id": "ptx2-pending", "account_id": plaidAcctID,
				"amount": 40.00, "iso_currency_code": "USD", "name": "Corner Cafe", "date": "2026-10-11", "pending": false,
			}}
			resp["next_cursor"] = "c3"
		default:
			resp["next_cursor"] = "c3"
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
		UserID: userID, PlaidItemID: "item-adopt-2", AccessTokenEnc: enc, Status: "active",
	}); err != nil {
		t.Fatalf("seed item: %v", err)
	}
	svc := plaidsvc.NewService(client, box, itemRepo, acctRepo, txRepo, repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), piiSvc, nil, g)
	sync := func(n int) {
		t.Helper()
		if _, err := svc.SyncTransactions(context.Background(), userID, "item-adopt-2"); err != nil {
			t.Fatalf("sync #%d: %v", n, err)
		}
	}

	sync(1)
	var pending model.Transaction
	if err := g.Where("user_id = ? AND plaid_transaction_id = ?", userID, "ptx2-pending").First(&pending).Error; err != nil {
		t.Fatalf("fetch pending: %v", err)
	}
	var cat model.Category
	if err := g.Where("slug = ?", "groceries").First(&cat).Error; err != nil {
		t.Fatalf("seeded category: %v", err)
	}
	now := time.Now().UTC()
	note := "team lunch"
	if err := g.Model(&model.Transaction{}).Where("id = ?", pending.ID).
		Updates(map[string]any{
			"notes": note, "reviewed_at": now, "hidden_at": now,
			"category_id": cat.ID, "categorization_method": "manual",
		}).Error; err != nil {
		t.Fatalf("edit pending: %v", err)
	}
	for _, amt := range []string{"-25", "-15"} {
		if err := g.Create(&model.TransactionSplit{TransactionID: pending.ID, UserID: userID, Amount: decimal.RequireFromString(amt)}).Error; err != nil {
			t.Fatalf("seed split: %v", err)
		}
	}

	sync(2) // pending removed on its own
	var live int64
	g.Model(&model.Transaction{}).Where("user_id = ? AND source = 'plaid'", userID).Count(&live)
	if live != 0 {
		t.Fatalf("live rows after pending removal = %d, want 0", live)
	}

	sync(3) // posted replacement arrives one drain later

	var rows []model.Transaction
	if err := g.Where("user_id = ? AND source = 'plaid'", userID).Find(&rows).Error; err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("live plaid rows = %d, want 1 (adopted, no duplicate)", len(rows))
	}
	got := rows[0]
	if got.ID != pending.ID {
		t.Errorf("row id = %d, want adopted pending id %d", got.ID, pending.ID)
	}
	if got.PlaidTransactionID == nil || *got.PlaidTransactionID != "ptx2-posted" {
		t.Errorf("plaid_transaction_id = %v, want ptx2-posted", got.PlaidTransactionID)
	}
	if got.Pending {
		t.Error("pending still true after the posted replacement adopted the row")
	}
	if got.Notes == nil || *got.Notes != note {
		t.Errorf("notes = %v, want preserved", got.Notes)
	}
	if got.ReviewedAt == nil {
		t.Error("reviewed_at lost across a split pending→posted drain")
	}
	if got.RestoredAfterUserDeleteAt != nil {
		t.Error("restored_after_user_delete_at set on a row Plaid (not the user) removed (#696)")
	}
	if got.HiddenAt == nil {
		t.Error("hidden_at lost across a split pending→posted drain")
	}
	if got.CategoryID == nil || *got.CategoryID != cat.ID {
		t.Errorf("category_id = %v, want user's pick %d preserved", got.CategoryID, cat.ID)
	}
	var nSplits int64
	g.Model(&model.TransactionSplit{}).Where("transaction_id = ?", got.ID).Count(&nSplits)
	if nSplits != 2 {
		t.Errorf("splits = %d, want 2 preserved", nSplits)
	}
	sumFlows := func() decimal.Decimal {
		var sum decimal.Decimal
		if err := g.Model(&model.Transaction{}).
			Where("user_id = ? AND account_id = ? AND kind = ?", userID, acct.ID, model.KindFlow).
			Select("COALESCE(SUM(amount), 0)").Scan(&sum).Error; err != nil {
			t.Fatalf("sum: %v", err)
		}
		return sum
	}
	if s := sumFlows(); !s.Equal(decimal.RequireFromString("-40")) {
		t.Errorf("flow sum = %s, want exactly -40 (posted amount once)", s)
	}

	sync(4) // idempotent
	var n int64
	g.Model(&model.Transaction{}).Where("user_id = ? AND source = 'plaid'", userID).Count(&n)
	if n != 1 {
		t.Errorf("rows after idempotent resync = %d, want 1", n)
	}
	if s := sumFlows(); !s.Equal(decimal.RequireFromString("-40")) {
		t.Errorf("flow sum after resync = %s, want -40", s)
	}
}
