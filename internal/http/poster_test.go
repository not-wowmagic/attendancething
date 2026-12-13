package http

import (
	"context"
	"strings"
	"testing"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

func TestEventPosterContentNoCodeAndNoStore(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedDashboardAttendance(t, store)
	// Give the event a real code value that must never reach the poster.
	if _, err := store.CreateEventCode(context.Background(), repo.EventCode{
		EventID: ev.ID, CodeHash: auth.Digest("135790"),
		ValidFrom: ev.AttendanceOpen, ValidUntil: ev.AttendanceClose,
	}); err != nil {
		t.Fatal(err)
	}
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	path := "/admin/events/" + itoa(ev.ID) + "/poster"
	rec := adminGet(s, path, cookie)
	if rec.Code != 200 {
		t.Fatalf("GET poster = %d body %.200q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Seed Event", "Gymnasium", "2026-12-13",
		"Dec 13, 2026 07:30:00 AM", "Dec 13, 2026 09:00:00 AM",
		"Scan the code with your phone camera.",
		"event code given by staff at the venue",
		"The event code is never printed here",
		`<img class="poster-qr" src="/admin/events/` + itoa(ev.ID) + `/qr.png"`,
		"http://example.com/?e=" + itoa(ev.ID),
		"/static/js/poster.js", "Print poster",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("poster missing %q:\n%.500q", want, body)
		}
	}
	for _, secret := range []string{"135790", testGabrielPIN, auth.Digest("135790")} {
		if strings.Contains(body, secret) {
			t.Errorf("poster leaked secret %q", secret)
		}
	}
	if rec := adminGet(s, "/admin/events/9999/poster", cookie); rec.Code != 404 ||
		!strings.Contains(rec.Body.String(), msgEventNotFound) {
		t.Errorf("poster unknown event = %d, want 404", rec.Code)
	}
}

func TestEventPosterRolesAndAnonymous(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedDashboardAttendance(t, store)
	path := "/admin/events/" + itoa(ev.ID) + "/poster"
	for _, denied := range []struct{ username, role, token string }{
		{"viewer", auth.RoleViewer, "token-poster-viewer"},
		{"staff", auth.RoleStaff, "token-poster-staff"},
	} {
		cookie := seedAdminToken(t, store, denied.username, denied.role, denied.token)
		rec := adminGet(s, path, cookie)
		if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("poster as %s = %d Location %q, want 303 login", denied.role, rec.Code, rec.Header().Get("Location"))
		}
	}
	super := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, "token-poster-super")
	if rec := adminGet(s, path, super); rec.Code != 200 {
		t.Errorf("poster as super_admin = %d, want 200", rec.Code)
	}
	if rec := adminGet(s, path, nil); rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
		t.Errorf("poster anonymous = %d, want 303 login", rec.Code)
	}
}

func TestEventDetailShowsQRAndPosterLink(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedDashboardAttendance(t, store)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	body := adminGet(s, "/admin/events/"+itoa(ev.ID), cookie).Body.String()
	for _, want := range []string{
		"Check-in QR &amp; poster",
		`<img class="poster-qr" src="/admin/events/` + itoa(ev.ID) + `/qr.png"`,
		`href="/admin/events/` + itoa(ev.ID) + `/poster"`,
		"Printable poster",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("event detail missing %q:\n%.500q", want, body)
		}
	}
	if strings.Contains(body, testGabrielPIN) {
		t.Error("event detail must never show a student PIN")
	}
}
