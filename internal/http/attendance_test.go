package http

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	stdhttp "net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/config"
	"attendancething/internal/db"
	"attendancething/internal/migrate"
	"attendancething/internal/repo"
	"attendancething/web"
)

const (
	testGabrielPIN = "582193" // seed_copy Gabriel PIN (synthetic fixture)
	testAnaPIN     = "129384"
	testBenPIN     = "394857"
	testEventCode  = "741926" // seed_copy event code (synthetic fixture)
)

// seedPublicFixture creates students (Gabriel eligible, Ana eligible, Ben
// not eligible), an event with the given window offsets from authTestNow,
// and its event code the way Python stores it: code_hash = SHA-256 hex of
// the trimmed code (app/main.py:255, app/security.py:30-31).
func seedPublicFixture(t *testing.T, store *repo.Store, openOff, closeOff time.Duration) (repo.Event, map[string]int64) {
	t.Helper()
	ctx := context.Background()
	day := time.Date(authTestNow.Year(), authTestNow.Month(), authTestNow.Day(), 0, 0, 0, 0, time.UTC)
	ev := repo.Event{
		Name: "Seed Event", Venue: "Gymnasium", EventDate: day,
		AttendanceOpen:  authTestNow.Add(openOff),
		EventStart:      authTestNow.Add(openOff + 20*time.Minute),
		LateAfter:       authTestNow.Add(openOff + 40*time.Minute),
		AttendanceClose: authTestNow.Add(closeOff),
		Status:          "active", CreatedAt: authTestNow, UpdatedAt: authTestNow,
	}
	evID, err := store.CreateEvent(ctx, ev)
	if err != nil {
		t.Fatal(err)
	}
	ev.ID = evID
	students := map[string]int64{}
	for _, st := range []struct{ num, first, middle, last, section, pin string }{
		{"2026000001", "Gabriel", "M", "Wong", "1-1", testGabrielPIN},
		{"2026000002", "Ana", "", "Cruz", "1-1", testAnaPIN},
		{"2026000003", "Ben", "", "Torres", "1-2", testBenPIN},
	} {
		hash, err := auth.HashPassword(st.pin)
		if err != nil {
			t.Fatal(err)
		}
		id, err := store.CreateStudent(ctx, repo.Student{
			StudentNumber: st.num, FirstName: st.first, MiddleName: st.middle,
			LastName: st.last, Program: "BSIT", YearLevel: "1", Section: st.section,
			AttendancePINHash: hash, CreatedAt: authTestNow, UpdatedAt: authTestNow,
		})
		if err != nil {
			t.Fatal(err)
		}
		students[st.first] = id
	}
	for _, first := range []string{"Gabriel", "Ana"} {
		if err := store.AddParticipant(ctx, evID, students[first]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.CreateEventCode(ctx, repo.EventCode{
		EventID: evID, CodeHash: auth.Digest(testEventCode),
		ValidFrom: ev.AttendanceOpen, ValidUntil: ev.AttendanceClose,
	}); err != nil {
		t.Fatal(err)
	}
	return ev, students
}

// newPublicServerDB is newAuthServer plus the raw handle, for tests that
// need DDL (e.g. a trigger forcing a constraint failure).
func newPublicServerDB(t *testing.T) (*Server, *repo.Store, *sql.DB) {
	t.Helper()
	sqldb, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqldb.Close() })
	if err := migrate.Apply(context.Background(), sqldb); err != nil {
		t.Fatal(err)
	}
	store := repo.New(sqldb)
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	loginTmpl, err := web.LoginTemplates()
	if err != nil {
		t.Fatal(err)
	}
	attTmpl, err := web.AttendanceTemplates()
	if err != nil {
		t.Fatal(err)
	}
	resultTmpl, err := web.ResultTemplates()
	if err != nil {
		t.Fatal(err)
	}
	s := New(config.Config{Location: time.UTC}, web.StaticFS(), tmpl, loginTmpl, attTmpl, resultTmpl,
		testAdminTemplates(t), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), store)
	s.now = func() time.Time { return authTestNow }
	return s, store, sqldb
}

