package db_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/lib/pq"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestMigration000076_KeepsExistingGlobalReanalysisRunnable verifies that an
// in-flight global re-analysis started before 000076 still has summary work to
// run after the additive migration and a down/up round trip. Completed legacy
// jobs and ordinary manual jobs must not be scheduled for a summary call.
func TestMigration000076_KeepsExistingGlobalReanalysisRunnable(t *testing.T) {
	baseURL := testutil.BaseDatabaseURL(t)
	migrationsPath, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatalf("resolve migrations path: %v", err)
	}
	ephemeral, cleanup := createEphemeralDB(t, baseURL)
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, migrationsPath)
	defer closeFn()
	mustMigrateTo(t, m, 75)

	conn, err := sql.Open("postgres", ephemeral)
	if err != nil {
		t.Fatalf("open ephemeral: %v", err)
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var assetID, userID int64
	if err := conn.QueryRowContext(ctx, `SELECT id FROM assets WHERE symbol = 'USD' AND kind = 'fiat' LIMIT 1`).Scan(&assetID); err != nil {
		t.Fatalf("seed asset: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO users (email, password_hash, last_scope, default_scope, primary_currency_asset_id)
		VALUES ('m76-legacy@example.test', 'x', 'personal', 'personal', $1)
		RETURNING id`, assetID).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	var otherUserID int64
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO users (email, password_hash, last_scope, default_scope, primary_currency_asset_id)
		VALUES ('m76-legacy-other@example.test', 'x', 'personal', 'personal', $1)
		RETURNING id`, assetID).Scan(&otherUserID); err != nil {
		t.Fatalf("seed other user: %v", err)
	}
	insertJob := func(owner int64, state string, reanalyze bool) int64 {
		t.Helper()
		var id int64
		if err := conn.QueryRowContext(ctx, `
			INSERT INTO classification_analysis_jobs
			  (user_id, state, reanalyze, since, analysis_key, total_tasks, completed_tasks, remaining_tasks)
			VALUES ($1, $2, $3, $4, 'legacy-key', 2, 2, 0)
			RETURNING id`, owner, state, reanalyze, time.Now().UTC().Add(-time.Hour)).Scan(&id); err != nil {
			t.Fatalf("insert %s reanalyze=%v job: %v", state, reanalyze, err)
		}
		return id
	}
	runningID := insertJob(userID, "running", true)
	mustMigrateTo(t, m, 76)

	expectSummaryState := func(id int64, want string) {
		t.Helper()
		var got string
		if err := conn.QueryRowContext(ctx, `SELECT summary_state FROM classification_analysis_jobs WHERE id = $1`, id).Scan(&got); err != nil {
			t.Fatalf("read legacy job %d: %v", id, err)
		}
		if got != want {
			t.Fatalf("legacy job %d summary_state = %q, want %q", id, got, want)
		}
	}
	expectSummaryState(runningID, "pending")

	// Re-adding the columns after a downgrade must also backfill rows that
	// were left in-flight at the time of the upgrade.
	mustMigrateTo(t, m, 75)
	var retained int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM classification_analysis_jobs WHERE id = $1 AND state = 'running'`, runningID).Scan(&retained); err != nil || retained != 1 {
		t.Fatalf("in-flight job lost during down migration: %d err=%v", retained, err)
	}
	mustMigrateTo(t, m, 76)
	expectSummaryState(runningID, "pending")

	// Completed legacy global passes and ordinary manual jobs must not be
	// re-queued for a new paid summary.
	completedID := insertJob(userID, "completed", true)
	ordinaryID := insertJob(otherUserID, "paused", false)
	mustMigrateTo(t, m, 75)
	mustMigrateTo(t, m, 76)
	expectSummaryState(runningID, "pending")
	expectSummaryState(completedID, "")
	expectSummaryState(ordinaryID, "")
}
