package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// Migration 000100 adds per-connection sync preferences with the old
// behaviour as defaults and marks connections already waiting for a new
// sign-in as reminded, so the upgrade sends no historical notification again.
func TestMigration000100_SyncPreferences(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	ephemeral, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, path)
	defer closeFn()
	mustMigrateTo(t, m, 99)
	conn, err := sql.Open("postgres", ephemeral)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()

	var usd, user int64
	if err := conn.QueryRow(`SELECT id FROM assets WHERE symbol = 'USD' AND kind = 'fiat'`).Scan(&usd); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRow(`INSERT INTO users (email, password_hash, is_admin, last_scope, default_scope, primary_currency_asset_id)
		VALUES ('m100@example.test', 'x', FALSE, 'personal', 'personal', $1) RETURNING id`, usd).Scan(&user); err != nil {
		t.Fatal(err)
	}
	item := func(plaidItemID, status, syncStatus, updatedAt string, lastSyncedAt any) int64 {
		t.Helper()
		var id int64
		if err := conn.QueryRow(`INSERT INTO plaid_items
			(user_id, plaid_item_id, access_token_enc, status, last_sync_status, last_synced_at, cursor, last_sync_error, created_at, updated_at)
			VALUES ($1, $2, '\x0102', 'active', $3, $4, 'cursor-' || $2, 'ITEM_LOGIN_REQUIRED: sign in', $5::timestamptz, $5::timestamptz)
			RETURNING id`, user, plaidItemID, syncStatus, lastSyncedAt, updatedAt).Scan(&id); err != nil {
			t.Fatalf("insert %s: %v", plaidItemID, err)
		}
		return id
	}
	reauth := item("m100-reauth", "active", "reauth_required", "2026-12-20T03:04:05Z", "2026-12-18T01:02:03Z")
	ok := item("m100-ok", "active", "ok", "2026-12-21T04:05:06Z", "2026-12-21T04:05:06Z")
	failed := item("m100-error", "active", "error", "2026-12-22T04:05:06Z", nil)

	mustMigrateTo(t, m, 100)

	type row struct {
		SyncPaused         bool
		Days               int64
		Notified           sql.NullTime
		UpdatedAt          time.Time
		LastSyncedAt       sql.NullTime
		LastCompleteSyncAt sql.NullTime
		LastSyncStatus     string
		LastSyncError      sql.NullString
		Cursor             sql.NullString
	}
	read := func(id int64) row {
		t.Helper()
		var r row
		if err := conn.QueryRow(`SELECT sync_paused, reauth_reminder_days, reauth_notified_at, updated_at,
			last_synced_at, last_complete_sync_at, last_sync_status, last_sync_error, cursor FROM plaid_items WHERE id = $1`, id).
			Scan(&r.SyncPaused, &r.Days, &r.Notified, &r.UpdatedAt, &r.LastSyncedAt, &r.LastCompleteSyncAt, &r.LastSyncStatus, &r.LastSyncError, &r.Cursor); err != nil {
			t.Fatalf("read item %d: %v", id, err)
		}
		return r
	}

	r := read(reauth)
	if r.SyncPaused || r.Days != 0 {
		t.Errorf("old connection defaults: paused=%v days=%d, want false and 0", r.SyncPaused, r.Days)
	}
	if !r.Notified.Valid || !r.Notified.Time.Equal(r.UpdatedAt) || !r.UpdatedAt.Equal(time.Date(2026, 12, 20, 3, 4, 5, 0, time.UTC)) {
		t.Errorf("existing disconnected reminder = %v (updated %v), want it marked at its original update time", r.Notified, r.UpdatedAt)
	}
	if r.LastSyncStatus != "reauth_required" || !r.LastSyncedAt.Valid || !r.LastSyncedAt.Time.Equal(time.Date(2026, 12, 18, 1, 2, 3, 0, time.UTC)) ||
		!r.LastCompleteSyncAt.Valid || !r.LastCompleteSyncAt.Time.Equal(r.LastSyncedAt.Time) ||
		r.LastSyncError.String != "ITEM_LOGIN_REQUIRED: sign in" || r.Cursor.String != "cursor-m100-reauth" {
		t.Errorf("old disconnected fields changed: %+v", r)
	}

	for _, id := range []int64{ok, failed} {
		r = read(id)
		if r.Notified.Valid {
			t.Errorf("item %d got a historical reminder: %v", id, r.Notified)
		}
		if r.SyncPaused || r.Days != 0 {
			t.Errorf("item %d defaults: paused=%v days=%d", id, r.SyncPaused, r.Days)
		}
		if r.LastSyncedAt.Valid != r.LastCompleteSyncAt.Valid ||
			(r.LastSyncedAt.Valid && !r.LastCompleteSyncAt.Time.Equal(r.LastSyncedAt.Time)) {
			t.Errorf("item %d complete sync %v, want old last_synced_at %v", id, r.LastCompleteSyncAt, r.LastSyncedAt)
		}
	}

	// The previous release writes only its old columns and gets the same defaults.
	var newID int64
	if err := conn.QueryRow(`INSERT INTO plaid_items (user_id, plaid_item_id, access_token_enc, status, last_sync_status)
		VALUES ($1, 'm100-old-writer', '\x0102', 'active', 'ok') RETURNING id`, user).Scan(&newID); err != nil {
		t.Fatalf("insert from old writer: %v", err)
	}
	if r := read(newID); r.SyncPaused || r.Days != 0 || r.Notified.Valid || r.LastCompleteSyncAt.Valid {
		t.Errorf("row written by old version: %+v", r)
	}
	if _, err := conn.Exec(`UPDATE plaid_items SET reauth_reminder_days = -1 WHERE id = $1`, ok); err == nil {
		t.Error("negative reminder days were accepted by the database")
	}
}
