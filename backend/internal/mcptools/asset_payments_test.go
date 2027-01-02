package mcptools_test

import (
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
)

func mcpCategory(t *testing.T, w *world, slug string) int64 {
	t.Helper()
	var id int64
	w.ok(w.db.Raw(`SELECT id FROM categories WHERE slug = ? AND deleted_at IS NULL`, slug).Scan(&id).Error)
	if id == 0 {
		t.Fatalf("category %s missing", slug)
	}
	return id
}

// MCP reads and changes the asset link on a payment and on each split line.
// A bad target is the existing input error. reports.summary and
// reports.cash_flow show the same Fixed assets shares and Net, deleting the
// asset moves its share to Other fixed assets, and undo restores it.
func TestAssetPayments_MCPReadsChangesReportsAndUndo(t *testing.T) {
	w := newWorld(t, config.Config{})
	u := w.user("asset-pay-mcp")
	other := w.user("asset-pay-other")
	checking := w.account(u, "Checking", "checking")
	theirs := add(w, model.Account{UserID: other, Name: "Theirs", AccountType: "fixed_asset", PrimaryQuoteAssetID: w.usd, IsActive: true})
	day := time.Date(today().Year(), today().Month(), min(15, today().Day()), 0, 0, 0, 0, time.UTC)
	fixedCat, incomeCat, feesCat := mcpCategory(t, w, "fixed-assets"), mcpCategory(t, w, "income"), mcpCategory(t, w, "groceries")

	c := w.connect(u)
	create := func(fields obj) int64 {
		c.Helper()
		out := c.call("change", obj{"edits": []obj{{"table": "transactions", "action": "create", "fields": fields}}})
		return int64(out["ids"].([]any)[0].(float64))
	}
	account := func(fields obj) int64 {
		c.Helper()
		out := c.call("change", obj{"edits": []obj{{"table": "accounts", "action": "create", "fields": fields}}})
		return int64(out["ids"].([]any)[0].(float64))
	}
	home := account(obj{"name": "Home", "account_type": "fixed_asset", "opening_balance": "500000"})
	car := account(obj{"name": "Car", "account_type": "fixed_asset", "opening_balance": "20000"})

	create(obj{"account_id": checking.ID, "amount": "60000", "transaction_date": day.Format(time.DateOnly), "category_id": incomeCat})
	payment := create(obj{"account_id": checking.ID, "amount": "-50000", "transaction_date": day.Format(time.DateOnly),
		"category_id": fixedCat, "fixed_asset_account_id": home})

	read := func() string { return c.read("transaction", obj{"transaction_id": payment}) }
	contains(t, read(), `"fixed_asset_account_id":`+jsonInt(home))
	// Leaving the field out keeps the link.
	c.call("change", obj{"edits": []obj{{"table": "transactions", "action": "update", "id": payment, "fields": obj{"notes": "deposit"}}}})
	contains(t, read(), `"fixed_asset_account_id":`+jsonInt(home))
	// Moving to another asset changes it; null clears it.
	c.call("change", obj{"edits": []obj{{"table": "transactions", "action": "update", "id": payment, "fields": obj{"fixed_asset_account_id": car}}}})
	contains(t, read(), `"fixed_asset_account_id":`+jsonInt(car))
	c.call("change", obj{"edits": []obj{{"table": "transactions", "action": "update", "id": payment, "fields": obj{"fixed_asset_account_id": nil}}}})
	lacks(t, read(), `"fixed_asset_account_id"`)

	// Split the payment into Home 30,000, Car 15,000 and fees 5,000, each line
	// carrying its own asset.
	splitFields := func(homeAsset, carAsset any) []obj {
		return []obj{
			{"category_id": fixedCat, "amount": "-30000", "fixed_asset_account_id": homeAsset},
			{"category_id": fixedCat, "amount": "-15000", "fixed_asset_account_id": carAsset},
			{"category_id": feesCat, "amount": "-5000", "note": "Fees"},
		}
	}
	c.call("change", obj{"edits": []obj{{"table": "transactions", "action": "update", "id": payment, "fields": obj{"splits": splitFields(home, car)}}}})
	splitRead := read()
	contains(t, splitRead, `"fixed_asset_account_id":`+jsonInt(home), `"fixed_asset_account_id":`+jsonInt(car), `"amount":"-30000"`, `"amount":"-15000"`)
	// An old client saving the same lines without the field keeps both links.
	oldSplits := []obj{
		{"category_id": fixedCat, "amount": "-30000", "note": "house"},
		{"category_id": fixedCat, "amount": "-15000", "note": "car"},
		{"category_id": feesCat, "amount": "-5000", "note": "Fees"},
	}
	c.call("change", obj{"edits": []obj{{"table": "transactions", "action": "update", "id": payment, "fields": obj{"splits": oldSplits}}}})
	splitRead = read()
	contains(t, splitRead, `"fixed_asset_account_id":`+jsonInt(home), `"fixed_asset_account_id":`+jsonInt(car))
	// Explicit null clears one line; setting it back restores the line.
	c.call("change", obj{"edits": []obj{{"table": "transactions", "action": "update", "id": payment, "fields": obj{"splits": splitFields(home, nil)}}}})
	splitRead = read()
	contains(t, splitRead, `"fixed_asset_account_id":`+jsonInt(home))
	if strings.Count(splitRead, `"fixed_asset_account_id":`) != 1 {
		t.Errorf("one cleared split still has a link: %s", splitRead)
	}
	lacks(t, splitRead, `"fixed_asset_account_id":`+jsonInt(car))
	c.call("change", obj{"edits": []obj{{"table": "transactions", "action": "update", "id": payment, "fields": obj{"splits": splitFields(home, car)}}}})

	// Bad targets are input errors with the same message as the web app.
	for _, bad := range []int64{theirs.ID, checking.ID} {
		text, failed := c.try("change", obj{"edits": []obj{{"table": "transactions", "action": "create", "fields": obj{
			"account_id": checking.ID, "amount": "-1", "transaction_date": day.Format(time.DateOnly),
			"category_id": fixedCat, "fixed_asset_account_id": bad,
		}}}})
		if !failed || !strings.Contains(text, "one of your fixed asset accounts") || strings.Contains(text, "could not complete") {
			t.Errorf("bad transaction asset %d: got %q (failed=%v)", bad, text, failed)
		}
		text, failed = c.try("change", obj{"edits": []obj{{"table": "transactions", "action": "update", "id": payment, "fields": obj{
			"splits": splitFields(home, bad),
		}}}})
		if !failed || !strings.Contains(text, "one of your fixed asset accounts") || strings.Contains(text, "could not complete") {
			t.Errorf("bad split asset %d: got %q (failed=%v)", bad, text, failed)
		}
	}

	shares := func(out string) {
		t.Helper()
		contains(t, out,
			`"key":"fixed_assets","name":"Fixed assets","amount":"45000","complete":true`,
			`"key":"fixed_assets:asset:`+jsonInt(home)+`","asset_id":`+jsonInt(home)+`,"name":"Home","amount":"30000","complete":true`,
			`"key":"fixed_assets:asset:`+jsonInt(car)+`","asset_id":`+jsonInt(car)+`,"name":"Car","amount":"15000","complete":true`)
	}
	summaryOut := c.read("reports.summary", obj{"period": "current_month"})
	contains(t, summaryOut, `"income":"60000"`, `"spending":"5000"`, `"net":"10000"`)
	shares(summaryOut)
	cashOut := c.read("reports.cash_flow", obj{"months": 1})
	contains(t, cashOut, `"outflow":"5000"`, `"net":"10000"`)
	shares(cashOut)

	// Deleting the car moves its 15,000 to Other fixed assets; total and Net
	// unchanged. Undo restores the car and its split link.
	deleted := c.call("change", obj{"edits": []obj{{"table": "accounts", "action": "delete", "id": car}}})
	afterDelete := c.read("reports.summary", obj{"period": "current_month"})
	contains(t, afterDelete, `"net":"10000"`, `"amount":"45000"`,
		`"key":"fixed_assets:asset:`+jsonInt(home)+`","asset_id":`+jsonInt(home)+`,"name":"Home","amount":"30000","complete":true`,
		`"key":"fixed_assets:other","name":"Other fixed assets","amount":"15000","complete":true`)
	lacks(t, afterDelete, `"name":"Car"`)
	lacks(t, read(), `"fixed_asset_account_id":`+jsonInt(car))
	c.call("undo", obj{"receipt_id": deleted["receipt_id"]})
	restored := c.read("reports.summary", obj{"period": "current_month"})
	shares(restored)
	lacks(t, restored, `"name":"Other fixed assets"`)
	contains(t, read(), `"fixed_asset_account_id":`+jsonInt(car))
}
