package plaid_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

// fakeServerPFC returns a single-page response where the same Plaid txn
// appears in `added` on the first call and in `modified` on the second.
// The modified payload keeps the same PFC. Lets us drive the
// initial-default-categorize then re-sync flow in one test.
func fakeServerPFC(t *testing.T, plaidAcctID, plaidTxnID string) (*httptest.Server, *int) {
	t.Helper()
	var calls int
	mux := http.NewServeMux()
	mux.HandleFunc("/transactions/sync", func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		base := map[string]any{
			"transaction_id":    plaidTxnID,
			"account_id":        plaidAcctID,
			"amount":            12.34,
			"iso_currency_code": "USD",
			"name":              "WHOLE FOODS",
			"merchant_name":     "Whole Foods",
			"date":              "2026-05-10",
			"pending":           false,
			// detailed is the wire form Plaid actually returns: the
			// primary token is repeated as a prefix
			// ("FOOD_AND_DRINK_GROCERIES", not "GROCERIES"). #181 fallout —
			// 000005 seeded the un-prefixed legacy form, 000012 normalized.
			"personal_finance_category": map[string]any{
				"confidence_level": "HIGH",
				"primary":          "FOOD_AND_DRINK",
				"detailed":         "FOOD_AND_DRINK_GROCERIES",
			},
		}
		var added, modified []map[string]any
		if calls == 1 {
			added = []map[string]any{base, {
				"transaction_id": plaidTxnID + "-salary", "account_id": plaidAcctID, "amount": -500, "iso_currency_code": "USD",
				"name": "Pay", "date": "2026-05-11", "pending": false,
				"personal_finance_category": map[string]any{"primary": "INCOME", "detailed": "INCOME_SALARY"},
			}}
		} else {
			// Second call: same Plaid txn comes through as a `modified`
			// (e.g., merchant_name cleaned up by Plaid). PFC unchanged.
			modified = []map[string]any{base}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"added":       added,
			"modified":    modified,
			"removed":     []any{},
			"next_cursor": "next",
			"has_more":    false,
			"request_id":  "req",
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected Plaid call: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", 500)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &calls
}

// TestPlaidSync_CategoryMappingFirstPass_AndPreservesUserChoiceOnReSync:
//
// Acceptance criteria from #64:
//   - First sync applies the Plaid PFC → category default
//   - User then re-categorizes the row (writes a different category_id)
//   - Second sync (same txn comes through as `modified`) MUST NOT overwrite
//     the user's choice
func TestPlaidSync_CategoryMappingFirstPass_AndPreservesUserChoiceOnReSync(t *testing.T) {
	g := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, g)

	// Seed two distinct categories: the Plaid default (groceries) and the
	// one the user will re-classify into (entertainment, picked because
	// it's nothing FOOD_AND_DRINK/GROCERIES would ever map to so the
	// assertion is unambiguous).
	var groceries, entertainment model.Category
	if err := g.Where("slug = ?", "groceries").First(&groceries).Error; err != nil {
		t.Fatalf("groceries category: %v", err)
	}
	if err := g.Where("slug = ?", "entertainment").First(&entertainment).Error; err != nil {
		t.Fatalf("entertainment category: %v", err)
	}

	const plaidAcctID = "pacct-pfc-1"
	const plaidTxnID = "ptx-pfc-1"
	acct := &model.Account{
		UserID: userID, Name: "PFC Acct", InstitutionSlug: "ins_test",
		AccountType: "checking", Currency: "USD",
		PlaidAccountID: ptr(plaidAcctID), IsActive: true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.Transaction{})
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.CategorizationRule{})
		g.Unscoped().Delete(&model.Account{}, acct.ID)
	})

	srv, _ := fakeServerPFC(t, plaidAcctID, plaidTxnID)
	client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
	box, _ := crypto.NewSecretBox(newTestKey())
	itemRepo := repository.NewPlaidItemRepository(g)
	acctRepo := repository.NewAccountRepository(g)
	txRepo := repository.NewTransactionRepository(g)
	piiSvc := service.NewPIIService(repository.NewPIIRepository(g), service.NewAccountService(g, acctRepo, repository.NewAssetRepository(g), repository.NewPositionRepository(g)))

	// Real mapper loaded from the seeded plaid_category_map table.
	mapper, err := plaidsvc.NewCategoryMapper(context.Background(),
		repository.NewPlaidCategoryMapRepository(g))
	if err != nil {
		t.Fatalf("NewCategoryMapper: %v", err)
	}
	if mapper.Size() == 0 {
		t.Fatal("plaid_category_map appears empty — migration 000005 didn't seed?")
	}

	enc, _ := box.Encrypt([]byte("access-sandbox-fake"))
	item := &model.PlaidItem{UserID: userID, PlaidItemID: "item-pfc", AccessTokenEnc: enc, Status: "active"}
	if err := itemRepo.Create(context.Background(), item); err != nil {
		t.Fatalf("seed item: %v", err)
	}

	svc := plaidsvc.NewService(client, box, itemRepo, acctRepo, txRepo, repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), piiSvc, mapper, g)

	rules := repository.NewCategorizationRuleRepository(g)
	svc.WithRuleRepo(rules)
	rule := model.CategorizationRule{UserID: userID, Pattern: "Whole Foods", MatchType: "exact", AddTags: model.Tags{"work"}, IsActive: true}
	if err := g.Create(&rule).Error; err != nil {
		t.Fatal(err)
	}

	// First sync: row is created with the Plaid default category.
	if _, err := svc.SyncTransactions(context.Background(), userID, "item-pfc"); err != nil {
		t.Fatalf("sync #1: %v", err)
	}
	var salary model.Transaction
	if err := g.Where("user_id=? AND plaid_transaction_id=?", userID, plaidTxnID+"-salary").First(&salary).Error; err != nil || salary.ReviewedAt != nil || salary.CategoryID == nil {
		t.Fatalf("salary without confidence: %+v %v", salary, err)
	}
	var afterFirst model.Transaction
	if err := g.Where("plaid_transaction_id = ?", plaidTxnID).First(&afterFirst).Error; err != nil {
		t.Fatalf("fetch after sync #1: %v", err)
	}
	if afterFirst.ReviewedAt == nil || len(afterFirst.Tags) != 1 || afterFirst.Tags[0] != "work" {
		t.Error("mapped bank transaction missing tag or still in review")
	}
	if afterFirst.CategoryID == nil || *afterFirst.CategoryID != groceries.ID {
		t.Errorf("first sync category = %v, want groceries (%d)", afterFirst.CategoryID, groceries.ID)
	}
	if afterFirst.CategorizationMethod == nil || *afterFirst.CategorizationMethod != "plaid_default" {
		t.Errorf("categorization_method = %v, want plaid_default", afterFirst.CategorizationMethod)
	}

	// A new user rule should correct an already populated bank default across
	// history, even after it has left the inbox. Resync preserves that result.
	ctx := context.Background()
	var shopping model.Category
	if err := g.Where("slug = ?", "shopping").First(&shopping).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Model(&rule).Updates(map[string]any{"category_id": shopping.ID, "add_tags": model.Tags{"home"}}).Error; err != nil {
		t.Fatal(err)
	}
	rulesSvc := service.NewCategorizationRuleService(rules, repository.NewCategoryRepository(g)).WithBulkApply(txRepo, g)
	for _, want := range []int{1, 0} {
		res, err := rulesSvc.Apply(ctx, userID, "all")
		if err != nil || res.Updated != want {
			t.Fatalf("apply: %+v %v", res, err)
		}
	}
	if _, err := svc.SyncTransactions(ctx, userID, "item-pfc"); err != nil {
		t.Fatal(err)
	}
	got, err := txRepo.GetByID(ctx, userID, afterFirst.ID)
	if err != nil || got.CategoryID == nil || *got.CategoryID != shopping.ID || !slices.Equal(got.Tags, model.Tags{"work", "home"}) || !slices.Equal(got.AutoTags, got.Tags) || got.ReviewedAt == nil {
		t.Fatalf("rule result after resync: %+v %v", got, err)
	}

	// User reclassifies — same write the UI would issue.
	if err := g.Model(&model.Transaction{}).
		Where("id = ?", afterFirst.ID).
		Updates(map[string]any{
			"category_id":            entertainment.ID,
			"categorization_rule_id": nil,
			"categorization_method":  "manual",
		}).Error; err != nil {
		t.Fatalf("user reclassify: %v", err)
	}

	// Next sync: same Plaid PFC, but the same txn now arrives as `modified`.
	// MergePlaidUpdate must NOT overwrite the user's category.
	if _, err := svc.SyncTransactions(context.Background(), userID, "item-pfc"); err != nil {
		t.Fatalf("sync #2: %v", err)
	}
	var afterSecond model.Transaction
	if err := g.Where("plaid_transaction_id = ?", plaidTxnID).First(&afterSecond).Error; err != nil {
		t.Fatalf("fetch after sync #2: %v", err)
	}
	if afterSecond.CategoryID == nil || *afterSecond.CategoryID != entertainment.ID {
		t.Errorf("after re-sync category = %v, want entertainment (%d) — user choice clobbered",
			afterSecond.CategoryID, entertainment.ID)
	}
	if afterSecond.CategorizationMethod == nil || *afterSecond.CategorizationMethod != "manual" {
		t.Errorf("after re-sync categorization_method = %v, want manual — should not revert to plaid_default",
			afterSecond.CategorizationMethod)
	}
	txService := service.NewTransactionService(txRepo, acctRepo, repository.NewCategoryRepository(g))
	if _, err := txService.Update(ctx, userID, afterFirst.ID, service.UpdateTransactionInput{ClearCategory: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SyncTransactions(ctx, userID, "item-pfc"); err != nil {
		t.Fatal(err)
	}
	if res, err := rulesSvc.Apply(ctx, userID, "all"); err != nil || res.Updated != 0 {
		t.Fatalf("cleared row changed: %+v %v", res, err)
	}
	cleared, err := txRepo.GetByID(ctx, userID, afterFirst.ID)
	if err != nil || cleared.CategoryID != nil || !slices.Equal(cleared.Tags, got.Tags) {
		t.Fatalf("manual clear after resync: %+v %v", cleared, err)
	}
}

// TestPlaidSync_NoMappingLeavesCategoryNull: when the PFC doesn't resolve
// (and the row arrives with no PFC at all, e.g., legacy/unclassified),
// CategoryID + CategorizationMethod are both nil. Captures the "manual
// re-categorization always wins; this is just a sane default" contract.
func TestPlaidSync_NoMappingLeavesCategoryNull(t *testing.T) {
	g := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, g)

	const plaidAcctID = "pacct-no-pfc"
	const plaidTxnID = "ptx-no-pfc"
	acct := &model.Account{
		UserID: userID, Name: "NoPFC Acct", InstitutionSlug: "ins_test",
		AccountType: "checking", Currency: "USD",
		PlaidAccountID: ptr(plaidAcctID), IsActive: true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, acct.ID)
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"added": []map[string]any{
				{
					"transaction_id":    plaidTxnID,
					"account_id":        plaidAcctID,
					"amount":            1.00,
					"iso_currency_code": "USD",
					"name":              "Mystery",
					"date":              "2026-05-10",
					"pending":           false,
					// No personal_finance_category at all.
				},
			},
			"modified":    []any{},
			"removed":     []any{},
			"next_cursor": "n",
			"has_more":    false,
			"request_id":  "r",
		})
	}))
	t.Cleanup(srv.Close)

	client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
	box, _ := crypto.NewSecretBox(newTestKey())
	itemRepo := repository.NewPlaidItemRepository(g)
	acctRepo := repository.NewAccountRepository(g)
	txRepo := repository.NewTransactionRepository(g)
	piiSvc := service.NewPIIService(repository.NewPIIRepository(g), service.NewAccountService(g, acctRepo, repository.NewAssetRepository(g), repository.NewPositionRepository(g)))
	mapper, _ := plaidsvc.NewCategoryMapper(context.Background(), repository.NewPlaidCategoryMapRepository(g))

	enc, _ := box.Encrypt([]byte("access-sandbox-fake"))
	item := &model.PlaidItem{UserID: userID, PlaidItemID: "item-no-pfc", AccessTokenEnc: enc, Status: "active"}
	if err := itemRepo.Create(context.Background(), item); err != nil {
		t.Fatalf("seed item: %v", err)
	}

	svc := plaidsvc.NewService(client, box, itemRepo, acctRepo, txRepo, repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), piiSvc, mapper, g)
	if _, err := svc.SyncTransactions(context.Background(), userID, "item-no-pfc"); err != nil {
		t.Fatalf("sync: %v", err)
	}

	var got model.Transaction
	if err := g.Where("plaid_transaction_id = ?", plaidTxnID).First(&got).Error; err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if got.CategoryID != nil {
		t.Errorf("category_id = %v, want nil (no mapping resolved)", got.CategoryID)
	}
	if got.CategorizationMethod != nil {
		t.Errorf("categorization_method = %v, want nil", got.CategorizationMethod)
	}
}

