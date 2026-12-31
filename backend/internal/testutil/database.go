package testutil

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joho/godotenv"
	_ "github.com/lib/pq"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/db"
)

// Go runs each package in its own process. Only TestMain assigns this,
// before any tests start. Migration tests create empty databases instead.
var packageURL string

// RunWithTestDB clones the migrated CI database once per package.
func RunWithTestDB(m *testing.M) int {
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		return m.Run()
	}
	u := ciDatabaseURL()

	// Connecting to the template itself would block other packages' clones.
	u.Path = "/postgres"
	admin, err := sql.Open("postgres", u.String())
	if err != nil {
		panic(err)
	}
	defer func() { _ = admin.Close() }()
	name := fmt.Sprintf("offbook_%d_test", os.Getpid())
	if _, err := admin.Exec("CREATE DATABASE " + name + " TEMPLATE offbook_test"); err != nil {
		panic(fmt.Errorf("clone CI database: %w", err))
	}
	defer func() {
		if _, err := admin.Exec("DROP DATABASE " + name + " WITH (FORCE)"); err != nil {
			panic(fmt.Errorf("drop CI database: %w", err))
		}
	}()
	u.Path = "/" + name
	packageURL = u.String()
	return m.Run()
}

func ciDatabaseURL() *url.URL {
	u, err := url.Parse(databaseURL())
	if err != nil || os.Getenv("APP_ENV") != "test" || u.Path != "/offbook_test" ||
		(u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1") ||
		u.RawQuery != "sslmode=disable" {
		panic("CI requires the local offbook_test database")
	}
	return u
}

func databaseURL() string {
	if s := os.Getenv("TEST_DATABASE_URL"); s != "" {
		return s
	}
	return os.Getenv("DATABASE_URL")
}

// BaseDatabaseURL supplies the server for migration tests and local tests.
func BaseDatabaseURL(t testing.TB) string {
	t.Helper()
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		return ciDatabaseURL().String()
	}
	loadRepoDotenv()
	if s := databaseURL(); s != "" {
		return s
	}
	t.Skip("no DATABASE_URL set; skipping integration test")
	return ""
}

// TestDatabaseURL is the URL OpenTestDB connects to in this test process.
func TestDatabaseURL(t testing.TB) string {
	t.Helper()
	if packageURL != "" {
		return packageURL
	}
	dsn := databaseURL()
	if dsn == "" {
		loadRepoDotenv()
		dsn = databaseURL()
	}
	if dsn == "" {
		t.Skip("no DATABASE_URL set; skipping integration test")
	}
	return dsn
}

func OpenTestDB(t testing.TB) *gorm.DB {
	t.Helper()
	dsn := packageURL
	if dsn == "" {
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatal("missing package database: use RunWithTestDB in TestMain")
		}
		dsn = BaseDatabaseURL(t)
	}
	g, err := db.Open(dsn)
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	// Registered before fixture cleanup so it runs last. Idle pools from
	// earlier tests would otherwise exhaust the shared server's connections.
	t.Cleanup(func() { _ = db.Close(g) })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.Ping(ctx, g); err != nil {
		if packageURL != "" {
			t.Fatalf("db.Ping: %v", err)
		}
		t.Skipf("db.Ping: %v; skipping integration test", err)
	}
	return g
}

func loadRepoDotenv() {
	dir, err := os.Getwd()
	if err != nil {
		return
	}
	for i := 0; i < 8; i++ {
		envPath := filepath.Join(dir, ".env")
		if _, err := os.Stat(envPath); err == nil {
			_ = godotenv.Load(envPath)
			return
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return
		}
		dir = parent
	}
}
