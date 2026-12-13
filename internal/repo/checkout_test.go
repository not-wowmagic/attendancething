package repo_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"attendancething/internal/repo"
)

func TestEventCheckoutWindowResolution(t *testing.T) {
	base := repo.Event{
		AttendanceOpen: testNow, AttendanceClose: testNow.Add(time.Hour),
	}
	open, close := base.CheckoutWindow()
	if !open.Equal(testNow) || !close.Equal(testNow.Add(time.Hour)) {
		t.Fatalf("unset pair must fall back to attendance window, got %v/%v", open, close)
	}
	co, cc := testNow.Add(2*time.Hour), testNow.Add(3*time.Hour)
	base.CheckoutOpen, base.CheckoutClose = &co, &cc
	open, close = base.CheckoutWindow()
	if !open.Equal(co) || !close.Equal(cc) {
		t.Fatalf("explicit pair must win, got %v/%v", open, close)
	}
	// Half-set (direct-DB-write only) falls back like unset.
	base.CheckoutClose = nil
	open, close = base.CheckoutWindow()
	if !open.Equal(testNow) || !close.Equal(testNow.Add(time.Hour)) {
		t.Fatalf("half pair must fall back, got %v/%v", open, close)
	}
}

func TestUpdateAttendanceTimeOutOnceOnly(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	ev := mustEvent(t, s, repo.Event{
		Name: "Seed Event", Venue: "Hall", EventDate: testNow,
		AttendanceOpen: testNow, EventStart: testNow, LateAfter: testNow, AttendanceClose: testNow,
		CreatedAt: testNow, UpdatedAt: testNow,
	})
	ana := mustStudent(t, s, sampleStudent("2026000002", "Ana", "Cruz", "BSIT", "1-1"))
	mustAttendance(t, s, repo.Attendance{
		EventID: ev.ID, StudentID: ana, TimeIn: testNow, Status: "late", Method: "automatic",
	})
	att, err := s.GetAttendance(ctx, ev.ID, ana)
	if err != nil {
		t.Fatal(err)
	}
	out := testNow.Add(45 * time.Minute)
	if err := s.UpdateAttendanceTimeOut(ctx, att.ID, out); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetAttendance(ctx, ev.ID, ana)
	if err != nil {
		t.Fatal(err)
	}
	if got.TimeOut == nil || !got.TimeOut.Equal(out) {
		t.Fatalf("time_out = %v, want %v", got.TimeOut, out)
	}
	if got.Status != "late" || got.Method != "automatic" || !got.TimeIn.Equal(testNow) {
		t.Fatalf("checkout must not change status/method/time_in: %+v", got)
	}
	// Second checkout is a no-row update; unknown id likewise.
	if err := s.UpdateAttendanceTimeOut(ctx, att.ID, out.Add(time.Hour)); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("second checkout err = %v, want ErrNotFound", err)
	}
	if err := s.UpdateAttendanceTimeOut(ctx, 9999, out); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("unknown id err = %v, want ErrNotFound", err)
	}
	again, err := s.GetAttendance(ctx, ev.ID, ana)
	if err != nil || again.TimeOut == nil || !again.TimeOut.Equal(out) {
		t.Fatalf("time_out after rejected second checkout = %+v (%v)", again, err)
	}
}
