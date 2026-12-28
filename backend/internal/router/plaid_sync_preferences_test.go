package router_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
)

// A new connection starts with automatic sync on and immediate reauth
// reminders. Settings updates persist per connection, shared by its accounts.
func TestSyncPreferencesDefaultsUpdateAndAccounts(t *testing.T) {
	b := newRelinkBank(t)
	c := b.connect(firstConnection())

	item := b.listed()[c.id]
	if item["sync_paused"] != false || item["reauth_reminder_days"] != float64(0) {
		t.Fatalf("defaults: paused=%v days=%v, want false and 0", item["sync_paused"], item["reauth_reminder_days"])
	}
	complete, _ := item["last_complete_sync_at"].(string)
	if complete == "" {
		t.Fatalf("last_complete_sync_at missing after a successful sync: %v", item["last_complete_sync_at"])
	}
	before := b.stored(c).UpdatedAt

	var out struct{ Data fields }
	b.call("PATCH", "/plaid/items/"+c.id+"/preferences", fields{"reauth_reminder_days": 7}, 200, &out)
	if out.Data["reauth_reminder_days"] != float64(7) || out.Data["sync_paused"] != false || out.Data["plaid_item_id"] != c.id {
		t.Fatalf("after saving days: %v", out.Data)
	}

	b.call("PATCH", "/plaid/items/"+c.id+"/preferences", fields{"sync_paused": true}, 200, &out)
	if out.Data["sync_paused"] != true || out.Data["reauth_reminder_days"] != float64(7) {
		t.Fatalf("after pausing: %v", out.Data)
	}
	stored := b.stored(c)
	if !stored.SyncPaused || stored.ReauthReminderDays != 7 {
		t.Fatalf("stored paused=%v days=%d, want true and 7", stored.SyncPaused, stored.ReauthReminderDays)
	}
	// Saving preferences must not look like a newer sync result.
	if !stored.UpdatedAt.Equal(before) {
		t.Errorf("preference save changed updated_at from %v to %v", before, stored.UpdatedAt)
	}

	// Persisted across requests (refresh, another device, restart).
	item = b.listed()[c.id]
	if item["sync_paused"] != true || item["reauth_reminder_days"] != float64(7) {
		t.Fatalf("reloaded: paused=%v days=%v", item["sync_paused"], item["reauth_reminder_days"])
	}

	// Every account of the connection carries the same preferences.
	var accounts struct{ Data []fields }
	b.call("GET", "/accounts", nil, 200, &accounts)
	if len(accounts.Data) != 3 {
		t.Fatalf("accounts = %d, want 3", len(accounts.Data))
	}
	for _, account := range accounts.Data {
		if account["sync_paused"] != true || account["reauth_reminder_days"] != float64(7) {
			t.Errorf("account %v: paused=%v days=%v, want true and 7", account["name"], account["sync_paused"], account["reauth_reminder_days"])
		}
		if account["last_complete_sync_at"] != complete {
			t.Errorf("account %v: last_complete_sync_at=%v, want %q", account["name"], account["last_complete_sync_at"], complete)
		}
	}
	accountID := int64(accounts.Data[0]["id"].(float64))
	var detail struct{ Data fields }
	b.call("GET", fmt.Sprintf("/accounts/%d", accountID), nil, 200, &detail)
	if detail.Data["sync_paused"] != true || detail.Data["reauth_reminder_days"] != float64(7) || detail.Data["last_complete_sync_at"] != complete {
		t.Errorf("account detail: paused=%v days=%v complete=%v", detail.Data["sync_paused"], detail.Data["reauth_reminder_days"], detail.Data["last_complete_sync_at"])
	}

	// Another connection to the same bank keeps its own defaults.
	c2 := b.connect(&connection{id: "second", accounts: []fields{
		bankAccount("second-checking", "Second Checking", "0501", "depository", "checking", 50),
	}})
	other := b.listed()[c2.id]
	if other["sync_paused"] != false || other["reauth_reminder_days"] != float64(0) {
		t.Errorf("second connection: paused=%v days=%v, want defaults", other["sync_paused"], other["reauth_reminder_days"])
	}

	// No product ceiling on the delay.
	b.call("PATCH", "/plaid/items/"+c.id+"/preferences", fields{"reauth_reminder_days": int64(1000000000000)}, 200, &out)
	if out.Data["reauth_reminder_days"] != float64(1000000000000) {
		t.Errorf("large delay: %v", out.Data["reauth_reminder_days"])
	}
}

