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
	// Existing links from older data keep both rows pointing at each other.
	if err := db.Model(&model.Transaction{}).Where("id = ? AND user_id = ?", a["transaction_id"], owner).
		Updates(args{"is_transfer": true, "transfer_pair_id": b["transaction_id"]}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.Transaction{}).Where("id = ? AND user_id = ?", b["transaction_id"], owner).
		Updates(args{"is_transfer": true, "transfer_pair_id": a["transaction_id"]}).Error; err != nil {
		t.Fatal(err)
	}
	check := func(id args, partner any) {
		t.Helper()
		row := call(cs, "read_transactions", id, false)
		if row["transfer_pair_id"] != partner || row["is_transfer"] != (partner != nil) {
			t.Fatal(row)
		}
	}
	check(a, b["transaction_id"])
	check(b, a["transaction_id"])
	for _, name := range []string{"confirm_transfer", "dismiss_transfer"} {
		res, err := cs.CallTool(t.Context(), mcpservertest.Action(name, args{"transaction_id_a": a["transaction_id"], "transaction_id_b": b["transaction_id"]}))
		if err == nil && !res.IsError {
			t.Fatalf("%s is still available", name)
		}
	}
	call(other, "unlink_transfer", a, true)
	call(cs, "unlink_transfer", args{"transaction_id": 0}, true)
	// An older one-sided reference can leave C pointing at A even though A links to B.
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
	// Historical dismissals stay readable; the removed candidates view errors.
	if err := db.Create(&model.TransferMatchDismissal{
		UserID: owner, TransactionLowID: int64(a["transaction_id"].(float64)), TransactionHighID: int64(b["transaction_id"].(float64)),
	}).Error; err != nil {
		t.Fatal(err)
	}
	history("transfer_dismissals", 1)
	r, err := cs.CallTool(t.Context(), mcpservertest.Action("read_history", args{"view": "transfer_candidates"}))
	if err != nil || !r.IsError {
		t.Fatalf("removed transfer_candidates view: result=%+v err=%v", r, err)
	}
	for id, want := range map[int64]string{first.ID: "-1.000000000000000001", second.ID: "1.000000000000000001"} {
		if got := call(cs, "read_accounts", args{"account_id": id}, false)["balance"]; got != want {
			t.Fatal(got, want)
		}
	}
}
