package migrate_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"attendancething/internal/db"
	"attendancething/internal/migrate"
)

var testCtx = context.Background()

func openTemp(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "t.db")
	sqldb, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqldb.Close() })
	return sqldb, path
}

func tableCount(t *testing.T, sqldb *sql.DB) int {
	t.Helper()
	var n int
	if err := sqldb.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestFreshDBAppliesV1AndV2(t *testing.T) {
	sqldb, _ := openTemp(t)
	if _, found, err := migrate.Version(testCtx, sqldb); err != nil || found {
		t.Fatalf("pre Version = found:%v err:%v, want not found", found, err)
	}
	if err := migrate.Apply(testCtx, sqldb); err != nil {
		t.Fatal(err)
	}
	v, found, err := migrate.Version(testCtx, sqldb)
	if err != nil || !found || v != 2 {
		t.Fatalf("Version = %d found=%v err=%v, want 2,true,nil", v, found, err)
	}
	// 11 baseline tables + schema_version.
	if got := tableCount(t, sqldb); got != 12 {
		t.Fatalf("tables = %d, want 12", got)
	}
	// Idempotent: second Apply is a no-op.
	if err := migrate.Apply(testCtx, sqldb); err != nil {
		t.Fatal(err)
	}
}

func pythonBaselineDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	sqldb, path := openTemp(t)
	migs, err := migrate.DefaultMigrations()
	if err != nil {
		t.Fatal(err)
	}
	// Simulate SQLAlchemy create_all: run baseline DDL only, no version table.
	if _, err := sqldb.Exec(migs[0].SQL); err != nil {
		t.Fatal(err)
	}
	if _, err := sqldb.Exec(`INSERT INTO students (student_number, first_name, middle_name, last_name,
		program, year_level, section, attendance_pin_hash, status, created_at, updated_at)
		VALUES ('2026000001','Gabriel','M','Wong','BSIT','1','1-1','hash','active','2026-01-01 00:00:00','2026-01-01 00:00:00')`); err != nil {
		t.Fatal(err)
	}
	return sqldb, path
}

func TestPythonDBStampedWithoutRerun(t *testing.T) {
	sqldb, _ := pythonBaselineDB(t)
	if err := migrate.Apply(testCtx, sqldb); err != nil {
		t.Fatal(err)
	}
	// Stamps v1 (baseline DDL not re-run), then applies v2 (audit index).
	v, found, err := migrate.Version(testCtx, sqldb)
	if err != nil || !found || v != 2 {
		t.Fatalf("Version = %d found=%v err=%v, want 2,true,nil", v, found, err)
	}
	var n int
	if err := sqldb.QueryRow("SELECT COUNT(*) FROM students").Scan(&n); err != nil || n != 1 {
		t.Fatalf("students = %d err=%v, want row preserved", n, err)
	}
}

func TestPythonDBStampThenApplyLater(t *testing.T) {
	sqldb, _ := pythonBaselineDB(t)
	migs, err := migrate.DefaultMigrations()
	if err != nil {
		t.Fatal(err)
	}
	v3 := migrate.Migration{Version: 3, Name: "extra", SQL: "CREATE TABLE extra (id INTEGER PRIMARY KEY);"}
	if err := migrate.ApplyMigrations(testCtx, sqldb, append(migs, v3)); err != nil {
		t.Fatal(err)
	}
	v, found, err := migrate.Version(testCtx, sqldb)
	if err != nil || !found || v != 3 {
		t.Fatalf("Version = %d found=%v err=%v, want 3,true,nil (stamp v1 then apply v2, v3)", v, found, err)
	}
	var n int
	if err := sqldb.QueryRow("SELECT COUNT(*) FROM students").Scan(&n); err != nil || n != 1 {
		t.Fatalf("students = %d err=%v, want seeded row preserved", n, err)
	}
}

func TestNewerVersionRefused(t *testing.T) {
	sqldb, _ := pythonBaselineDB(t)
	if err := migrate.Apply(testCtx, sqldb); err != nil {
		t.Fatal(err)
	}
	if _, err := sqldb.Exec("INSERT INTO schema_version (version, name, applied_at) VALUES (99, 'future', '2026-01-01 00:00:00')"); err != nil {
		t.Fatal(err)
	}
	err := migrate.Apply(testCtx, sqldb)
	if !errors.Is(err, migrate.ErrNewerVersion) {
		t.Fatalf("err = %v, want ErrNewerVersion", err)
	}
}

