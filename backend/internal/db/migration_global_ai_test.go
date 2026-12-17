package db_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestMigration000072_DeduplicatesLegacyStaging upgrades a real migration-71
// schema holding two unconfirmed previews for the same user/account/file plus
// an already committed import. Migration 72 must invalidate only the older
// duplicate staging, keep the newest preview usable, preserve the committed
// import and its undo links, and then reject another active duplicate.
func TestMigration000072_DeduplicatesLegacyStaging(t *testing.T) {
	baseURL := testutil.BaseDatabaseURL(t)
	migrationsPath, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatalf("resolve migrations path: %v", err)
	}
	ephemeral, cleanup := createEphemeralDB(t, baseURL)
	defer cleanup()

	m, closeFn := newMigrator(t, ephemeral, migrationsPath)
	defer closeFn()
	mustMigrateTo(t, m, 71)

	conn, err := sql.Open("postgres", ephemeral)
	if err != nil {
		t.Fatalf("open ephemeral: %v", err)
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	var userID, accountID, assetID int64
	if err := conn.QueryRowContext(ctx, `SELECT id FROM assets WHERE symbol = 'USD' AND kind = 'fiat' LIMIT 1`).Scan(&assetID); err != nil {
		t.Fatalf("seed asset: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO users (email, password_hash, last_scope, default_scope, primary_currency_asset_id)
		VALUES ('m72-legacy@example.test', 'x', 'personal', 'personal', $1)
		RETURNING id`, assetID).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO accounts (user_id, name, institution_slug, account_type, primary_quote_asset_id)
		VALUES ($1, 'M72 Checking', 'fixture', 'checking', $2)
		RETURNING id`, userID, assetID).Scan(&accountID); err != nil {
		t.Fatalf("seed account: %v", err)
	}

	oldExtraction := `{"source":"pdf","rows":[{"line":1,"date":"2026-05-15","amount":"-4.50","description":"Older preview","confidence":0.9}]}`
	newExtraction := `{"source":"pdf","rows":[{"line":1,"date":"2026-05-15","amount":"-4.50","description":"Newest preview","confidence":0.9}]}`
	insertJob := func(status, extraction, hash string, created time.Time) int64 {
		t.Helper()
		var id int64
		if err := conn.QueryRowContext(ctx, `
			INSERT INTO ingestion_jobs
			  (user_id, account_id, source, file_name, status, rows_total, created_at, updated_at,
			   provider, extractor, consented_at, extraction, content_hash)
			VALUES ($1, $2, 'pdf', 'legacy.pdf', $3, 1, $4, $4, 'openai', 'ai', $4, $5::jsonb, $6)
			RETURNING id`, userID, accountID, status, created, extraction, hash).Scan(&id); err != nil {
			t.Fatalf("insert job %s: %v", status, err)
		}
		return id
	}
	// Two valid unconfirmed previews with the same user/account/fingerprint.
	olderID := insertJob("extracted", oldExtraction, "legacy-hash", time.Now().UTC().Add(-2*time.Hour))
	newerID := insertJob("extracted", newExtraction, "legacy-hash", time.Now().UTC().Add(-1*time.Hour))
	// A different file's active preview must stay untouched.
	otherID := insertJob("extracted", newExtraction, "other-hash", time.Now().UTC().Add(-30*time.Minute))
	// Committed history for the same account, including undo links.
	completedID := insertJob("completed", newExtraction, "committed-hash", time.Now().UTC().Add(-3*time.Hour))
	var txnID, obsID int64
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO transactions (user_id, account_id, asset_id, amount, description, transaction_date, source, import_job_id, created_at, updated_at)
		VALUES ($1, $2, $3, -4.50, 'Committed import row', '2026-05-15', 'pdf', $4, NOW(), NOW())
		RETURNING id`, userID, accountID, assetID, completedID).Scan(&txnID); err != nil {
		t.Fatalf("seed committed txn: %v", err)
	}
	if err := conn.QueryRowContext(ctx, `
		INSERT INTO account_balance_observations (user_id, account_id, asset_id, observed_quantity, as_of, source, import_job_id)
		VALUES ($1, $2, $3, 95.50, NOW(), 'csv', $4)
		RETURNING id`, userID, accountID, assetID, completedID).Scan(&obsID); err != nil {
		t.Fatalf("seed observation: %v", err)
	}

	mustMigrateTo(t, m, 72)

	// The older duplicate is invalidated as a non-preview failure; the newest
	// preview and the unrelated active preview remain.
	var status, code string
	var extractionLen int
	if err := conn.QueryRowContext(ctx, `SELECT status, COALESCE(error_code,''), COALESCE(length(extraction::text),0) FROM ingestion_jobs WHERE id = $1`, olderID).Scan(&status, &code, &extractionLen); err != nil {
		t.Fatalf("read older duplicate: %v", err)
	}
	if status != "failed" || code != "superseded" || extractionLen != 0 {
		t.Fatalf("older duplicate = status %q code %q extraction_len %d, want failed/superseded/0", status, code, extractionLen)
	}
	if got := scalarInt(t, conn, "SELECT COUNT(*) FROM ingestion_jobs WHERE id IN ("+intText(newerID)+","+intText(otherID)+") AND status = 'extracted' AND extraction IS NOT NULL"); got != 2 {
		t.Fatalf("valid active previews = %d, want 2", got)
	}
	// Committed history and its undo links survive.
	if got := scalarInt(t, conn, "SELECT COUNT(*) FROM ingestion_jobs WHERE id = "+intText(completedID)+" AND status = 'completed' AND extraction IS NOT NULL"); got != 1 {
		t.Fatal("committed job was altered by migration")
	}
	if got := scalarInt(t, conn, "SELECT COUNT(*) FROM transactions WHERE id = "+intText(txnID)+" AND import_job_id = "+intText(completedID)+" AND deleted_at IS NULL"); got != 1 {
		t.Fatal("committed transaction lost its import link")
	}
	if got := scalarInt(t, conn, "SELECT COUNT(*) FROM account_balance_observations WHERE id = "+intText(obsID)+" AND import_job_id = "+intText(completedID)); got != 1 {
		t.Fatal("committed observation lost its import link")
	}

	// The unique active index now rejects another preview of the same file.
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO ingestion_jobs (user_id, account_id, source, status, created_at, updated_at, provider, extractor, extraction, content_hash)
		VALUES ($1, $2, 'pdf', 'extracted', NOW(), NOW(), 'openai', 'ai', $3::jsonb, 'legacy-hash')`,
		userID, accountID, newExtraction); err == nil || !strings.Contains(strings.ToLower(err.Error()), "unique") && !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("duplicate active insert error = %v, want unique violation", err)
	}
}

func intText(v int64) string {
	return strconv.FormatInt(v, 10)
}
