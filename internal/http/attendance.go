package http

import (
	"strconv"
	"strings"
	"time"

	"attendancething/internal/repo"
)

// resolveCurrentEvent picks the event for the public form from today's
// active events (spec §4 item 38; Python's current_event in app/main.py:63-65
// only ever took today's latest opener, with no window or pin logic).
//
// A pin (?e=<id>) selects among today's events only and never bypasses the
// window checks the handlers apply afterwards; a pin naming no today-active
// event resolves to none rather than silently switching events. Without a
// pin: an event whose [attendance_open, attendance_close] contains now
// (latest opener wins ties, mirroring Python's ordering), else the earliest
// upcoming event, else none.
func resolveCurrentEvent(events []repo.Event, pin string, now time.Time) *repo.Event {
	if pin = strings.TrimSpace(pin); pin != "" {
		id, err := strconv.ParseInt(pin, 10, 64)
		if err != nil {
			return nil
		}
		for i := range events {
			if events[i].ID == id {
				return &events[i]
			}
		}
		return nil
	}
	var open, upcoming *repo.Event
	for i := range events {
		ev := &events[i]
		switch {
		case !now.Before(ev.AttendanceOpen) && !now.After(ev.AttendanceClose):
			if open == nil || ev.AttendanceOpen.After(open.AttendanceOpen) ||
				(ev.AttendanceOpen.Equal(open.AttendanceOpen) && ev.ID > open.ID) {
				open = ev
			}
		case now.Before(ev.AttendanceOpen):
			if upcoming == nil || ev.AttendanceOpen.Before(upcoming.AttendanceOpen) ||
				(ev.AttendanceOpen.Equal(upcoming.AttendanceOpen) && ev.ID < upcoming.ID) {
				upcoming = ev
			}
		}
	}
	if open != nil {
		return open
	}
	return upcoming
}
