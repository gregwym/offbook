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

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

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
	cs, foreign := client(user), client(other)
	type args = map[string]any
	call := func(session *mcp.ClientSession, name string, input args, bad bool) args {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: input})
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
		var r struct{ Data args }
		must(json.Unmarshal(body, &r))
		return r.Data
	}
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
	reverse := func() args {
		p := call(cs, "read_correction_preview", args{"undo_of": id}, false)
		u := order("undo", p)
		u["undo_of"] = id
		return u
	}
	u := reverse()
	call(cs, "apply_correction", order("wrong-tool", u), true)
	wrong := order("wrong-tool", req)
	wrong["undo_of"] = 0
	call(cs, "undo_correction", wrong, true)
	flow(first, "2")
	call(cs, "undo_correction", u, true)
	check(2, 1, "1")
	u = reverse()
	call(foreign, "undo_correction", u, true)
	undo := call(cs, "undo_correction", u, false)
	if undo["undo_of"] != id || call(cs, "undo_correction", u, false)["receipt_id"] != undo["receipt_id"] {
		t.Fatal("undo replay")
	}
	check(0, 2, "-4.000000000000000001")
	u["operation_id"] = "again"
	call(cs, "undo_correction", u, true)
	call(cs, "read_correction_preview", args{"undo_of": id}, true)
	next := order("third", preview())
	applied := call(cs, "apply_correction", next, false)
	edited := call(cs, "read_correction_preview", args{"undo_of": applied["receipt_id"]}, false)
	staleUndo := order("edited", edited)
	staleUndo["undo_of"] = applied["receipt_id"]
	must(db.Model(&model.Transaction{}).Where("user_id=? AND kind=?", user, model.KindAdjustment).Update("notes", "later edit").Error)
	call(cs, "undo_correction", staleUndo, true)
	audit := call(cs, "read_correction_receipt", args{"operation_id": "third"}, false)
	if audit["needs_review"] != true {
		t.Fatal("missing review warning")
	}
	call(cs, "read_correction_preview", args{"undo_of": applied["receipt_id"]}, true)
	_ = client(user)
	if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "apply_correction", Arguments: next}); err == nil {
		t.Fatal("revoked key accepted")
	}
	check(2, 3, "3")
}
