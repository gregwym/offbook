package mcptools_test

import (
	"net/http"
	"testing"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
)

func (w *world) admin(name string) int64 {
	w.Helper()
	id := w.user(name)
	w.ok(w.db.Model(&model.User{}).Where("id = ?", id).Update("is_admin", true).Error)
	return id
}

// A Debug key belongs to an administrator and reaches what nobody shared.
func TestDebugKey_ReadsAndChangesEveryUser(t *testing.T) {
	w := newWorld(t, config.Config{})
	admin, other := w.admin("debug-admin"), w.user("debug-other")
	account := w.account(other, "other-private-account", "checking")
	entry := w.entry(account, "other-merchant", "-3", today())
	c, _, _ := w.limitedKey(admin, w.keySession(admin), []string{"debug"})

	list, err := c.session.ListTools(t.Context(), nil)
	w.ok(err)
	if len(list.Tools) != 5 {
		t.Fatalf("debug tools: %d, want 5", len(list.Tools))
	}

	// Without a user the key stays with its own book.
	c.refuses("reconciliation", obj{"account_id": account.ID}, "not found")
	made := c.call("change", obj{"user_id": other, "edits": []obj{
		{"table": "balance_reports", "action": "create", "fields": obj{"account_id": account.ID, "balance": "4"}},
	}})
	text, failed := c.try("read", obj{"user_id": other, "view": "reconciliation", "input": obj{"account_id": account.ID}})
	if failed {
		t.Fatal(text)
	}
	contains(t, text, `"observed_quantity":"4"`)
	c.call("undo", obj{"user_id": other, "receipt_id": made["receipt_id"]})
	text, _ = c.try("read", obj{"user_id": other, "view": "reconciliation", "input": obj{"account_id": account.ID}})
	lacks(t, text, `"observed_quantity":"4"`)
	if text, failed = c.try("read", obj{"user_id": 999999999, "view": "accounts"}); !failed {
		t.Errorf("read for a missing user: %s", text)
	}

	amount := func() string {
		out := c.call("sql", obj{"statements": []string{"SELECT amount, note FROM (SELECT amount, NULL::text AS note FROM transactions WHERE id = " + itoa(entry.ID) + ") t"}})
		row := out["results"].([]any)[0].(obj)["rows"].([]any)[0].([]any)
		if row[1] != nil {
			t.Errorf("NULL came back as %v", row[1])
		}
		return row[0].(string)
	}
	before := amount()
	update := "UPDATE transactions SET amount = -8 WHERE id = " + itoa(entry.ID)
	text, failed = c.try("sql", obj{"statements": []string{update}, "preview": true})
	if failed {
		t.Fatal(text)
	}
	contains(t, text, `"command":"UPDATE 1"`, `"preview":true`)
	if text, failed = c.try("sql", obj{"statements": []string{update, "/**/commit"}, "preview": true}); !failed {
		t.Errorf("a preview committed: %s", text)
	}
	for name, statements := range map[string][]string{
		"a later failure":       {update, "SELECT * FROM no_such_table"},
		"an early commit":       {update, "commit;"},
		"a commented commit":    {update, "/* done */ -- now\nCOMMIT"},
		"a result that escapes": {update, "SELECT repeat(chr(1), 200000)"},
		"a result out of range": {update, "SELECT repeat('x', 1000) FROM generate_series(1, 2000)"},
		"nothing":               {},
	} {
		if text, failed = c.try("sql", obj{"statements": statements}); !failed {
			t.Errorf("%s: %s", name, text)
		}
		lacks(t, text, "could not confirm")
	}
	if got := amount(); got != before {
		t.Fatalf("amount %s after a preview and failures, want %s", got, before)
	}
	c.call("sql", obj{"statements": []string{update}})
	if got := amount(); got == before {
		t.Errorf("amount is still %s after the write", got)
	}
	mustTry(c, "SET application_name = 'left-behind'")
	for range 5 {
		lacks(t, mustTry(c, "SHOW application_name"), "left-behind")
	}
	contains(t, mustTry(c, "SELECT email FROM users WHERE id = "+itoa(other)), "debug-other")
}

func mustTry(c client, statement string) string {
	c.Helper()
	text, failed := c.try("sql", obj{"statements": []string{statement}})
	if failed {
		c.Fatal(text)
	}
	return text
}

func TestDebugKey_OnlyForAdministrators(t *testing.T) {
	w := newWorld(t, config.Config{})
	member, other := w.user("debug-member"), w.user("debug-target")
	cookie := w.keySession(member)
	limited, _, id := w.limitedKey(member, cookie, []string{"personal:accounts"})
	debug := `{"name":"D","full_access":false,"scopes":["debug"]}`
	if status, raw := w.keyRequest(http.MethodPost, "/me/mcp-keys", cookie, debug); status != http.StatusForbidden {
		t.Errorf("a member created a Debug key: HTTP %d %s", status, raw)
	}
	if status, raw := w.keyRequest(http.MethodPatch, "/me/mcp-keys/"+itoa(id), cookie, debug); status != http.StatusForbidden {
		t.Errorf("a member raised a key to Debug: HTTP %d %s", status, raw)
	}
	admin := w.keySession(w.admin("debug-mixed"))
	if status, raw := w.keyRequest(http.MethodPost, "/me/mcp-keys", admin, `{"scopes":["debug","personal:totals"]}`); status != http.StatusBadRequest {
		t.Errorf("a mixed key was created: HTTP %d %s", status, raw)
	}

	// Full access of an administrator stays with that administrator.
	full := w.connect(w.admin("debug-full"))
	for name, c := range map[string]client{"limited": limited, "full": full} {
		text, failed := c.try("read", obj{"user_id": other, "view": "accounts"})
		if !failed {
			t.Errorf("%s key read another user: %s", name, text)
		}
		contains(t, text, "needs a Debug key")
		if text, refused := c.rejectsTool("sql", obj{"statements": []string{"SELECT 1"}}); !refused {
			t.Errorf("%s key ran SQL: %s", name, text)
		}
	}
	text, failed := full.try("change", obj{"user_id": other, "edits": []obj{{"table": "savings_goals", "action": "create", "fields": obj{"name": "x", "target_amount": "1"}}}})
	if !failed {
		t.Errorf("full key changed another user: %s", text)
	}
}
