package repo_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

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
		rows, total, err := s.SearchStudentsPage(ctx, repo.StudentQuery{Term: term}, 50, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != want || total != want {
			t.Errorf("search %q = %d rows (total %d), want %d", term, len(rows), total, want)
		}
	}
	// Python strips q (main.py:313): padded term matches, whitespace-only = all.
	padded, _, err := s.SearchStudentsPage(ctx, repo.StudentQuery{Term: "  gab  "}, 50, 0)
	if err != nil || len(padded) != 1 {
		t.Fatalf("padded search = %d rows, %v, want 1", len(padded), err)
	}
	wsOnly, _, err := s.SearchStudentsPage(ctx, repo.StudentQuery{Term: "   "}, 50, 0)
	if err != nil || len(wsOnly) != 2 {
		t.Fatalf("whitespace-only search = %d rows, %v, want 2 (unfiltered)", len(wsOnly), err)
	}
	// Empty term: all, ordered last_name/first_name (Cruz before Wong).
	all, total, err := s.SearchStudentsPage(ctx, repo.StudentQuery{Term: ""}, 50, 0)
	if err != nil || len(all) != 2 || total != 2 || all[0].LastName != "Cruz" {
		t.Fatalf("all = %+v (total %d), %v", all, total, err)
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

func TestSearchStudentsPagination(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	for i, last := range []string{"Alpha", "Bravo", "Charlie", "Delta", "Echo"} {
		number := "20260000" + string(rune('1'+i))
		mustStudent(t, s, sampleStudent(number, "First", last, "BSIT", "1-1"))
	}
	want := [][]string{
		{"Alpha", "Bravo"},
		{"Charlie", "Delta"},
		{"Echo"},
	}
	for page, wantLast := range want {
		rows, total, err := s.SearchStudentsPage(ctx, repo.StudentQuery{Term: ""}, 2, page*2)
		if err != nil {
			t.Fatal(err)
		}
		if total != 5 {
			t.Errorf("page %d total = %d, want 5", page, total)
		}
		if len(rows) != len(wantLast) {
			t.Fatalf("page %d = %d rows, want %d", page, len(rows), len(wantLast))
		}
		for i := range rows {
			if rows[i].LastName != wantLast[i] {
				t.Errorf("page %d row %d = %q, want %q", page, i, rows[i].LastName, wantLast[i])
			}
		}
	}
	// Offset past the end returns an empty page, still with the full total.
	rows, total, err := s.SearchStudentsPage(ctx, repo.StudentQuery{Term: ""}, 2, 10)
	if err != nil || len(rows) != 0 || total != 5 {
		t.Fatalf("past-end page = %d rows total %d err %v", len(rows), total, err)
	}
	// Exact section filter combines with the text term.
	sections, total, err := s.SearchStudentsPage(ctx, repo.StudentQuery{Section: "1-1"}, 50, 0)
	if err != nil || len(sections) != 5 || total != 5 {
		t.Fatalf("section filter = %d rows total %d err %v", len(sections), total, err)
	}
	none, total, err := s.SearchStudentsPage(ctx, repo.StudentQuery{Section: "no-such-section"}, 50, 0)
	if err != nil || len(none) != 0 || total != 0 {
		t.Fatalf("unknown section = %d rows total %d err %v", len(none), total, err)
	}
}

func TestSectionOptionsIncludeEventParticipants(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	mustStudent(t, s, sampleStudent("2026000001", "Gabriel", "Wong", "BSIT", "1-1"))
	inactive := sampleStudent("2026000009", "Ina", "Ctive", "BSIT", "9-9")
	inactive.Status = "inactive"
	inactiveID := mustStudent(t, s, inactive)
	mustStudent(t, s, sampleStudent("2026000010", "Blank", "Section", "BSIT", ""))
	ev := mustEvent(t, s, repo.Event{
		Name: "Seed Event", Venue: "Gym", EventDate: testNow,
		AttendanceOpen: testNow.Add(-time.Hour), EventStart: testNow.Add(-30 * time.Minute),
		LateAfter: testNow.Add(30 * time.Minute), AttendanceClose: testNow.Add(time.Hour),
		CreatedAt: testNow, UpdatedAt: testNow,
	})
	if err := s.AddParticipant(ctx, ev.ID, inactiveID); err != nil {
		t.Fatal(err)
	}
	withEvent, err := s.SectionOptions(ctx, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(withEvent) != 2 || withEvent[0] != "1-1" || withEvent[1] != "9-9" {
		t.Fatalf("section options = %v, want [1-1 9-9]", withEvent)
	}
	withoutEvent, err := s.SectionOptions(ctx, 0)
	if err != nil || len(withoutEvent) != 1 || withoutEvent[0] != "1-1" {
		t.Fatalf("active-only sections = %v, %v, want [1-1]", withoutEvent, err)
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
