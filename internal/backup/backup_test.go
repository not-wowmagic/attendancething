package backup

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"attendancething/internal/db"
	"attendancething/internal/migrate"
	"attendancething/internal/repo"
)

func testStore(t *testing.T, dbPath string) *repo.Store {
	t.Helper()
	sqldb, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqldb.Close() })
	if err := migrate.Apply(context.Background(), sqldb); err != nil {
		t.Fatal(err)
	}
	return repo.New(sqldb)
}

func TestCreateAndVerify(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(root, "data", "attendance.db")
	store := testStore(t, dbPath)
	now := time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)

	target, filename, err := Create(context.Background(), store, dbPath, now, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "backups", "2026-12-13", "080000.db"); target != want {
		t.Fatalf("target = %q, want %q", target, want)
	}
	if filename != "backups/2026-12-13/080000.db" {
		t.Fatalf("filename = %q", filename)
	}
	if got := Verify(target); got != "ok" {
		t.Fatalf("Verify(created) = %q, want ok", got)
	}
	// Same-second second create uniquifies instead of overwriting.
	target2, _, err := Create(context.Background(), store, dbPath, now, time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "backups", "2026-12-13", "080000-2.db"); target2 != want {
		t.Fatalf("second target = %q, want %q", target2, want)
	}
}

func TestVerifyMissingCorruptAndEmpty(t *testing.T) {
	dir := t.TempDir()
	if got := Verify(filepath.Join(dir, "nope.db")); got != "missing" {
		t.Fatalf("missing = %q", got)
	}
	garbage := filepath.Join(dir, "garbage.db")
	if err := os.WriteFile(garbage, []byte("this is not a sqlite database at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Verify(garbage); got != "failed" {
		t.Fatalf("garbage = %q, want failed", got)
	}
	empty := filepath.Join(dir, "empty.db")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Verify(empty); got != "failed" {
		t.Fatalf("empty = %q, want failed (0-byte is a truncated backup)", got)
	}
}

// With a regular file at the backups root, Stat on any candidate fails
// with a non-IsNotExist error (ENOTDIR on Linux); TargetFor must return
// promptly, not spin suffixes.
func TestTargetForBlockedRootReturns(t *testing.T) {
	root := filepath.Join(t.TempDir(), "backups")
	if err := os.WriteFile(root, []byte("blocked"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- TargetFor(root, "2026-12-13", "080000") }()
	select {
	case got := <-done:
		want := filepath.Join(root, "2026-12-13", "080000.db")
		if got != want {
			t.Fatalf("target = %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("TargetFor spun on a blocked root (ENOTDIR loop)")
	}
}
