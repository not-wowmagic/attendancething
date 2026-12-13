package http

import (
	"context"
	"fmt"
	stdhttp "net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// checkInGabriel runs the real pinned public flow for Gabriel and returns
// the issued device-session cookie pair.
func checkInGabriel(t *testing.T, s *Server, ev *repo.Event) (session, csrf *stdhttp.Cookie) {
	t.Helper()
	session, csrf = publicFlow(t, s, ev)
	rec := postForm(s, fmt.Sprintf("/attendance?e=%d", ev.ID), validGabriel(csrf.Value), session, csrf)
	if rec.Code != 200 {
		t.Fatalf("check-in = %d %.300q", rec.Code, rec.Body.String())
	}
	return session, csrf
}

func postCheckout(s *Server, evID int64, csrfValue string, session, csrf *stdhttp.Cookie) *httptest.ResponseRecorder {
	path := "/attendance/checkout"
	if evID != 0 {
		path = fmt.Sprintf("/attendance/checkout?e=%d", evID)
	}
	var cookies []*stdhttp.Cookie
	for _, c := range []*stdhttp.Cookie{session, csrf} {
		if c != nil {
			cookies = append(cookies, c)
		}
	}
	return postForm(s, path, url.Values{"csrf": {csrfValue}}, cookies...)
}

func TestCheckoutHappyFallbackWindowAuditAndLockKept(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour) // no checkout pair: fallback = event window, contains now
	session, csrf := checkInGabriel(t, s, &ev)

	rec := postCheckout(s, ev.ID, csrf.Value, session, csrf)
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("checkout = %d %.300q", rec.Code, body)
	}
	for _, want := range []string{"Attendance recorded", "Gabriel M Wong", "Checked out at 08:00:00 AM.", "Time Out", "PRESENT"} {
		if !strings.Contains(body, want) {
			t.Errorf("checkout result missing %q:\n%.400q", want, body)
		}
	}
	if strings.Contains(body, `action="/attendance/checkout"`) {
		t.Error("done result must not offer Check out again")
	}
	att, err := store.GetAttendance(context.Background(), ev.ID, students["Gabriel"])
	if err != nil {
		t.Fatal(err)
	}
	if att.TimeOut == nil || !att.TimeOut.Equal(authTestNow) {
		t.Fatalf("time_out = %v, want %v", att.TimeOut, authTestNow)
	}
	if att.Status != "present" || att.Method != "automatic" || !att.TimeIn.Equal(authTestNow) {
		t.Fatalf("checkout must leave status/method/time_in untouched: %+v", att)
	}
	rows := auditRows(t, store, "attendance_checkout")
	wantMeta := fmt.Sprintf(`{"event_id":%d,"student_id":%d,"time_out":"2026-12-13 08:00:00"}`, ev.ID, students["Gabriel"])
	if len(rows) != 1 || rows[0].Result != "success" || rows[0].MetadataJSON != wantMeta {
		t.Fatalf("checkout audit = %+v, want one row with metadata %s", rows, wantMeta)
	}
	if rows[0].EventID == nil || *rows[0].EventID != ev.ID || rows[0].StudentID == nil ||
		*rows[0].StudentID != students["Gabriel"] || rows[0].SessionID == nil {
		t.Fatalf("checkout audit links wrong: %+v", rows[0])
	}
	if strings.Contains(rows[0].MetadataJSON, testGabrielPIN) || strings.Contains(rows[0].MetadataJSON, testEventCode) {
		t.Fatal("checkout audit must never contain PIN/event code")
	}
	// The device session stays used (checkout never unlocks it, item 82).
	sess, err := store.GetSessionByID(context.Background(), *rows[0].SessionID)
	if err != nil || !sess.Used || sess.OverrideAllowed {
		t.Fatalf("session after checkout = %+v (%v), want still used/locked", sess, err)
	}
	// The pair cookies are reissued on the checkout response.
	publicCookies(t, rec)
}

func TestCheckoutSecondAttemptIsIdempotentNoSecondAudit(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	session, csrf := checkInGabriel(t, s, &ev)
	if rec := postCheckout(s, ev.ID, csrf.Value, session, csrf); rec.Code != 200 {
		t.Fatalf("first checkout = %d", rec.Code)
	}
	rec := postCheckout(s, ev.ID, csrf.Value, session, csrf)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Checked out at") {
		t.Fatalf("second checkout = %d %.300q, want friendly done page", rec.Code, rec.Body.String())
	}
	if rows := auditRows(t, store, "attendance_checkout"); len(rows) != 1 {
		t.Fatalf("checkout audits = %d, want exactly 1 (no duplicate)", len(rows))
	}
	att, err := store.GetAttendance(context.Background(), ev.ID, students["Gabriel"])
	if err != nil || att.TimeOut == nil || !att.TimeOut.Equal(authTestNow) {
		t.Fatalf("time_out after second checkout = %+v (%v)", att, err)
	}
}

