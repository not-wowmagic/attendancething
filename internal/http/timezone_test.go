package http

import (
	"context"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/config"
	"attendancething/internal/repo"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("LoadLocation(%q): %v (time/tzdata must keep Windows working)", name, err)
	}
	return loc
}

func TestLocalTimeTextAsiaManilaAndDateRollover(t *testing.T) {
	manila := mustLoc(t, "Asia/Manila")
	cases := []struct{ utc, want string }{
		// 08:00 UTC -> 16:00 same day (UTC+8).
		{"2026-12-13T08:00:00Z", "Dec 13, 2026 04:00:00 PM"},
		// 20:00 UTC -> 04:00 the next day: the date must roll over.
		{"2026-12-13T20:00:00Z", "Dec 14, 2026 04:00:00 AM"},
		// 15:59:59 UTC -> 23:59:59 same day, boundary.
		{"2026-12-13T15:59:59Z", "Dec 13, 2026 11:59:59 PM"},
	}
	for _, c := range cases {
		in, err := time.Parse(time.RFC3339, c.utc)
		if err != nil {
			t.Fatal(err)
		}
		if got := localTimeText(in, manila); got != c.want {
			t.Errorf("localTimeText(%s) = %q, want %q", c.utc, got, c.want)
		}
	}
}

func TestLocalInputValueRoundTrip(t *testing.T) {
	for _, zone := range []string{"Asia/Manila", "America/New_York", "UTC"} {
		loc := mustLoc(t, zone)
		// 2027-01-10 08:00 wall time in the zone.
		stored, err := parseLocalInput("2027-01-10T08:00", loc)
		if err != nil {
			t.Fatalf("%s parse: %v", zone, err)
		}
		if got := localInputValue(stored, loc); got != "2027-01-10T08:00" {
			t.Errorf("%s round trip = %q", zone, got)
		}
	}
	// Seconds survive the round trip (edit forms must not truncate them).
	withSeconds := time.Date(2026, 12, 13, 8, 0, 42, 0, time.UTC)
	manila := mustLoc(t, "Asia/Manila")
	if got := localInputValue(withSeconds, manila); got != "2026-12-13T16:00:42" {
		t.Errorf("seconds round trip = %q", got)
	}
	if back, err := parseLocalInput("2026-12-13T16:00:42", manila); err != nil || !back.Equal(withSeconds) {
		t.Errorf("seconds parse = %v (err %v)", back, err)
	}
	if got, _ := parseLocalInput("2027-01-10T08:00", manila); !got.Equal(time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("Manila 08:00 stored %v, want 00:00 UTC", got)
	}
	ny := mustLoc(t, "America/New_York")
	if got, _ := parseLocalInput("2027-01-10T08:00", ny); !got.Equal(time.Date(2027, 1, 10, 13, 0, 0, 0, time.UTC)) {
		t.Errorf("New York 08:00 stored %v, want 13:00 UTC (EST)", got)
	}
	if got, _ := parseLocalInput("2027-07-10T08:00", ny); !got.Equal(time.Date(2027, 7, 10, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("New York July 08:00 stored %v, want 12:00 UTC (EDT)", got)
	}
}

func TestEventDetailRendersTimesInConfiguredZone(t *testing.T) {
	s, store := newAuthServer(t)
	manila := mustLoc(t, "Asia/Manila")
	s.cfg.Location = manila
	day := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	ev := repo.Event{
		Name: "Manila Event", Venue: "Gym", EventDate: day,
		AttendanceOpen:  time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC),
		EventStart:      time.Date(2026, 12, 13, 0, 30, 0, 0, time.UTC),
		LateAfter:       time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC),
		AttendanceClose: time.Date(2026, 12, 13, 4, 0, 0, 0, time.UTC),
		Status:          "active", CreatedAt: authTestNow, UpdatedAt: authTestNow,
	}
	id, err := store.CreateEvent(context.Background(), ev)
	if err != nil {
		t.Fatal(err)
	}
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	rec := adminGet(s, "/admin/events/"+itoa(id), cookie)
	if rec.Code != 200 {
		t.Fatalf("detail = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Dec 13, 2026 08:00:00 AM", // 00:00 UTC
		"Dec 13, 2026 08:30:00 AM", // 00:30 UTC
		"Dec 13, 2026 09:00:00 AM", // 01:00 UTC
		"Dec 13, 2026 12:00:00 PM", // 04:00 UTC
		"Times shown in the configured event timezone.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Manila detail missing %q", want)
		}
	}
	// The form edits the same instants as local wall time.
	formRec := adminGet(s, "/admin/events/"+itoa(id)+"/edit", cookie)
	if !strings.Contains(formRec.Body.String(), `value="2026-12-13T08:00"`) ||
		!strings.Contains(formRec.Body.String(), `value="2026-12-13T12:00"`) {
		t.Errorf("edit form not prefilled in Asia/Manila: %.400q", formRec.Body.String())
	}
}

func TestTimezoneEnvOverrideRendersAmericaNewYork(t *testing.T) {
	env := map[string]string{"ATTENDANCE_TIMEZONE": "America/New_York"}
	cfg, err := config.Load(func(k string) string { return env[k] }, nil, config.Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Location.String() != "America/New_York" {
		t.Fatalf("Location = %v", cfg.Location)
	}
	s, store := newAuthServer(t)
	s.cfg = cfg
	cookie := seedDashboardViewer(t, store)
	rec := dashboardRequest(s, "/admin/dashboard.json", cookie)
	if !strings.Contains(rec.Body.String(), `"server_time":"03:00:00 AM"`) {
		t.Errorf("New York server_time wrong: %.300q", rec.Body.String())
	}
	// Event windows render in EST (UTC-5) too.
	ev := repo.Event{
		Name: "NY Event", Venue: "Gym", EventDate: time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC),
		AttendanceOpen:  time.Date(2026, 12, 13, 13, 0, 0, 0, time.UTC),
		EventStart:      time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC),
		LateAfter:       time.Date(2026, 12, 13, 14, 30, 0, 0, time.UTC),
		AttendanceClose: time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC),
		Status:          "active", CreatedAt: authTestNow, UpdatedAt: authTestNow,
	}
	id, err := store.CreateEvent(context.Background(), ev)
	if err != nil {
		t.Fatal(err)
	}
	admin := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	detail := adminGet(s, "/admin/events/"+itoa(id), admin)
	if !strings.Contains(detail.Body.String(), "Dec 13, 2026 08:00:00 AM") {
		t.Errorf("NY detail missing EST-converted opening time: %.400q", detail.Body.String())
	}
	// A create posted in New York wall time stores the corresponding UTC.
	form := baseEventForm()
	form.Set("event_date", "2027-01-10")
	form.Set("attendance_open", "2027-01-10T08:00")
	form.Set("event_start", "2027-01-10T09:00")
	form.Set("late_after", "2027-01-10T09:15")
	form.Set("attendance_close", "2027-01-10T12:00")
	form.Set("checkout_open", "")
	form.Set("checkout_close", "")
	form.Set("name", "NY Created")
	if rec := adminPost(s, "/admin/events", admin, form); rec.Code != 303 {
		t.Fatalf("NY create = %d %.200q", rec.Code, rec.Body.String())
	}
	events, err := store.ListEvents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if e.Name == "NY Created" {
			if !e.AttendanceOpen.Equal(time.Date(2027, 1, 10, 13, 0, 0, 0, time.UTC)) {
				t.Fatalf("NY 08:00 stored %v, want 13:00 UTC", e.AttendanceOpen)
			}
			return
		}
	}
	t.Fatal("NY-created event not found")
}