// TestCategoryMapper_SandboxHoldouts_195: three PFC pairs a fresh Plaid
// sandbox sync returns (SparkFun gift purchases, a credit-card payment, and
// an "other" loan payment) were absent from the 000005 seed, leaving 9/42
// sandbox transactions uncategorized (78.6%, below the #181 >=80% bar).
// Asserts migration 000028 closes all three against the real seeded table.
func TestCategoryMapper_SandboxHoldouts_195(t *testing.T) {
	g := openPlaidTestDB(t)
	mapper, err := plaidsvc.NewCategoryMapper(context.Background(),
		repository.NewPlaidCategoryMapRepository(g))
	if err != nil {
		t.Fatalf("NewCategoryMapper: %v", err)
	}

	cases := []struct {
		name     string
		primary  string
		detailed string
		wantSlug string
	}{
		{"gifts and novelties", "GENERAL_MERCHANDISE", "GENERAL_MERCHANDISE_GIFTS_AND_NOVELTIES", "shopping"},
		{"credit card payment", "LOAN_PAYMENTS", "LOAN_PAYMENTS_CREDIT_CARD_PAYMENT", "transfer"},
		{"salary", "INCOME", "INCOME_SALARY", "income"},
		{"electronics", "GENERAL_MERCHANDISE", "GENERAL_MERCHANDISE_ELECTRONICS", "shopping"},
		{"automotive", "GENERAL_SERVICES", "GENERAL_SERVICES_AUTOMOTIVE", "transportation"},
		{"other loan payment", "LOAN_PAYMENTS", "LOAN_PAYMENTS_OTHER_PAYMENT", "transfer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotID, ok := mapper.MapPlaidCategory(tc.primary, tc.detailed)
			if !ok {
				t.Fatalf("(%q,%q) unmapped, want %q", tc.primary, tc.detailed, tc.wantSlug)
			}
			var want model.Category
			if err := g.Where("slug = ?", tc.wantSlug).First(&want).Error; err != nil {
				t.Fatalf("lookup want category %q: %v", tc.wantSlug, err)
			}
			if gotID != want.ID {
				t.Errorf("(%q,%q) → category %d, want %q (%d)", tc.primary, tc.detailed, gotID, tc.wantSlug, want.ID)
			}
		})
	}
}