func TestCheckoutDoesNotUnlockDeviceForCheckin(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	session, csrf := checkInGabriel(t, s, &ev)
	if rec := postCheckout(s, ev.ID, csrf.Value, session, csrf); rec.Code != 200 {
		t.Fatalf("checkout = %d", rec.Code)
	}
	ana := url.Values{
		"first_name": {"Ana"}, "last_name": {"Cruz"}, "section": {"1-1"},
		"csrf": {csrf.Value}, "attendance_pin": {testAnaPIN}, "event_code": {testEventCode},
	}
	rec := postForm(s, fmt.Sprintf("/attendance?e=%d", ev.ID), ana, session, csrf)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgDeviceSubmitted) {
		t.Fatalf("post-checkout check-in = %d %.300q, want device-locked 400", rec.Code, rec.Body.String())
	}
	if n := countAttendance(t, store, ev.ID); n != 1 {
		t.Fatalf("attendance rows = %d, want 1 (checkout must not unlock)", n)
	}
}

func TestCheckoutTooEarlyAndClosedExplicitWindow(t *testing.T) {
	ctx := context.Background()
	// Too early: explicit window has not opened yet.
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	open := authTestNow.Add(10 * time.Minute)
	close := authTestNow.Add(time.Hour)
	ev.CheckoutOpen, ev.CheckoutClose = &open, &close
	if err := store.UpdateEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	session, csrf := checkInGabriel(t, s, &ev)
	// Result page shows the too-early state and no button.
	rec := getPublic(s, fmt.Sprintf("/?e=%d", ev.ID), session, csrf)
	body := rec.Body.String()
	if !strings.Contains(body, "Checkout opens at Dec 13, 2026 08:10:00 AM.") {
		t.Fatalf("too-early result = %.400q", body)
	}
	if strings.Contains(body, `action="/attendance/checkout"`) {
		t.Error("too-early result must not offer Check out")
	}
	if rec := postCheckout(s, ev.ID, csrf.Value, session, csrf); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), "Checkout opens at") {
		t.Fatalf("early checkout POST = %d %.300q, want 400 too-early", rec.Code, rec.Body.String())
	}
	att, err := store.GetAttendance(ctx, ev.ID, students["Gabriel"])
	if err != nil || att.TimeOut != nil {
		t.Fatalf("early checkout must not write time_out: %+v (%v)", att, err)
	}
	if rows := auditRows(t, store, "attendance_checkout"); len(rows) != 0 {
		t.Fatalf("early checkout audits = %d, want 0", len(rows))
	}

	// Closed: explicit window already over (check-in window is separate).
	s, store = newAuthServer(t)
	ev, students = seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	open = authTestNow.Add(-2 * time.Hour)
	close = authTestNow.Add(-10 * time.Minute)
	ev.CheckoutOpen, ev.CheckoutClose = &open, &close
	if err := store.UpdateEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	session, csrf = checkInGabriel(t, s, &ev)
	rec = getPublic(s, fmt.Sprintf("/?e=%d", ev.ID), session, csrf)
	if !strings.Contains(rec.Body.String(), "Checkout has closed.") ||
		strings.Contains(rec.Body.String(), `action="/attendance/checkout"`) {
		t.Fatalf("closed result = %.400q, want closed note and no button", rec.Body.String())
	}
	if rec := postCheckout(s, ev.ID, csrf.Value, session, csrf); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), "Checkout has closed.") {
		t.Fatalf("late checkout POST = %d %.300q, want 400 closed", rec.Code, rec.Body.String())
	}
	att, err = store.GetAttendance(ctx, ev.ID, students["Gabriel"])
	if err != nil || att.TimeOut != nil {
		t.Fatalf("late checkout must not write time_out: %+v (%v)", att, err)
	}
	if rows := auditRows(t, store, "attendance_checkout"); len(rows) != 0 {
		t.Fatalf("late checkout audits = %d, want 0", len(rows))
	}
}

