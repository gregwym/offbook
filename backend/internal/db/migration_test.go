package db_test

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4"
	migratepg "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	_ "github.com/lib/pq"

	"github.com/gregwym/offbook/backend/internal/db"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestMigrations_FromEmpty: a new instance reaches the newest schema and has
// the categories that everything else counts on.
func TestMigrations_FromEmpty(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	database, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanup()
	if err := db.RunMigrations(database, path, nil); err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("postgres", database)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for query, want := range map[string]int{
		`SELECT count(*) FROM categories WHERE is_system AND deleted_at IS NULL`:                                                      25,
		`SELECT count(*) FROM categories WHERE slug IN ('income', 'transfer', 'reconciliation') AND is_system AND deleted_at IS NULL`: 3,
		`SELECT count(DISTINCT plaid_primary) FROM plaid_category_map m JOIN categories c ON c.id = m.category_id
			WHERE plaid_primary IN ('INCOME', 'TRANSFER_IN') AND c.deleted_at IS NULL`: 2,
	} {
		if got := scalarInt(t, conn, query); got != want {
			t.Errorf("%s: %d, want %d", query, got, want)
		}
	}
}

// createEphemeralDB issues CREATE DATABASE against the same Postgres
// instance referenced by baseURL and returns a URL pointing at the new DB
// plus a cleanup that drops it. Only local runs may skip if the role lacks CREATEDB.
func createEphemeralDB(t *testing.T, baseURL string) (string, func()) {
	t.Helper()
	u, err := url.Parse(baseURL)
	if err != nil {
		t.Fatalf("parse DATABASE_URL: %v", err)
	}
	if u.Path == "" || u.Path == "/" {
		t.Fatalf("DATABASE_URL has no database name: %s", baseURL)
	}
	adminURL := *u
	// Connect to the maintenance database "postgres" to create our scratch
	// DB. This avoids "database in use" issues if the original db has open
	// connections elsewhere.
	adminURL.Path = "/postgres"

	admin, err := sql.Open("postgres", adminURL.String())
	if err != nil {
		t.Fatalf("open admin connection: %v", err)
	}
	defer func() { _ = admin.Close() }()
	if err := admin.Ping(); err != nil {
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatalf("admin db ping: %v", err)
		}
		t.Skipf("admin db ping failed: %v; skipping", err)
	}

	dbName := fmt.Sprintf("offbook_migtest_%d", time.Now().UnixNano())
	if _, err := admin.Exec(fmt.Sprintf("CREATE DATABASE %q", dbName)); err != nil {
		if os.Getenv("GITHUB_ACTIONS") != "true" && strings.Contains(err.Error(), "permission denied") {
			t.Skipf("role lacks CREATEDB privilege: %v", err)
		}
		t.Fatalf("create ephemeral db: %v", err)
	}

	target := *u
	target.Path = "/" + dbName
	cleanup := func() {
		adm, err := sql.Open("postgres", adminURL.String())
		if err != nil {
			t.Logf("cleanup: reopen admin: %v", err)
			return
		}
		defer func() { _ = adm.Close() }()
		// Force-drop in case any test goroutine left a connection open.
		if _, err := adm.Exec(fmt.Sprintf("DROP DATABASE IF EXISTS %q WITH (FORCE)", dbName)); err != nil {
			t.Logf("cleanup: drop %s: %v", dbName, err)
		}
	}
	return target.String(), cleanup
}

func newMigrator(t *testing.T, databaseURL, migrationsPath string) (*migrate.Migrate, func()) {
	t.Helper()
	sqlDB, err := sql.Open("postgres", databaseURL)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	driver, err := migratepg.WithInstance(sqlDB, &migratepg.Config{})
	if err != nil {
		_ = sqlDB.Close()
		t.Fatalf("migrate driver: %v", err)
	}
	m, err := migrate.NewWithDatabaseInstance("file://"+migrationsPath, "postgres", driver)
	if err != nil {
		_ = sqlDB.Close()
		t.Fatalf("migrate.New: %v", err)
	}
	return m, func() {
		srcErr, dbErr := m.Close()
		if srcErr != nil {
			t.Logf("migrator source close: %v", srcErr)
		}
		if dbErr != nil {
			t.Logf("migrator db close: %v", dbErr)
		}
	}
}

func mustMigrateTo(t *testing.T, m *migrate.Migrate, v uint) {
	t.Helper()
	if err := m.Migrate(v); err != nil {
		t.Fatalf("migrate to %d: %v", v, err)
	}
}
