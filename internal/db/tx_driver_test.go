package db_test

import (
	"path/filepath"
	"testing"

	"attendancething/internal/db"
)

func TestMultiStatementExecAndRollback(t *testing.T) {
	sqldb, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()
	tx, err := sqldb.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("CREATE TABLE a (id INTEGER); CREATE TABLE b (id INTEGER); INSERT INTO a VALUES (1);"); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("THIS IS NOT SQL"); err == nil {
		t.Fatal("want error for bad SQL")
	}
	_ = tx.Rollback()
	var n int
	if err := sqldb.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE name='a'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("rollback left table a behind (n=%d)", n)
	}
}
