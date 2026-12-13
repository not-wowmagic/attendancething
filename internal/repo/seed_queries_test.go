package repo_test

import (
	"context"
	"testing"

	"attendancething/internal/repo"
)

func TestSeedQueryHelpers(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	now := testNow

	if n, err := s.CountStudents(ctx); err != nil || n != 0 {
		t.Fatalf("empty CountStudents = %d err %v", n, err)
	}
	id1 := mustStudent(t, s, sampleStudent("S1", "A", "One", "BSIT", "1-1"))
	st2 := sampleStudent("S2", "B", "Two", "BSCS", "1-2")
	st2.Status = "inactive"
	id2 := mustStudent(t, s, st2)

	if n, _ := s.CountStudents(ctx); n != 2 {
		t.Fatalf("CountStudents = %d, want 2", n)
	}
	ids, err := s.AllStudentIDs(ctx)
	if err != nil || len(ids) != 2 || ids[0] != id1 || ids[1] != id2 {
		t.Fatalf("AllStudentIDs = %v err %v (inactive students included, id order)", ids, err)
	}

	evID, err := s.CreateEvent(ctx, repo.Event{
		Name: "Demo General Assembly", Venue: "Gym", EventDate: now,
		AttendanceOpen: now, EventStart: now, LateAfter: now, AttendanceClose: now,
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if id, found, err := s.FindEventIDByNameDate(ctx, "Demo General Assembly", "2026-12-13"); err != nil || !found || id != evID {
		t.Fatalf("by name+date = %d found %v err %v", id, found, err)
	}
	if _, found, _ := s.FindEventIDByNameDate(ctx, "Demo General Assembly", "2026-12-14"); found {
		t.Fatal("wrong date must not be found")
	}
	if id, found, err := s.FindEventIDByName(ctx, "Demo General Assembly"); err != nil || !found || id != evID {
		t.Fatalf("by name = %d found %v err %v", id, found, err)
	}
	if _, found, _ := s.FindEventIDByName(ctx, "Nope"); found {
		t.Fatal("unknown name must not be found")
	}
	if n, _ := s.CountAttendanceByStatus(ctx, evID, "present"); n != 0 {
		t.Fatalf("present count empty = %d", n)
	}
	if _, err := s.CreateAttendance(ctx, repo.Attendance{
		EventID: evID, StudentID: id1, TimeIn: now, Status: "present", CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.CountAttendanceByStatus(ctx, evID, "present"); n != 1 {
		t.Fatalf("present count = %d, want 1", n)
	}
}
