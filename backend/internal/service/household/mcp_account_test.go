package household_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

func TestMCPUnified_AccountActions(t *testing.T) {
	_, db := newAggregator(t)
	user, other := seedUser(t, db, "exercise"), seedUser(t, db, "foreign")
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	client, call := correctionClients(t, db)
	cs, foreign := client(user), client(other)
	type args = map[string]any
	t.Cleanup(func() {
		db.Unscoped().Where("user_id=?", user).Delete(&model.Transaction{})
		db.Where("user_id=?", user).Delete(&model.AccountBalanceObservation{})
		db.Unscoped().Where("user_id=?", user).Delete(&model.Position{})
	})
	const opening = "1.000000000000000001"
	const reported = "19.000000000000000001"
	create := args{"name": "Lab", "institution_slug": "manual", "account_type": "checking", "balance": opening, "last_four": "9999"}
	for _, k := range []string{"user_id", "holder_name", "address", "account_number", "routing_number"} {
		create[k] = "restricted"
		call(cs, "create_account", create, true)
		delete(create, k)
	}
	create["balance"] = "0.0000000000000000001"
	call(cs, "create_account", create, true)
	create["balance"] = opening
	id := call(cs, "create_account", create, false)["account_id"]

	// A failed account change must not publish a new currency to all users.
	var before, after int64
	assets := db.Model(&model.Asset{}).Where("symbol IN ?", []string{"BADCREATE", "BADUPDATE", "US1", "EU7"})
	must(assets.Count(&before).Error)
	call(cs, "create_account", args{"name": "lab", "institution_slug": "manual", "account_type": "checking", "currency": "BADCREATE"}, true)
	call(cs, "update_account", args{"account_id": id, "currency": "BADUPDATE"}, true)
	call(cs, "create_account", args{"name": "lab", "institution_slug": "manual", "account_type": "checking", "currency": "US1"}, true)
	call(cs, "update_account", args{"account_id": id, "currency": "EU7"}, true)
	must(assets.Count(&after).Error)
	if before != after {
		t.Errorf("invalid currencies added %d global assets", after-before)
	}

	euroID := call(cs, "create_account", args{"name": "Euro", "institution_slug": "manual", "account_type": "checking", "currency": " eur "}, false)["account_id"]
	if got := call(cs, "read_accounts", args{"account_id": euroID}, false)["currency"]; got != "EUR" {
		t.Fatalf("new currency = %v", got)
	}

	accountID := int64(id.(float64))
	pii := repository.NewPIIRepository(db)
	t.Cleanup(func() { must(pii.DeleteAll(context.Background(), "account", accountID)) })
	for _, field := range []string{"holder_name", "address", "account_number", "routing_number"} {
		must(pii.Set(t.Context(), "account", accountID, field, "private-marker"))
		call(cs, "update_account", args{"account_id": id, field: "restricted"}, true)
	}
	call(cs, "update_account", args{"account_id": id, "last_four": "123456789"}, true)
	call(cs, "update_account", args{"account_id": id, "balance": "5"}, true)
	read := args{"account_id": id}
	call(foreign, "update_account", args{"account_id": id, "name": "bad"}, true)
	call(cs, "update_account", args{"account_id": id, "name": "Verified", "last_four": ""}, false)
	got := call(cs, "read_accounts", read, false)
	if got["name"] != "Verified" || got["last_four"] != nil {
		t.Fatal(got)
	}
	if got["balance"] != opening || got["currency"] != "USD" {
		t.Fatal(got)
	}
	report := args{"account_id": id, "balance": reported}
	call(foreign, "report_balance", report, true)
	call(cs, "report_balance", args{"account_id": id, "balance": "0", "as_of": "2999-01-01"}, true)
	call(cs, "report_balance", args{"account_id": id, "balance": "1", "as_of": "bad"}, true)
	call(cs, "report_balance", args{"account_id": id, "balance": "19.0000000000000000001"}, true)
	result := call(cs, "report_balance", report, false)
	if result["recorded"] != nil {
		t.Fatal("unexpected adjustment")
	}
	latest := func() args {
		t.Helper()
		res, e := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "read_reconciliation", Arguments: read})
		must(e)
		raw, e := json.Marshal(res.StructuredContent)
		must(e)
		var r struct{ Data []args }
		must(json.Unmarshal(raw, &r))
		var req args
		for _, row := range r.Data {
			if row["can_confirm"] == true {
				req = args{"account_id": id, "asset_id": row["asset_id"], "observation_id": row["observation_id"], "difference": row["difference"], "current": row["current"]}
			}
		}
		if req == nil || req["difference"] != "18" || req["current"] != opening {
			t.Fatal(r)
		}
		return req
	}
	stale := latest()
	call(cs, "report_balance", report, false)
	call(cs, "confirm_difference", stale, true)
	req := latest()
	call(foreign, "confirm_difference", req, true)
	req["difference"] = "17"
	call(cs, "confirm_difference", req, true)
	req["difference"] = "18"
	rec := call(cs, "confirm_difference", req, false)
	if rec["amount"] != "18" {
		t.Fatal(rec)
	}
	call(cs, "confirm_difference", req, true)
	if after := call(cs, "read_accounts", read, false)["balance"]; after != reported {
		t.Fatal(after)
	}
	linked := seedAccount(t, db, user, "bank")
	must(db.Model(linked).Update("plaid_account_id", "linked").Error)
	call(cs, "report_balance", args{"account_id": linked.ID, "balance": "5"}, true)
	must(db.Model(linked).Update("account_type", "credit_card").Error)
	for _, name := range []string{"read_accounts", "read_reconciliation", "read_personal_data_health"} {
		input := args{}
		if name != "read_personal_data_health" {
			input["account_id"] = linked.ID
		}
		res, e := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: input})
		must(e)
		raw, e := json.Marshal(res.StructuredContent)
		must(e)
		if res.IsError || !strings.Contains(string(raw), `"statement_status":"unverified"`) || strings.Contains(string(raw), `"needs_attention":true`) {
			t.Fatalf("%s missing unverified card: %s", name, raw)
		}
	}
	cash := call(cs, "create_account", args{"name": "Wallet", "institution_slug": "manual", "account_type": "cash"}, false)
	first := call(cs, "report_balance", args{"account_id": cash["account_id"], "balance": "-2.000000000000000001", "as_of": "2026-01-01"}, false)
	if txn := first["recorded"].(args); txn["kind"] != "opening_balance" || txn["amount"] != "-2.000000000000000001" {
		t.Fatal(first)
	}
	call(cs, "delete_account", args{"account_id": 0}, true)
	call(foreign, "delete_account", read, true)
	call(cs, "delete_account", read, false)
	call(cs, "read_accounts", read, true)
	values, err := pii.GetAll(t.Context(), "account", accountID)
	must(err)
	if len(values) != 4 {
		t.Fatal("private fields changed")
	}
	for _, v := range values {
		if v != "private-marker" {
			t.Fatal("private field overwritten")
		}
	}
	var original model.Account
	must(db.Unscoped().First(&original, accountID).Error)
	if !original.DeletedAt.Valid {
		t.Fatal("expected soft deletion")
	}
}