func seedNamedEvent(t *testing.T, store *repo.Store, name string, openOff, closeOff time.Duration) repo.Event {
	t.Helper()
	ctx := context.Background()
	day := time.Date(authTestNow.Year(), authTestNow.Month(), authTestNow.Day(), 0, 0, 0, 0, time.UTC)
	ev := repo.Event{
		Name: name, Venue: "Gymnasium", EventDate: day,
		AttendanceOpen:  authTestNow.Add(openOff),
		EventStart:      authTestNow.Add(openOff + 20*time.Minute),
		LateAfter:       authTestNow.Add(openOff + 40*time.Minute),
		AttendanceClose: authTestNow.Add(closeOff),
		Status:          "active", CreatedAt: authTestNow, UpdatedAt: authTestNow,
	}
	id, err := store.CreateEvent(ctx, ev)
	if err != nil {
		t.Fatal(err)
	}
	ev.ID = id
	return ev
}

func getPublic(s *Server, path string, cookies ...*stdhttp.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(stdhttp.MethodGet, path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func publicCookies(t *testing.T, rec *httptest.ResponseRecorder) (session, csrf *stdhttp.Cookie) {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		switch c.Name {
		case publicSessionCookieName:
			session = c
		case publicCSRFCookieName:
			csrf = c
		}
	}
	if session == nil || csrf == nil {
		t.Fatalf("missing public cookies in %v (status %d)", rec.Header().Values("Set-Cookie"), rec.Code)
	}
	return session, csrf
}

func TestPublicFormOpenStateAndSession(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	rec := getPublic(s, "/")
	if rec.Code != 200 {
		t.Fatalf("GET / = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Seed Event", "Gymnasium", `action="/attendance"`, `name="first_name"`, `name="last_name"`,
		`name="section"`, `value="1-1"`, `value="1-2"`, `name="attendance_pin"`, `name="event_code"`,
		`name="csrf"`, "Submit attendance", "/static/js/form.js",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("open form missing %q:\n%.400q", want, body)
		}
	}
	if strings.Contains(body, `value="1-15"`) {
		t.Error("sections must come from the roster, not Python's hardcoded 1-1..1-15")
	}
	session, csrf := publicCookies(t, rec)
	for _, c := range []*stdhttp.Cookie{session, csrf} {
		if !c.HttpOnly || c.SameSite != stdhttp.SameSiteStrictMode || c.Path != "/" || c.MaxAge != 86400 || c.Secure {
			t.Errorf("public cookie %+v attrs wrong (want HttpOnly/Strict/Path=/ MaxAge=86400, Secure off)", c)
		}
	}
	if !strings.Contains(body, `value="`+csrf.Value+`"`) {
		t.Error("form CSRF hidden field must carry the csrf cookie value")
	}
	// Hashed at rest, never raw (app/attendance_service.py:59).
	row, err := store.GetSessionByTokenHash(context.Background(), ev.ID, auth.Digest(session.Value))
	if err != nil {
		t.Fatal(err)
	}
	if row.SessionTokenHash == session.Value || row.CSRFTokenHash != auth.Digest(csrf.Value) {
		t.Fatalf("session row not hashed at rest: %+v", row)
	}
	if !row.FirstSeen.Equal(authTestNow) {
		t.Fatalf("first_seen = %v, want injected now %v", row.FirstSeen, authTestNow)
	}
	// Reuse: same cookies back, same session row.
	rec2 := getPublic(s, "/", session, csrf)
	s2, c2 := publicCookies(t, rec2)
	if s2.Value != session.Value || c2.Value != csrf.Value {
		t.Fatal("valid session must be reused (same token pair returned)")
	}
}

func TestPublicFormNoneUpcomingClosedStates(t *testing.T) {
	// None: no events at all -> unavailable page, no form, NO cookies
	// (Python returns before setting cookies, app/main.py:98-99).
	s, _ := newAuthServer(t)
	rec := getPublic(s, "/")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), msgNoEventToday) || strings.Contains(rec.Body.String(), "<form") {
		t.Fatalf("none state = %d %.200q", rec.Code, rec.Body.String())
	}
	if vals := rec.Header().Values("Set-Cookie"); len(vals) != 0 {
		t.Fatalf("none state must set no cookies, got %v", vals)
	}

	// Upcoming: locked with Python wording, cookies still issued.
	s, store := newAuthServer(t)
	seedPublicFixture(t, store, 30*time.Minute, 3*time.Hour)
	rec = getPublic(s, "/")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), msgNotOpen) || strings.Contains(rec.Body.String(), "<form") {
		t.Fatalf("upcoming state = %d %.200q", rec.Code, rec.Body.String())
	}
	publicCookies(t, rec)

	// Only a past event today: §4 item 38 resolves none (Python would show
	// the closed-locked page; divergence logged in the ledger).
	s, store = newAuthServer(t)
	seedPublicFixture(t, store, -3*time.Hour, -time.Hour)
	rec = getPublic(s, "/")
	if !strings.Contains(rec.Body.String(), msgNoEventToday) {
		t.Fatalf("past-only state = %.200q, want no-event message", rec.Body.String())
	}
}

