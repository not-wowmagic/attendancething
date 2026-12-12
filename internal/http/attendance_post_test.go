package http

import (
	"context"
	"fmt"
	stdhttp "net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// publicFlow does GET / and returns the issued cookie pair (the way a
// browser on the event Wi-Fi would obtain session+CSRF).
func publicFlow(t *testing.T, s *Server, ev *repo.Event) (session, csrf *stdhttp.Cookie) {
	t.Helper()
	path := "/"
	if ev != nil {
		path = fmt.Sprintf("/?e=%d", ev.ID)
	}
	rec := getPublic(s, path)
	if rec.Code != 200 {
		t.Fatalf("GET %s = %d", path, rec.Code)
	}
	return publicCookies(t, rec)
}

func validGabriel(csrf string) url.Values {
	return url.Values{
		"first_name": {"Gabriel"}, "last_name": {"Wong"}, "section": {"1-1"},
		"csrf": {csrf}, "attendance_pin": {testGabrielPIN}, "event_code": {testEventCode},
	}
}

func countAttendance(t *testing.T, store *repo.Store, evID int64) int {
	t.Helper()
	n, err := store.CountAttendanceByStatus(context.Background(), evID, "present")
	if err != nil {
		t.Fatal(err)
	}
	late, err := store.CountAttendanceByStatus(context.Background(), evID, "late")
	if err != nil {
		t.Fatal(err)
	}
	return n + late
}

func TestAttendanceHappyPresentAndUsedSession(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	session, csrf := publicFlow(t, s, nil)
	rec := postForm(s, "/attendance", validGabriel(csrf.Value), session, csrf)
	if rec.Code != 200 {
		t.Fatalf("POST = %d %.300q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"Attendance recorded", "Gabriel M Wong", "Section 1-1", "PRESENT"} {
		if !strings.Contains(body, want) {
			t.Errorf("result missing %q:\n%.300q", want, body)
		}
	}
	ctx := context.Background()
	att, err := store.GetAttendance(ctx, ev.ID, students["Gabriel"])
	if err != nil {
		t.Fatal(err)
	}
	if att.Status != "present" || att.Method != "automatic" || att.SessionID == nil || !att.TimeIn.Equal(authTestNow) {
		t.Fatalf("attendance row = %+v", att)
	}
	sess, err := store.GetSessionByID(ctx, *att.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if !sess.Used || sess.OverrideAllowed || sess.StudentID == nil || *sess.StudentID != students["Gabriel"] ||
		sess.SubmittedAt == nil || !sess.SubmittedAt.Equal(authTestNow) {
		t.Fatalf("session after submit = %+v", sess)
	}
	rows := auditRows(t, store, "attendance_submitted")
	if len(rows) != 1 || rows[0].Result != "success" || rows[0].MetadataJSON != `{"status":"present"}` ||
		rows[0].StudentID == nil || *rows[0].StudentID != students["Gabriel"] ||
		rows[0].EventID == nil || *rows[0].EventID != ev.ID || rows[0].SessionID == nil || *rows[0].SessionID != sess.ID {
		t.Fatalf("success audit = %+v", rows)
	}
	if strings.Contains(rows[0].MetadataJSON, testGabrielPIN) || strings.Contains(rows[0].MetadataJSON, testEventCode) {
		t.Fatal("audit metadata must never contain PIN/event code")
	}
	// Revisit: used session shows the prior result (Python GET state).
	rec = getPublic(s, "/", session, csrf)
	if !strings.Contains(rec.Body.String(), "Attendance recorded") || !strings.Contains(rec.Body.String(), "Gabriel M Wong") {
		t.Fatalf("revisit = %.300q, want prior result", rec.Body.String())
	}
}

func TestAttendanceHappyLate(t *testing.T) {
	s, store := newAuthServer(t)
	// late_after = open+40m = now-80m < now, so the status is late.
	ev, students := seedPublicFixture(t, store, -2*time.Hour, time.Hour)
	session, csrf := publicFlow(t, s, nil)
	rec := postForm(s, "/attendance", validGabriel(csrf.Value), session, csrf)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "LATE") {
		t.Fatalf("late POST = %d %.300q", rec.Code, rec.Body.String())
	}
	att, err := store.GetAttendance(context.Background(), ev.ID, students["Gabriel"])
	if err != nil || att.Status != "late" {
		t.Fatalf("attendance = %+v, %v, want late", att, err)
	}
	if rows := auditRows(t, store, "attendance_submitted"); len(rows) != 1 || rows[0].MetadataJSON != `{"status":"late"}` {
		t.Fatalf("late audit = %+v", rows)
	}
}

func TestAttendanceBadCSRFAndNoEvent(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	session, csrf := publicFlow(t, s, nil)
	values := validGabriel("bogus-token")
	rec := postForm(s, "/attendance", values, session, csrf)
	body := rec.Body.String()
	if rec.Code != 400 || !strings.Contains(body, msgFormExpired) {
		t.Fatalf("bad CSRF = %d %.300q", rec.Code, body)
	}
	// Non-secret input preserved; secrets never echoed.
	for _, want := range []string{`value="Gabriel"`, `value="Wong"`, `value="1-1" selected`} {
		if !strings.Contains(body, want) {
			t.Errorf("bad-CSRF re-render missing preserved %q", want)
		}
	}
	if strings.Contains(body, testGabrielPIN) || strings.Contains(body, testEventCode) {
		t.Fatal("PIN/event code must never be echoed back")
	}
	if countAttendance(t, store, ev.ID) != 0 {
		t.Fatal("bad CSRF must not record attendance")
	}
	if rows := auditRows(t, store, "attendance_invalid_attempt"); len(rows) != 0 {
		t.Fatalf("bad CSRF records no failure audit (Python), got %+v", rows)
	}

	// No event today: 409, no cookies (Python app/main.py:128-129).
	s, _ = newAuthServer(t)
	rec = postForm(s, "/attendance", validGabriel("anything"))
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), msgNoEventToday) {
		t.Fatalf("no-event POST = %d %.200q, want 409", rec.Code, rec.Body.String())
	}
	if vals := rec.Header().Values("Set-Cookie"); len(vals) != 0 {
		t.Fatalf("no-event POST must set no cookies, got %v", vals)
	}
}

