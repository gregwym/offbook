package plaid_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

// A rule acts on an entry once. The bank sends its own merchant name with
// every update, so the clean name is written each time, but what the owner
// takes off again (hidden, reviewed, a tag) stays off. A name typed by hand
// beats both.
func TestPlaidSync_RuleActionsAcrossUpdates(t *testing.T) {
	g := openPlaidTestDB(t)
	uid := seedPlaidTestUser(t, g)
	const bankAccount, bankID, bankName = "pacct-actions", "ptx-actions", "SQ *BLUE BOTTLE"
	acct := &model.Account{UserID: uid, Name: "Actions", InstitutionSlug: "ins_test", AccountType: "checking",
		Currency: "USD", PlaidAccountID: ptr(bankAccount), IsActive: true}
	rule := &model.CategorizationRule{UserID: uid, Pattern: "BLUE BOTTLE", MatchType: "contains", IsActive: true,
		RenameMerchant: ptr("Coffee shop"), HideMatches: true, MarkReviewed: true, AddTags: model.Tags{"work"}}
	for _, row := range []any{acct, rule} {
		if err := g.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.Transaction{})
		g.Unscoped().Delete(rule)
		g.Unscoped().Delete(acct)
	})

	event, amount, pending := "added", 6.50, true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{"added": []any{}, "modified": []any{}, "removed": []any{}, "next_cursor": "n", "has_more": false, "request_id": "r"}
		resp[event] = []map[string]any{{"transaction_id": bankID, "account_id": bankAccount, "amount": amount, "iso_currency_code": "USD",
			"name": bankName + " 123", "merchant_name": bankName, "date": "2026-05-18", "pending": pending}}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
	box, _ := crypto.NewSecretBox(newTestKey())
	items := repository.NewPlaidItemRepository(g)
	enc, _ := box.Encrypt([]byte("access-sandbox-fake"))
	if err := items.Create(t.Context(), &model.PlaidItem{UserID: uid, PlaidItemID: "item-actions", AccessTokenEnc: enc, Status: "active"}); err != nil {
		t.Fatal(err)
	}
	svc := plaidsvc.NewService(client, box, items, repository.NewAccountRepository(g), repository.NewTransactionRepository(g),
		repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), g)
	sync := func(wantAmount string) model.Transaction {
		t.Helper()
		if _, err := svc.SyncTransactions(t.Context(), uid, "item-actions"); err != nil {
			t.Fatal(err)
		}
		var row model.Transaction
		if err := g.Where("user_id = ? AND plaid_transaction_id = ?", uid, bankID).First(&row).Error; err != nil {
			t.Fatal(err)
		}
		if !row.Amount.Equal(decimal.RequireFromString(wantAmount)) {
			t.Fatalf("amount = %s, want %s", row.Amount, wantAmount)
		}
		return row
	}
	edit := func(id int64, fields map[string]any) {
		t.Helper()
		if err := g.Model(&model.Transaction{}).Where("id = ?", id).Updates(fields).Error; err != nil {
			t.Fatal(err)
		}
	}

	row := sync("-6.5")
	if row.MerchantName == nil || *row.MerchantName != "Coffee shop" || row.HiddenAt == nil || row.ReviewedAt == nil || len(row.Tags) != 1 {
		t.Fatalf("new entry: merchant=%v hidden=%v reviewed=%v tags=%v", row.MerchantName, row.HiddenAt, row.ReviewedAt, row.Tags)
	}
	edit(row.ID, map[string]any{"hidden_at": nil, "reviewed_at": nil, "tags": model.Tags{}})

	event, amount = "modified", 7
	for _, pending = range []bool{true, false} {
		row = sync("-7")
		if row.MerchantName == nil || *row.MerchantName != "Coffee shop" || row.HiddenAt != nil || row.ReviewedAt != nil || len(row.Tags) != 0 {
			t.Fatalf("update pending=%t: merchant=%v hidden=%v reviewed=%v tags=%v", pending, row.MerchantName, row.HiddenAt, row.ReviewedAt, row.Tags)
		}
	}

	edit(row.ID, map[string]any{"merchant_name": "Blue Bottle Coffee", "merchant_edited_at": time.Now().UTC()})
	amount = 8
	if row = sync("-8"); *row.MerchantName != "Blue Bottle Coffee" || row.MerchantEditedAt == nil {
		t.Fatalf("name typed by hand = %v", *row.MerchantName)
	}
}