func TestPublicFormPinSelection(t *testing.T) {
	s, store := newAuthServer(t)
	// Open event (default) plus a later upcoming event and a past event.
	open := seedNamedEvent(t, store, "Open Event", -30*time.Minute, time.Hour)
	upcoming := seedNamedEvent(t, store, "Future Event", 2*time.Hour, 3*time.Hour)
	past := seedNamedEvent(t, store, "Past Event", -3*time.Hour, -time.Hour)
	seedPublicFixtureStudentsOnly(t, store)

	// No pin: the open event wins.
	rec := getPublic(s, "/")
	if !strings.Contains(rec.Body.String(), "Open Event") || !strings.Contains(rec.Body.String(), "<form") {
		t.Fatalf("default = %.200q, want open form", rec.Body.String())
	}
	// Pinned upcoming: shows that event locked, never switches to open.
	rec = getPublic(s, fmt.Sprintf("/?e=%d", upcoming.ID))
	body := rec.Body.String()
	if !strings.Contains(body, "Future Event") || !strings.Contains(body, msgNotOpen) || strings.Contains(body, "<form") {
		t.Fatalf("pinned upcoming = %.300q, want locked Future Event", body)
	}
	if !strings.Contains(body, fmt.Sprintf(`action="/attendance?e=%d"`, upcoming.ID)) && strings.Contains(body, "<form") {
		t.Fatal("pinned form action must carry ?e")
	}
	// Pinned past/closed: locked closed page for that event.
	rec = getPublic(s, fmt.Sprintf("/?e=%d", past.ID))
	body = rec.Body.String()
	if !strings.Contains(body, "Past Event") || !strings.Contains(body, msgClosed) || strings.Contains(body, "<form") {
		t.Fatalf("pinned past = %.300q, want locked Past Event", body)
	}
	// Pinned open event: form posts back with the same pin.
	rec = getPublic(s, fmt.Sprintf("/?e=%d", open.ID))
	if !strings.Contains(rec.Body.String(), fmt.Sprintf(`action="/attendance?e=%d"`, open.ID)) {
		t.Fatalf("pinned open form action missing pin: %.300q", rec.Body.String())
	}
	// Unknown pin and other-day pin: none state, never silently switches.
	otherDay := seedNamedEvent(t, store, "Tomorrow Event", -30*time.Minute, time.Hour)
	otherDay.EventDate = otherDay.EventDate.AddDate(0, 0, 1)
	if err := store.UpdateEvent(context.Background(), otherDay); err != nil {
		t.Fatal(err)
	}
	for _, pin := range []string{"99999", "abc", fmt.Sprint(otherDay.ID)} {
		rec = getPublic(s, "/?e="+pin)
		if !strings.Contains(rec.Body.String(), msgNoEventToday) {
			t.Fatalf("pin %s = %.200q, want no-event state", pin, rec.Body.String())
		}
	}
}

// seedPublicFixtureStudentsOnly adds one active student so section lists
// are non-empty in pin tests (sections are not under test there).
func seedPublicFixtureStudentsOnly(t *testing.T, store *repo.Store) {
	t.Helper()
	if _, err := store.CreateStudent(context.Background(), repo.Student{
		StudentNumber: "2026000001", FirstName: "Gabriel", LastName: "Wong",
		Section: "1-1", AttendancePINHash: "unused", CreatedAt: authTestNow, UpdatedAt: authTestNow,
	}); err != nil {
		t.Fatal(err)
	}
}

