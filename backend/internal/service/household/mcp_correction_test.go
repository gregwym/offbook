package household_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/mcpserver/mcpservertest"
	"github.com/gregwym/offbook/backend/internal/model"
)

func TestMCPUnified_CorrectionReceipt(t *testing.T) {
	_, db := newAggregator(t)
	owner, other := seedUser(t, db, "receipt-owner"), seedUser(t, db, "receipt-other")
	key := sha256.Sum256([]byte("private-operation"))
	insert := func(user int64, hash [32]byte, undo any) int64 {
		t.Helper()
		var id int64
		if err := db.Raw(`INSERT INTO correction_receipts(user_id,operation_hash,request_digest,undo_of,changes)
 VALUES(?,?,?,?, '[
 {"account_id":1,"transaction_id":2,"asset_id":3,"action":"opening",
 "before":{"amount":"0","date":"2026-12-01","address":"private-address"},
 "after":{"amount":"-11.250000000000000001","date":"2026-12-01"},
 "account_number":"private-account","routing_number":"private-routing","holder_name":"private-holder"}]') RETURNING id`, user, hash[:], key[:], undo).Scan(&id).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}
	original := insert(owner, key, nil)
	undo := insert(owner, sha256.Sum256([]byte("undo")), original)
	foreign := insert(other, key, nil)
	cs := openReadOnlyKey(t, db, owner, model.MCPUnified)
	read := func(args map[string]any, wantError bool) string {
		t.Helper()
		out, err := cs.CallTool(t.Context(), mcpservertest.Action("read_correction_receipt", args))
		if err != nil || out.IsError != wantError {
			t.Fatalf("unexpected result %v %v", out, err)
		}
		raw, err := json.Marshal(out)
		if err != nil || strings.Contains(string(raw), "private-") || strings.Contains(string(raw), "hash") || strings.Contains(string(raw), "digest") {
			t.Fatal("unsafe response", err)
		}
		return string(raw)
	}
	out := read(map[string]any{"operation_id": "private-operation"}, false)
	for _, want := range []string{fmt.Sprintf(`"receipt_id":%d`, original), fmt.Sprintf(`"undone_by":%d`, undo), `"amount":"0"`, `"amount":"-11.250000000000000001"`} {
		if !strings.Contains(out, want) {
			t.Fatal("missing", want, out)
		}
	}
	if !strings.Contains(read(map[string]any{"receipt_id": undo}, false), fmt.Sprintf(`"undo_of":%d`, original)) {
		t.Fatal("missing link")
	}
	for _, args := range []map[string]any{{}, {"operation_id": " "}, {"receipt_id": -1}, {"receipt_id": foreign}, {"operation_id": "private-unknown"}, {"receipt_id": original, "operation_id": "private-operation"}} {
		read(args, true)
	}
	if err := db.Exec(`UPDATE correction_receipts SET changes = jsonb_set(changes, '{0,action}', '"private-action"') WHERE id=?`, original).Error; err != nil {
		t.Fatal(err)
	}
	read(map[string]any{"receipt_id": original}, true)
}