func TestCorruptFileCleanError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.db")
	if err := os.WriteFile(path, []byte("this is not sqlite at all, just junk bytes........"), 0o644); err != nil {
		t.Fatal(err)
	}
	sqldb, err := db.Open(path)
	if err != nil {
		return // clean error at open: acceptable, no panic, no writes
	}
	defer sqldb.Close()
	if err := migrate.Apply(testCtx, sqldb); err == nil {
		t.Fatal("want clean error for corrupt file, got nil")
	}
}

func TestFailingMigrationRollsBack(t *testing.T) {
	sqldb, _ := openTemp(t)
	migs, err := migrate.DefaultMigrations()
	if err != nil {
		t.Fatal(err)
	}
	bad := migrate.Migration{Version: 2, Name: "bad", SQL: "CREATE TABLE ghost (id INTEGER); THIS IS NOT SQL;"}
	testMigs := []migrate.Migration{migs[0], bad}
	err = migrate.ApplyMigrations(testCtx, sqldb, testMigs)
	if err == nil {
		t.Fatal("want error from failing v2")
	}
	// v1 applied and recorded; v2 fully rolled back (no ghost table, no v2 row).
	v, found, err := migrate.Version(testCtx, sqldb)
	if err != nil || !found || v != 1 {
		t.Fatalf("Version = %d found=%v err=%v, want 1,true,nil", v, found, err)
	}
	var n int
	if err := sqldb.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE name='ghost'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatal("ghost table survived rollback")
	}
}

func TestPendingBeforeAndAfterApply(t *testing.T) {
	sqldb, _ := openTemp(t)
	migs, err := migrate.DefaultMigrations()
	if err != nil {
		t.Fatal(err)
	}
	pending, err := migrate.Pending(testCtx, sqldb, migs)
	if err != nil || len(pending) != 2 {
		t.Fatalf("pending before = %v, %v, want 2", pending, err)
	}
	if err := migrate.Apply(testCtx, sqldb); err != nil {
		t.Fatal(err)
	}
	pending, err = migrate.Pending(testCtx, sqldb, migs)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending after = %v, %v, want 0", pending, err)
	}
}

func TestApplyMigrationsValidation(t *testing.T) {
	sqldb, _ := openTemp(t)
	if err := migrate.ApplyMigrations(testCtx, sqldb, nil); err == nil {
		t.Fatal("empty migration list should error")
	}
	bad := []migrate.Migration{{Version: 2, Name: "skip", SQL: "SELECT 1"}}
	if err := migrate.ApplyMigrations(testCtx, sqldb, bad); err == nil {
		t.Fatal("non-contiguous versions should error")
	}
	noName := []migrate.Migration{{Version: 1, Name: "", SQL: "SELECT 1"}}
	if err := migrate.ApplyMigrations(testCtx, sqldb, noName); err == nil {
		t.Fatal("empty migration name should error")
	}
}

func TestApplySecondGoodMigration(t *testing.T) {
	sqldb, _ := openTemp(t)
	migs, err := migrate.DefaultMigrations()
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.ApplyMigrations(testCtx, sqldb, migs); err != nil {
		t.Fatal(err)
	}
	v3 := migrate.Migration{Version: 3, Name: "extra", SQL: "CREATE TABLE extra (id INTEGER PRIMARY KEY);"}
	if err := migrate.ApplyMigrations(testCtx, sqldb, append(migs, v3)); err != nil {
		t.Fatal(err)
	}
	v, found, err := migrate.Version(testCtx, sqldb)
	if err != nil || !found || v != 3 {
		t.Fatalf("Version = %d found=%v err=%v, want 3,true,nil", v, found, err)
	}
}

func TestEmptySchemaVersionTableIsNotFound(t *testing.T) {
	sqldb, _ := openTemp(t)
	if _, err := sqldb.Exec("CREATE TABLE schema_version (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := migrate.Version(testCtx, sqldb); err != nil || found {
		t.Fatalf("empty schema_version: found=%v err=%v, want false,nil", found, err)
	}
}

func TestPartialBaselineRefused(t *testing.T) {
	sqldb, _ := openTemp(t)
	if _, err := sqldb.Exec("CREATE TABLE students (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Apply(testCtx, sqldb); err == nil {
		t.Fatal("want refusal for partial schema")
	}
}