// TestPublicFormDateOnlyRendersInAnyZone pins sol-loop R1 S2: event_date is
// a date, stored as midnight UTC; rendering it must not convert into the
// display zone (west of UTC that showed the previous day).
func TestPublicFormDateOnlyRendersInAnyZone(t *testing.T) {
	s, store := newAuthServer(t)
	la, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	s.cfg.Location = la
	// 02:00 UTC is still the previous day in Los Angeles: the resolved
	// "today" is 2026-12-12 there.
	clock := time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return clock }
	day := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	if _, err := store.CreateEvent(context.Background(), repo.Event{
		Name: "West Zone Event", Venue: "Gym", EventDate: day,
		AttendanceOpen: clock.Add(-30 * time.Minute), EventStart: clock,
		LateAfter: clock.Add(10 * time.Minute), AttendanceClose: clock.Add(time.Hour),
		Status: "active", CreatedAt: clock, UpdatedAt: clock,
	}); err != nil {
		t.Fatal(err)
	}
	rec := getPublic(s, "/")
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "West Zone Event") {
		t.Fatalf("west-zone GET = %d %.300q", rec.Code, body)
	}
	if !strings.Contains(body, "December 12, 2026") {
		t.Fatalf("date renders wrong in a west-of-UTC zone (want December 12, 2026):\n%.400q", body)
	}
	if strings.Contains(body, "December 11, 2026") {
		t.Fatal("event_date was timezone-converted (previous day shown)")
	}
}

func TestPublicFormFreeTextSectionFallback(t *testing.T) {
	s, store := newAuthServer(t)
	seedNamedEvent(t, store, "No Roster Event", -30*time.Minute, time.Hour)
	rec := getPublic(s, "/")
	body := rec.Body.String()
	if !strings.Contains(body, `<input id="section" name="section"`) || strings.Contains(body, "<select") {
		t.Fatalf("empty roster must fall back to a free-text section input:\n%.400q", body)
	}
}

