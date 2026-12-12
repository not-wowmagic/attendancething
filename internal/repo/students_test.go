package repo_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"attendancething/internal/repo"
)

func TestStudentCRUDAndSearch(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	id1 := mustStudent(t, s, sampleStudent("2026000001", "Gabriel", "Wong", "BSIT", "1-1"))
	mustStudent(t, s, sampleStudent("2026000002", "Ana", "Cruz", "BSCS", "1-2"))

	got, err := s.GetStudentByID(ctx, id1)
	if err != nil {
		t.Fatal(err)
	}
	if got.FullName() != "Gabriel Wong" || got.StudentNumber != "2026000001" {
		t.Fatalf("got %+v", got)
	}
	if !got.CreatedAt.Equal(testNow) {
		t.Fatalf("created_at = %v, want %v", got.CreatedAt, testNow)
	}
	byNumber, err := s.GetStudentByNumber(ctx, "2026000002")
	if err != nil || byNumber.FirstName != "Ana" {
		t.Fatalf("byNumber = %+v, %v", byNumber, err)
	}
	if _, err := s.GetStudentByID(ctx, 9999); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing id err = %v, want ErrNoRows", err)
	}

	// Search mirrors Python: number/name/program/section substrings.
	for term, want := range map[string]int{"2026": 2, "gab": 1, "CRUZ": 1, "bsit": 1, "1-2": 1, "zzz": 0} {
		rows, err := s.SearchStudents(ctx, term, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != want {
			t.Errorf("search %q = %d rows, want %d", term, len(rows), want)
		}
	}
	// Python strips q (main.py:313): padded term matches, whitespace-only = all.
	padded, err := s.SearchStudents(ctx, "  gab  ", 0)
	if err != nil || len(padded) != 1 {
		t.Fatalf("padded search = %d rows, %v, want 1", len(padded), err)
	}
	wsOnly, err := s.SearchStudents(ctx, "   ", 0)
	if err != nil || len(wsOnly) != 2 {
		t.Fatalf("whitespace-only search = %d rows, %v, want 2 (unfiltered)", len(wsOnly), err)
	}
	// Empty term: all, ordered last_name/first_name (Cruz before Wong).
	all, err := s.SearchStudents(ctx, "", 0)
	if err != nil || len(all) != 2 || all[0].LastName != "Cruz" {
		t.Fatalf("all = %+v, %v", all, err)
	}

	got.Section = "9-9"
	if err := s.UpdateStudent(ctx, got); err != nil {
		t.Fatal(err)
	}
	again, _ := s.GetStudentByID(ctx, id1)
	if again.Section != "9-9" {
		t.Fatalf("section after update = %q", again.Section)
	}
	if err := s.SetStudentPINHash(ctx, id1, "newhash"); err != nil {
		t.Fatal(err)
	}
	again, _ = s.GetStudentByID(ctx, id1)
	if again.AttendancePINHash != "newhash" {
		t.Fatalf("pin hash = %q", again.AttendancePINHash)
	}

	// Active students with a blank section are excluded: the public select
	// uses this list and "" collides with its placeholder option.
	blank := sampleStudent("2026000009", "Blank", "Section", "BSIT", "")
	mustStudent(t, s, blank)
	secs, err := s.DistinctActiveSections(ctx)
	if err != nil || len(secs) != 2 {
		t.Fatalf("sections = %v, %v, want 2 non-blank", secs, err)
	}
	for _, sec := range secs {
		if sec == "" {
			t.Fatalf("blank section leaked into %v", secs)
		}
	}
	if err := s.DeleteStudent(ctx, id1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetStudentByID(ctx, id1); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("after delete err = %v", err)
	}
}

func TestListActiveStudents(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	mustStudent(t, s, sampleStudent("2026000001", "Gabriel", "Wong", "BSIT", "1-1"))
	inactive := sampleStudent("2026000002", "Ana", "Cruz", "BSIT", "1-1")
	inactive.Status = "inactive"
	mustStudent(t, s, inactive)
	got, err := s.ListActiveStudents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].StudentNumber != "2026000001" || got[0].FirstName != "Gabriel" {
		t.Fatalf("active students = %+v, want only Gabriel", got)
	}
}

func TestStudentUniqueViolation(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	mustStudent(t, s, sampleStudent("2026000001", "Gabriel", "Wong", "BSIT", "1-1"))
	_, err := s.CreateStudent(ctx, sampleStudent("2026000001", "Other", "Person", "BSIT", "1-1"))
	if !errors.Is(err, repo.ErrUniqueViolation) {
		t.Fatalf("err = %v, want ErrUniqueViolation", err)
	}
}
