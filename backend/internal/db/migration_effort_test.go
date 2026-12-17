package db_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestMigration000073_EffortConstraintAndDowngrade checks the only schema
// change approved for #970: ai_use_cases.effort accepts newer protocol and
// Ollama boolean/named choices while preserving existing values. A downgrade
// with incompatible values must stop without clearing them.
func TestMigration000073_EffortConstraintAndDowngrade(t *testing.T) {
	baseURL := testutil.BaseDatabaseURL(t)
	migrationsPath, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatalf("resolve migrations path: %v", err)
	}
	ephemeral, cleanup := createEphemeralDB(t, baseURL)
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, migrationsPath)
	defer closeFn()
	mustMigrateTo(t, m, 72)

	conn, err := sql.Open("postgres", ephemeral)
	if err != nil {
		t.Fatalf("open ephemeral: %v", err)
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO ai_use_cases (key, model, effort) VALUES
		('categorization', '', 'high'),
		('statement_extraction', '', NULL),
		('personal_qa', '', 'none'),
		('household_qa', '', 'medium')`); err != nil {
		t.Fatalf("seed migration-72 rows: %v", err)
	}

	mustMigrateTo(t, m, 73)
	// Existing rows and legacy values are preserved exactly.
	expectEffort := func(key string, want sql.NullString) {
		t.Helper()
		var got sql.NullString
		if err := conn.QueryRowContext(ctx, `SELECT effort FROM ai_use_cases WHERE key = $1`, key).Scan(&got); err != nil {
			t.Fatalf("read %s: %v", key, err)
		}
		if got != want {
			t.Fatalf("%s effort = %v, want %v", key, got, want)
		}
	}
	expectEffort("categorization", sql.NullString{String: "high", Valid: true})
	expectEffort("statement_extraction", sql.NullString{})
	expectEffort("personal_qa", sql.NullString{String: "none", Valid: true})
	expectEffort("household_qa", sql.NullString{String: "medium", Valid: true})

	// Newer protocol levels and Ollama's unambiguous boolean form are accepted.
	if _, err := conn.ExecContext(ctx, `
		UPDATE ai_use_cases SET effort = 'xhigh' WHERE key = 'personal_qa';
		UPDATE ai_use_cases SET effort = 'max' WHERE key = 'categorization';
		UPDATE ai_use_cases SET effort = 'bool:true' WHERE key = 'household_qa';`); err != nil {
		t.Fatalf("write new effort levels: %v", err)
	}
	// The old personal-settings table is not altered by this migration.
	var legacyConstraint string
	if err := conn.QueryRowContext(ctx, `
		SELECT pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conrelid = 'user_settings'::regclass AND conname = 'user_settings_reasoning_effort_check'`).Scan(&legacyConstraint); err != nil {
		t.Fatalf("read legacy constraint: %v", err)
	}
	if !strings.Contains(legacyConstraint, "none") || strings.Contains(legacyConstraint, "xhigh") || strings.Contains(legacyConstraint, "max") {
		t.Fatalf("user_settings constraint changed: %s", legacyConstraint)
	}

	// Downgrade stops and leaves every value intact.
	if err := m.Migrate(72); err == nil || !strings.Contains(err.Error(), "cannot downgrade migration 73") {
		t.Fatalf("downgrade with incompatible values err = %v", err)
	}
	expectEffort("categorization", sql.NullString{String: "max", Valid: true})
	expectEffort("personal_qa", sql.NullString{String: "xhigh", Valid: true})
	expectEffort("household_qa", sql.NullString{String: "bool:true", Valid: true})
	expectEffort("statement_extraction", sql.NullString{})

	// After an explicit operator adjustment the downgrade succeeds without
	// clearing rows, and the legacy constraint is restored.
	if err := m.Force(73); err != nil {
		t.Fatalf("clear dirty migration state: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `
		UPDATE ai_use_cases SET effort = 'high' WHERE key = 'categorization';
		UPDATE ai_use_cases SET effort = 'low' WHERE key = 'personal_qa';
		UPDATE ai_use_cases SET effort = 'medium' WHERE key = 'household_qa';`); err != nil {
		t.Fatalf("adjust for downgrade: %v", err)
	}
	mustMigrateTo(t, m, 72)
	expectEffort("categorization", sql.NullString{String: "high", Valid: true})
	expectEffort("statement_extraction", sql.NullString{})
	expectEffort("personal_qa", sql.NullString{String: "low", Valid: true})
	expectEffort("household_qa", sql.NullString{String: "medium", Valid: true})
	if _, err := conn.ExecContext(ctx, `UPDATE ai_use_cases SET effort = 'xhigh' WHERE key = 'personal_qa'`); err == nil {
		t.Fatal("legacy constraint accepted xhigh after downgrade")
	}
}
