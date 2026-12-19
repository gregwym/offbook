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

// TestMigration000077_AnalysisDiscardCompatibility verifies that pre-existing
// analysis jobs survive the additive discard migration as legacy untracked
// rounds, new per-round verdicts can be stored and deleted only by ownership,
// and a downgrade restores the previous schema without leaving invalid states.
func TestMigration000077_AnalysisDiscardCompatibility(t *testing.T) {
	baseURL := testutil.BaseDatabaseURL(t)
	migrationsPath, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatalf("resolve migrations path: %v", err)
	}
	ephemeral, cleanup := createEphemeralDB(t, baseURL)
	defer cleanup()
	m, closeFn := newMigrator(t, ephemeral, migrationsPath)
	defer closeFn()
	mustMigrateTo(t, m, 76)

	conn, err := sql.Open("postgres", ephemeral)
	if err != nil {
		t.Fatalf("open ephemeral: %v", err)
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var assetID, userID, categoryID int64
	if err := conn.QueryRowContext(ctx, `SELECT id FROM assets WHERE symbol = 'USD' AND kind = 'fiat' LIMIT 1`).Scan(&assetID); err != nil {
		t.Fatalf("seed asset: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO users (email, password_hash, last_scope, default_scope, primary_currency_asset_id)
		VALUES ('m77-legacy@example.test', 'x', 'personal', 'personal', $1)
		RETURNING id`, assetID).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT id FROM categories WHERE slug = 'groceries' LIMIT 1`).Scan(&categoryID); err != nil {
		t.Fatalf("seed category: %v", err)
	}
	insertJob := func(state string, reanalyze bool) int64 {
		t.Helper()
		var id int64
		if err := conn.QueryRowContext(ctx, `
			INSERT INTO classification_analysis_jobs
			  (user_id, state, reanalyze, since, analysis_key, total_tasks, completed_tasks, remaining_tasks)
			VALUES ($1, $2, $3, $4, 'legacy-key', 2, 2, 0)
			RETURNING id`, userID, state, reanalyze, time.Now().UTC().Add(-time.Hour)).Scan(&id); err != nil {
			t.Fatalf("insert %s job: %v", state, err)
		}
		return id
	}
	runningID := insertJob("running", true)
	retainedID := insertJob("completed", false)

	mustMigrateTo(t, m, 77)
	var roundTracked bool
	var discardedAt, discardNote sql.NullString
	if err := conn.QueryRowContext(ctx, `SELECT round_tracked, discarded_at::text, discard_note FROM classification_analysis_jobs WHERE id = $1`, runningID).Scan(&roundTracked, &discardedAt, &discardNote); err != nil {
		t.Fatalf("read legacy job: %v", err)
	}
	if roundTracked || discardedAt.Valid || discardNote.Valid {
		t.Fatalf("legacy job defaults tracked=%v discarded=%v note=%v", roundTracked, discardedAt, discardNote)
	}
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO classification_analysis_verdicts
		  (job_id, user_id, merchant_key, pattern, category_id, confidence, provider)
		VALUES ($1, $2, 'round-key', '{"ref":0,"confidence":0.9}'::jsonb, $3, 0.9, 'fixture')`, runningID, userID, categoryID); err != nil {
		t.Fatalf("insert owned verdict: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE classification_analysis_jobs SET state = 'discarded', discarded_at = NOW() WHERE id = $1`, retainedID); err != nil {
		t.Fatalf("state check rejected discarded: %v", err)
	}
	if got := scalarInt(t, conn, `SELECT COUNT(*) FROM classification_analysis_verdicts WHERE job_id = `+intText(runningID)); got != 1 {
		t.Fatalf("owned verdicts=%d want 1", got)
	}

	// Downgrade restores the old schema and removes only discarded rows that
	// the previous version cannot represent; ordinary history is preserved.
	mustMigrateTo(t, m, 76)
	var table sql.NullString
	if err := conn.QueryRowContext(ctx, `SELECT to_regclass('public.classification_analysis_verdicts')::text`).Scan(&table); err != nil || table.Valid {
		t.Fatalf("verdict table after down=%v err=%v", table, err)
	}
	if got := scalarInt(t, conn, `SELECT COUNT(*) FROM information_schema.columns WHERE table_name = 'classification_analysis_jobs' AND column_name IN ('round_tracked','discarded_at','discard_note')`); got != 0 {
		t.Fatalf("discard columns after down=%d", got)
	}
	if got := scalarInt(t, conn, `SELECT COUNT(*) FROM classification_analysis_jobs WHERE id = `+intText(runningID)); got != 1 {
		t.Fatalf("ordinary legacy job lost on down=%d", got)
	}
	if got := scalarInt(t, conn, `SELECT COUNT(*) FROM classification_analysis_jobs WHERE id = `+intText(retainedID)); got != 0 {
		t.Fatalf("discarded row retained on old schema=%d", got)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE classification_analysis_jobs SET state = 'discarded' WHERE id = $1`, runningID); err == nil {
		t.Fatal("old state constraint accepted discarded after downgrade")
	}

	// Re-applying the migration restores the new shape and legacy defaults.
	mustMigrateTo(t, m, 77)
	if err := conn.QueryRowContext(ctx, `SELECT round_tracked FROM classification_analysis_jobs WHERE id = $1`, runningID).Scan(&roundTracked); err != nil || roundTracked {
		t.Fatalf("re-up legacy tracked=%v err=%v", roundTracked, err)
	}
	if err := conn.QueryRowContext(ctx, `SELECT to_regclass('public.classification_analysis_verdicts')::text`).Scan(&table); err != nil || !table.Valid {
		t.Fatalf("verdict table after re-up=%v err=%v", table, err)
	}
}
