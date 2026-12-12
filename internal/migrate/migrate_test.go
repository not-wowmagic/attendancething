package migrate_test

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"attendancething/internal/db"
	"attendancething/internal/migrate"
)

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

func TestFreshDBAppliesV1(t *testing.T) {
	sqldb, _ := openTemp(t)
	if _, found, err := migrate.Version(sqldb); err != nil || found {
		t.Fatalf("pre Version = found:%v err:%v, want not found", found, err)
	}
	if err := migrate.Apply(sqldb); err != nil {
		t.Fatal(err)
	}
	v, found, err := migrate.Version(sqldb)
	if err != nil || !found || v != 1 {
		t.Fatalf("Version = %d found=%v err=%v, want 1,true,nil", v, found, err)
	}
	// 11 baseline tables + schema_version.
	if got := tableCount(t, sqldb); got != 12 {
		t.Fatalf("tables = %d, want 12", got)
	}
	// Idempotent: second Apply is a no-op.
	if err := migrate.Apply(sqldb); err != nil {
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
	if err := migrate.Apply(sqldb); err != nil {
		t.Fatal(err)
	}
	v, found, err := migrate.Version(sqldb)
	if err != nil || !found || v != 1 {
		t.Fatalf("Version = %d found=%v err=%v, want 1,true,nil", v, found, err)
	}
	var n int
	if err := sqldb.QueryRow("SELECT COUNT(*) FROM students").Scan(&n); err != nil || n != 1 {
		t.Fatalf("students = %d err=%v, want row preserved", n, err)
	}
}

func TestNewerVersionRefused(t *testing.T) {
	sqldb, _ := pythonBaselineDB(t)
	if err := migrate.Apply(sqldb); err != nil {
		t.Fatal(err)
	}
	if _, err := sqldb.Exec("INSERT INTO schema_version (version, name, applied_at) VALUES (99, 'future', '2026-01-01 00:00:00')"); err != nil {
		t.Fatal(err)
	}
	err := migrate.Apply(sqldb)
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
	if err := migrate.Apply(sqldb); err == nil {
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
	err = migrate.ApplyMigrations(sqldb, testMigs)
	if err == nil {
		t.Fatal("want error from failing v2")
	}
	// v1 applied and recorded; v2 fully rolled back (no ghost table, no v2 row).
	v, found, err := migrate.Version(sqldb)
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

func TestPartialBaselineRefused(t *testing.T) {
	sqldb, _ := openTemp(t)
	if _, err := sqldb.Exec("CREATE TABLE students (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if err := migrate.Apply(sqldb); err == nil {
		t.Fatal("want refusal for partial schema")
	}
}
