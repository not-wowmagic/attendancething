package http

import (
	"context"
	"html"
	stdhttp "net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

const eventAdminToken = "token-event-admin"

// seedAdminToken seeds a user+login session and returns its session cookie.
// The form CSRF value for that session is "csrf-for-"+token (seedSessionUser).
func seedAdminToken(t *testing.T, store *repo.Store, username, role, token string) *stdhttp.Cookie {
	t.Helper()
	seedSessionUser(t, store, username, role, true, token, authTestNow.Add(auth.SessionLifetime))
	return &stdhttp.Cookie{Name: sessionCookieName, Value: token}
}

func adminGet(s *Server, path string, cookie *stdhttp.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(stdhttp.MethodGet, path, nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func adminPost(s *Server, path string, cookie *stdhttp.Cookie, values url.Values) *httptest.ResponseRecorder {
	if cookie != nil && values.Get("csrf") == "" {
		values.Set("csrf", "csrf-for-"+cookie.Value)
	}
	req := httptest.NewRequest(stdhttp.MethodPost, path, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

// baseEventForm mirrors tests/test_characterization_events.py BASE with a
// synthetic (non-seed) six-digit code.
func baseEventForm() url.Values {
	return url.Values{
		"name": {"Characterization Event"}, "venue": {"Hall"},
		"description":     {"Doors at seven."},
		"event_date":      {"2027-01-10"},
		"attendance_open": {"2027-01-10T08:00"}, "event_start": {"2027-01-10T09:00"},
		"late_after": {"2027-01-10T09:15"}, "attendance_close": {"2027-01-10T12:00"},
		"checkout_open": {"2027-01-10T12:00"}, "checkout_close": {"2027-01-10T13:00"},
		"event_code": {"135790"},
	}
}

func eventByName(t *testing.T, store *repo.Store, name string) (repo.Event, bool) {
	t.Helper()
	events, err := store.ListEvents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		if ev.Name == name {
			return ev, true
		}
	}
	return repo.Event{}, false
}

func TestEventsPageListsEventsAndCreateForm(t *testing.T) {
	s, store := newAuthServer(t)
	seedNamedEvent(t, store, "Seed Event", -30*time.Minute, time.Hour)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	rec := adminGet(s, "/admin/events", cookie)
	if rec.Code != 200 {
		t.Fatalf("GET /admin/events = %d, body %.300q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Create event", "All events", "Seed Event",
		`action="/admin/events"`, `name="event_date"`, `name="attendance_open"`,
		`name="event_start"`, `name="late_after"`, `name="attendance_close"`,
		`name="event_code"`, `name="assign_all"`,
		`href="/admin/events/1"`, "Active",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("events page missing %q", want)
		}
	}
	// Empty state.
	emptyServer, emptyStore := newAuthServer(t)
	emptyCookie := seedAdminToken(t, emptyStore, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	if rec := adminGet(emptyServer, "/admin/events", emptyCookie); !strings.Contains(rec.Body.String(), "No events created.") {
		t.Error("empty events page missing its empty state")
	}
}

func TestCreateEventStoresCodeAndAudit(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	rec := adminPost(s, "/admin/events", cookie, baseEventForm())
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/events" {
		t.Fatalf("create = %d Location %q, body %.300q", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	ev, ok := eventByName(t, store, "Characterization Event")
	if !ok {
		t.Fatal("event not stored")
	}
	if ev.Venue != "Hall" || ev.Status != "active" || ev.Description != "Doors at seven." {
		t.Fatalf("event = %+v", ev)
	}
	if ev.AttendanceOpen != time.Date(2027, 1, 10, 8, 0, 0, 0, time.UTC) ||
		ev.AttendanceClose != time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC) {
		t.Fatalf("windows = %v / %v", ev.AttendanceOpen, ev.AttendanceClose)
	}
	if ev.CheckoutOpen == nil || ev.CheckoutClose == nil ||
		!ev.CheckoutOpen.Equal(time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)) ||
		!ev.CheckoutClose.Equal(time.Date(2027, 1, 10, 13, 0, 0, 0, time.UTC)) {
		t.Fatalf("checkout round-trip = %v / %v", ev.CheckoutOpen, ev.CheckoutClose)
	}
	codes, err := store.ListEventCodes(context.Background(), ev.ID)
	if err != nil || len(codes) != 1 {
		t.Fatalf("codes = %v (err %v)", codes, err)
	}
	code := codes[0]
	if code.CodeHash != auth.Digest("135790") || code.CodeHash == "135790" {
		t.Fatalf("code_hash = %q, want SHA-256 hex of the trimmed code (Python storage format)", code.CodeHash)
	}
	if !code.Enabled || !code.ValidFrom.Equal(ev.AttendanceOpen) || !code.ValidUntil.Equal(ev.AttendanceClose) {
		t.Fatalf("code row = %+v", code)
	}
	if !auth.MatchesDigest(code.CodeHash, "135790") || auth.MatchesDigest(code.CodeHash, "999999") {
		t.Fatal("stored digest must verify the created code and reject another")
	}
	rows := auditRows(t, store, "event_created")
	if len(rows) != 1 || rows[0].Result != "success" || rows[0].MetadataJSON != `{"assigned_all":false}` {
		t.Fatalf("audit = %+v, want Python's {\"assigned_all\":false}", rows)
	}
}

func TestCreateEventAssignAllAssignsOnlyActiveStudents(t *testing.T) {
	s, store := newAuthServer(t)
	active := mustCreateStudent(t, store, "2026000001", "Ana", "", "Cruz", "BSIT", "1-1")
	inactive := mustCreateStudent(t, store, "2026000009", "Ina", "", "Ctive", "BSIT", "1-1")
	inactiveStudent, err := store.GetStudentByID(context.Background(), inactive)
	if err != nil {
		t.Fatal(err)
	}
	inactiveStudent.Status = "inactive"
	if err := store.UpdateStudent(context.Background(), inactiveStudent); err != nil {
		t.Fatal(err)
	}
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	form := baseEventForm()
	form.Set("assign_all", "true")
	if rec := adminPost(s, "/admin/events", cookie, form); rec.Code != 303 {
		t.Fatalf("create = %d", rec.Code)
	}
	ev, ok := eventByName(t, store, "Characterization Event")
	if !ok {
		t.Fatal("event not stored")
	}
	ids, err := store.ListParticipantIDs(context.Background(), ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != active {
		t.Fatalf("participants = %v, want only the active student %d", ids, active)
	}
	rows := auditRows(t, store, "event_created")
	if len(rows) != 1 || rows[0].MetadataJSON != `{"assigned_all":true}` {
		t.Fatalf("audit = %+v", rows)
	}
}

func TestCreateEventTimeOrderMatrix(t *testing.T) {
	cases := []struct{ name, field, value string }{
		{"start before open", "event_start", "2027-01-10T07:00"},
		{"late before start", "late_after", "2027-01-10T08:30"},
		{"close before late", "attendance_close", "2027-01-10T09:00"},
	}
	for _, c := range cases {
		s, store := newAuthServer(t)
		cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
		form := baseEventForm()
		form.Set(c.field, c.value)
		rec := adminPost(s, "/admin/events", cookie, form)
		if rec.Code != 400 {
			t.Errorf("%s: status %d, want 400", c.name, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), msgEventTimesOrder) {
			t.Errorf("%s: body missing Python's message; %.200q", c.name, rec.Body.String())
		}
		if _, ok := eventByName(t, store, "Characterization Event"); ok {
			t.Errorf("%s: invalid event must not be stored", c.name)
		}
	}
	// Equal boundaries pass (Python's <= chain).
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	form := baseEventForm()
	for _, f := range []string{"event_start", "late_after", "attendance_close"} {
		form.Set(f, "2027-01-10T08:00")
	}
	if rec := adminPost(s, "/admin/events", cookie, form); rec.Code != 303 {
		t.Fatalf("equal boundaries = %d, want 303", rec.Code)
	}
}

func TestCreateEventCodeValidation(t *testing.T) {
	for _, code := range []string{"12345", "12345a", "", "１２３４５６"} {
		s, store := newAuthServer(t)
		cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
		form := baseEventForm()
		form.Set("event_code", code)
		rec := adminPost(s, "/admin/events", cookie, form)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgEventCode) {
			t.Errorf("code %q: status %d body %.160q, want 400 + %q", code, rec.Code, rec.Body.String(), msgEventCode)
		}
		// Inline summary (PR-11 item 99): the create form re-renders at 400
		// with the error at the top and submitted values preserved; the
		// submitted code itself is never echoed back.
		body := rec.Body.String()
		if !strings.Contains(body, `role="alert"`) || !strings.Contains(body, `value="Characterization Event"`) {
			t.Errorf("code %q: inline summary/preserved value missing: %.300q", code, body)
		}
		if code != "" && strings.Contains(body, `value="`+code+`"`) {
			t.Errorf("code %q: submitted event code must not be echoed", code)
		}
		if _, ok := eventByName(t, store, "Characterization Event"); ok {
			t.Errorf("code %q: invalid event must not be stored", code)
		}
	}
}

func TestCreateEventCheckoutValidation(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	form := baseEventForm()
	form.Set("checkout_close", "")
	rec := adminPost(s, "/admin/events", cookie, form)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgCheckoutPair) {
		t.Fatalf("half checkout = %d %.160q", rec.Code, rec.Body.String())
	}
	form = baseEventForm()
	form.Set("checkout_open", "2027-01-10T13:30")
	rec = adminPost(s, "/admin/events", cookie, form)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgCheckoutOrder) {
		t.Fatalf("reversed checkout = %d %.160q", rec.Code, rec.Body.String())
	}
}

func TestCreateEventRejectsMissingFieldsAndBadDates(t *testing.T) {
	for _, tc := range []struct{ name, field, value, msg string }{
		{"missing name", "name", "  ", msgEventRequired},
		{"missing venue", "venue", "", msgEventRequired},
		{"bad date", "event_date", "not-a-date", msgEventInvalidTime},
		{"bad time", "attendance_open", "nope", msgEventInvalidTime},
	} {
		s, store := newAuthServer(t)
		cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
		form := baseEventForm()
		form.Set(tc.field, tc.value)
		rec := adminPost(s, "/admin/events", cookie, form)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), tc.msg) {
			t.Errorf("%s: %d %.160q", tc.name, rec.Code, rec.Body.String())
		}
	}
}

