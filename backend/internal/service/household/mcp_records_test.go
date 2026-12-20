package household_test

import (
	"fmt"
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
)

func TestMCPUnified_Records(t *testing.T) {
	_, db := newAggregator(t)
	user, other := seedUser(t, db, "records"), seedUser(t, db, "records-other")
	if err := db.Model(&model.User{}).Where("id = ?", user).Update("is_admin", true).Error; err != nil {
		t.Fatal(err)
	}
	foreignAccount := seedAccount(t, db, other, "private-marker")
	t.Cleanup(func() {
		for _, table := range []string{"transactions", "positions", "budgets", "categorization_rules", "savings_goals", "categories"} {
			if err := db.Exec("DELETE FROM "+table+" WHERE user_id=?", user).Error; err != nil {
				t.Error(err)
			}
		}
	})
	client, call := correctionClients(t, db)
	cs, foreign := client(user), client(other)
	type args = map[string]any
	edit := func(table, action string, id any, fields args) args {
		e := args{"table": table, "action": action}
		if id != nil {
			e["id"] = id
		}
		if fields != nil {
			e["fields"] = fields
		}
		return e
	}
	preview := func(edits []args, bad bool) args { return call(cs, "read_record_preview", args{"edits": edits}, bad) }
	apply := func(op string, edits ...args) args {
		p := preview(edits, false)
		order := args{"operation_id": op, "digest": p["digest"], "edits": edits}
		receipt := call(cs, "apply_records", order, false)
		if retry := call(cs, "apply_records", order, false); retry["receipt_id"] != receipt["receipt_id"] {
			t.Fatal(retry)
		}
		call(foreign, "read_record_undo", args{"undo_of": receipt["receipt_id"]}, true)
		return receipt
	}
	undo := func(op string, r args) {
		id := r["receipt_id"]
		p := call(cs, "read_record_undo", args{"undo_of": id}, false)
		call(cs, "undo_records", args{"operation_id": op, "undo_of": id, "digest": p["digest"]}, false)
		call(cs, "read_record_undo", args{"undo_of": id}, true)
	}
	read := func(table string, id any) args {
		input := args{"table": table, "id": id}
		call(foreign, "read_records", input, true)
		return call(cs, "read_records", input, false)["values"].(args)
	}
	changeID := func(r args, i int) any { return r["changes"].([]any)[i].(args)["record"].(args)["id"] }
	for _, name := range []string{"users", "pii_store", "sessions", "plaid_items", "plaid_source_rows", "correction_receipts", "household_members", "assets", "account_shares", "ingestion_jobs", "prices"} {
		call(cs, "read_records", args{"table": name}, true)
		preview([]args{edit(name, "delete", 1, nil)}, true)
	}
	preview([]args{edit("accounts", "delete", foreignAccount.ID, nil)}, true)
	preview([]args{edit("savings_goals", "create", nil, args{"name": "Trial", "account_id": fmt.Sprint(foreignAccount.ID), "target_amount": "5"})}, true)
	root := apply("root", edit("accounts", "create", nil, args{"name": "Cash", "institution_slug": "manual", "account_type": "cash"}), edit("categories", "create", nil, args{"name": "Fixture category"}))
	account, category := changeID(root, 0), changeID(root, 1)
	acct, cat := fmt.Sprint(account), fmt.Sprint(category)
	for _, field := range []string{"user_id", "holder_name", "account_number", "plaid_item_id", "deleted_at"} {
		preview([]args{edit("accounts", "update", account, args{field: "bad"})}, true)
	}
	preview([]args{edit("transactions", "create", nil, args{"amount": "0.0000000000000000001", "account_id": acct, "transaction_date": "2026-01-01"})}, true)
	child := apply("child",
		edit("transactions", "create", nil, args{"amount": "-5.000000000000000001", "account_id": acct, "category_id": cat, "transaction_date": "2026-02-03"}),
		edit("savings_goals", "create", nil, args{"name": "Trip", "target_amount": "100", "account_id": acct}),
		edit("budgets", "create", nil, args{"period": "monthly", "amount": "25", "category_id": cat}),
		edit("categorization_rules", "create", nil, args{"pattern": "test rule", "match_type": "contains", "category_id": cat, "account_id": acct}))
	txn, goal, budget, rule := changeID(child, 0), changeID(child, 1), changeID(child, 2), changeID(child, 3)
	if read("transactions", txn)["amount"] != "-5.000000000000000001" {
		t.Fatal("lost precision")
	}
	preview([]args{edit("categories", "delete", category, nil)}, true)
	rename := edit("accounts", "update", account, args{"name": "Pocket"})
	stale := preview([]args{rename}, false)
	updated := apply("edit", rename, edit("categories", "update", category, args{"name": "New fixture name"}), edit("transactions", "update", txn, args{"amount": "-2"}), edit("savings_goals", "update", goal, args{"account_id": ""}), edit("budgets", "update", budget, args{"amount": "33"}), edit("categorization_rules", "update", rule, args{"is_active": "false"}))
	if read("accounts", account)["name"] != "Pocket" || read("savings_goals", goal)["account_id"] != nil || read("categorization_rules", rule)["is_active"] != "false" {
		t.Fatal("update missing")
	}
	call(cs, "apply_records", args{"edits": []args{rename}, "digest": stale["digest"], "operation_id": "stale"}, true)
	undo("reverse", updated)
	if read("accounts", account)["name"] != "Cash" || read("transactions", txn)["amount"] != "-5.000000000000000001" || read("savings_goals", goal)["account_id"] != acct || read("budgets", budget)["amount"] != "25.000000000000000000" {
		t.Fatal("reverse incomplete")
	}
	conflict := []args{rename, edit("categories", "create", nil, args{"name": "Fixture category"})}
	p := preview(conflict, false)
	call(cs, "apply_records", args{"operation_id": "abort", "digest": p["digest"], "edits": conflict}, true)
	if read("accounts", account)["name"] != "Cash" {
		t.Fatal("partial write")
	}
	call(cs, "read_correction_receipt", args{"operation_id": "abort"}, true)
	removed := apply("remove", edit("transactions", "delete", txn, nil), edit("savings_goals", "delete", goal, nil))
	call(cs, "read_records", args{"table": "transactions", "id": txn}, true)
	undo("bring back", removed)
	if read("transactions", txn)["deleted_at"] != nil {
		t.Fatal("still removed")
	}
	call(cs, "read_record_undo", args{"undo_of": root["receipt_id"]}, true)
	preview([]args{edit("accounts", "delete", account, nil), edit("savings_goals", "update", goal, args{"account_id": acct})}, true)
	changed := apply("new-name", rename)
	apply("later", edit("accounts", "update", account, args{"name": "Later"}))
	call(cs, "read_record_undo", args{"undo_of": changed["receipt_id"]}, true)
	single := apply("temporary", edit("categories", "create", nil, args{"name": "Temporary category"}))
	undo("remove temporary", single)
	call(cs, "read_records", args{"table": "categories", "id": changeID(single, 0)}, true)
	ro := openReadOnlyKey(t, db, user, model.MCPUnified)
	call(ro, "read_records", args{"table": "budgets", "id": budget}, false)
	call(ro, "read_record_preview", args{"edits": []args{edit("savings_goals", "update", goal, args{"account_id": acct})}}, false)
}
