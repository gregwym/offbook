package db

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/golang-migrate/migrate/v4"
	migratepg "github.com/golang-migrate/migrate/v4/database/postgres"
	_ "github.com/golang-migrate/migrate/v4/source/file"
	_ "github.com/lib/pq"
)

// RunMigrations brings the database to the newest migration in migrationsPath.
// When a database that already holds a book is behind, beforeUpgrade runs first
// and its error stops the upgrade. It may be nil.
func RunMigrations(databaseURL, migrationsPath string, beforeUpgrade func() error) error {
	latest, err := latestMigration(migrationsPath)
	if err != nil {
		return err
	}
	if latest == 0 {
		return nil
	}

	sqlDB, err := sql.Open("postgres", databaseURL)
	if err != nil {
		return fmt.Errorf("sql.Open: %w", err)
	}
	defer func() { _ = sqlDB.Close() }()

	driver, err := migratepg.WithInstance(sqlDB, &migratepg.Config{})
	if err != nil {
		return fmt.Errorf("migrate postgres driver: %w", err)
	}

	m, err := migrate.NewWithDatabaseInstance("file://"+migrationsPath, "postgres", driver)
	if err != nil {
		return fmt.Errorf("migrate.NewWithDatabaseInstance: %w", err)
	}

	version, _, err := m.Version()
	if err != nil && !errors.Is(err, migrate.ErrNilVersion) {
		return fmt.Errorf("read schema version: %w", err)
	}
	if beforeUpgrade != nil && version > 0 && version < latest {
		if err := beforeUpgrade(); err != nil {
			return fmt.Errorf("before upgrade: %w", err)
		}
	}

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return fmt.Errorf("migrate up: %w", err)
	}
	return nil
}

// latestMigration returns the highest version in dir, or 0 when it has none.
func latestMigration(dir string) (uint, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.up.sql"))
	if err != nil {
		return 0, fmt.Errorf("glob migrations: %w", err)
	}
	var latest uint
	for _, file := range files {
		number, _, _ := strings.Cut(filepath.Base(file), "_")
		version, err := strconv.ParseUint(number, 10, 32)
		if err != nil {
			return 0, fmt.Errorf("migration file %s has no version", filepath.Base(file))
		}
		latest = max(latest, uint(version))
	}
	return latest, nil
}