func TestEventRoutesDenyBelowEventAdminAndBadCSRF(t *testing.T) {
	s, store := newAuthServer(t)
	seedNamedEvent(t, store, "Seed Event", -30*time.Minute, time.Hour)
	viewer := seedAdminToken(t, store, "viewer", auth.RoleViewer, "token-viewer")
	staff := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-staff")
	super := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, "token-super")
	for _, cookie := range []*stdhttp.Cookie{viewer, staff} {
		rec := adminGet(s, "/admin/events", cookie)
		if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("GET /admin/events as %s = %d Location %q, want 303 login", cookie.Value, rec.Code, rec.Header().Get("Location"))
		}
		rec = adminPost(s, "/admin/events", cookie, baseEventForm())
		if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("POST /admin/events as %s = %d, want role denial", cookie.Value, rec.Code)
		}
	}
	if rec := adminGet(s, "/admin/events", nil); rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
		t.Errorf("anonymous GET /admin/events = %d, want 303 login", rec.Code)
	}
	if rec := adminGet(s, "/admin/events", super); rec.Code != 200 {
		t.Errorf("super_admin GET /admin/events = %d, want 200", rec.Code)
	}
	eventadmin := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	form := baseEventForm()
	form.Set("csrf", "bogus")
	rec := adminPost(s, "/admin/events", eventadmin, form)
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "Invalid CSRF token") {
		t.Fatalf("bad csrf = %d %.160q, want 403", rec.Code, rec.Body.String())
	}
	if _, ok := eventByName(t, store, "Characterization Event"); ok {
		t.Fatal("bad-csrf create must not store an event")
	}
}

