package db_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/gregwym/offbook/backend/internal/db"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestRunMigrationsBacksUpOnlyBeforeAnUpgrade(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	database, cleanup := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanup()
	backups := 0
	backup := func() error { backups++; return nil }
	run := func(want int, step string) {
		t.Helper()
		if err := db.RunMigrations(database, path, backup); err != nil {
			t.Fatal(err)
		}
		if backups != want {
			t.Fatalf("%s: %d backups, want %d", step, backups, want)
		}
	}
	run(0, "empty database")
	run(0, "already current")

	files, err := filepath.Glob(filepath.Join(path, "*.up.sql"))
	if err != nil {
		t.Fatal(err)
	}
	behind, cleanupBehind := createEphemeralDB(t, testutil.BaseDatabaseURL(t))
	defer cleanupBehind()
	database = behind
	m, closeFn := newMigrator(t, database, path)
	if err := m.Steps(len(files) - 1); err != nil {
		t.Fatal(err)
	}
	closeFn()
	full := errors.New("disk full")
	if err := db.RunMigrations(database, path, func() error { return full }); !errors.Is(err, full) {
		t.Fatalf("a failed backup did not stop the upgrade: %v", err)
	}
	run(1, "one migration behind")
}
