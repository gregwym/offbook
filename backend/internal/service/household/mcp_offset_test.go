package household_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/mcpserver/mcpservertest"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

func correctionClients(t *testing.T, db *gorm.DB) (func(int64) *mcp.ClientSession, func(*mcp.ClientSession, string, map[string]any, bool) map[string]any) {
	t.Helper()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(router.New(config.Config{SessionSecret: testSecret, FrontendURL: "http://localhost"}, db))
	t.Cleanup(server.Close)
	keys := auth.NewMCPKeyService(repository.NewMCPKeyRepository(db), testSecret)
	client := func(uid int64) *mcp.ClientSession {
		token, err := keys.IssueUserKey(ctx, model.MCPUnified, uid)
		must(err)
		c := mcp.NewClient(&mcp.Implementation{Name: "test-offset", Version: "1"}, nil)
		cs, err := c.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/api/v1/mcp", HTTPClient: &http.Client{Transport: mcpBearer(token)}, MaxRetries: -1}, nil)
		must(err)
		t.Cleanup(func() { _ = cs.Close() })
		return cs
	}

	call := func(session *mcp.ClientSession, name string, input map[string]any, bad bool) map[string]any {
		t.Helper()
		res, err := session.CallTool(ctx, mcpservertest.Action(name, input))
		must(err)
		wire, err := json.Marshal(res)
		must(err)
		if strings.Contains(string(wire), "private-marker") || res.IsError != bad {
			t.Fatalf("%s: %s", name, wire)
		}
		if bad {
			return nil
		}
		body, err := json.Marshal(res.StructuredContent)
		must(err)
		var r struct{ Data map[string]any }
		must(json.Unmarshal(body, &r))
		return r.Data
	}
	return client, call
}