func TestEventDetailShowsScheduleCountsAndActions(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedDashboardAttendance(t, store)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	rec := adminGet(s, "/admin/events/"+itoa(ev.ID), cookie)
	if rec.Code != 200 {
		t.Fatalf("GET detail = %d, body %.300q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Seed Event", "Schedule", "Attendance opens", "Dec 13, 2026 07:30:00 AM",
		"Attendance closes", "Dec 13, 2026 09:00:00 AM", "Expected</dt><dd>2",
		"Present</dt><dd>1", "Late</dt><dd>0", "Edit event",
		`action="/admin/events/1/assign-all"`, `action="/admin/events/1/rotate-code"`,
		`action="/admin/events/1/close"`, "Assign all active students", "Rotate code", "Close event",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("detail missing %q", want)
		}
	}
	// Missing/invalid events are templated 404s.
	for _, path := range []string{"/admin/events/9999", "/admin/events/abc"} {
		rec := adminGet(s, path, cookie)
		if rec.Code != 404 || !strings.Contains(rec.Body.String(), msgEventNotFound) ||
			!strings.Contains(rec.Body.String(), "<!doctype html>") {
			t.Errorf("%s = %d %.200q, want templated 404", path, rec.Code, rec.Body.String())
		}
	}
}

func TestCloseEventDisablesCodesAndIsRepeatable(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	codes, err := store.ListEventCodes(context.Background(), ev.ID)
	if err != nil || len(codes) != 1 {
		t.Fatalf("codes = %v (err %v)", codes, err)
	}
	oldUntil := codes[0].ValidUntil
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	for i := 0; i < 2; i++ {
		rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/close", cookie, url.Values{})
		if rec.Code != 303 || rec.Header().Get("Location") != "/admin/events" {
			t.Fatalf("close #%d = %d Location %q", i+1, rec.Code, rec.Header().Get("Location"))
		}
	}
	closed, err := store.GetEventByID(context.Background(), ev.ID)
	if err != nil || closed.Status != "closed" {
		t.Fatalf("event after close = %+v (err %v)", closed, err)
	}
	codes, err = store.ListEventCodes(context.Background(), ev.ID)
	if err != nil || len(codes) != 1 {
		t.Fatalf("codes after close = %v (err %v)", codes, err)
	}
	if codes[0].Enabled {
		t.Fatal("close must disable every enabled code")
	}
	if !codes[0].ValidUntil.Equal(oldUntil) {
		t.Fatal("close must not clamp valid_until (Python only flips enabled)")
	}
	if rows := auditRows(t, store, "event_closed"); len(rows) != 2 {
		t.Fatalf("close audits = %d, want 2 (Python audits every close)", len(rows))
	}
	if rec := adminPost(s, "/admin/events/9999/close", cookie, url.Values{}); rec.Code != 404 ||
		!strings.Contains(rec.Body.String(), msgEventNotFound) {
		t.Fatalf("close missing event = %d %.160q", rec.Code, rec.Body.String())
	}
}

