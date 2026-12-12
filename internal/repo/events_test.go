package repo_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"attendancething/internal/db"
	"attendancething/internal/repo"
)

func sampleEvent(name string, date time.Time) repo.Event {
	open := time.Date(date.Year(), date.Month(), date.Day(), 7, 0, 0, 0, time.UTC)
	return repo.Event{
		Name: name, Description: "desc", Venue: "Gym",
		EventDate: date, AttendanceOpen: open,
		EventStart: open.Add(time.Hour), LateAfter: open.Add(2 * time.Hour),
		AttendanceClose: open.Add(3 * time.Hour),
		Status:          "active", CreatedAt: testNow, UpdatedAt: testNow,
	}
}

func TestEventCRUDCurrentAndWindows(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	day := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	ev := sampleEvent("Seed", day)
	checkout := day.Add(10 * time.Hour)
	ev.CheckoutOpen = &checkout
	ev.CheckoutClose = &checkout
	id, err := s.CreateEvent(ctx, ev)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetEventByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "Seed" || got.CheckoutOpen == nil || !got.CheckoutOpen.Equal(checkout) {
		t.Fatalf("got %+v", got)
	}
	if got.EventDate.Format(db.DateLayout) != "2026-12-13" {
		t.Fatalf("event_date = %v", got.EventDate)
	}
	cur, err := s.CurrentEvent(ctx, "2026-12-13")
	if err != nil || cur.ID != id {
		t.Fatalf("current = %+v, %v", cur, err)
	}
	if _, err := s.CurrentEvent(ctx, "2026-12-14"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("other-day err = %v, want ErrNoRows", err)
	}
	got.Status = "closed"
	if err := s.UpdateEvent(ctx, got); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CurrentEvent(ctx, "2026-12-13"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("closed current err = %v", err)
	}
	if err := s.DeleteEvent(ctx, id); err != nil {
		t.Fatal(err)
	}
}