func TestAttendanceWindowRejections(t *testing.T) {
	// Not open yet (upcoming default event).
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, 30*time.Minute, 3*time.Hour)
	session, csrf := publicFlow(t, s, nil)
	rec := postForm(s, "/attendance", validGabriel(csrf.Value), session, csrf)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgNotOpen) {
		t.Fatalf("not-open POST = %d %.300q", rec.Code, rec.Body.String())
	}
	if countAttendance(t, store, ev.ID) != 0 {
		t.Fatal("not-open POST must not record attendance")
	}

	// Closed via pin: pinned past event stays pinned and locked on POST.
	s, store = newAuthServer(t)
	past := seedNamedEvent(t, store, "Past Event", -3*time.Hour, -time.Hour)
	seedPublicFixtureStudentsOnly(t, store)
	session, csrf = publicFlow(t, s, &past)
	rec = postForm(s, fmt.Sprintf("/attendance?e=%d", past.ID), validGabriel(csrf.Value), session, csrf)
	body := rec.Body.String()
	if rec.Code != 400 || !strings.Contains(body, msgClosed) || strings.Contains(body, "<form") {
		t.Fatalf("closed POST = %d %.300q, want 400 locked closed", rec.Code, body)
	}
}

func TestAttendanceIdentityPaths(t *testing.T) {
	ctx := context.Background()

	// Not found: Python wording + failure recorded (failed_attempts+audit).
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	session, csrf := publicFlow(t, s, nil)
	values := validGabriel(csrf.Value)
	values.Set("first_name", "Nobody")
	values.Set("last_name", "Here")
	rec := postForm(s, "/attendance", values, session, csrf)
	body := rec.Body.String()
	if rec.Code != 400 || !strings.Contains(body, "find a matching student") {
		t.Fatalf("not-found = %d %.300q", rec.Code, body)
	}
	n, err := store.CountFailedAttempts(ctx, ev.ID, identityKey("Nobody", "Here", "1-1"), "", "no-such-ip", authTestNow.Add(-time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("failed attempts = %d, %v, want 1", n, err)
	}
	rows := auditRows(t, store, "attendance_invalid_attempt")
	if len(rows) != 1 || rows[0].Result != "rejected" || !strings.Contains(rows[0].MetadataJSON, `"reason":"student_not_found"`) {
		t.Fatalf("not-found audit = %+v", rows)
	}

	// Ambiguous: two active Sam Lee 1-3 students.
	s, store = newAuthServer(t)
	ev, _ = seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	for _, num := range []string{"2026000010", "2026000011"} {
		hash, err := auth.HashPassword("111111")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateStudent(ctx, repo.Student{
			StudentNumber: num, FirstName: "Sam", LastName: "Lee", Program: "BSIT",
			YearLevel: "1", Section: "1-3", AttendancePINHash: hash,
			CreatedAt: authTestNow, UpdatedAt: authTestNow,
		}); err != nil {
			t.Fatal(err)
		}
	}
	session, csrf = publicFlow(t, s, nil)
	values = validGabriel(csrf.Value)
	values.Set("first_name", "Sam")
	values.Set("last_name", "Lee")
	values.Set("section", "1-3")
	values.Set("attendance_pin", "111111")
	rec = postForm(s, "/attendance", values, session, csrf)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgAmbiguous) && !strings.Contains(rec.Body.String(), "More than one student") {
		t.Fatalf("ambiguous = %d %.300q", rec.Code, rec.Body.String())
	}
	if rows := auditRows(t, store, "attendance_invalid_attempt"); len(rows) != 1 || !strings.Contains(rows[0].MetadataJSON, `"reason":"ambiguous_student"`) {
		t.Fatalf("ambiguous audit = %+v", rows)
	}

	// Trim + case-insensitive identity succeeds.
	s, store = newAuthServer(t)
	ev, _ = seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	session, csrf = publicFlow(t, s, nil)
	values = validGabriel(csrf.Value)
	values.Set("first_name", "  gabriel ")
	values.Set("last_name", "WONG")
	values.Set("section", " 1-1 ")
	rec = postForm(s, "/attendance", values, session, csrf)
	if rec.Code != 200 {
		t.Fatalf("trim/case identity = %d %.300q, want success", rec.Code, rec.Body.String())
	}
}

