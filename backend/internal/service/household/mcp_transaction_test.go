package household_test

import (
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregwym/offbook/backend/internal/model"
)

func TestMCPUnified_EntryActions(t *testing.T) {
	_, db := newAggregator(t)
	user, other := seedUser(t, db, "entry"), seedUser(t, db, "neighbor")
	client, call := correctionClients(t, db)
	cs, foreign := client(user), client(other)
	type args = map[string]any
	t.Cleanup(func() {
		db.Unscoped().Where("user_id=?", user).Delete(&model.Transaction{})
		db.Unscoped().Where("user_id=?", user).Delete(&model.Position{})
		db.Where("user_id=?", user).Delete(&model.AccountBalanceObservation{})
	})
	id := call(cs, "create_account", args{"name": "cash", "account_type": "checking", "institution_slug": "manual", "balance": "3"}, false)["account_id"]
	input := args{"account_id": id, "amount": "-1.000000000000000001", "transaction_date": "2026-10-01"}
	call(foreign, "create_transaction", input, true)
	for _, field := range []string{"source", "user_id", "holder_name", "address", "account_number", "routing_number"} {
		input[field] = "private"
		call(cs, "create_transaction", input, true)
		delete(input, field)
	}
	input["amount"] = "-1.0000000000000000001"
	call(cs, "create_transaction", input, true)
	input["amount"] = "-1.000000000000000001"
	input["posted_date"] = "2026-10-02"

	read := call(cs, "create_transaction", input, false)
	trans := read["transaction_id"]
	call(cs, "edit_transaction", args{"transaction_id": trans, "amount": "1"}, true)
	call(cs, "edit_transaction", args{"transaction_id": trans, "notes": "sample", "hidden": true, "tags": []string{"day"}}, false)
	row := call(cs, "read_transactions", read, false)
	if row["source"] != "manual" || row["amount"] != "-1.000000000000000001" || row["notes"] != "sample" || row["hidden_at"] == nil || row["posted_date"] == nil || len(row["tags"].([]any)) != 1 {
		t.Fatal(row)
	}
	balance := func(want string) {
		t.Helper()
		if got := call(cs, "read_accounts", args{"account_id": id}, false)["balance"]; got != want {
			t.Fatal(got, want)
		}
	}
	balance("1.999999999999999999")
	var opening model.Transaction
	if err := db.Where("account_id=? AND kind=?", id, model.KindOpeningBalance).First(&opening).Error; err != nil {
		t.Fatal(err)
	}
	for _, sel := range []struct {
		cs *mcp.ClientSession
		id any
	}{{foreign, trans}, {cs, opening.ID}} {
		call(sel.cs, "edit_transaction", args{"transaction_id": sel.id, "notes": "unauthorized"}, true)
		call(sel.cs, "revise_transaction", args{"transaction_id": sel.id, "amount": "1"}, true)
		call(sel.cs, "delete_transaction", args{"transaction_id": sel.id}, true)
		call(sel.cs, "split_transaction", args{"transaction_id": sel.id, "splits": []args{}}, true)
	}
	call(cs, "revise_transaction", args{"transaction_id": trans, "amount": "-3", "transaction_date": "2026-02-30"}, true)
	call(cs, "revise_transaction", args{"transaction_id": trans, "amount": "-3.0000000000000000001"}, true)
	balance("1.999999999999999999")
	call(cs, "revise_transaction", args{"transaction_id": trans, "amount": "-2.000000000000000001", "posted_date": "", "transaction_date": "2026-10-03"}, false)
	balance("0.999999999999999999")
	parts := []args{{"amount": "-1"}, {"amount": "-1"}}
	split := args{"transaction_id": trans, "splits": parts}
	call(cs, "split_transaction", split, true)
	parts[1]["amount"] = "-1.000000000000000001"
	call(cs, "split_transaction", split, false)
	call(cs, "revise_transaction", args{"transaction_id": trans, "amount": "-5"}, true)
	row = call(cs, "read_transactions", read, false)
	if row["posted_date"] != nil || !strings.HasPrefix(row["transaction_date"].(string), "2026-10-03") || len(row["splits"].([]any)) != 2 {
		t.Fatal(row)
	}
	if got := call(cs, "bulk_edit_transactions", args{"ids": []any{trans}, "clear_category": true}, false)["skipped_split"]; got != float64(1) {
		t.Fatal(got)
	}
	call(cs, "split_transaction", args{"transaction_id": trans, "splits": []args{}}, false)
	ids := []any{trans}
	review := args{"ids": ids, "reviewed": false}
	if got := call(foreign, "review_transactions", review, false)["updated"]; got != float64(0) {
		t.Fatal(got)
	}
	if got := call(cs, "review_transactions", review, false)["updated"]; got != float64(1) {
		t.Fatal(got)
	}
	bulk := args{"ids": ids, "hidden": false}
	call(cs, "bulk_edit_transactions", args{"ids": ids, "hidden": false, "clear_category": true}, true)
	if got := call(foreign, "bulk_edit_transactions", bulk, false)["updated"]; got != float64(0) {
		t.Fatal(got)
	}
	undo := args{"undo": call(cs, "bulk_edit_transactions", bulk, false)["undo"]}
	if got := call(foreign, "undo_bulk_edit", undo, false)["restored"]; got != float64(0) {
		t.Fatal(got)
	}
	if got := call(cs, "undo_bulk_edit", undo, false)["restored"]; got != float64(1) {
		t.Fatal(got)
	}
	if call(cs, "read_transactions", read, false)["hidden_at"] == nil {
		t.Fatal("visibility not restored")
	}
	undo["undo"] = call(cs, "bulk_edit_transactions", bulk, false)["undo"]
	call(cs, "edit_transaction", args{"transaction_id": trans, "notes": "later", "tags": []string{}}, false)
	if got := call(cs, "undo_bulk_edit", undo, false)["restored"]; got != float64(0) {
		t.Fatal(got)
	}
	row = call(cs, "read_transactions", read, false)
	if row["hidden_at"] != nil || row["notes"] != "later" || row["reviewed_at"] != nil {
		t.Fatal(row)
	}
	balance("0.999999999999999999")

	for _, patch := range []args{{"is_transfer": true}, {"is_transfer": false, "transfer_pair_id": opening.ID}} {
		if err := db.Model(&model.Transaction{}).Where("id = ?", trans).Updates(map[string]any(patch)).Error; err != nil {
			t.Fatal(err)
		}
		call(cs, "delete_transaction", read, true)
		call(cs, "revise_transaction", args{"transaction_id": trans, "amount": "1"}, true)
	}
	if err := db.Model(&model.Transaction{}).Where("id = ?", trans).Update("transfer_pair_id", nil).Error; err != nil {
		t.Fatal(err)
	}
	balance("0.999999999999999999")
	call(cs, "delete_transaction", read, false)
	call(cs, "read_transactions", read, true)
	balance("3")
}