func TestCheckoutFallbackWindowClosedAfterEventWindow(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour) // fallback window ends authTestNow+1h
	session, csrf := checkInGabriel(t, s, &ev)
	// Move the clock past the attendance window: with no explicit checkout
	// pair the fallback window is closed.
	s.now = func() time.Time { return authTestNow.Add(2 * time.Hour) }
	rec := postCheckout(s, ev.ID, csrf.Value, session, csrf)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "Checkout has closed.") {
		t.Fatalf("fallback-closed checkout = %d %.300q, want 400 closed", rec.Code, rec.Body.String())
	}
	att, err := store.GetAttendance(context.Background(), ev.ID, students["Gabriel"])
	if err != nil || att.TimeOut != nil {
		t.Fatalf("fallback-closed checkout must not write: %+v (%v)", att, err)
	}
}

func TestCheckoutNoSessionNoAttendanceAndBadCSRF(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)

	// No cookies at all.
	if rec := postCheckout(s, ev.ID, "anything", nil, nil); rec.Code != 404 ||
		!strings.Contains(rec.Body.String(), msgCheckoutUnavailable) {
		t.Fatalf("no-cookie checkout = %d %.200q, want clean 404", rec.Code, rec.Body.String())
	}
	// Bogus session cookie.
	bogus := &stdhttp.Cookie{Name: publicSessionCookieName, Value: "bogus-token"}
	bogusCSRF := &stdhttp.Cookie{Name: publicCSRFCookieName, Value: "bogus-csrf"}
	if rec := postCheckout(s, ev.ID, "bogus-csrf", bogus, bogusCSRF); rec.Code != 404 {
		t.Fatalf("bogus-session checkout = %d, want 404", rec.Code)
	}
	// Fresh session that never checked in: no attendance row.
	session, csrf := publicFlow(t, s, &ev)
	if rec := postCheckout(s, ev.ID, csrf.Value, session, csrf); rec.Code != 404 {
		t.Fatalf("no-attendance checkout = %d %.200q, want 404", rec.Code, rec.Body.String())
	}
	// Real check-in, then a bad CSRF field: 400 expired-form, no write.
	session, csrf = checkInGabriel(t, s, &ev)
	if rec := postCheckout(s, ev.ID, "bogus-token", session, csrf); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), msgFormExpired) {
		t.Fatalf("bad-csrf checkout = %d %.200q, want 400 form-expired", rec.Code, rec.Body.String())
	}
	att, err := store.GetAttendance(context.Background(), ev.ID, students["Gabriel"])
	if err != nil || att.TimeOut != nil {
		t.Fatalf("bad-csrf checkout must not write: %+v (%v)", att, err)
	}
	if rows := auditRows(t, store, "attendance_checkout"); len(rows) != 0 {
		t.Fatalf("denied checkouts audited %d times, want 0", len(rows))
	}
}

func TestCheckoutPinHonored(t *testing.T) {
	s, store := newAuthServer(t)
	ctx := context.Background()
	// Default event A opens later (unpinned resolution picks A); pinned B
	// opened earlier. Gabriel is enrolled in both.
	evA, students := seedPublicFixture(t, store, -5*time.Minute, time.Hour)
	evB := repo.Event{
		Name: "Pinned Event", Venue: "Hall", EventDate: evA.EventDate,
		AttendanceOpen: authTestNow.Add(-30 * time.Minute), EventStart: authTestNow.Add(-20 * time.Minute),
		LateAfter: authTestNow.Add(-10 * time.Minute), AttendanceClose: authTestNow.Add(time.Hour),
		Status: "active", CreatedAt: authTestNow, UpdatedAt: authTestNow,
	}
	bID, err := store.CreateEvent(ctx, evB)
	if err != nil {
		t.Fatal(err)
	}
	evB.ID = bID
	if err := store.AddParticipant(ctx, bID, students["Gabriel"]); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateEventCode(ctx, repo.EventCode{
		EventID: bID, CodeHash: auth.Digest(testEventCode),
		ValidFrom: evB.AttendanceOpen, ValidUntil: evB.AttendanceClose,
	}); err != nil {
		t.Fatal(err)
	}
	// Check in under the pin; unpinned checkout resolves A (no session
	// there) → 404. Pinned checkout records under B.
	session, csrf := checkInGabriel(t, s, &evB)
	if rec := postForm(s, "/attendance/checkout", url.Values{"csrf": {csrf.Value}}, session, csrf); rec.Code != 404 {
		t.Fatalf("unpinned checkout = %d, want 404 (resolves default event A)", rec.Code)
	}
	if rec := postCheckout(s, evB.ID, csrf.Value, session, csrf); rec.Code != 200 {
		t.Fatalf("pinned checkout = %d %.300q, want 200 under B", rec.Code, rec.Body.String())
	}
	attB, err := store.GetAttendance(ctx, evB.ID, students["Gabriel"])
	if err != nil || attB.TimeOut == nil {
		t.Fatalf("pinned attendance time_out = %+v (%v)", attB, err)
	}
	if n := countAttendance(t, store, evA.ID); n != 0 {
		t.Fatalf("default event A rows = %d, want 0 (pin must not leak)", n)
	}
}

