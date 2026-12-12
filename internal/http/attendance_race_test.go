package http

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html"
	stdhttp "net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"attendancething/internal/auth"
)

// htmlUnescape is html.UnescapeString under a short local name (templates
// render apostrophes as &#39;).
func htmlUnescape(s string) string { return html.UnescapeString(s) }

// TestAttendanceDuplicateRaceUniqueViolation forces the insert-time UNIQUE
// violation deterministically (a trigger aborting with SQLite's constraint
// message), so the race branch is exercised without relying on timing: the
// response is the friendly duplicate page, never a 500, with no success
// audit and the device session left unused (Python rollback parity,
// attendance_service.py:155-164).
func TestAttendanceDuplicateRaceUniqueViolation(t *testing.T) {
	s, store, sqldb := newPublicServerDB(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	if _, err := sqldb.Exec(`CREATE TRIGGER race_duplicate BEFORE INSERT ON attendance
		BEGIN SELECT RAISE(ABORT, 'UNIQUE constraint failed: attendance.event_id, attendance.student_id'); END;`); err != nil {
		t.Fatal(err)
	}
	session, csrf := publicFlow(t, s, nil)
	before := len(auditRows(t, store, "attendance_submitted"))
	rec := postAttendance(s, "/attendance", validGabriel(csrf.Value), session, csrf)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgDuplicate) {
		t.Fatalf("race duplicate = %d %.300q, want 400 duplicate", rec.Code, rec.Body.String())
	}
	if rows := auditRows(t, store, "attendance_submitted"); len(rows) != before {
		t.Fatalf("race duplicate wrote a success audit: %+v (before %d)", rows, before)
	}
	sess, err := store.GetSessionByTokenHash(context.Background(), ev.ID, auth.Digest(session.Value))
	if err != nil {
		t.Fatal(err)
	}
	if sess.Used || sess.OverrideAllowed {
		t.Fatalf("race duplicate must leave the session unused, got %+v", sess)
	}
}

// TestAttendanceConcurrentSameStudent real race: several devices submit the
// same student at once. SQLite serializes the writes; exactly one insert
// wins and the rest take the duplicate path (pre-check or unique violation),
// with exactly one attendance row and one success audit.
func TestAttendanceConcurrentSameStudent(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	const devices = 6
	type attempt struct {
		session, csrf *stdhttp.Cookie
	}
	var attempts []attempt
	for i := 0; i < devices; i++ {
		session, csrf := publicFlow(t, s, nil)
		attempts = append(attempts, attempt{session, csrf})
	}
	start := make(chan struct{})
	type result struct {
		code int
		body string
	}
	results := make(chan result, devices)
	var wg sync.WaitGroup
	for _, a := range attempts {
		wg.Add(1)
		go func(a attempt) {
			defer wg.Done()
			<-start
			rec := postAttendance(s, "/attendance", validGabriel(a.csrf.Value), a.session, a.csrf)
			results <- result{rec.Code, rec.Body.String()}
		}(a)
	}
	close(start)
	wg.Wait()
	close(results)
	successes, duplicates := 0, 0
	for r := range results {
		switch {
		case r.code == 200 && strings.Contains(r.body, "Attendance recorded"):
			successes++
		case r.code == 400 && strings.Contains(r.body, msgDuplicate):
			duplicates++
		default:
			t.Fatalf("unexpected race response %d %.200q", r.code, r.body)
		}
	}
	if successes != 1 || duplicates != devices-1 {
		t.Fatalf("race = %d success / %d duplicate, want 1/%d", successes, duplicates, devices-1)
	}
	if n := countAttendance(t, store, ev.ID); n != 1 {
		t.Fatalf("attendance rows = %d, want 1", n)
	}
	if rows := auditRows(t, store, "attendance_submitted"); len(rows) != 1 || rows[0].Result != "success" {
		t.Fatalf("success audits = %d, want exactly 1 (%+v)", len(rows), rows)
	}
}