func TestEventCreatedByRoundTrip(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	adminID, err := s.CreateAdminUser(ctx, repo.AdminUser{
		Username: "admin", PasswordHash: "h", FullName: "A", Role: "super_admin",
		Active: true, CreatedAt: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	ev := sampleEvent("WithCreator", time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
	ev.CreatedBy = &adminID
	id, err := s.CreateEvent(ctx, ev)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.GetEventByID(ctx, id)
	if err != nil || got.CreatedBy == nil || *got.CreatedBy != adminID {
		t.Fatalf("created_by = %+v, %v", got.CreatedBy, err)
	}
}

func TestListEvents(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	d1 := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	d2 := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	if _, err := s.CreateEvent(ctx, sampleEvent("Older", d1)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateEvent(ctx, sampleEvent("Newer", d2)); err != nil {
		t.Fatal(err)
	}
	events, err := s.ListEvents(ctx)
	if err != nil || len(events) != 2 || events[0].Name != "Newer" {
		t.Fatalf("events = %+v, %v, want newest-date first", events, err)
	}
}

func TestParticipantsAndCodes(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	day := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	evID, err := s.CreateEvent(ctx, sampleEvent("E", day))
	if err != nil {
		t.Fatal(err)
	}
	st1 := mustStudent(t, s, sampleStudent("2026000001", "A", "One", "BSIT", "1-1"))
	st2 := mustStudent(t, s, sampleStudent("2026000002", "B", "Two", "BSIT", "1-1"))
	inactive := sampleStudent("2026000003", "C", "Three", "BSIT", "1-1")
	inactive.Status = "inactive"
	mustStudent(t, s, inactive)

	if err := s.AddParticipant(ctx, evID, st1); err != nil {
		t.Fatal(err)
	}
	if err := s.AddParticipant(ctx, evID, st1); !errors.Is(err, repo.ErrUniqueViolation) {
		t.Fatalf("dup participant err = %v, want ErrUniqueViolation", err)
	}
	ok, _ := s.IsParticipant(ctx, evID, st1)
	if !ok {
		t.Fatal("st1 should be participant")
	}
	added, err := s.AssignAllActive(ctx, evID)
	if err != nil || added != 1 {
		t.Fatalf("assign-all added=%d err=%v, want 1 (st2 only; st1 present, st3 inactive)", added, err)
	}
	ids, _ := s.ListParticipantIDs(ctx, evID)
	if len(ids) != 2 {
		t.Fatalf("participants = %v", ids)
	}
	if err := s.RemoveParticipant(ctx, evID, st2); err != nil {
		t.Fatal(err)
	}

	// Codes: window lookup + disable (rotation data access).
	code := repo.EventCode{EventID: evID, CodeHash: "abc", Enabled: true,
		ValidFrom: testNow.Add(-time.Hour), ValidUntil: testNow.Add(time.Hour)}
	codeID, err := s.CreateEventCode(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	inWindow, err := s.EnabledCodesInWindow(ctx, evID, testNow)
	if err != nil || len(inWindow) != 1 {
		t.Fatalf("in-window = %v, %v", inWindow, err)
	}
	outside, _ := s.EnabledCodesInWindow(ctx, evID, testNow.Add(2*time.Hour))
	if len(outside) != 0 {
		t.Fatalf("outside = %v, want empty", outside)
	}
	n, err := s.DisableEnabledCodes(ctx, evID, testNow)
	if err != nil || n != 1 {
		t.Fatalf("disable enabled n=%d err=%v", n, err)
	}
	codes, _ := s.ListEventCodes(ctx, evID)
	if len(codes) != 1 || codes[0].Enabled {
		t.Fatalf("codes after disable = %+v", codes)
	}
	if err := s.DisableEventCode(ctx, codeID); err != nil {
		t.Fatal(err)
	}
	// Zero-value Enabled create reads back enabled (Python default=True).
	zeroID, err := s.CreateEventCode(ctx, repo.EventCode{
		EventID: evID, CodeHash: "zero", ValidFrom: testNow, ValidUntil: testNow.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	allCodes, _ := s.ListEventCodes(ctx, evID)
	found := false
	for _, c := range allCodes {
		if c.ID == zeroID {
			found = true
			if !c.Enabled {
				t.Fatal("zero-value event code stored disabled, want enabled")
			}
		}
	}
	if !found {
		t.Fatal("zero-value code not listed")
	}
}

// TestRotateInvalidatesOldCode pins rotation as a data behavior: the rotate
// flow (Python app/main.py:284-291) disables the old row and clamps its
// valid_until to now, so only the new code is returned by
// EnabledCodesInWindow within the event window.
func TestRotateInvalidatesOldCode(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	day := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	evID, err := s.CreateEvent(ctx, sampleEvent("E", day))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateEventCode(ctx, repo.EventCode{
		EventID: evID, CodeHash: "old-hash",
		ValidFrom: day.Add(7 * time.Hour), ValidUntil: day.Add(10 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	now := day.Add(8 * time.Hour)
	codes, err := s.EnabledCodesInWindow(ctx, evID, now)
	if err != nil || len(codes) != 1 || codes[0].CodeHash != "old-hash" {
		t.Fatalf("before rotate = %+v, %v", codes, err)
	}
	if _, err := s.DisableEnabledCodes(ctx, evID, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateEventCode(ctx, repo.EventCode{
		EventID: evID, CodeHash: "new-hash",
		ValidFrom: now, ValidUntil: day.Add(10 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	codes, err = s.EnabledCodesInWindow(ctx, evID, now)
	if err != nil || len(codes) != 1 || codes[0].CodeHash != "new-hash" {
		t.Fatalf("after rotate = %+v, %v, want only the new code (old disabled)", codes, err)
	}
	// A code whose window has not started yet is excluded as well.
	if _, err := s.CreateEventCode(ctx, repo.EventCode{
		EventID: evID, CodeHash: "future-hash",
		ValidFrom: day.Add(9 * time.Hour), ValidUntil: day.Add(10 * time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	codes, err = s.EnabledCodesInWindow(ctx, evID, now)
	if err != nil || len(codes) != 1 || codes[0].CodeHash != "new-hash" {
		t.Fatalf("with future code = %+v, %v, want only new-hash", codes, err)
	}
}

func TestListActiveEventsOnDate(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	day := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	late := sampleEvent("LateOpen", day)
	late.AttendanceOpen = day.Add(9 * time.Hour)
	early := sampleEvent("EarlyOpen", day)
	early.AttendanceOpen = day.Add(7 * time.Hour)
	closed := sampleEvent("ClosedDay", day)
	closed.Status = "closed"
	otherDay := sampleEvent("OtherDay", day.AddDate(0, 0, 1))
	for _, ev := range []repo.Event{late, early, closed, otherDay} {
		if _, err := s.CreateEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.ListActiveEventsOnDate(ctx, "2026-12-13")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "EarlyOpen" || got[1].Name != "LateOpen" {
		t.Fatalf("today active = %+v, want [EarlyOpen LateOpen]", got)
	}
	got, err = s.ListActiveEventsOnDate(ctx, "2026-12-25")
	if err != nil || len(got) != 0 {
		t.Fatalf("empty day = %+v, %v", got, err)
	}
}
