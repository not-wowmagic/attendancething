package http

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// TestQRDeepLinkEndToEnd proves the whole scan chain (PR-09 item 78):
// the QR PNG an admin downloads decodes (real ZXing decode) to the
// check-in URL, opening that URL pins the intended event among today's
// open events, and the pinned submission records under that event only.
// PR-05 pinned resolveCurrentEvent alone; this pins the wiring from the
// printed code to the recorded row.
func TestQRDeepLinkEndToEnd(t *testing.T) {
	s, store := newAuthServer(t)
	ctx := context.Background()
	// A opens later, so an unpinned visit would land on A; B is the QR's
	// event. Both are open today with Gabriel enrolled.
	evA, students := seedPublicFixture(t, store, -5*time.Minute, time.Hour)
	mkEvent := func(name string, openOff, closeOff time.Duration) repo.Event {
		ev := repo.Event{
			Name: name, Venue: "Hall", EventDate: evA.EventDate,
			AttendanceOpen: authTestNow.Add(openOff), EventStart: authTestNow.Add(openOff + 20*time.Minute),
			LateAfter: authTestNow.Add(openOff + 40*time.Minute), AttendanceClose: authTestNow.Add(closeOff),
			Status: "active", CreatedAt: authTestNow, UpdatedAt: authTestNow,
		}
		id, err := store.CreateEvent(ctx, ev)
		if err != nil {
			t.Fatal(err)
		}
		ev.ID = id
		if err := store.AddParticipant(ctx, id, students["Gabriel"]); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateEventCode(ctx, repo.EventCode{
			EventID: id, CodeHash: auth.Digest(testEventCode),
			ValidFrom: ev.AttendanceOpen, ValidUntil: ev.AttendanceClose,
		}); err != nil {
			t.Fatal(err)
		}
		return ev
	}
	evB := mkEvent("QR Pinned Event", -30*time.Minute, time.Hour)
	evC := mkEvent("QR Upcoming Event", 2*time.Hour, 3*time.Hour)

	admin := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	decodePath := func(ev repo.Event) string {
		t.Helper()
		rec := adminGet(s, fmt.Sprintf("/admin/events/%d/qr.png", ev.ID), admin)
		if rec.Code != 200 {
			t.Fatalf("qr for %s = %d", ev.Name, rec.Code)
		}
		payload := decodeQRCodePayload(t, rec.Body.Bytes())
		u, err := url.Parse(payload)
		if err != nil {
			t.Fatalf("payload %q unparseable: %v", payload, err)
		}
		if u.Path != "/" || u.Query().Get("e") != itoa(ev.ID) {
			t.Fatalf("payload %q: want path / with e=%d", payload, ev.ID)
		}
		return u.Path + "?" + u.RawQuery
	}

	// Scan → pinned open form for B (not the unpinned default A) → submit
	// records under B only.
	path := decodePath(evB)
	rec := getPublic(s, path)
	body := rec.Body.String()
	if !strings.Contains(body, "QR Pinned Event") || strings.Contains(body, "Seed Event") {
		t.Fatalf("qr landing = %.400q, want B's form, not default A", body)
	}
	if !strings.Contains(body, fmt.Sprintf(`action="/attendance?e=%d"`, evB.ID)) {
		t.Fatalf("qr landing form must post pinned:\n%.400q", body)
	}
	session, csrf := publicCookies(t, rec)
	// The form action the landing page rendered carries the same pin.
	rec = postForm(s, fmt.Sprintf("/attendance?e=%d", evB.ID), validGabriel(csrf.Value), session, csrf)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Gabriel M Wong") {
		t.Fatalf("qr-chain submit = %d %.300q", rec.Code, rec.Body.String())
	}
	if n := countAttendance(t, store, evB.ID); n != 1 {
		t.Fatalf("pinned event B rows = %d, want 1", n)
	}
	if n := countAttendance(t, store, evA.ID); n != 0 {
		t.Fatalf("default event A rows = %d, want 0 (qr pin must not leak)", n)
	}

	// Upcoming event's QR lands on that event locked, never on the open one.
	rec = getPublic(s, decodePath(evC))
	body = rec.Body.String()
	if !strings.Contains(body, "QR Upcoming Event") || !strings.Contains(body, msgNotOpen) {
		t.Fatalf("upcoming qr landing = %.400q, want locked upcoming event", body)
	}
	if strings.Contains(body, `action="/attendance?e=`) && strings.Contains(body, msgNotOpen) &&
		strings.Contains(body, "<form") {
		t.Fatal("upcoming qr landing must be locked (no form)")
	}
}
