package http

import (
	"context"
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
		`name="checkout_open"`, `name="event_code"`, `name="assign_all"`,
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