func TestRotateCodeInvalidatesOldCodeEndToEnd(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	ctx := context.Background()
	// The old seed code works before rotation (Python-seeded storage).
	sess, csrf := publicFlow(t, s, &ev)
	if rec := postForm(s, "/attendance", validGabriel(csrf.Value), sess, csrf); rec.Code != 200 {
		t.Fatalf("pre-rotate submit = %d %.200q", rec.Code, rec.Body.String())
	}
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/rotate-code", cookie,
		url.Values{"event_code": {"654321"}})
	if rec.Code != 303 {
		t.Fatalf("rotate = %d %.200q", rec.Code, rec.Body.String())
	}
	codes, err := store.ListEventCodes(ctx, ev.ID)
	if err != nil || len(codes) != 2 {
		t.Fatalf("codes after rotate = %v (err %v)", codes, err)
	}
	if codes[0].Enabled || codes[0].CodeHash != auth.Digest(testEventCode) {
		t.Fatalf("old code row = %+v, want disabled with its original digest", codes[0])
	}
	if !codes[0].ValidUntil.Equal(authTestNow) {
		t.Fatalf("old valid_until = %v, want clamped to rotation time %v", codes[0].ValidUntil, authTestNow)
	}
	if !codes[1].Enabled || codes[1].CodeHash != auth.Digest("654321") ||
		!codes[1].ValidFrom.Equal(authTestNow) || !codes[1].ValidUntil.Equal(ev.AttendanceClose) {
		t.Fatalf("new code row = %+v", codes[1])
	}
	if rows := auditRows(t, store, "event_code_changed"); len(rows) != 1 || rows[0].Result != "success" {
		t.Fatalf("rotate audit = %+v", rows)
	}

	// Same event, different student: the old code now fails, the new works.
	anaOld := url.Values{
		"first_name": {"Ana"}, "last_name": {"Cruz"}, "section": {"1-1"},
		"attendance_pin": {testAnaPIN}, "event_code": {testEventCode},
	}
	sess, csrf = publicFlow(t, s, &ev)
	anaOld.Set("csrf", csrf.Value)
	rec = postForm(s, "/attendance", anaOld, sess, csrf)
	if rec.Code != 400 || !strings.Contains(html.UnescapeString(rec.Body.String()), msgPinCodeInvalid) {
		t.Fatalf("old code after rotate = %d %.200q, want generic 400", rec.Code, rec.Body.String())
	}
	if n := countAttendance(t, store, ev.ID); n != 1 {
		t.Fatalf("attendance after old-code rejection = %d, want 1", n)
	}
	anaNew := url.Values{
		"first_name": {"Ana"}, "last_name": {"Cruz"}, "section": {"1-1"},
		"attendance_pin": {testAnaPIN}, "event_code": {"654321"},
	}
	sess, csrf = publicFlow(t, s, &ev)
	anaNew.Set("csrf", csrf.Value)
	rec = postForm(s, "/attendance", anaNew, sess, csrf)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Ana Cruz") {
		t.Fatalf("new code after rotate = %d %.200q", rec.Code, rec.Body.String())
	}
	if n := countAttendance(t, store, ev.ID); n != 2 {
		t.Fatalf("attendance after new-code success = %d, want 2", n)
	}
}

func TestRotateCodeValidationAndClosedEvent(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/rotate-code", cookie,
		url.Values{"event_code": {"123"}})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgEventCode) {
		t.Fatalf("short code rotate = %d %.160q", rec.Code, rec.Body.String())
	}
	if rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/close", cookie, url.Values{}); rec.Code != 303 {
		t.Fatalf("close = %d", rec.Code)
	}
	rec = adminPost(s, "/admin/events/"+itoa(ev.ID)+"/rotate-code", cookie,
		url.Values{"event_code": {"654321"}})
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), msgActiveEventMissing) {
		t.Fatalf("rotate closed event = %d %.160q", rec.Code, rec.Body.String())
	}
	if rec := adminPost(s, "/admin/events/9999/rotate-code", cookie,
		url.Values{"event_code": {"654321"}}); rec.Code != 404 {
		t.Fatalf("rotate missing event = %d", rec.Code)
	}
}