func seedUsedSession(t *testing.T, store *repo.Store, evID, studentID int64, firstSeen time.Time, withAttendance bool) *stdhttp.Cookie {
	t.Helper()
	ctx := context.Background()
	sessID, err := store.CreateSession(ctx, repo.AttendanceSession{
		EventID: evID, SessionTokenHash: auth.Digest("seed-session-token"),
		CSRFTokenHash: auth.Digest("seed-csrf-token"), StudentID: &studentID,
		IPAddress: "127.0.0.1", UserAgentHash: auth.Digest("SeedAgent"),
		FirstSeen: firstSeen, SubmittedAt: &firstSeen, Used: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if withAttendance {
		if _, err := store.CreateAttendance(ctx, repo.Attendance{
			EventID: evID, StudentID: studentID, TimeIn: authTestNow,
			Status: "present", Method: "automatic", SessionID: &sessID,
			CreatedAt: authTestNow, UpdatedAt: authTestNow,
		}); err != nil {
			t.Fatal(err)
		}
	}
	return &stdhttp.Cookie{Name: publicSessionCookieName, Value: "seed-session-token"}
}

// TestPublicFormUsedSessionWithoutStudent covers the defensive branch for a
// used row whose student_id is nil (imported or hand-edited data: Go's own
// MarkSessionUsed always sets it): the page must fall back to the locked
// already-used state rather than 500 or render no result.
func TestPublicFormUsedSessionWithoutStudent(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	now := authTestNow
	if _, err := store.CreateSession(context.Background(), repo.AttendanceSession{
		EventID: ev.ID, SessionTokenHash: auth.Digest("nil-student-token"),
		CSRFTokenHash: auth.Digest("nil-student-csrf"), IPAddress: "127.0.0.1",
		UserAgentHash: auth.Digest("SeedAgent"), FirstSeen: now, SubmittedAt: &now, Used: true,
	}); err != nil {
		t.Fatal(err)
	}
	rec := getPublic(s, "/",
		&stdhttp.Cookie{Name: publicSessionCookieName, Value: "nil-student-token"},
		&stdhttp.Cookie{Name: publicCSRFCookieName, Value: "nil-student-csrf"})
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, msgDeviceAlready) || strings.Contains(body, "<form") {
		t.Fatalf("used-without-student state = %d %.300q, want locked already-used", rec.Code, body)
	}
}

func TestPublicFormUsedOverrideAndLockedStates(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	ctx := context.Background()

	// Used + attendance: the prior result page (app/main.py:106-109). PR-09:
	// inside the fallback checkout window it offers Check out — the
	// checkout form, never the check-in form.
	cookie := seedUsedSession(t, store, ev.ID, students["Ana"], authTestNow, true)
	csrfCookie := &stdhttp.Cookie{Name: publicCSRFCookieName, Value: "seed-csrf-token"}
	rec := getPublic(s, "/", cookie, csrfCookie)
	body := rec.Body.String()
	for _, want := range []string{"Attendance recorded", "Ana Cruz", "Section 1-1", "PRESENT"} {
		if !strings.Contains(body, want) {
			t.Errorf("used-result state missing %q:\n%.300q", want, body)
		}
	}
	if strings.Contains(body, `action="/attendance"`) {
		t.Fatal("used-result state must not show the check-in form")
	}
	if !strings.Contains(body, `action="/attendance/checkout?e=`+itoa(ev.ID)+`"`) {
		t.Fatal("used-result state inside the checkout window must offer Check out (pinned to the event)")
	}

	// Used without attendance: device-locked page (app/main.py:111).
	s, store = newAuthServer(t)
	ev, students = seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	cookie = seedUsedSession(t, store, ev.ID, students["Ana"], authTestNow, false)
	rec = getPublic(s, "/", cookie, csrfCookie)
	body = rec.Body.String()
	if !strings.Contains(body, msgDeviceAlready) || strings.Contains(body, "<form") {
		t.Fatalf("device-locked state = %.300q", body)
	}

	// Override: unlocked form with the staff-approved message.
	sess, err := store.GetSessionByTokenHash(ctx, ev.ID, auth.Digest("seed-session-token"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetSessionOverride(ctx, sess.ID, true); err != nil {
		t.Fatal(err)
	}
	rec = getPublic(s, "/", cookie, csrfCookie)
	body = rec.Body.String()
	if !strings.Contains(body, msgOverrideApproved) || !strings.Contains(body, "<form") {
		t.Fatalf("override state = %.300q, want staff message + form", body)
	}
}

func TestPublicSessionExpiryBoundary(t *testing.T) {
	csrfCookie := &stdhttp.Cookie{Name: publicCSRFCookieName, Value: "seed-csrf-token"}
	for _, c := range []struct {
		name      string
		firstSeen time.Time
		wantReuse bool
	}{
		{"fresh", authTestNow.Add(-time.Hour), true},
		{"one second inside", authTestNow.Add(-auth.PublicSessionLifetime + time.Second), true},
		{"exactly at lifetime", authTestNow.Add(-auth.PublicSessionLifetime), false},
		{"stale", authTestNow.Add(-25 * time.Hour), false},
	} {
		s, store := newAuthServer(t)
		ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
		cookie := seedUsedSession(t, store, ev.ID, students["Ana"], c.firstSeen, false)
		rec := getPublic(s, "/", cookie, csrfCookie)
		session, _ := publicCookies(t, rec)
		if c.wantReuse && session.Value != "seed-session-token" {
			t.Errorf("%s: session must be reused, got a fresh token", c.name)
		}
		if !c.wantReuse {
			if session.Value == "seed-session-token" {
				t.Errorf("%s: expired session must mint a fresh token", c.name)
			}
			if _, err := store.GetSessionByTokenHash(context.Background(), ev.ID, auth.Digest(session.Value)); err != nil {
				t.Errorf("%s: fresh session row missing: %v", c.name, err)
			}
		}
	}
}

func TestPublicFormNilStoreAndNilTemplate500(t *testing.T) {
	noStore, _ := testServer(t)
	if rec := getPublic(noStore, "/"); rec.Code != 500 {
		t.Fatalf("nil-store GET / = %d, want 500", rec.Code)
	}
	s, store := newAuthServer(t)
	seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	s.attTmpl = nil
	if rec := getPublic(s, "/"); rec.Code != 500 {
		t.Fatalf("nil attendance template GET / = %d, want 500", rec.Code)
	}
}
