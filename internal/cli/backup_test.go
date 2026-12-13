package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"attendancething/internal/backup"
)

func TestBackupCommandCustomPathRowAndIntegrity(t *testing.T) {
	// Deliberately NOT <cwd>/data/attendance.db: the configured custom
	// path must be honored (Python's hardcoded-path bug, D9).
	root := t.TempDir()
	dbPath := filepath.Join(root, "custom", "my.db")
	if code, _, stderr := runCLI("migrate", "--db", dbPath); code != 0 {
		t.Fatalf("setup migrate = %d stderr %q", code, stderr)
	}

	code, stdout, stderr := runCLI("backup", "--db", dbPath)
	if code != 0 {
		t.Fatalf("backup = %d stderr %q", code, stderr)
	}
	target := strings.TrimSpace(stdout)
	if target == "" || !strings.HasPrefix(target, root) {
		t.Fatalf("backup stdout path = %q, want a path under the custom root %q", target, root)
	}
	if got := backup.Verify(target); got != "ok" {
		t.Fatalf("created backup integrity = %q, want ok", got)
	}

	// Exactly one backups row: reason "scheduled" (Python script),
	// no creator, filename resolving to the printed file.
	storeDB, store := openFixtureStore(t, dbPath)
	_ = storeDB
	records, err := store.ListBackupRecords(context.Background(), 0)
	if err != nil || len(records) != 1 {
		t.Fatalf("records = %d err %v, want 1", len(records), err)
	}
	rec := records[0]
	if rec.Reason != "scheduled" || rec.CreatedBy != nil {
		t.Fatalf("record = %+v, want reason scheduled, no creator", rec)
	}
	if want := filepath.Join(root, filepath.FromSlash(rec.Filename)); want != target {
		t.Fatalf("record file %q resolves to %q, stdout said %q", rec.Filename, want, target)
	}
	if !strings.HasPrefix(rec.Filename, "backups/") || !strings.HasSuffix(rec.Filename, ".db") {
		t.Fatalf("record filename = %q, want backups/YYYY-MM-DD/HHMMSS.db shape", rec.Filename)
	}

	// Second run adds a second row/file (same-second uniquified or not).
	if code, _, stderr := runCLI("backup", "--db", dbPath); code != 0 {
		t.Fatalf("second backup = %d stderr %q", code, stderr)
	}
	if records, _ := store.ListBackupRecords(context.Background(), 0); len(records) != 2 {
		t.Fatalf("records after second = %d, want 2", len(records))
	}

	// A directory as --db is a runtime failure, extra args a usage error.
	if code, _, _ := runCLI("backup", "--db", root); code != 1 {
		t.Fatalf("backup on directory db = %d, want 1", code)
	}
	if code, _, _ := runCLI("backup", "extra", "--db", dbPath); code != 2 {
		t.Fatalf("backup extra arg = %d, want 2", code)
	}
}

func TestBackupCommandMissingDBIsCreatedMigrated(t *testing.T) {
	// Python's init_db() runs before create_backup, so a first backup
	// against a fresh path creates+migrates then copies (parity).
	dbPath := filepath.Join(t.TempDir(), "fresh", "attendance.db")
	code, stdout, stderr := runCLI("backup", "--db", dbPath)
	if code != 0 {
		t.Fatalf("backup fresh = %d stderr %q", code, stderr)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("source db not created: %v", err)
	}
	if got := backup.Verify(strings.TrimSpace(stdout)); got != "ok" {
		t.Fatalf("fresh backup integrity = %q", got)
	}
}