func TestAssignAllExistingIsIdempotentAndAudited(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour) // Gabriel + Ana enrolled, Ben not
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	for i := 0; i < 2; i++ {
		rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/assign-all", cookie, url.Values{})
		if rec.Code != 303 {
			t.Fatalf("assign-all #%d = %d", i+1, rec.Code)
		}
	}
	ids, err := store.ListParticipantIDs(context.Background(), ev.ID)
	if err != nil || len(ids) != 3 {
		t.Fatalf("participants = %v (err %v), want 3", ids, err)
	}
	rows := auditRows(t, store, "event_participants_assigned")
	if len(rows) != 2 {
		t.Fatalf("assign audits = %d, want 2", len(rows))
	}
	// Newest first: second run added 0, first run added 1.
	if rows[0].MetadataJSON != `{"added":0,"mode":"all_active"}` ||
		rows[1].MetadataJSON != `{"added":1,"mode":"all_active"}` {
		t.Fatalf("assign audit metadata = %q / %q", rows[0].MetadataJSON, rows[1].MetadataJSON)
	}
	for _, row := range rows {
		if row.EventID == nil || *row.EventID != ev.ID || row.AdminUserID == nil {
			t.Errorf("assign audit links = %+v", row)
		}
	}
	if rec := adminPost(s, "/admin/events/9999/assign-all", cookie, url.Values{}); rec.Code != 404 {
		t.Fatalf("assign-all missing event = %d", rec.Code)
	}
}

func TestEventActionRoutesRoleAndCSRFGate(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	viewer := seedAdminToken(t, store, "viewer", auth.RoleViewer, "token-viewer")
	staff := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-staff")
	paths := []string{
		"/admin/events/" + itoa(ev.ID) + "/close",
		"/admin/events/" + itoa(ev.ID) + "/rotate-code",
		"/admin/events/" + itoa(ev.ID) + "/assign-all",
	}
	for _, cookie := range []*stdhttp.Cookie{viewer, staff} {
		for _, path := range paths {
			rec := adminPost(s, path, cookie, url.Values{"event_code": {"654321"}})
			if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
				t.Errorf("%s as %s = %d, want 303 login", path, cookie.Value, rec.Code)
			}
		}
	}
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	for _, path := range paths {
		values := url.Values{"event_code": {"654321"}, "csrf": {"bogus"}}
		rec := adminPost(s, path, cookie, values)
		if rec.Code != 403 || !strings.Contains(rec.Body.String(), "Invalid CSRF token") {
			t.Errorf("%s bad csrf = %d %.160q", path, rec.Code, rec.Body.String())
		}
	}
}
func TestCreateEventFailureRollsBackEveryWrite(t *testing.T) {
	s, store, sqldb := newPublicServerDB(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	if _, err := sqldb.Exec(`CREATE TRIGGER fail_codes BEFORE INSERT ON event_codes
		BEGIN SELECT RAISE(ABORT, 'forced code failure'); END`); err != nil {
		t.Fatal(err)
	}
	rec := adminPost(s, "/admin/events", cookie, baseEventForm())
	if rec.Code != 500 {
		t.Fatalf("forced code failure = %d, want templated 500", rec.Code)
	}
	if _, ok := eventByName(t, store, "Characterization Event"); ok {
		t.Fatal("event insert must roll back with the failed code insert")
	}
	if rows := auditRows(t, store, "event_created"); len(rows) != 0 {
		t.Fatalf("audit = %+v, want none", rows)
	}
}

func editFormFor(ev repo.Event) url.Values {
	format := func(t time.Time) string {
		if t.Second() != 0 || t.Nanosecond() != 0 {
			return t.Format("2006-01-02T15:04:05")
		}
		return t.Format("2006-01-02T15:04")
	}
	return url.Values{
		"name": {"Edited Event"}, "venue": {"New Hall"}, "description": {"Updated."},
		"event_date":       {ev.EventDate.Format("2006-01-02")},
		"attendance_open":  {format(ev.AttendanceOpen)},
		"event_start":      {format(ev.EventStart)},
		"late_after":       {format(ev.LateAfter)},
		"attendance_close": {format(ev.AttendanceClose)},
	}
}

func TestEventEditFormPrefillsLocalValues(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	rec := adminGet(s, "/admin/events/"+itoa(ev.ID)+"/edit", cookie)
	if rec.Code != 200 {
		t.Fatalf("GET edit = %d %.200q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Edit event", `action="/admin/events/1/edit"`, `value="Seed Event"`, `value="Gymnasium"`,
		`value="` + ev.AttendanceOpen.Format("2006-01-02T15:04") + `"`,
		`value="` + ev.AttendanceClose.Format("2006-01-02T15:04") + `"`,
		"never rotates or invalidates its event codes",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("edit form missing %q", want)
		}
	}
	for _, path := range []string{"/admin/events/9999/edit", "/admin/events/abc/edit"} {
		if rec := adminGet(s, path, cookie); rec.Code != 404 || !strings.Contains(rec.Body.String(), msgEventNotFound) {
			t.Errorf("%s = %d %.160q, want 404", path, rec.Code, rec.Body.String())
		}
	}
}

func TestEventEditUpdatesFieldsAndPreservesCodes(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	ctx := context.Background()
	before, err := store.ListEventCodes(ctx, ev.ID)
	if err != nil || len(before) != 1 {
		t.Fatalf("codes before = %v (err %v)", before, err)
	}
	form := editFormFor(ev)
	form.Set("name", "Edited Event")
	form.Set("venue", "New Hall")
	form.Set("checkout_open", ev.AttendanceClose.Format("2006-01-02T15:04"))
	form.Set("checkout_close", ev.AttendanceClose.Add(time.Hour).Format("2006-01-02T15:04"))
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/edit", cookie, form)
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/events/"+itoa(ev.ID) {
		t.Fatalf("edit = %d Location %q %.200q", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	updated, err := store.GetEventByID(ctx, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "Edited Event" || updated.Venue != "New Hall" || updated.Description != "Updated." {
		t.Fatalf("updated event = %+v", updated)
	}
	if updated.Status != "active" || (updated.CreatedBy == nil) != (ev.CreatedBy == nil) {
		t.Fatalf("edit must not change status/creator: %+v", updated)
	}
	if updated.CheckoutOpen == nil || updated.CheckoutClose == nil {
		t.Fatalf("checkout window not saved: %+v", updated)
	}
	after, err := store.ListEventCodes(ctx, ev.ID)
	if err != nil || len(after) != 1 {
		t.Fatalf("codes after = %v (err %v)", after, err)
	}
	if after[0] != before[0] {
		t.Fatalf("editing must never touch code rows:\nbefore %+v\nafter  %+v", before[0], after[0])
	}
	if rows := auditRows(t, store, "event_updated"); len(rows) != 1 || rows[0].EventID == nil ||
		*rows[0].EventID != ev.ID || rows[0].MetadataJSON != "{}" {
		t.Fatalf("edit audit = %+v", rows)
	}
}

func TestEventEditKeepsOldCodeWorkingEndToEnd(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	form := editFormFor(ev)
	form.Set("attendance_open", authTestNow.Add(-time.Hour).Format("2006-01-02T15:04"))
	form.Set("event_start", authTestNow.Add(-50*time.Minute).Format("2006-01-02T15:04"))
	form.Set("late_after", authTestNow.Add(20*time.Minute).Format("2006-01-02T15:04"))
	form.Set("attendance_close", authTestNow.Add(2*time.Hour).Format("2006-01-02T15:04"))
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	if rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/edit", cookie, form); rec.Code != 303 {
		t.Fatalf("edit = %d %.200q", rec.Code, rec.Body.String())
	}
	session, csrf := publicFlow(t, s, &ev)
	rec := postForm(s, "/attendance", validGabriel(csrf.Value), session, csrf)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Gabriel M Wong") {
		t.Fatalf("submit after edit = %d %.200q", rec.Code, rec.Body.String())
	}
}

func TestEventEditUsesSameValidationBeforeWriting(t *testing.T) {
	cases := []struct{ name, field, value, msg string }{
		{"time order", "event_start", "2027-01-10T07:00", msgEventTimesOrder},
		{"missing name", "name", "", msgEventRequired},
		{"bad date", "event_date", "nope", msgEventInvalidTime},
		{"half checkout", "checkout_open", "2027-01-10T12:00", msgCheckoutPair},
	}
	for _, c := range cases {
		s, store := newAuthServer(t)
		ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
		form := editFormFor(ev)
		form.Set(c.field, c.value)
		cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
		rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/edit", cookie, form)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), c.msg) {
			t.Errorf("%s: %d %.160q", c.name, rec.Code, rec.Body.String())
		}
		unchanged, err := store.GetEventByID(context.Background(), ev.ID)
		if err != nil || unchanged.Name != "Seed Event" {
			t.Errorf("%s: invalid edit must not write (%+v, %v)", c.name, unchanged, err)
		}
	}
}

