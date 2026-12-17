package plaid_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

func TestSyncItemMissingBankAmount(t *testing.T) {
	db := openPlaidTestDB(t)
	ctx := t.Context()
	userID := seedPlaidTestUser(t, db)
	itemID := fmt.Sprintf("missing-amount-item-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		db.Exec("DELETE FROM plaid_sync_errors WHERE user_id = ?", userID)
		db.Exec("DELETE FROM plaid_source_rows WHERE user_id = ?", userID)
		db.Exec("DELETE FROM plaid_account_links WHERE user_id = ?", userID)
		db.Exec("DELETE FROM transaction_splits WHERE user_id = ?", userID)
	})
	const bankA, bankB = "missing-amount-bank-a", "missing-amount-bank-b"
	day := time.Now().UTC().AddDate(0, 0, -5).Format(time.DateOnly)

	tx := func(account, id string, amount any, pending bool) map[string]any {
		row := map[string]any{
			"transaction_id":    id,
			"account_id":        account,
			"date":              day,
			"name":              "Synthetic " + id,
			"iso_currency_code": "USD",
			"pending":           pending,
		}
		if amount != nil {
			row["amount"] = amount
		}
		return row
	}

	round := func(cursor string) map[string]any {
		page := map[string]any{
			"added":                      []any{},
			"modified":                   []any{},
			"removed":                    []any{},
			"has_more":                   false,
			"transactions_update_status": "HISTORICAL_UPDATE_COMPLETE",
		}
		switch cursor {
		case "":
			// First sync: a posted row and a pending row on each account.
			page["added"] = []any{
				tx(bankA, "ptx-posted", 10, false),
				tx(bankA, "ptx-pending", 25, true),
				tx(bankB, "ptx-b-posted", 7, false),
				tx(bankB, "ptx-b-zero-existing", 7, false),
				tx(bankB, "ptx-b-pending", 30, true),
			}
			page["next_cursor"] = "c1"
		case "c1":
			// Second sync: missing amounts mixed with valid zero and normal records.
			postedFromPending := tx(bankA, "ptx-posted-from-pending", nil, false)
			postedFromPending["amount"] = nil
			postedFromPending["pending_transaction_id"] = "ptx-pending"
			nullAdded := tx(bankB, "ptx-b-null", nil, false)
			nullAdded["amount"] = nil
			omittedAdded := tx(bankB, "ptx-b-omitted", nil, false)
			nullModified := tx(bankA, "ptx-posted", nil, false)
			nullModified["amount"] = nil
			pendingModified := tx(bankB, "ptx-b-pending", nil, false)
			pendingModified["amount"] = nil
			page["added"] = []any{
				postedFromPending,
				nullAdded,
				omittedAdded,
				tx(bankB, "ptx-b-zero-new", 0, false),
				tx(bankB, "ptx-b-normal-added", 12, false),
			}
			page["modified"] = []any{
				nullModified,
				pendingModified,
				tx(bankB, "ptx-b-posted", 9, false),
				tx(bankB, "ptx-b-zero-existing", 0, false),
			}
			page["next_cursor"] = "c2"
		case "c2":
			// Third sync: the previously failed records arrive with real amounts.
			adopted := tx(bankA, "ptx-posted-from-pending", 25, false)
			adopted["pending_transaction_id"] = "ptx-pending"
			page["added"] = []any{adopted}
			page["modified"] = []any{
				tx(bankA, "ptx-posted", 11, false),
				tx(bankB, "ptx-b-pending", 30, false),
				tx(bankB, "ptx-b-null", 4, false),
			}
			page["next_cursor"] = "c3"
		default:
			page["next_cursor"] = cursor
		}
		return page
	}

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/accounts/get":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accounts": []any{
					map[string]any{"account_id": bankA, "name": "Missing Amount Checking", "type": "depository", "subtype": "checking", "balances": map[string]any{"current": 100, "iso_currency_code": "USD"}},
					map[string]any{"account_id": bankB, "name": "Missing Amount Savings", "type": "depository", "subtype": "savings", "balances": map[string]any{"current": 50, "iso_currency_code": "USD"}},
				},
				"item": map[string]any{"item_id": itemID, "products": []string{"transactions"}},
			})
		case "/transactions/sync":
			var request struct{ Cursor string }
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			_ = json.NewEncoder(w).Encode(round(request.Cursor))
		default:
			t.Errorf("unexpected Plaid request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	svc := newOpeningService(t, db, userID, itemID, upstream.URL)
	accounts := repository.NewAccountRepository(db)
	txRepo := repository.NewTransactionRepository(db)

	sync := func(label string) {
		t.Helper()
		if err := svc.SyncItem(ctx, userID, itemID); err != nil {
			t.Fatalf("%s: %v", label, err)
		}
	}
	row := func(plaidID string) (model.Transaction, bool) {
		t.Helper()
		var found model.Transaction
		err := db.Where("user_id = ? AND source = 'plaid' AND plaid_transaction_id = ?", userID, plaidID).First(&found).Error
		if err == gorm.ErrRecordNotFound {
			return model.Transaction{}, false
		}
		if err != nil {
			t.Fatalf("load %s: %v", plaidID, err)
		}
		return found, true
	}
	expectAmount := func(plaidID, want string, wantPending bool) model.Transaction {
		t.Helper()
		got, ok := row(plaidID)
		if !ok {
			t.Fatalf("%s missing from ledger", plaidID)
		}
		if !got.Amount.Equal(decimal.RequireFromString(want)) {
			t.Fatalf("%s amount = %s, want %s", plaidID, got.Amount, want)
		}
		if got.Pending != wantPending {
			t.Fatalf("%s pending = %v, want %v", plaidID, got.Pending, wantPending)
		}
		return got
	}
	expectAbsent := func(plaidID string) {
		t.Helper()
		if got, ok := row(plaidID); ok {
			t.Fatalf("%s should not be booked, got amount %s pending=%v", plaidID, got.Amount, got.Pending)
		}
	}

	sync("first import")
	posted := expectAmount("ptx-posted", "-10", false)
	expectAmount("ptx-pending", "-25", true)
	expectAmount("ptx-b-posted", "-7", false)
	expectAmount("ptx-b-zero-existing", "-7", false)
	expectAmount("ptx-b-pending", "-30", true)

	// User edits that must survive a rejected missing-amount update and the
	// later valid correction.
	var cat model.Category
	if err := db.Where("slug = ?", "groceries").First(&cat).Error; err != nil {
		t.Fatalf("seed category: %v", err)
	}
	note := "manual note"
	merchant := "Manual Merchant"
	now := time.Now().UTC()
	if err := db.Model(&model.Transaction{}).Where("id = ?", posted.ID).Updates(map[string]any{
		"notes": note, "category_id": cat.ID, "categorization_method": "manual",
		"merchant_name": merchant, "merchant_edited_at": now, "tags": model.Tags{"keep"},
	}).Error; err != nil {
		t.Fatalf("edit posted: %v", err)
	}
	pending, _ := row("ptx-pending")
	if err := db.Model(&model.Transaction{}).Where("id = ?", pending.ID).Updates(map[string]any{
		"notes": note, "category_id": cat.ID, "categorization_method": "manual",
	}).Error; err != nil {
		t.Fatalf("edit pending: %v", err)
	}
	for _, amount := range []string{"-10", "-15"} {
		if err := db.Create(&model.TransactionSplit{
			TransactionID: pending.ID, UserID: userID, Amount: decimal.RequireFromString(amount),
		}).Error; err != nil {
			t.Fatalf("seed pending split: %v", err)
		}
	}
	assertSplitCount := func(want int64) {
		t.Helper()
		var count int64
		if err := db.Model(&model.TransactionSplit{}).Where("transaction_id = ?", pending.ID).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		if count != want {
			t.Fatalf("pending splits = %d, want %d", count, want)
		}
	}

	sync("missing amount batch")
	unchanged := expectAmount("ptx-posted", "-10", false)
	if unchanged.Notes == nil || *unchanged.Notes != note || unchanged.CategoryID == nil || *unchanged.CategoryID != cat.ID {
		t.Fatalf("rejected update changed user edits: notes=%v category=%v", unchanged.Notes, unchanged.CategoryID)
	}
	if unchanged.MerchantName == nil || *unchanged.MerchantName != merchant {
		t.Fatalf("rejected update changed pinned merchant: %v", unchanged.MerchantName)
	}
	stillPending := expectAmount("ptx-pending", "-25", true)
	if stillPending.Notes == nil || *stillPending.Notes != note || stillPending.CategoryID == nil || *stillPending.CategoryID != cat.ID {
		t.Fatalf("failed pending adoption lost edits: notes=%v category=%v", stillPending.Notes, stillPending.CategoryID)
	}
	assertSplitCount(2)
	expectAbsent("ptx-posted-from-pending")
	expectAbsent("ptx-b-null")
	expectAbsent("ptx-b-omitted")

	expectAmount("ptx-b-pending", "-30", true)
	expectAmount("ptx-b-posted", "-9", false)
	expectAmount("ptx-b-zero-existing", "0", false)
	expectAmount("ptx-b-zero-new", "0", false)
	expectAmount("ptx-b-normal-added", "-12", false)

	var failed []model.PlaidSyncError
	if err := db.Where("user_id = ? AND error_code = ?", userID, model.PlaidSyncErrorCodeValidation).Order("id").Find(&failed).Error; err != nil {
		t.Fatalf("load validation errors: %v", err)
	}
	if len(failed) != 5 {
		t.Fatalf("validation errors = %d, want 5 for missing amounts: %+v", len(failed), failed)
	}
	for _, record := range failed {
		if record.ErrorMessage != "plaid: missing transaction amount" || record.PlaidTransactionID == nil {
			t.Fatalf("missing-amount failure not recorded as a row validation row: %+v", record)
		}
	}

	sync("normal correction")
	corrected := expectAmount("ptx-posted", "-11", false)
	if corrected.ID != posted.ID {
		t.Fatalf("normal update created a duplicate row: id=%d want %d", corrected.ID, posted.ID)
	}
	if corrected.Notes == nil || *corrected.Notes != note || corrected.CategoryID == nil || *corrected.CategoryID != cat.ID {
		t.Fatalf("normal update lost user edits: notes=%v category=%v", corrected.Notes, corrected.CategoryID)
	}
	if corrected.MerchantName == nil || *corrected.MerchantName != merchant {
		t.Fatalf("normal update lost pinned merchant: %v", corrected.MerchantName)
	}
	adopted := expectAmount("ptx-posted-from-pending", "-25", false)
	if adopted.ID != pending.ID {
		t.Fatalf("posted replacement did not adopt pending row: id=%d want %d", adopted.ID, pending.ID)
	}
	if adopted.Notes == nil || *adopted.Notes != note || adopted.CategoryID == nil || *adopted.CategoryID != cat.ID {
		t.Fatalf("adoption lost pending edits: notes=%v category=%v", adopted.Notes, adopted.CategoryID)
	}
	assertSplitCount(2)
	expectAmount("ptx-b-pending", "-30", false)
	expectAmount("ptx-b-null", "-4", false)
	expectAbsent("ptx-b-omitted")

	acctA, err := accounts.FindByPlaidAccountID(ctx, userID, bankA)
	if err != nil {
		t.Fatal(err)
	}
	rowsA, err := txRepo.ListByAccountAndAsset(ctx, userID, acctA.ID, acctA.PrimaryQuoteAssetID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rowsA) != 2 {
		t.Fatalf("bank A plaid rows = %d, want 2 (no duplicates)", len(rowsA))
	}
	var allRows []model.Transaction
	if err := db.Where("user_id = ? AND source = 'plaid'", userID).Order("plaid_transaction_id").Find(&allRows).Error; err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, row := range allRows {
		if row.PlaidTransactionID == nil {
			t.Fatalf("plaid row without provider id: %+v", row)
		}
		if seen[*row.PlaidTransactionID] {
			t.Fatalf("duplicate plaid row for %s", *row.PlaidTransactionID)
		}
		seen[*row.PlaidTransactionID] = true
	}
	if len(allRows) != 8 {
		t.Fatalf("plaid rows = %d, want 8: %+v", len(allRows), seen)
	}
}