// TestAttendanceOverrideAllowsExactlyOneMoreAttempt mirrors Python's
// consume semantics (attendance_service.py:106,149-151): an updated device
// session may submit one more time; that success clears override_allowed
// and used stays true, so the device is locked again immediately.
func TestAttendanceOverrideAllowsExactlyOneMoreAttempt(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	ctx := context.Background()
	cookie := seedUsedSession(t, store, ev.ID, students["Ana"], authTestNow, true)
	csrfCookie := &stdhttp.Cookie{Name: publicCSRFCookieName, Value: "seed-csrf-token"}
	sess, err := store.GetSessionByTokenHash(ctx, ev.ID, auth.Digest("seed-session-token"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetSessionOverride(ctx, sess.ID, true); err != nil {
		t.Fatal(err)
	}
	// Override consumed by one successful submission from that device.
	rec := postAttendance(s, "/attendance", validGabriel("seed-csrf-token"), cookie, csrfCookie)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Attendance recorded") {
		t.Fatalf("override submit = %d %.300q", rec.Code, rec.Body.String())
	}
	after, err := store.GetSessionByID(ctx, sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !after.Used || after.OverrideAllowed || after.StudentID == nil || *after.StudentID != students["Gabriel"] {
		t.Fatalf("session after override submit = %+v", after)
	}
	// Revisit shows THIS student's result (§4-40 keys on student+event, not
	// session_id: the old Ana row still carries the same session_id).
	revisit := getPublic(s, "/", cookie, csrfCookie)
	body := revisit.Body.String()
	if !strings.Contains(body, "Gabriel M Wong") || strings.Contains(body, "Ana Cruz") {
		t.Fatalf("revisit after override = %.300q, want Gabriel's result (not the older session row)", body)
	}
	// Locked again: the next attempt from the same device is refused.
	values := url.Values{
		"first_name": {"Ben"}, "last_name": {"Torres"}, "section": {"1-2"},
		"csrf": {"seed-csrf-token"}, "attendance_pin": {testBenPIN}, "event_code": {testEventCode},
	}
	rec = postAttendance(s, "/attendance", values, cookie, csrfCookie)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgDeviceSubmitted) {
		t.Fatalf("post-override attempt = %d %.300q, want device locked", rec.Code, rec.Body.String())
	}
}

// TestAttendanceOverrideDoesNotBypassChecks: override unlocks the device
// lock only. Window, PIN, event code, eligibility and rate limit still apply.
func TestAttendanceOverrideDoesNotBypassChecks(t *testing.T) {
	ctx := context.Background()
	// Closed window: override still refused.
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -3*time.Hour, -time.Hour)
	cookie := seedUsedSession(t, store, ev.ID, students["Ana"], authTestNow.Add(-2*time.Hour), true)
	csrfCookie := &stdhttp.Cookie{Name: publicCSRFCookieName, Value: "seed-csrf-token"}
	sess, err := store.GetSessionByTokenHash(ctx, ev.ID, auth.Digest("seed-session-token"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetSessionOverride(ctx, sess.ID, true); err != nil {
		t.Fatal(err)
	}
	// Pinned to the closed event (an unpinned POST resolves no event).
	rec := postAttendance(s, fmt.Sprintf("/attendance?e=%d", ev.ID),
		validGabriel("seed-csrf-token"), cookie, csrfCookie)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgClosed) {
		t.Fatalf("override + closed = %d %.300q, want closed refusal", rec.Code, rec.Body.String())
	}

	// Wrong PIN: override still refused.
	s, store = newAuthServer(t)
	ev, students = seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	cookie = seedUsedSession(t, store, ev.ID, students["Ana"], authTestNow, true)
	sess, err = store.GetSessionByTokenHash(ctx, ev.ID, auth.Digest("seed-session-token"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetSessionOverride(ctx, sess.ID, true); err != nil {
		t.Fatal(err)
	}
	values := validGabriel("seed-csrf-token")
	values.Set("attendance_pin", "999999")
	rec = postAttendance(s, "/attendance", values, cookie, csrfCookie)
	if rec.Code != 400 || !strings.Contains(htmlUnescape(rec.Body.String()), msgPinCodeInvalid) {
		t.Fatalf("override + wrong pin = %d %.300q, want generic refusal", rec.Code, rec.Body.String())
	}
	if _, err := store.GetAttendance(ctx, ev.ID, students["Gabriel"]); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("override + wrong pin recorded attendance: %v", err)
	}
}

// TestAttendanceRateLimitBoundaryAndWindowSlide pins the exact Python
// predicate (attendance_service.py:67-81): count >= 5 within attempted_at
// >= now-10m; the 5th failure is still a normal failure response, the 6th
// is the 429, and the window slides with the injected clock.
func TestAttendanceRateLimitBoundaryAndWindowSlide(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, 4*time.Hour)
	clock := authTestNow
	s.now = func() time.Time { return clock }
	session, csrf := publicFlow(t, s, nil)
	values := validGabriel(csrf.Value)
	values.Set("first_name", "Nobody")
	values.Set("last_name", "Here")
	at := func() int {
		return postAttendance(s, "/attendance", values, session, csrf).Code
	}
	for i := 1; i <= 4; i++ {
		if code := at(); code != 400 {
			t.Fatalf("attempt %d = %d, want 400", i, code)
		}
	}
	// 5th failure: still the ordinary 400 (the attacker gets no early hint),
	// and it is the row that trips the predicate for the next attempt.
	if code := at(); code != 400 {
		t.Fatalf("5th = %d, want 400", code)
	}
	if code := at(); code != 429 {
		t.Fatalf("6th = %d, want 429", code)
	}
	// One second before the earliest failure leaves the window: still 429.
	clock = authTestNow.Add(10*time.Minute - time.Second)
	if code := at(); code != 429 {
		t.Fatalf("just inside window = %d, want 429", code)
	}
	// Past the window (inclusive >=): the oldest rows fall out, so the
	// attempt is evaluated again (400, not 429).
	clock = authTestNow.Add(10*time.Minute + time.Second)
	if code := at(); code != 400 {
		t.Fatalf("after window = %d, want 400 (window slid)", code)
	}
	// A later window starts empty: 5 fresh failures then the 429, from a
	// different device session, showing the predicate is per trailing
	// window rather than a sticky lock.
	clock = authTestNow.Add(25 * time.Minute)
	session2, csrf2 := publicFlow(t, s, nil)
	values2 := validGabriel(csrf2.Value)
	values2.Set("first_name", "Nobody")
	values2.Set("last_name", "Here")
	for i := 1; i <= 5; i++ {
		if code := postAttendance(s, "/attendance", values2, session2, csrf2).Code; code != 400 {
			t.Fatalf("second-window attempt %d = %d, want 400", i, code)
		}
	}
	if code := postAttendance(s, "/attendance", values2, session2, csrf2).Code; code != 429 {
		t.Fatalf("second-window 6th = %d, want 429", code)
	}
	if n := countAttendance(t, store, ev.ID); n != 0 {
		t.Fatalf("attendance rows = %d, want 0", n)
	}
}

// TestAttendanceRateLimitSharedByIP: a fresh identity from the same IP after
// five failures elsewhere is still limited (Python OR includes ip_address).
func TestAttendanceRateLimitSharedByIP(t *testing.T) {
	s, store := newAuthServer(t)
	seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	session, csrf := publicFlow(t, s, nil)
	values := validGabriel(csrf.Value)
	values.Set("first_name", "Nobody")
	values.Set("last_name", "Here")
	for i := 0; i < 5; i++ {
		postAttendance(s, "/attendance", values, session, csrf)
	}
	// Different person, different device session, same IP (httptest default).
	session2, csrf2 := publicFlow(t, s, nil)
	other := url.Values{
		"first_name": {"Ghost"}, "last_name": {"Person"}, "section": {"9-9"},
		"csrf": {csrf2.Value}, "attendance_pin": {"111111"}, "event_code": {testEventCode},
	}
	if rec := postAttendance(s, "/attendance", other, session2, csrf2); rec.Code != 429 {
		t.Fatalf("same-IP other identity = %d, want 429", rec.Code)
	}
}
