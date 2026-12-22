package backup

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestRunWritesARestorableDumpAndKeepsTheNewest(t *testing.T) {
	if _, err := exec.LookPath("pg_dump"); err != nil {
		t.Skip("pg_dump is not installed")
	}
	dir := t.TempDir()
	for i := range keep + 2 {
		old := filepath.Join(dir, fmt.Sprintf("offbook-20200101-%06d.000.dump", i))
		if err := os.WriteFile(old, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path, err := Run(context.Background(), testutil.BaseDatabaseURL(t), dir)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("pg_restore", "--list", path).CombinedOutput(); err != nil {
		t.Fatalf("pg_restore cannot read the dump: %v: %s", err, out)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != keep {
		t.Fatalf("kept %d files, want the newest %d", len(files), keep)
	}
	if files[len(files)-1].Name() != filepath.Base(path) {
		t.Fatalf("the new dump was pruned: %v", files)
	}
}

func TestRunLeavesNothingBehindOnFailure(t *testing.T) {
	dir := t.TempDir()
	if _, err := Run(context.Background(), "postgres://nobody:wrong@127.0.0.1:1/missing", dir); err == nil {
		t.Fatal("a dump of an unreachable database succeeded")
	}
	if files, _ := os.ReadDir(dir); len(files) != 0 {
		t.Fatalf("left %v", files)
	}
}
