package household_test

import (
	"encoding/json"
	"testing"

	"github.com/gregwym/offbook/backend/internal/mcpserver/mcpservertest"
	"github.com/gregwym/offbook/backend/internal/model"
)

func TestMCPUnified_TransferActions(t *testing.T) {
	_, db := newAggregator(t)
	owner, neighbor := seedUser(t, db, "transfer-owner"), seedUser(t, db, "other")
	first, second := seedAccount(t, db, owner, "checking"), seedAccount(t, db, owner, "savings")
	client, call := correctionClients(t, db)
	cs, other := client(owner), client(neighbor)
	type args = map[string]any
	t.Cleanup(func() {
		db.Unscoped().Where("user_id=?", owner).Delete(&model.TransferMatchDismissal{})
		db.Unscoped().Where("user_id=?", owner).Delete(&model.Transaction{})
		db.Unscoped().Where("user_id=?", owner).Delete(&model.Position{})
	})
	create := func(account int64, amount string) args {
		return call(cs, "create_transaction", args{"account_id": account, "amount": amount, "transaction_date": "2026-10-01"}, false)
	}
	history := func(view string, want int) {
		t.Helper()
		r, err := cs.CallTool(t.Context(), mcpservertest.Action("read_history", args{"view": view}))
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(r.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var body struct{ Data []args }
		if err = json.Unmarshal(b, &body); err != nil || r.IsError || len(body.Data) != want {
			t.Fatalf("%s: %s %v", view, b, err)
		}
	}
	a, b := create(first.ID, "-1.000000000000000001"), create(second.ID, "1.000000000000000001")
	pair := args{"transaction_id_a": a["transaction_id"], "transaction_id_b": b["transaction_id"]}
	history("transfer_candidates", 1)
	for _, name := range []string{"confirm_transfer", "dismiss_transfer"} {
		call(other, name, pair, true)
		call(cs, name, args{"transaction_id_a": 0, "transaction_id_b": b["transaction_id"]}, true)
	}
	call(cs, "confirm_transfer", pair, false)
	call(cs, "confirm_transfer", pair, true)
	call(other, "unlink_transfer", a, true)
	call(cs, "delete_transaction", b, true)
	check := func(id args, partner any) {
		t.Helper()
		row := call(cs, "read_transactions", id, false)
		if row["transfer_pair_id"] != partner || row["is_transfer"] != (partner != nil) {
			t.Fatal(row)
		}
	}
	check(a, b["transaction_id"])
	check(b, a["transaction_id"])
	history("transfer_candidates", 0)
	// Older competing confirmations could leave C pointing at A even though A links to B.
	c := create(second.ID, "1.000000000000000001")
	if err := db.Model(&model.Transaction{}).Where("id = ? AND user_id = ?", c["transaction_id"], owner).
		Updates(args{"is_transfer": true, "transfer_pair_id": a["transaction_id"]}).Error; err != nil {
		t.Fatal(err)
	}
	call(cs, "unlink_transfer", c, false)
	check(c, nil)
	check(a, b["transaction_id"])
	check(b, a["transaction_id"])
	call(cs, "delete_transaction", c, false)
	call(cs, "unlink_transfer", b, false)
	call(cs, "unlink_transfer", a, true)
	check(a, nil)
	check(b, nil)
	history("transfer_candidates", 1)
	call(cs, "dismiss_transfer", pair, false)
	call(cs, "dismiss_transfer", pair, false)
	history("transfer_candidates", 0)
	history("transfer_dismissals", 1)
	for id, want := range map[int64]string{first.ID: "-1.000000000000000001", second.ID: "1.000000000000000001"} {
		if got := call(cs, "read_accounts", args{"account_id": id}, false)["balance"]; got != want {
			t.Fatal(got, want)
		}
	}
}