func TestMCPUnified_OffsetAndUndo(t *testing.T) {
	_, db := newAggregator(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	user := seedUser(t, db, "offset")
	other := seedUser(t, db, "other")
	first, second := seedAccount(t, db, user, "first"), seedAccount(t, db, user, "second")
	t.Cleanup(func() {
		db.Unscoped().Where("user_id=?", user).Delete(&model.Transaction{})
		db.Unscoped().Where("user_id=?", user).Delete(&model.Position{})
	})
	flow := func(a *model.Account, amount string) int64 {
		note := "private-marker"
		row := model.Transaction{UserID: user, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID, TransactionDate: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), Source: "manual", Kind: model.KindFlow, Amount: decimal.RequireFromString(amount), Notes: &note}
		must(db.Create(&row).Error)
		return row.ID
	}
	debit, credit := flow(first, "-7.000000000000000001"), flow(second, "20")
	client, call := correctionClients(t, db)
	cs, foreign := client(user), client(other)
	type args = map[string]any
	preview := func() args {
		return call(cs, "read_correction_preview", args{"items": []args{{"transaction_id": credit, "action": "offset"}, {"transaction_id": debit, "action": "offset"}}}, false)
	}
	order := func(op string, p args) args {
		return args{"operation_id": op, "digest": p["digest"], "lines": p["lines"]}
	}
	check := func(adjustments, receipts int64, want string) {
		t.Helper()
		var n int64
		must(db.Model(&model.Transaction{}).Where("user_id=? AND kind=?", user, model.KindAdjustment).Count(&n).Error)
		if n != adjustments {
			t.Fatalf("adjustments %d want %d", n, adjustments)
		}
		must(db.Table("correction_receipts").Where("user_id=?", user).Count(&n).Error)
		if n != receipts {
			t.Fatalf("receipts %d want %d", n, receipts)
		}
		if want != "" {
			var pos model.Position
			must(db.Take(&pos, "user_id=? AND account_id=?", user, first.ID).Error)
			if pos.Quantity.String() != want {
				t.Fatalf("quantity %s want %s", pos.Quantity, want)
			}
		}
	}
	plan := preview()
	tampered := order("bad", plan)
	tampered["lines"].([]any)[1].(args)["delta"] = "99"
	call(cs, "apply_correction", tampered, true)
	stale := order("first", preview())
	flow(first, "1")
	call(cs, "apply_correction", stale, true)
	req := order("first", preview())
	call(foreign, "apply_correction", req, true)
	check(0, 0, "")
	receipt := call(cs, "apply_correction", req, false)
	id := receipt["receipt_id"]
	if id == nil || call(cs, "apply_correction", req, false)["receipt_id"] != id {
		t.Fatal("lost response retry")
	}
	check(2, 1, "1")
	if call(cs, "read_correction_receipt", args{"receipt_id": id}, false)["needs_review"] != nil {
		t.Fatal("fresh receipt flagged")
	}
	req["operation_id"] = "second"
	call(cs, "apply_correction", req, true)
	call(foreign, "read_correction_preview", args{"undo_of": id}, true)
	withdraw := func(id any, op string) args {
		p := call(cs, "read_correction_preview", args{"items": []args{{"transaction_id": id, "action": "withdraw_adjustment"}}}, false)
		return order(op, p)
	}
	undoOrder := func(id any, op string) args {
		p := call(cs, "read_correction_preview", args{"undo_of": id}, false)
		u := order(op, p)
		u["undo_of"] = id
		return u
	}
	u := undoOrder(id, "undo")
	call(cs, "apply_correction", order("wrong-tool", u), true)
	wrong := order("wrong-tool", req)
	wrong["undo_of"] = 0
	call(cs, "undo_correction", wrong, true)
	flow(first, "2")
	call(cs, "undo_correction", u, true)
	check(2, 1, "1")
	u = undoOrder(id, "undo")
	call(foreign, "undo_correction", u, true)

	// Restoring one member preserves its row version but invalidates the
	// earlier approval to remove the whole group.
	member := receipt["changes"].([]any)[1].(args)["transaction_id"]
	single := call(cs, "withdraw_adjustments", withdraw(member, "one"), false)
	putBack := undoOrder(single["receipt_id"], "put-back")
	call(cs, "undo_correction", putBack, false)
	fresh := undoOrder(id, "undo")
	if fresh["digest"] == u["digest"] {
		t.Error("group preview ignored member restoration")
	}
	call(cs, "undo_correction", u, true)
	check(2, 3, "3")
	u = fresh
	undo := call(cs, "undo_correction", u, false)
	if undo["undo_of"] != id || call(cs, "undo_correction", u, false)["receipt_id"] != undo["receipt_id"] {
		t.Fatal("undo replay")
	}
	check(0, 4, "-4.000000000000000001")
	u["operation_id"] = "again"
	call(cs, "undo_correction", u, true)
	call(cs, "read_correction_preview", args{"undo_of": id}, true)
	next := order("third", preview())
	applied := call(cs, "apply_correction", next, false)
	edited := call(cs, "read_correction_preview", args{"undo_of": applied["receipt_id"]}, false)
	staleUndo := order("edited", edited)
	staleUndo["undo_of"] = applied["receipt_id"]
	target := applied["changes"].([]any)[1].(args)["transaction_id"]
	must(db.Model(&model.Transaction{}).Where("user_id=? AND id=?", user, int64(target.(float64))).Update("notes", "later edit").Error)
	call(cs, "undo_correction", staleUndo, true)
	audit := call(cs, "read_correction_receipt", args{"operation_id": "third"}, false)
	if audit["needs_review"] != true {
		t.Fatal("missing review warning")
	}
	call(cs, "read_correction_preview", args{"undo_of": applied["receipt_id"]}, true)
	review := func(filters args, want int) {
		t.Helper()
		filters["account_id"] = first.ID
		res, err := cs.CallTool(ctx, mcpservertest.Action("read_reconciliation", filters))
		must(err)
		raw, err := json.Marshal(res.StructuredContent)
		must(err)
		var result struct {
			IDs []int64 `json:"adjustments_to_review"`
		}
		must(json.Unmarshal(raw, &result))
		if res.IsError || len(result.IDs) != want || (want == 1 && float64(result.IDs[0]) != target) {
			t.Fatalf("unexpected review list %s", raw)
		}
	}
	review(args{}, 1)
	review(args{"from": "2026-09-02"}, 0)
	review(args{"asset_id": first.PrimaryQuoteAssetID + 1}, 0)
	review(args{"to": "2026-09-01"}, 1)
	remove := withdraw(target, "remove")
	call(cs, "apply_correction", remove, true)
	call(cs, "withdraw_adjustments", next, true)
	call(foreign, "withdraw_adjustments", remove, true)
	must(db.Model(&model.Transaction{}).Where("id=?", debit).Update("notes", "original changed").Error)
	call(cs, "withdraw_adjustments", remove, true)
	check(2, 5, "3")
	remove = withdraw(target, "remove")
	removal := call(cs, "withdraw_adjustments", remove, false)
	if call(cs, "withdraw_adjustments", remove, false)["receipt_id"] != removal["receipt_id"] {
		t.Fatal("withdraw retry")
	}
	call(cs, "apply_correction", remove, true)
	remove["operation_id"] = "another"
	call(cs, "withdraw_adjustments", remove, true)
	review(args{}, 0)
	check(1, 6, "-4.000000000000000001")
	audit = call(cs, "read_correction_receipt", args{"operation_id": "third"}, false)
	if audit["needs_review"] != nil || audit["changes"].([]any)[1].(args)["withdrawn_by"] != removal["receipt_id"] {
		t.Fatal("missing withdrawal link")
	}
	back := undoOrder(removal["receipt_id"], "restore")
	call(cs, "withdraw_adjustments", order("wrong", back), true)
	call(foreign, "undo_correction", back, true)
	restored := call(cs, "undo_correction", back, false)
	if call(cs, "undo_correction", back, false)["receipt_id"] != restored["receipt_id"] {
		t.Fatal("restore retry")
	}
	back["operation_id"] = "again-restore"
	call(cs, "undo_correction", back, true)
	call(cs, "withdraw_adjustments", remove, true)
	check(2, 7, "3")
	review(args{}, 1)
	var row model.Transaction
	must(db.First(&row, "id=?", int64(target.(float64))).Error)
	if row.Notes == nil || *row.Notes != "later edit" || row.DeletedBy != nil {
		t.Fatal("metadata not restored")
	}

	// A later adjustment for the same observation must not be doubled by undo.
	obs := model.AccountBalanceObservation{UserID: user, AccountID: first.ID, AssetID: first.PrimaryQuoteAssetID, AsOf: row.TransactionDate, Source: "plaid", ObservedQuantity: decimal.Zero}
	must(db.Create(&obs).Error)
	t.Cleanup(func() { db.Delete(&obs) })
	adjustment := func() int64 {
		a := model.Transaction{UserID: user, AccountID: first.ID, AssetID: obs.AssetID, Amount: decimal.NewFromInt(-3), TransactionDate: obs.AsOf, Source: "system", Kind: model.KindAdjustment, CausedByObservationID: &obs.ID}
		must(db.Create(&a).Error)
		return a.ID
	}
	old := adjustment()
	removed := call(cs, "withdraw_adjustments", withdraw(old, "remove-old"), false)
	replace := undoOrder(removed["receipt_id"], "restore-old")
	adjustment()
	call(cs, "undo_correction", replace, true)
	call(cs, "read_correction_preview", args{"undo_of": removed["receipt_id"]}, true)
	_ = client(user)
	if _, err := cs.CallTool(ctx, mcpservertest.Action("apply_correction", next)); err == nil {
		t.Fatal("revoked key accepted")
	}
	check(3, 8, "3")
}