func TestMCPUnified_BulkUndoAfterSplits(t *testing.T) {
	_, db := newAggregator(t)
	uid := seedUser(t, db, "split-undo")
	client, call := correctionClients(t, db)
	cs := client(uid)
	type args = map[string]any
	t.Cleanup(func() {
		db.Unscoped().Where("user_id=?", uid).Delete(&model.Transaction{})
		db.Unscoped().Where("user_id=?", uid).Delete(&model.Position{})
	})
	account := call(cs, "create_account", args{"name": "cash", "account_type": "checking", "institution_slug": "manual"}, false)
	create := func() args {
		return call(cs, "create_transaction", args{"account_id": account["account_id"], "amount": "-3", "transaction_date": "2026-10-01"}, false)
	}
	first, second := create(), create()
	ids := []any{first["transaction_id"], second["transaction_id"]}
	split := args{"transaction_id": first["transaction_id"], "splits": []args{{"amount": "-1"}, {"amount": "-2"}}}
	for _, step := range []string{"add", "replace", "clear"} {
		batch := call(cs, "bulk_edit_transactions", args{"ids": ids, "hidden": true}, false)
		if batch["updated"] != float64(2) {
			t.Fatal(batch)
		}
		switch step {
		case "replace":
			split["splits"] = []args{{"amount": "-2.5"}, {"amount": "-0.5"}}
		case "clear":
			split["splits"] = []args{}
		}
		call(cs, "split_transaction", split, false)
		undone := call(cs, "undo_bulk_edit", args{"undo": batch["undo"]}, false)
		a, b := call(cs, "read_transactions", first, false), call(cs, "read_transactions", second, false)
		if undone["restored"] != float64(1) || a["hidden_at"] == nil || b["hidden_at"] != nil {
			t.Errorf("%s: restored=%v, edited hidden=%v, unchanged hidden=%v", step, undone["restored"], a["hidden_at"] != nil, b["hidden_at"] != nil)
		}
		call(cs, "edit_transaction", args{"transaction_id": first["transaction_id"], "hidden": false}, false)
	}
	if got := call(cs, "read_accounts", account, false)["balance"]; got != "-6" {
		t.Fatal(got)
	}
}
