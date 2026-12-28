package plaid_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// The bank spells one merchant in several ways, with different IDs or none. Its
// entries get one name, and no entry is merged or loses a name the owner chose.
func TestPlaidSync_OneNamePerMerchant(t *testing.T) {
	g := openPlaidTestDB(t)
	uid := seedPlaidTestUser(t, g)
	const bankAccount = "pacct-merchants"
	acct := &model.Account{UserID: uid, Name: "Merchants", InstitutionSlug: "ins_test", AccountType: "checking",
		Currency: "USD", PlaidAccountID: ptr(bankAccount), IsActive: true}
	rule := &model.CategorizationRule{UserID: uid, Pattern: "GROCER 77", MatchType: "contains", IsActive: true, RenameMerchant: ptr("GROCER")}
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

	record := func(id string, amount float64, name string, entity any, counterparties ...map[string]any) map[string]any {
		return map[string]any{"transaction_id": id, "account_id": bankAccount, "amount": amount, "iso_currency_code": "USD", "name": "CARD " + id,
			"merchant_name": name, "merchant_entity_id": entity, "counterparties": counterparties, "date": "2026-05-18", "pending": false}
	}
	platform := func(name, kind, confidence string) map[string]any {
		return map[string]any{"name": name, "type": kind, "confidence_level": confidence, "website": nil, "logo_url": nil}
	}
	ruled := record("grocer-ruled", 9, "Grocer!", "ent-grocer")
	ruled["name"] = "GROCER 77"
	added := []map[string]any{
		// One merchant, three spellings; two equal purchases and a refund.
		record("cafe-1", 5, "Corner Cafe", "ent-cafe"),
		record("cafe-2", 5, "Corner Cafe", "ent-cafe"),
		record("cafe-3", 7, "Corner Cafe!", "ent-cafe-other"),
		record("cafe-refund", -7, "Corner Cafe!", "ent-cafe"),
		record("cafe-4", 8, "Corner Cafe", "ent-cafe"),
		record("cafe-spaces", 5, "CornerCafe", nil),
		// A word more, or other letters in any script, is another name.
		record("cafe-north", 5, "Corner Cafe North", "ent-cafe"),
		record("tea-east", 5, "Tea 東", nil),
		record("tea-west", 5, "Tea 西", nil),
		// Two sellers behind one terminal.
		record("seller-a", 5, "Seller A", "ent-a", platform("Pay Terminal", "payment_terminal", "VERY_HIGH")),
		record("seller-b", 5, "Seller B", "ent-b", platform("Seller B", "merchant", "HIGH"), platform("Pay Terminal", "payment_terminal", "HIGH")),
		// A guess, and an app that is itself the merchant.
		record("seller-guess", 5, "Seller C", "ent-c", platform("Some App", "payment_app", "LOW"), map[string]any{"name": "Other App", "type": "payment_app"}),
		record("app-itself", 5, "Pay App", "ent-app", platform("Pay App", "payment_app", "VERY_HIGH")),
		// A rule names one of these.
		record("grocer-1", 9, "Grocer", "ent-grocer"),
		ruled,
	}
	modified := []map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"added": added, "modified": modified, "removed": []any{}, "next_cursor": "n", "has_more": false, "request_id": "r"})
	}))
	t.Cleanup(srv.Close)
	client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
	box, _ := crypto.NewSecretBox(newTestKey())
	items := repository.NewPlaidItemRepository(g)
	enc, _ := box.Encrypt([]byte("access-sandbox-fake"))
	if err := items.Create(t.Context(), &model.PlaidItem{UserID: uid, PlaidItemID: "item-merchants", AccessTokenEnc: enc, Status: "active"}); err != nil {
		t.Fatal(err)
	}
	txRepo := repository.NewTransactionRepository(g)
	svc := plaidsvc.NewService(client, box, items, repository.NewAccountRepository(g), txRepo,
		repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), g)

	type shown struct{ merchant, through string }
	check := func(step string, want map[string]shown) {
		t.Helper()
		if _, err := svc.SyncTransactions(t.Context(), uid, "item-merchants"); err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		rows, _, err := txRepo.List(t.Context(), uid, repository.TransactionFilter{Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]shown{}
		for _, row := range rows {
			if row.Kind != model.KindFlow {
				continue
			}
			s := shown{merchant: *row.MerchantName}
			if row.PaidThrough != nil {
				s.through = *row.PaidThrough
			}
			got[testutil.BankIDOf(t, g, row.ID)] = s
		}
		if len(got) != len(want) {
			t.Fatalf("%s: %d entries, want %d", step, len(got), len(want))
		}
		for id, w := range want {
			if got[id] != w {
				t.Errorf("%s: %s = %+v, want %+v", step, id, got[id], w)
			}
		}
	}

	want := map[string]shown{
		"cafe-1": {merchant: "Corner Cafe"}, "cafe-2": {merchant: "Corner Cafe"}, "cafe-3": {merchant: "Corner Cafe"},
		"cafe-refund": {merchant: "Corner Cafe"}, "cafe-4": {merchant: "Corner Cafe"}, "cafe-spaces": {merchant: "Corner Cafe"},
		"cafe-north": {merchant: "Corner Cafe North"}, "tea-east": {merchant: "Tea 東"}, "tea-west": {merchant: "Tea 西"},
		"seller-a": {"Seller A", "Pay Terminal"}, "seller-b": {"Seller B", "Pay Terminal"},
		"seller-guess": {merchant: "Seller C"}, "app-itself": {merchant: "Pay App"},
		"grocer-1": {merchant: "Grocer"}, "grocer-ruled": {merchant: "GROCER"},
	}
	check("first sync", want)

	// The owner names one entry with a spelling of the bank. An update with the
	// other spelling changes neither that name nor the shared one.
	var pinned model.Transaction
	if err := g.Where("user_id = ? AND "+testutil.BankID, uid, "cafe-1").First(&pinned).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Model(&pinned).Updates(map[string]any{"merchant_name": "Corner Cafe!", "merchant_edited_at": time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	added = nil
	modified = []map[string]any{record("cafe-3", 7.5, "Corner Cafe!", "ent-cafe-other")}
	want["cafe-1"] = shown{merchant: "Corner Cafe!"}
	check("update", want)

	// Nothing is left to change.
	if n, err := repository.AlignBankMerchants(t.Context(), g, uid); err != nil || n != 0 {
		t.Fatalf("second run changed %d entries, err %v", n, err)
	}
}