// TestAttendanceUnicodeIdentity proves the real behaviour of Go's EqualFold
// matching against non-ASCII names (§4-42 asks for an honest Unicode test).
// Python matched with SQLite's LIKE-based ILIKE, whose case folding is ASCII
// only, so "JOSÉ" never matched "josé" there; Go's EqualFold does fold é/É.
// The stored bytes are identical in both (Python stored them, Go never
// rewrites them); only the comparison is wider. Divergence D20.
func TestAttendanceUnicodeIdentity(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	ctx := context.Background()
	stored, err := store.CreateStudent(ctx, repo.Student{
		StudentNumber: "2026000077", FirstName: "JOSÉ", LastName: "Ñuble",
		Program: "BSIT", YearLevel: "1", Section: "1-4",
		AttendancePINHash: auth.Digest("unused"), Status: "active",
		CreatedAt: authTestNow, UpdatedAt: authTestNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddParticipant(ctx, ev.ID, stored); err != nil {
		t.Fatal(err)
	}
	hash, err := auth.HashPassword("246810")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetStudentPINHash(ctx, stored, hash); err != nil {
		t.Fatal(err)
	}
	session, csrf := publicFlow(t, s, nil)
	values := url.Values{
		"first_name": {"josé"}, "last_name": {"ñuble"}, "section": {"1-4"},
		"csrf": {csrf.Value}, "attendance_pin": {"246810"}, "event_code": {testEventCode},
	}
	rec := postForm(s, "/attendance", values, session, csrf)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Attendance recorded") {
		t.Fatalf("unicode identity = %d %.300q, want success (EqualFold folds é/É and ñ/Ñ)", rec.Code, rec.Body.String())
	}
	// A different letter is still a different student: no over-folding.
	session2, csrf2 := publicFlow(t, s, nil)
	values.Set("csrf", csrf2.Value)
	values.Set("first_name", "jose") // plain e, not é
	rec = postForm(s, "/attendance", values, session2, csrf2)
	if rec.Code != 400 || !strings.Contains(strings.ReplaceAll(rec.Body.String(), "&#39;", "'"), msgStudentNotFound) {
		t.Fatalf("ascii lookalike = %d %.300q, want student-not-found", rec.Code, rec.Body.String())
	}
}

func TestAttendanceNotEligibleDuplicateDeviceUsed(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	session, csrf := publicFlow(t, s, nil)

	// Ben is active but not a participant.
	values := url.Values{
		"first_name": {"Ben"}, "last_name": {"Torres"}, "section": {"1-2"},
		"csrf": {csrf.Value}, "attendance_pin": {testBenPIN}, "event_code": {testEventCode},
	}
	rec := postForm(s, "/attendance", values, session, csrf)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgNotEligible) {
		t.Fatalf("not-eligible = %d %.300q", rec.Code, rec.Body.String())
	}
	if rows := auditRows(t, store, "attendance_submission"); len(rows) != 1 || rows[0].Result != "not_eligible" {
		t.Fatalf("not-eligible audit = %+v", rows)
	}

	// Gabriel succeeds, then the used session is device-locked for Ana.
	if rec := postForm(s, "/attendance", validGabriel(csrf.Value), session, csrf); rec.Code != 200 {
		t.Fatalf("gabriel = %d", rec.Code)
	}
	values = url.Values{
		"first_name": {"Ana"}, "last_name": {"Cruz"}, "section": {"1-1"},
		"csrf": {csrf.Value}, "attendance_pin": {testAnaPIN}, "event_code": {testEventCode},
	}
	rec = postForm(s, "/attendance", values, session, csrf)
	body := rec.Body.String()
	if rec.Code != 400 || !strings.Contains(body, msgDeviceSubmitted) || strings.Contains(body, "<form") {
		t.Fatalf("device-used = %d %.300q, want 400 locked", rec.Code, body)
	}
	if rows := auditRows(t, store, "device_reuse_attempt"); len(rows) != 1 || rows[0].Result != "rejected" {
		t.Fatalf("device audit = %+v", rows)
	}
	if countAttendance(t, store, ev.ID) != 1 {
		t.Fatal("device-used must not add a second row")
	}

	// Fresh session, same student: sequential duplicate path.
	session2, csrf2 := publicFlow(t, s, nil)
	rec = postForm(s, "/attendance", validGabriel(csrf2.Value), session2, csrf2)
	body = rec.Body.String()
	if rec.Code != 400 || !strings.Contains(body, msgDuplicate) || strings.Contains(body, "<form") {
		t.Fatalf("duplicate = %d %.300q, want 400 locked duplicate", rec.Code, body)
	}
	if rows := auditRows(t, store, "duplicate_attendance_attempt"); len(rows) != 1 || rows[0].Result != "rejected" {
		t.Fatalf("duplicate audit = %+v", rows)
	}
	if countAttendance(t, store, ev.ID) != 1 {
		t.Fatal("duplicate must not add a second row")
	}
}

