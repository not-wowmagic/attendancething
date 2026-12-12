package http

import (
	"testing"
	"time"

	"attendancething/internal/repo"
)

func resolverEvent(id int64, open, close time.Time) repo.Event {
	return repo.Event{ID: id, AttendanceOpen: open, AttendanceClose: close}
}

func TestResolveCurrentEventTable(t *testing.T) {
	day := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return day.Add(time.Duration(h) * time.Hour) }
	past := resolverEvent(1, at(6), at(8))
	openNow := resolverEvent(2, at(9), at(12))
	openLater := resolverEvent(3, at(10), at(13))
	future := resolverEvent(4, at(15), at(18))
	futureLater := resolverEvent(5, at(17), at(20))
	now := at(11) // inside openNow and openLater; after past; before futures

	cases := []struct {
		name   string
		events []repo.Event
		pin    string
		want   int64 // 0 = none
	}{
		{"no events", nil, "", 0},
		{"only past", []repo.Event{past}, "", 0},
		{"open picks latest opener", []repo.Event{openNow, openLater, past, future}, "", openLater.ID},
		{"past plus future picks future", []repo.Event{past, future}, "", future.ID},
		{"earliest upcoming", []repo.Event{futureLater, future}, "", future.ID},
		{"pin open", []repo.Event{openNow, openLater}, "2", openNow.ID},
		{"pin past stays past", []repo.Event{past, openNow}, "1", past.ID},
		{"pin future stays future", []repo.Event{openNow, future}, "4", future.ID},
		{"pin unknown id", []repo.Event{openNow}, "999", 0},
		{"pin garbage", []repo.Event{openNow}, "abc", 0},
		{"pin other-day id absent from today list", []repo.Event{openNow}, "7", 0},
		{"empty pin is no pin", []repo.Event{future, openNow}, "", openNow.ID},
	}
	for _, c := range cases {
		got := resolveCurrentEvent(c.events, c.pin, now)
		switch {
		case c.want == 0 && got != nil:
			t.Errorf("%s: got event %d, want none", c.name, got.ID)
		case c.want != 0 && (got == nil || got.ID != c.want):
			t.Errorf("%s: got %v, want event %d", c.name, got, c.want)
		}
	}
	// Inclusive bounds: exactly at open and exactly at close both count open.
	for _, boundary := range []time.Time{openNow.AttendanceOpen, openNow.AttendanceClose} {
		got := resolveCurrentEvent([]repo.Event{openNow}, "", boundary)
		if got == nil || got.ID != openNow.ID {
			t.Errorf("boundary %v: got %v, want open event %d", boundary, got, openNow.ID)
		}
	}
	// One second past close with nothing upcoming resolves none.
	got := resolveCurrentEvent([]repo.Event{past}, "", past.AttendanceClose.Add(time.Second))
	if got != nil {
		t.Errorf("past close+1s: got event %d, want none", got.ID)
	}
}
