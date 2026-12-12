package db_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"attendancething/internal/db"
)

func queryString(t *testing.T, sqldb *sql.DB, q string) string {
	t.Helper()
	var v string
	if err := sqldb.QueryRow(q).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

func TestOpenFreshDBPragmas(t *testing.T) {
	sqldb, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()
	if got := queryString(t, sqldb, "PRAGMA journal_mode"); got != "wal" {
		t.Errorf("journal_mode = %q, want wal", got)
	}
	if got := queryString(t, sqldb, "PRAGMA busy_timeout"); got != "15000" {
		t.Errorf("busy_timeout = %q, want 15000", got)
	}
	if got := queryString(t, sqldb, "PRAGMA foreign_keys"); got != "1" {
		t.Errorf("foreign_keys = %q, want 1", got)
	}
	if _, err := sqldb.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if _, err := sqldb.Exec("INSERT INTO t DEFAULT VALUES"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := sqldb.QueryRow("SELECT COUNT(*) FROM t").Scan(&n); err != nil || n != 1 {
		t.Fatalf("count = %d, err = %v", n, err)
	}
}

func TestOpenCreatesMissingParentDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "deep", "t.db")
	sqldb, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()
	if _, err := sqldb.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("db file after open in created dir: %v", err)
	}
}

func TestOpenConcurrentReadDuringWrite(t *testing.T) {
	sqldb, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()
	if _, err := sqldb.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 50; i++ {
			if _, err := sqldb.Exec("INSERT INTO t (v) VALUES ('x')"); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for i := 0; i < 50; i++ {
		var n int
		if err := sqldb.QueryRow("SELECT COUNT(*) FROM t").Scan(&n); err != nil {
			t.Fatalf("read during write: %v", err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
