package repo_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"attendancething/internal/repo"
)

func TestNotFoundBranches(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	day := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	ghostEvent := sampleEvent("Ghost", day)
	ghostEvent.ID = 4242

	checks := map[string]error{
		"update student":       s.UpdateStudent(ctx, repo.Student{ID: 4242}),
		"delete student":       s.DeleteStudent(ctx, 4242),
		"update event":         s.UpdateEvent(ctx, ghostEvent),
		"delete event":         s.DeleteEvent(ctx, 4242),
		"remove participant":   s.RemoveParticipant(ctx, 4242, 4242),
		"disable code":         s.DisableEventCode(ctx, 4242),
		"mark session used":    s.MarkSessionUsed(ctx, 4242, 1, testNow),
		"set session override": s.SetSessionOverride(ctx, 4242, true),
		"attendance manual":    s.UpdateAttendanceManual(ctx, 4242, "present", "reason here"),
		"update admin":         s.UpdateAdminUser(ctx, repo.AdminUser{ID: 4242}),
		"set admin pw hash":    s.SetAdminUserPasswordHash(ctx, 4242, "h"),
		"delete login session": s.DeleteLoginSession(ctx, 4242),
	}
	for name, err := range checks {
		if !errors.Is(err, repo.ErrNotFound) {
			t.Errorf("%s err = %v, want ErrNotFound", name, err)
		}
	}
	if err := s.SetStudentPINHash(ctx, 4242, "h"); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("set pin hash ghost err = %v, want ErrNoRows", err)
	}
}

func TestListRecentAttendanceAndActiveIDs(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	day := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	evID, err := s.CreateEvent(ctx, sampleEvent("E", day))
	if err != nil {
		t.Fatal(err)
	}
	st1 := mustStudent(t, s, sampleStudent("2026000001", "A", "One", "BSIT", "1-1"))
	st2 := mustStudent(t, s, sampleStudent("2026000002", "B", "Two", "BSIT", "1-1"))
	for _, stID := range []int64{st1, st2} {
		if _, err := s.CreateAttendance(ctx, repo.Attendance{
			EventID: evID, StudentID: stID, TimeIn: testNow, Status: "present",
			CreatedAt: testNow, UpdatedAt: testNow,
		}); err != nil {
			t.Fatal(err)
		}
	}
	recent, err := s.ListRecentAttendance(ctx, evID, 1)
	if err != nil || len(recent) != 1 {
		t.Fatalf("recent = %+v, %v", recent, err)
	}
	ids, err := s.ActiveStudentIDs(ctx)
	if err != nil || len(ids) != 2 {
		t.Fatalf("active ids = %v, %v", ids, err)
	}
}