func TestAttendanceRateLimitedAfterFiveFailures(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	session, csrf := publicFlow(t, s, nil)
	values := validGabriel(csrf.Value)
	values.Set("first_name", "Nobody")
	values.Set("last_name", "Here")
	for i := 1; i <= 5; i++ {
		if rec := postForm(s, "/attendance", values, session, csrf); rec.Code != 400 {
			t.Fatalf("failure %d = %d, want 400", i, rec.Code)
		}
	}
	rec := postForm(s, "/attendance", values, session, csrf)
	if rec.Code != 429 || rec.Header().Get("Retry-After") != "600" || !strings.Contains(rec.Body.String(), msgRateLimited) {
		t.Fatalf("6th = %d Retry-After %q %.200q, want 429+600", rec.Code, rec.Header().Get("Retry-After"), rec.Body.String())
	}
	rows := auditRows(t, store, "rate_limit_triggered")
	if len(rows) != 1 || rows[0].Result != "rejected" || !strings.Contains(rows[0].MetadataJSON, `"scope":"attendance"`) {
		t.Fatalf("rate-limit audit = %+v", rows)
	}
	// The limited attempt records no new failure (Python parity: no window
	// extension) — still exactly 5 failed_attempts rows.
	n, err := store.CountFailedAttempts(context.Background(), ev.ID, identityKey("Nobody", "Here", "1-1"), "", "no-ip", authTestNow.Add(-time.Minute))
	if err != nil || n != 5 {
		t.Fatalf("failed attempts = %d, %v, want 5", n, err)
	}
}
