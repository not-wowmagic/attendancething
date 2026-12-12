package repo_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"attendancething/internal/db"
	"attendancething/internal/migrate"
	"attendancething/internal/repo"
)

var testNow = time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)

func newStore(t *testing.T) (*repo.Store, *sql.DB) {
	t.Helper()
	sqldb, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqldb.Close() })
	if err := migrate.Apply(context.Background(), sqldb); err != nil {
		t.Fatal(err)
	}
	return repo.New(sqldb), sqldb
}

func mustStudent(t *testing.T, s *repo.Store, st repo.Student) int64 {
	t.Helper()
	if st.CreatedAt.IsZero() {
		st.CreatedAt = testNow
	}
	if st.UpdatedAt.IsZero() {
		st.UpdatedAt = testNow
	}
	id, err := s.CreateStudent(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func sampleStudent(number, first, last, program, section string) repo.Student {
	return repo.Student{
		StudentNumber: number, FirstName: first, MiddleName: "", LastName: last,
		Program: program, YearLevel: "1", Section: section,
		AttendancePINHash: "hash", Status: "active",
		CreatedAt: testNow, UpdatedAt: testNow,
	}
}
