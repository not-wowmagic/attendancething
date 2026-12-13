package cli

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"attendancething/internal/backup"
	"attendancething/internal/db"
	"attendancething/internal/migrate"
	"attendancething/internal/repo"
)

// makeMarkerDB creates a migrated database at path whose only event is
// named marker, so tests can prove which database a path holds.
func makeMarkerDB(t *testing.T, path, marker string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	sqldb, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()
	if err := migrate.Apply(context.Background(), sqldb); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := repo.New(sqldb).CreateEvent(context.Background(), repo.Event{
		Name: marker, Venue: "Hall", EventDate: now,
		AttendanceOpen: now, EventStart: now, LateAfter: now, AttendanceClose: now,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
}

func markerOf(t *testing.T, path string) string {
	t.Helper()
	sqldb, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()
	events, err := repo.New(sqldb).ListEvents(context.Background())
	if err != nil || len(events) != 1 {
		t.Fatalf("marker read events=%d err %v", len(events), err)
	}
	return events[0].Name
}

func readBytes(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type restoreLayout struct {
	root       string
	dbPath     string
	backupsDir string
	source     string
}

func newRestoreLayout(t *testing.T) restoreLayout {
	t.Helper()
	root := t.TempDir()
	l := restoreLayout{
		root:       root,
		dbPath:     filepath.Join(root, "data", "attendance.db"),
		backupsDir: filepath.Join(root, "backups"),
		source:     filepath.Join(root, "backups", "2026-01-02", "010101.db"),
	}
	makeMarkerDB(t, l.dbPath, "CurrentDB")
	makeMarkerDB(t, l.source, "SourceDB")
	return l
}

func TestRestoreHappyPathSafetyAndWALCleanup(t *testing.T) {
	l := newRestoreLayout(t)
	// Stale sidecars next to the target must not survive the restore.
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := os.WriteFile(l.dbPath+suffix, []byte("stale"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	code, stdout, stderr := runCLI("restore", l.source, "--confirm", "--db", l.dbPath)
	if code != 0 {
		t.Fatalf("restore = %d stderr %q", code, stderr)
	}
	// The source is printed symlink-resolved (Python resolve()
	// parity), which differs from t.TempDir()'s short form on Windows
	// CI (RUNNER~1 vs runneradmin) — compare resolved forms.
	resolvedSource, err := filepath.EvalSymlinks(l.source)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout, "Restored "+resolvedSource+" to "+l.dbPath) {
		t.Fatalf("stdout = %q, want Python Restored line", stdout)
	}
	if !strings.Contains(stdout, "schema_version=1") {
		t.Fatalf("stdout = %q, want schema_version=1", stdout)
	}
	if !strings.Contains(stdout, "Current database preserved at ") {
		t.Fatalf("stdout = %q, want safety-copy line", stdout)
	}
	// WAL cleanup is asserted before anything reopens the target.
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(l.dbPath + suffix); !os.IsNotExist(err) {
			t.Fatalf("stale sidecar %s survived restore (stat err %v)", suffix, err)
		}
	}
	if got := markerOf(t, l.dbPath); got != "SourceDB" {
		t.Fatalf("target marker = %q, want SourceDB", got)
	}
	// The safety copy holds the pre-restore database.
	safetyEntries, err := os.ReadDir(filepath.Join(l.backupsDir, "pre-restore"))
	if err != nil || len(safetyEntries) != 1 {
		t.Fatalf("pre-restore entries = %v err %v, want 1", safetyEntries, err)
	}
	safetyPath := filepath.Join(l.backupsDir, "pre-restore", safetyEntries[0].Name())
	if got := backup.Verify(safetyPath); got != "ok" {
		t.Fatalf("safety copy integrity = %q", got)
	}
	if got := markerOf(t, safetyPath); got != "CurrentDB" {
		t.Fatalf("safety marker = %q, want CurrentDB", got)
	}
}

func TestRestoreRelativePaths(t *testing.T) {
	l := newRestoreLayout(t)
	t.Chdir(l.root)
	code, stdout, stderr := runCLI("restore", "backups/2026-01-02/010101.db", "--confirm", "--db", "data/attendance.db")
	if code != 0 {
		t.Fatalf("relative restore = %d stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "Restored ") {
		t.Fatalf("stdout = %q", stdout)
	}
	if got := markerOf(t, l.dbPath); got != "SourceDB" {
		t.Fatalf("target marker = %q, want SourceDB", got)
	}
}

func TestRestoreRefusalsChangeNothing(t *testing.T) {
	l := newRestoreLayout(t)
	before := readBytes(t, l.dbPath)
	assertUnchanged := func(name string) {
		t.Helper()
		if after := readBytes(t, l.dbPath); string(after) != string(before) {
			t.Fatalf("%s: target bytes changed on refusal", name)
		}
		if _, err := os.Stat(filepath.Join(l.backupsDir, "pre-restore")); !os.IsNotExist(err) {
			t.Fatalf("%s: safety copy created on refusal (stat err %v)", name, err)
		}
	}

	// Missing --confirm: usage exit 2 with instructions.
	code, _, stderr := runCLI("restore", l.source, "--db", l.dbPath)
	if code != 2 || !strings.Contains(stderr, "--confirm") {
		t.Fatalf("missing confirm = %d stderr %q, want 2 with instructions", code, stderr)
	}
	assertUnchanged("missing-confirm")

	// Corrupt source inside backups: runtime exit 1, nothing destroyed.
	corrupt := filepath.Join(l.backupsDir, "2026-01-02", "999999.db")
	if err := os.WriteFile(corrupt, []byte("this is not a sqlite database at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, stderr = runCLI("restore", corrupt, "--confirm", "--db", l.dbPath)
	if code != 1 || !strings.Contains(stderr, "integrity") {
		t.Fatalf("corrupt = %d stderr %q, want 1 integrity refusal", code, stderr)
	}
	assertUnchanged("corrupt")

	// Existing file outside the backups dir, absolute and via traversal.
	outside := filepath.Join(l.root, "outside.db")
	if err := os.WriteFile(outside, readBytes(t, l.source), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, arg := range map[string]string{
		"absolute-outside": outside,
		"traversal":        filepath.Join(l.backupsDir, "..", "outside.db"),
	} {
		code, _, stderr = runCLI("restore", arg, "--confirm", "--db", l.dbPath)
		if code != 1 || !strings.Contains(stderr, "inside") {
			t.Fatalf("%s = %d stderr %q, want 1 inside-backups refusal", name, code, stderr)
		}
		assertUnchanged(name)
	}

	// Missing file inside the backups dir.
	code, _, _ = runCLI("restore", filepath.Join(l.backupsDir, "2026-01-02", "000000.db"), "--confirm", "--db", l.dbPath)
	if code != 1 {
		t.Fatalf("missing file = %d, want 1", code)
	}
	assertUnchanged("missing-file")
}

func TestRestoreUsageErrors(t *testing.T) {
	l := newRestoreLayout(t)
	for name, args := range map[string][]string{
		"no-file":     {"restore", "--confirm", "--db", l.dbPath},
		"two-files":   {"restore", l.source, l.source, "--confirm", "--db", l.dbPath},
		"unknown":     {"restore", l.source, "--confirm", "--bogus"},
		"db-no-value": {"restore", l.source, "--confirm", "--db"},
	} {
		if code, _, _ := runCLI(args...); code != 2 {
			t.Errorf("%s = %d, want 2", name, code)
		}
	}
	if got := markerOf(t, l.dbPath); got != "CurrentDB" {
		t.Fatalf("usage errors changed target: %q", got)
	}
}

// The post-restore schema_version read must tolerate a Python-shaped
// baseline DB (no schema_version table): restore accepts it and
// reports version 0. Covered indirectly by Verify+Version here.
func TestSchemaVersionOfPythonBaselineIsNotFound(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "py.db")
	sqldb, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Create only a baseline-ish table set without schema_version by
	// migrating then dropping the meta table on this throwaway copy.
	if err := migrate.Apply(context.Background(), sqldb); err != nil {
		t.Fatal(err)
	}
	if _, err := sqldb.ExecContext(context.Background(), "DROP TABLE schema_version"); err != nil {
		t.Fatal(err)
	}
	_ = sqldb.Close()
	ro, err := sql.Open(db.DriverName, "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	version, found, err := migrate.Version(context.Background(), ro)
	if err != nil || found || version != 0 {
		t.Fatalf("Version = %d found %v err %v, want 0/false/nil", version, found, err)
	}
}
