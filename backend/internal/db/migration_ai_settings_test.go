package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// Classification that was already on keeps running from its original start, and
// connections, models and preferences survive.
func TestMigration000080_KeepsAISettings(t *testing.T) {
	migrations, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	url, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanup()
	m, closeFn := newMigrator(t, url, migrations)
	defer closeFn()
	mustMigrateTo(t, m, 79)
	conn, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Exec(`
		INSERT INTO users (id, email, password_hash, primary_currency_asset_id)
		SELECT 1, 'migration@example.test', 'x', id FROM assets WHERE symbol = 'USD' LIMIT 1;
		INSERT INTO user_settings (user_id, preferred_provider, auto_categorize, categorize_since, auto_price_refresh)
		VALUES (1, 'openai', TRUE, '2026-05-01T00:00:00Z', TRUE);
		INSERT INTO ai_connections (id, name, protocol, endpoint, token_enc, revision) VALUES (7, 'Kept', 'openai', 'https://ai.example.test/v1', '\\x01', 4);
		INSERT INTO ai_use_cases (key, connection_id, model, effort, categorization_license, revision) VALUES
			('categorization', 7, 'kept-model', 'high', 'legacy', 3), ('personal_qa', NULL, '', NULL, 'instance', 1);`); err != nil {
		t.Fatal(err)
	}
	mustMigrateTo(t, m, 80)
	var modelID, effort, name string
	var since time.Time
	var refresh bool
	if err := conn.QueryRow(`
		SELECT u.model, u.effort, u.active_since, c.name, (SELECT auto_price_refresh FROM user_settings WHERE user_id = 1)
		FROM ai_use_cases u JOIN ai_connections c ON c.id = u.connection_id WHERE u.key = 'categorization'`).Scan(&modelID, &effort, &since, &name, &refresh); err != nil {
		t.Fatal(err)
	}
	if modelID != "kept-model" || effort != "high" || name != "Kept" || !refresh || !since.Equal(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("model=%q effort=%q name=%q refresh=%v since=%v", modelID, effort, name, refresh, since)
	}
	mustMigrateTo(t, m, 79)
}