func TestSyncPreferencesValidationAndOwnerOnly(t *testing.T) {
	b := newRelinkBank(t)
	c := b.connect(firstConnection())

	for _, body := range []any{
		fields{"reauth_reminder_days": -1},
		fields{"reauth_reminder_days": 1.5},
		fields{"reauth_reminder_days": "7"},
		fields{"sync_paused": "yes"},
		fields{"sync_paused": nil},
		fields{},
		fields{"unknown": true},
	} {
		var failed struct{ Error, Code string }
		b.call("PATCH", "/plaid/items/"+c.id+"/preferences", body, 400, &failed)
		if failed.Code != "INVALID_REQUEST" || failed.Error == "" {
			t.Errorf("%v: got %+v, want INVALID_REQUEST", body, failed)
		}
	}
	if stored := b.stored(c); stored.SyncPaused || stored.ReauthReminderDays != 0 {
		t.Fatalf("invalid requests changed preferences: paused=%v days=%d", stored.SyncPaused, stored.ReauthReminderDays)
	}

	b.call("PATCH", "/plaid/items/no-such-item/preferences", fields{"sync_paused": true}, 404, nil)

	// Another signed-in user cannot read or change this connection.
	other := newRelinkBank(t)
	var failed struct{ Error, Code string }
	other.call("PATCH", "/plaid/items/"+c.id+"/preferences", fields{"sync_paused": true, "reauth_reminder_days": 3}, 404, &failed)
	if failed.Code != "PLAID_ITEM_NOT_FOUND" {
		t.Errorf("other user: %+v", failed)
	}
	if stored := b.stored(c); stored.SyncPaused || stored.ReauthReminderDays != 0 {
		t.Fatalf("another user changed preferences: paused=%v days=%d", stored.SyncPaused, stored.ReauthReminderDays)
	}
	if _, ok := other.listed()[c.id]; ok {
		t.Error("another user's list contains this connection")
	}

	// The owner can still save.
	b.call("PATCH", "/plaid/items/"+c.id+"/preferences", fields{"sync_paused": true, "reauth_reminder_days": 3}, 200, nil)
	if stored := b.stored(c); !stored.SyncPaused || stored.ReauthReminderDays != 3 {
		t.Fatalf("owner save: paused=%v days=%d", stored.SyncPaused, stored.ReauthReminderDays)
	}
}

// Pausing stops background automatic sync only: manual actions keep working
// and never switch automatic sync back on.
func TestSyncPausedManualActionsKeepPreferences(t *testing.T) {
	b := newRelinkBank(t)
	c := b.connect(firstConnection())
	b.call("PATCH", "/plaid/items/"+c.id+"/preferences", fields{"sync_paused": true, "reauth_reminder_days": 7}, 200, nil)

	c.added = []fields{purchase("old-checking", "manual-while-paused", "2026-11-21", "Manual", 3)}
	b.sync(c)
	if stored := b.stored(c); !stored.SyncPaused || stored.ReauthReminderDays != 7 {
		t.Fatalf("manual sync changed preferences: paused=%v days=%d", stored.SyncPaused, stored.ReauthReminderDays)
	}
	if b.listed()[c.id]["last_sync_status"] != "ok" {
		t.Errorf("manual sync did not run: %v", b.listed()[c.id]["last_sync_status"])
	}

	var tok struct{ Data fields }
	b.call("POST", "/plaid/link/token", fields{"plaid_item_id": c.id}, 200, &tok)
	if tok.Data["link_token"] == nil || tok.Data["link_token"] == "" {
		t.Errorf("reauthorize token while paused: %v", tok.Data)
	}
	if stored := b.stored(c); !stored.SyncPaused || stored.ReauthReminderDays != 7 {
		t.Fatalf("reauthorize changed preferences: paused=%v days=%d", stored.SyncPaused, stored.ReauthReminderDays)
	}

	b.call("DELETE", "/plaid/items/"+c.id, nil, 204, nil)
}

// Account rows and pages decide on the same sign-in as the reconnect line, so
// they need the date the connection's access ends, when the bank gave one.
func TestSyncPreferencesAccountsCarryConsentExpiry(t *testing.T) {
	b := newRelinkBank(t)
	c := b.connect(firstConnection())

	var accounts struct{ Data []fields }
	b.call("GET", "/accounts", nil, 200, &accounts)
	if _, ok := accounts.Data[0]["consent_expires_at"]; ok {
		t.Errorf("no date from the bank, got %v", accounts.Data[0]["consent_expires_at"])
	}

	expires := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	b.ok(b.db.Model(&model.PlaidItem{}).Where("plaid_item_id = ?", c.id).UpdateColumn("consent_expires_at", expires).Error)
	b.call("GET", "/accounts", nil, 200, &accounts)
	var detail struct{ Data fields }
	b.call("GET", fmt.Sprintf("/accounts/%d", int64(accounts.Data[0]["id"].(float64))), nil, 200, &detail)
	for _, account := range append(accounts.Data, detail.Data) {
		got, _ := account["consent_expires_at"].(string)
		if at, err := time.Parse(time.RFC3339, got); err != nil || !at.Equal(expires) {
			t.Errorf("account %v: consent_expires_at=%q, want %v", account["name"], got, expires)
		}
	}
}
