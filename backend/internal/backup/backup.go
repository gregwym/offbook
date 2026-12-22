// Package backup keeps restorable dumps of the instance's database in one
// directory (docs/ops/backup-restore.md).
package backup

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// keep is how many dumps stay on disk: two weeks of nightly runs.
const keep = 14

// Run writes one pg_dump archive to dir, removes dumps past the newest keep
// and returns the new file's path. The dump is written under a temporary name,
// so an interrupted run never looks like a usable backup.
func Run(ctx context.Context, databaseURL, dir string) (string, error) {
	if dir == "" {
		return "", errors.New("BACKUP_DIR is not set")
	}
	target, err := url.Parse(databaseURL)
	if err != nil {
		return "", errors.New("parse DATABASE_URL")
	}
	// The password travels in the environment, not in the process arguments.
	env := os.Environ()
	if password, ok := target.User.Password(); ok {
		env = append(env, "PGPASSWORD="+password)
		target.User = url.User(target.User.Username())
	}

	path := filepath.Join(dir, "offbook-"+time.Now().UTC().Format("20060102-150405.000")+".dump")
	partial := path + ".partial"
	defer func() { _ = os.Remove(partial) }()

	var stderr strings.Builder
	dump := exec.CommandContext(ctx, "pg_dump", "--format=custom", "--file="+partial, "--dbname="+target.String())
	dump.Env = env
	dump.Stderr = &stderr
	if err := dump.Run(); err != nil {
		return "", fmt.Errorf("pg_dump: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if err := os.Rename(partial, path); err != nil {
		return "", err
	}
	return path, prune(dir)
}

func prune(dir string) error {
	dumps, err := filepath.Glob(filepath.Join(dir, "offbook-*.dump"))
	if err != nil {
		return err
	}
	slices.Sort(dumps) // names carry the UTC time, so this is oldest first
	for _, old := range dumps[:max(0, len(dumps)-keep)] {
		if err := os.Remove(old); err != nil {
			return err
		}
	}
	return nil
}