func TestCheckoutResultPageAvailableThenDoneOnRevisit(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	session, csrf := checkInGabriel(t, s, &ev)
	rec := getPublic(s, fmt.Sprintf("/?e=%d", ev.ID), session, csrf)
	body := rec.Body.String()
	if !strings.Contains(body, `action="/attendance/checkout?e=`+itoa(ev.ID)+`"`) || !strings.Contains(body, ">Check out</button>") {
		t.Fatalf("available revisit must offer pinned Check out:\n%.500q", body)
	}
	if rec := postCheckout(s, ev.ID, csrf.Value, session, csrf); rec.Code != 200 {
		t.Fatalf("checkout = %d", rec.Code)
	}
	rec = getPublic(s, fmt.Sprintf("/?e=%d", ev.ID), session, csrf)
	body = rec.Body.String()
	if !strings.Contains(body, "Checked out at 08:00:00 AM.") || strings.Contains(body, `action="/attendance/checkout"`) {
		t.Fatalf("done revisit = %.400q, want done note, no button", body)
	}
}

func TestCheckoutNilStore500(t *testing.T) {
	s, _ := testServer(t)
	rec := postForm(s, "/attendance/checkout", url.Values{"csrf": {"x"}})
	if rec.Code != 500 {
		t.Fatalf("nil-store checkout = %d, want 500", rec.Code)
	}
}

// TestCheckoutAfterAttendanceCloseUsesPinnedAction is the sol-loop R1 S1
// regression: a student who checked in via the bare URL (no ?e=) and
// kept the confirmation page must still check out after
// attendance_close inside an explicit checkout window that runs past
// it. The kept page's action is pinned to the resolved event at render
// time; an unpinned post at that moment resolves no event and 404s.
func TestCheckoutAfterAttendanceCloseUsesPinnedAction(t *testing.T) {
	s, store := newAuthServer(t)
	ctx := context.Background()
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	open := authTestNow.Add(-10 * time.Minute)
	close := authTestNow.Add(3 * time.Hour)
	ev.CheckoutOpen, ev.CheckoutClose = &open, &close
	if err := store.UpdateEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	// Bare-URL check-in (no pin anywhere in the flow), explicit window
	// already open: the kept confirmation page offers Check out with
	// the action pinned to this event.
	session, csrf := publicFlow(t, s, nil)
	rec := postForm(s, "/attendance", validGabriel(csrf.Value), session, csrf)
	if rec.Code != 200 {
		t.Fatalf("bare check-in = %d %.300q", rec.Code, rec.Body.String())
	}
	wantAction := `action="/attendance/checkout?e=` + itoa(ev.ID) + `"`
	if !strings.Contains(rec.Body.String(), wantAction) {
		t.Fatalf("bare check-in result must pin checkout action %s:\n%.400q", wantAction, rec.Body.String())
	}
	// Past attendance_close (+1h) but inside the explicit window (+3h):
	// unpinned resolution finds no event (404); the pinned action works.
	s.now = func() time.Time { return authTestNow.Add(2 * time.Hour) }
	if rec := postForm(s, "/attendance/checkout", url.Values{"csrf": {csrf.Value}}, session, csrf); rec.Code != 404 {
		t.Fatalf("unpinned late checkout = %d, want 404 (no resolvable event)", rec.Code)
	}
	if rec := postCheckout(s, ev.ID, csrf.Value, session, csrf); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), "Checked out at 10:00:00 AM.") {
		t.Fatalf("pinned late checkout = %d %.300q, want 200 done inside explicit window", rec.Code, rec.Body.String())
	}
	att, err := store.GetAttendance(ctx, ev.ID, students["Gabriel"])
	if err != nil || att.TimeOut == nil || !att.TimeOut.Equal(authTestNow.Add(2*time.Hour)) {
		t.Fatalf("time_out = %+v (%v), want moved-clock checkout time", att, err)
	}
}