func TestEventEditRoleAndCSRFGate(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	viewer := seedAdminToken(t, store, "viewer", auth.RoleViewer, "token-viewer")
	if rec := adminGet(s, "/admin/events/"+itoa(ev.ID)+"/edit", viewer); rec.Code != 303 ||
		rec.Header().Get("Location") != "/admin/login" {
		t.Fatalf("viewer edit form = %d, want 303 login", rec.Code)
	}
	if rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/edit", viewer, editFormFor(ev)); rec.Code != 303 ||
		rec.Header().Get("Location") != "/admin/login" {
		t.Fatalf("viewer edit post = %d, want 303 login", rec.Code)
	}
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	values := editFormFor(ev)
	values.Set("csrf", "bogus")
	if rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/edit", cookie, values); rec.Code != 403 {
		t.Fatalf("bad csrf edit = %d, want 403", rec.Code)
	}
}

// TestEventsRouteMatrixRealRouter mirrors PR-01 #5's diagonal over the real
// router: each events route's minimum role, allowed above it and redirected
// to login below it (Python's admin_context). New routes read the same rule.
func TestEventsRouteMatrixRealRouter(t *testing.T) {
	routes := []struct {
		method, path, minimum, redirect string
		form                            func(repo.Event) url.Values
	}{
		{"GET", "/admin/events", auth.RoleEventAdmin, "", nil},
		{"GET", "/admin/events/1", auth.RoleEventAdmin, "", nil},
		{"GET", "/admin/events/1/edit", auth.RoleEventAdmin, "", nil},
		{"POST", "/admin/events", auth.RoleEventAdmin, "/admin/events",
			func(repo.Event) url.Values { return baseEventForm() }},
		{"POST", "/admin/events/1/edit", auth.RoleEventAdmin, "/admin/events/1",
			func(ev repo.Event) url.Values { return editFormFor(ev) }},
		{"POST", "/admin/events/1/assign-all", auth.RoleEventAdmin, "/admin/events",
			func(repo.Event) url.Values { return url.Values{} }},
		{"POST", "/admin/events/1/rotate-code", auth.RoleEventAdmin, "/admin/events",
			func(repo.Event) url.Values { return url.Values{"event_code": {"654321"}} }},
		{"POST", "/admin/events/1/close", auth.RoleEventAdmin, "/admin/events",
			func(repo.Event) url.Values { return url.Values{} }},
	}
	roles := []struct{ name, role string }{
		{"viewer", auth.RoleViewer},
		{"staff", auth.RoleStaff},
		{"eventadmin", auth.RoleEventAdmin},
		{"admin", auth.RoleSuperAdmin},
	}
	for _, rt := range routes {
		for _, r := range roles {
			s, store := newAuthServer(t)
			ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
			token := "token-matrix-" + r.name
			cookie := seedAdminToken(t, store, r.name, r.role, token)
			values := url.Values{}
			if rt.form != nil {
				values = rt.form(ev)
			}
			var rec *httptest.ResponseRecorder
			if rt.method == "GET" {
				rec = adminGet(s, rt.path, cookie)
			} else {
				rec = adminPost(s, rt.path, cookie, values)
			}
			allowed := auth.RoleLevel(r.role) >= auth.RoleLevel(rt.minimum)
			if !allowed {
				if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
					t.Errorf("%s %s as %s = %d Location %q, want 303 login", rt.method, rt.path, r.role, rec.Code, rec.Header().Get("Location"))
				}
				continue
			}
			if rt.method == "GET" {
				if rec.Code != 200 {
					t.Errorf("%s %s as %s = %d, want 200 (body %.160q)", rt.method, rt.path, r.role, rec.Code, rec.Body.String())
				}
			} else if rec.Code != 303 || rec.Header().Get("Location") != rt.redirect {
				t.Errorf("%s %s as %s = %d Location %q, want 303 %s", rt.method, rt.path, r.role, rec.Code, rec.Header().Get("Location"), rt.redirect)
			}
		}
		// Anonymous is never allowed.
		s, store := newAuthServer(t)
		seedPublicFixture(t, store, -30*time.Minute, time.Hour)
		var rec *httptest.ResponseRecorder
		if rt.method == "GET" {
			rec = adminGet(s, rt.path, nil)
		} else {
			rec = adminPost(s, rt.path, nil, url.Values{})
		}
		if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("anonymous %s %s = %d Location %q, want 303 login", rt.method, rt.path, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestEventsTemplateFailureIsTemplated500(t *testing.T) {
	s, store := newAuthServer(t)
	seedNamedEvent(t, store, "Seed Event", -30*time.Minute, time.Hour)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	s.admin.Events = nil
	rec := adminGet(s, "/admin/events", cookie)
	if rec.Code != 500 {
		t.Fatalf("nil events template = %d, want 500", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "500") || !strings.Contains(body, "Internal error") {
		t.Fatalf("500 body = %.300q", body)
	}
	if strings.Contains(body, "goroutine") || strings.Contains(body, "panic") {
		t.Fatal("500 page must not leak a stack")
	}
}

func TestEventEditPreservesStoredSeconds(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	ev.AttendanceOpen = ev.AttendanceOpen.Add(42 * time.Second)
	if err := store.UpdateEvent(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	page := adminGet(s, "/admin/events/"+itoa(ev.ID)+"/edit", cookie)
	if !strings.Contains(page.Body.String(), ev.AttendanceOpen.Format("2006-01-02T15:04:05")) {
		t.Fatalf("edit form must render stored seconds: %.400q", page.Body.String())
	}
	form := editFormFor(ev)
	form.Set("name", "Seconds Kept")
	if rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/edit", cookie, form); rec.Code != 303 {
		t.Fatalf("edit = %d %.200q", rec.Code, rec.Body.String())
	}
	updated, err := store.GetEventByID(context.Background(), ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "Seconds Kept" || !updated.AttendanceOpen.Equal(ev.AttendanceOpen) ||
		updated.AttendanceOpen.Second() != 42 {
		t.Fatalf("untouched window lost its seconds: %v (want %v)", updated.AttendanceOpen, ev.AttendanceOpen)
	}
}

func TestEventsCreateFormSurfacesCheckoutInputs(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	body := adminGet(s, "/admin/events", cookie).Body.String()
	if !strings.Contains(body, `name="checkout_open"`) || !strings.Contains(body, `name="checkout_close"`) {
		t.Fatal("PR-09: create form must surface the checkout inputs")
	}
	// A filled pair round-trips (backend since PR-06, UI since PR-09).
	form := baseEventForm()
	if rec := adminPost(s, "/admin/events", cookie, form); rec.Code != 303 {
		t.Fatalf("create = %d %.160q", rec.Code, rec.Body.String())
	}
	ev, ok := eventByName(t, store, "Characterization Event")
	if !ok || ev.CheckoutOpen == nil || ev.CheckoutClose == nil {
		t.Fatalf("checkout fields did not round-trip: %+v", ev)
	}
	// A blank pair stores a null window (fallback semantics, item 79).
	form = baseEventForm()
	form.Set("name", "No Checkout Event")
	form.Set("checkout_open", "")
	form.Set("checkout_close", "")
	if rec := adminPost(s, "/admin/events", cookie, form); rec.Code != 303 {
		t.Fatalf("blank-pair create = %d %.160q", rec.Code, rec.Body.String())
	}
	ev, ok = eventByName(t, store, "No Checkout Event")
	if !ok || ev.CheckoutOpen != nil || ev.CheckoutClose != nil {
		t.Fatalf("blank pair must store nulls: %+v", ev)
	}
}

func TestEventEditKeepsDormantCheckoutWhenFormOmitsIt(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	open := authTestNow.Add(2 * time.Hour)
	close := authTestNow.Add(3 * time.Hour)
	ev.CheckoutOpen, ev.CheckoutClose = &open, &close
	if err := store.UpdateEvent(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	form := editFormFor(ev) // no checkout fields (PR-09 owns the inputs)
	if _, ok := form["checkout_open"]; ok {
		t.Fatal("test form must omit checkout fields")
	}
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	if rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/edit", cookie, form); rec.Code != 303 {
		t.Fatalf("edit = %d %.200q", rec.Code, rec.Body.String())
	}
	updated, err := store.GetEventByID(context.Background(), ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.CheckoutOpen == nil || updated.CheckoutClose == nil ||
		!updated.CheckoutOpen.Equal(open) || !updated.CheckoutClose.Equal(close) {
		t.Fatalf("edit erased dormant checkout window: %+v", updated)
	}
}

func TestEventEditExtendsCodeWindowAndNeverShortensIt(t *testing.T) {
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	ctx := context.Background()
	before, err := store.ListEventCodes(ctx, ev.ID)
	if err != nil || len(before) != 1 {
		t.Fatalf("codes = %v (err %v)", before, err)
	}
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)

	// Widen both ends: the enabled code must cover the new window.
	widerOpen := authTestNow.Add(-2 * time.Hour)
	widerClose := authTestNow.Add(3 * time.Hour)
	form := editFormFor(ev)
	form.Set("attendance_open", widerOpen.Format("2006-01-02T15:04"))
	form.Set("event_start", widerOpen.Add(10*time.Minute).Format("2006-01-02T15:04"))
	form.Set("late_after", widerOpen.Add(20*time.Minute).Format("2006-01-02T15:04"))
	form.Set("attendance_close", widerClose.Format("2006-01-02T15:04"))
	if rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/edit", cookie, form); rec.Code != 303 {
		t.Fatalf("widen edit = %d %.200q", rec.Code, rec.Body.String())
	}
	after, err := store.ListEventCodes(ctx, ev.ID)
	if err != nil || len(after) != 1 {
		t.Fatalf("codes after widen = %v (err %v)", after, err)
	}
	code := after[0]
	if code.ID != before[0].ID || code.CodeHash != before[0].CodeHash || !code.Enabled {
		t.Fatalf("edit must not rotate/replace the code: before %+v after %+v", before[0], code)
	}
	if !code.ValidFrom.Equal(widerOpen) || !code.ValidUntil.Equal(widerClose) {
		t.Fatalf("code window = [%v, %v], want widened to [%v, %v]", code.ValidFrom, code.ValidUntil, widerOpen, widerClose)
	}

	// Shrinking the schedule never shortens the code window (event window
	// still gates submissions).
	form = editFormFor(ev)
	narrowClose := authTestNow.Add(10 * time.Minute)
	form.Set("attendance_open", authTestNow.Add(-10*time.Minute).Format("2006-01-02T15:04"))
	form.Set("event_start", authTestNow.Format("2006-01-02T15:04"))
	form.Set("late_after", authTestNow.Add(5*time.Minute).Format("2006-01-02T15:04"))
	form.Set("attendance_close", narrowClose.Format("2006-01-02T15:04"))
	if rec := adminPost(s, "/admin/events/"+itoa(ev.ID)+"/edit", cookie, form); rec.Code != 303 {
		t.Fatalf("narrow edit = %d", rec.Code)
	}
	shrunk, err := store.ListEventCodes(ctx, ev.ID)
	if err != nil || len(shrunk) != 1 {
		t.Fatalf("codes after narrow = %v (err %v)", shrunk, err)
	}
	if !shrunk[0].ValidFrom.Equal(widerOpen) || !shrunk[0].ValidUntil.Equal(widerClose) {
		t.Fatalf("shrinking must not shorten the code window: %+v", shrunk[0])
	}
}
