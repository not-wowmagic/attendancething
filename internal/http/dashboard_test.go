package http

import (
	"context"
	"encoding/json"
	stdhttp "net/http"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

const dashboardViewerToken = "token-dashboard-viewer"

// seedDashboardViewer seeds a viewer login session usable without a login
// round-trip (queries go straight through the session cookie).
func seedDashboardViewer(t *testing.T, store *repo.Store) *stdhttp.Cookie {
	t.Helper()
	seedSessionUser(t, store, "viewer", auth.RoleViewer, true, dashboardViewerToken, authTestNow.Add(auth.SessionLifetime))
	return &stdhttp.Cookie{Name: sessionCookieName, Value: dashboardViewerToken}
}

// seedDashboardAttendance creates one open event with Gabriel + Ana enrolled
// and Ana present, mirroring the seed_copy dashboard fixture
// (tests/test_characterization_admin_auth.py test_dashboard_json_shape).
func seedDashboardAttendance(t *testing.T, store *repo.Store) repo.Event {
	t.Helper()
	ctx := context.Background()
	day := time.Date(authTestNow.Year(), authTestNow.Month(), authTestNow.Day(), 0, 0, 0, 0, time.UTC)
	ev := repo.Event{
		Name: "Seed Event", Venue: "Gymnasium", EventDate: day,
		AttendanceOpen: authTestNow.Add(-30 * time.Minute), EventStart: authTestNow.Add(-10 * time.Minute),
		LateAfter: authTestNow.Add(10 * time.Minute), AttendanceClose: authTestNow.Add(time.Hour),
		Status: "active", CreatedAt: authTestNow, UpdatedAt: authTestNow,
	}
	id, err := store.CreateEvent(ctx, ev)
	if err != nil {
		t.Fatal(err)
	}
	ev.ID = id
	ana := mustCreateStudent(t, store, "2026000002", "Ana", "", "Cruz", "BSIT", "1-1")
	gabriel := mustCreateStudent(t, store, "2026000001", "Gabriel", "M", "Wong", "BSIT", "1-1")
	for _, studentID := range []int64{ana, gabriel} {
		if err := store.AddParticipant(ctx, ev.ID, studentID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.CreateAttendance(ctx, repo.Attendance{
		EventID: ev.ID, StudentID: ana, TimeIn: authTestNow,
		TimeOut: func() *time.Time { t := authTestNow.Add(30 * time.Minute); return &t }(),
		Status:  "present",
		Method:  "automatic", CreatedAt: authTestNow, UpdatedAt: authTestNow,
	}); err != nil {
		t.Fatal(err)
	}
	return ev
}

func mustCreateStudent(t *testing.T, store *repo.Store, number, first, middle, last, program, section string) int64 {
	t.Helper()
	hash, err := auth.HashPassword("582193")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.CreateStudent(context.Background(), repo.Student{
		StudentNumber: number, FirstName: first, MiddleName: middle, LastName: last,
		Program: program, YearLevel: "1", Section: section, AttendancePINHash: hash,
		CreatedAt: authTestNow, UpdatedAt: authTestNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestDashboardJSONPythonShapeAndValues(t *testing.T) {
	s, store := newAuthServer(t)
	seedDashboardAttendance(t, store)
	cookie := seedDashboardViewer(t, store)
	rec := adminGet(s, "/admin/dashboard.json", cookie)
	if rec.Code != 200 {
		t.Fatalf("dashboard.json = %d, body %.300q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v\n%.400q", err, rec.Body.String())
	}
	wantKeys := []string{"event", "expected", "present", "late", "remaining", "rate", "recent", "groups", "server_time"}
	if len(body) != len(wantKeys) {
		t.Fatalf("keys = %v, want exactly %v", keysOf(body), wantKeys)
	}
	for _, key := range wantKeys {
		if _, ok := body[key]; !ok {
			t.Errorf("missing Python key %q", key)
		}
	}
	if body["event"] != "Seed Event" {
		t.Errorf("event = %v", body["event"])
	}
	for key, want := range map[string]float64{"expected": 2, "present": 1, "late": 0, "remaining": 1, "rate": 50} {
		if body[key] != want {
			t.Errorf("%s = %v (%T), want %v", key, body[key], body[key], want)
		}
	}
	if body["server_time"] != "08:00:00 AM" {
		t.Errorf("server_time = %v", body["server_time"])
	}
	recent, ok := body["recent"].([]any)
	if !ok || len(recent) != 1 {
		t.Fatalf("recent = %v", body["recent"])
	}
	row := recent[0].(map[string]any)
	// The row shape is pinned exactly: Python's four keys plus PR-09's
	// one additive time_out — nothing more, nothing less (Spec axis).
	wantRowKeys := []string{"name", "number", "time", "time_out", "status"}
	if len(row) != len(wantRowKeys) {
		t.Fatalf("recent[0] keys = %v, want exactly %v", keysOf(row), wantRowKeys)
	}
	for key, want := range map[string]string{
		"name": "Ana Cruz", "number": "2026000002", "time": "08:00:00 AM",
		"time_out": "08:30:00 AM", "status": "Present",
	} {
		if row[key] != want {
			t.Errorf("recent[0].%s = %v, want %q", key, row[key], want)
		}
	}
	groups, ok := body["groups"].([]any)
	if !ok || len(groups) != 1 || groups[0].(map[string]any)["name"] != "BSIT" ||
		groups[0].(map[string]any)["count"] != float64(1) {
		t.Errorf("groups = %v, want [{name:BSIT,count:1}]", body["groups"])
	}
	// Python json.dumps emits round(x, 1) floats with one decimal and the
	// int 0 without one; encoding/json would shorten 50.0 to 50.
	if !strings.Contains(rec.Body.String(), `"rate":50.0`) {
		t.Errorf("rate must serialize as Python's 50.0; body %.300q", rec.Body.String())
	}
}

func TestDashboardJSONZeroState(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedDashboardViewer(t, store)
	rec := adminGet(s, "/admin/dashboard.json", cookie)
	if rec.Code != 200 {
		t.Fatalf("dashboard.json = %d", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["event"] != nil {
		t.Errorf("event = %v, want null", body["event"])
	}
	for key, want := range map[string]float64{"expected": 0, "present": 0, "late": 0, "remaining": 0, "rate": 0} {
		if body[key] != want {
			t.Errorf("%s = %v, want %v", key, body[key], want)
		}
	}
	if recent, ok := body["recent"].([]any); !ok || len(recent) != 0 {
		t.Errorf("recent = %v, want []", body["recent"])
	}
	if groups, ok := body["groups"].([]any); !ok || len(groups) != 0 {
		t.Errorf("groups = %v, want []", body["groups"])
	}
	if strings.Contains(rec.Body.String(), `"rate":0.0`) {
		t.Error("zero expected must serialize rate as the int 0, like Python")
	}
	if !strings.Contains(rec.Body.String(), `"recent":[]`) || !strings.Contains(rec.Body.String(), `"groups":[]`) {
		t.Errorf("empty arrays must be [], not null; body %.300q", rec.Body.String())
	}
}

func TestDashboardHTMLRendersValuesSwitcherAndPollScript(t *testing.T) {
	s, store := newAuthServer(t)
	seedDashboardAttendance(t, store)
	cookie := seedDashboardViewer(t, store)
	rec := adminGet(s, "/admin", cookie)
	if rec.Code != 200 {
		t.Fatalf("GET /admin = %d, body %.300q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Seed Event", "Gymnasium", "Server time", `id="server-time"`, `id="expected">2<`,
		`id="present">1<`, `id="late">0<`, `id="remaining">1<`, `id="rate">50.0<`,
		"Ana Cruz", "2026000002", "08:30:00 AM", "Time Out", "Present", "BSIT", `/static/js/dashboard.js`,
		`name="event_id"`, "Switch event", "Recent check-ins", "Attendance by program",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard missing %q", want)
		}
	}
	if strings.Contains(body, "No check-ins yet.") {
		t.Error("with a check-in the empty state must not render")
	}
}

// TestReportExportLinksRenderOnDashboardAndEventDetail (PR-16 D45): the
// report routes have existed since PR-08, but no template linked them. The
// dashboard (viewer+) and the event detail (event_admin+) now render both
// export buttons for the event on screen. A viewer cannot open the detail
// page, so the dashboard is the only export link that role sees; a day with
// no event must not render a dangling link.
func TestReportExportLinksRenderOnDashboardAndEventDetail(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedDashboardAttendance(t, store)
	viewer := seedDashboardViewer(t, store)
	admin := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	csvHref := `href="/admin/events/` + itoa(ev.ID) + `/report.csv"`
	pdfHref := `href="/admin/events/` + itoa(ev.ID) + `/report.pdf"`
	for _, page := range []struct {
		path   string
		cookie *stdhttp.Cookie
	}{
		{"/admin", viewer},
		{"/admin/events/" + itoa(ev.ID), admin},
	} {
		rec := adminGet(s, page.path, page.cookie)
		if rec.Code != 200 {
			t.Fatalf("GET %s = %d", page.path, rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{csvHref, pdfHref, "Export CSV", "Export PDF"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q", page.path, want)
			}
		}
	}

	empty, emptyStore := newAuthServer(t)
	body := adminGet(empty, "/admin", seedDashboardViewer(t, emptyStore)).Body.String()
	if strings.Contains(body, "/report.csv") || strings.Contains(body, "Export CSV") {
		t.Error("a dashboard with no event must not render export links")
	}
}

func TestDashboardEmptyStates(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedDashboardViewer(t, store)
	rec := adminGet(s, "/admin", cookie)
	if rec.Code != 200 {
		t.Fatalf("GET /admin = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"No active event today", "No check-ins yet.", "No attendance data yet.",
		`id="expected">0<`, `id="rate">0<`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("empty dashboard missing %q", want)
		}
	}
}

func TestDashboardSwitcherSelection(t *testing.T) {
	s, store := newAuthServer(t)
	ctx := context.Background()
	day := time.Date(authTestNow.Year(), authTestNow.Month(), authTestNow.Day(), 0, 0, 0, 0, time.UTC)
	earlier := authTestNow.Add(-2 * time.Hour)
	mk := func(name string, date time.Time, status string, open time.Time) repo.Event {
		id, err := store.CreateEvent(ctx, repo.Event{
			Name: name, Venue: "Gym", EventDate: date,
			AttendanceOpen: open, EventStart: open.Add(10 * time.Minute),
			LateAfter: open.Add(20 * time.Minute), AttendanceClose: open.Add(time.Hour),
			Status: status, CreatedAt: authTestNow, UpdatedAt: authTestNow,
		})
		if err != nil {
			t.Fatal(err)
		}
		return repo.Event{ID: id, Name: name}
	}
	mk("Today Earlier", day, "active", earlier)
	latest := mk("Today Latest", day, "active", authTestNow.Add(-time.Hour))
	oldActive := mk("Old Active", day.AddDate(0, 0, -1), "active", authTestNow.AddDate(0, 0, -1))
	oldClosed := mk("Old Closed", day.AddDate(0, 0, -1), "closed", authTestNow.AddDate(0, 0, -1))
	cookie := seedDashboardViewer(t, store)

	cases := []struct {
		name, query string
		want        string
	}{
		{"default picks today's latest opener", "", "Today Latest"},
		{"explicit today event", "?event_id=" + itoa(latest.ID), "Today Latest"},
		{"explicit active but not today", "?event_id=" + itoa(oldActive.ID), "Old Active"},
		{"unknown id falls back to default", "?event_id=99999", "Today Latest"},
		{"out-of-set id falls back to default", "?event_id=" + itoa(oldClosed.ID), "Today Latest"},
		{"non-numeric id falls back to default", "?event_id=nope", "Today Latest"},
	}
	for _, c := range cases {
		rec := adminGet(s, "/admin"+c.query, cookie)
		if rec.Code != 200 {
			t.Fatalf("%s: status %d", c.name, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "<h1>"+c.want+"</h1>") {
			t.Errorf("%s: dashboard does not show %q", c.name, c.want)
		}
		// The switcher always lists the full set (today + any active).
		for _, listed := range []string{"Today Earlier", "Today Latest", "Old Active"} {
			if !strings.Contains(body, listed) {
				t.Errorf("%s: switcher missing %q", c.name, listed)
			}
		}
		if strings.Contains(body, "Old Closed") {
			t.Errorf("%s: closed non-today event must stay out of the switcher", c.name)
		}
		// dashboard.json follows the same selection.
		jsonRec := adminGet(s, "/admin/dashboard.json"+c.query, cookie)
		var payload struct {
			Event string `json:"event"`
		}
		if err := json.Unmarshal(jsonRec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Event != c.want {
			t.Errorf("%s: dashboard.json event = %q, want %q", c.name, payload.Event, c.want)
		}
	}
}

func TestDashboardServerTimeUsesConfiguredZone(t *testing.T) {
	for _, tc := range []struct{ zone, want string }{
		{"Asia/Manila", "04:00:00 PM"},
		{"America/New_York", "03:00:00 AM"},
	} {
		s, store := newAuthServer(t)
		loc, err := time.LoadLocation(tc.zone)
		if err != nil {
			t.Fatal(err)
		}
		s.cfg.Location = loc
		cookie := seedDashboardViewer(t, store)
		rec := adminGet(s, "/admin/dashboard.json", cookie)
		var payload struct {
			ServerTime string `json:"server_time"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.ServerTime != tc.want {
			t.Errorf("%s server_time = %q, want %q", tc.zone, payload.ServerTime, tc.want)
		}
	}
}

func TestDashboardTemplateFailureIsTemplated500(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedDashboardViewer(t, store)
	s.admin.Dashboard = nil
	rec := adminGet(s, "/admin", cookie)
	if rec.Code != 500 {
		t.Fatalf("nil dashboard template = %d, want 500", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "500") || !strings.Contains(body, "Internal error") {
		t.Fatalf("500 body = %.300q", body)
	}
	if strings.Contains(body, "goroutine") || strings.Contains(body, "panic") {
		t.Fatal("500 page must not leak a stack")
	}
}

func TestDashboardZeroRosterEventRendersPythonIntZeroRate(t *testing.T) {
	s, store := newAuthServer(t)
	// An event with no participants: Python's dashboard_data returns rate 0
	// (int), so the server-rendered page must show "0%" and the JSON the int
	// 0, never "0.0".
	if _, err := store.CreateEvent(context.Background(), repo.Event{
		Name: "Unassigned Event", Venue: "Gym",
		EventDate:      time.Date(authTestNow.Year(), authTestNow.Month(), authTestNow.Day(), 0, 0, 0, 0, time.UTC),
		AttendanceOpen: authTestNow.Add(-time.Hour), EventStart: authTestNow.Add(-30 * time.Minute),
		LateAfter: authTestNow.Add(30 * time.Minute), AttendanceClose: authTestNow.Add(2 * time.Hour),
		Status: "active", CreatedAt: authTestNow, UpdatedAt: authTestNow,
	}); err != nil {
		t.Fatal(err)
	}
	cookie := seedDashboardViewer(t, store)
	rec := adminGet(s, "/admin", cookie)
	if rec.Code != 200 {
		t.Fatalf("dashboard = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `id="rate">0</span>%`) {
		t.Errorf("zero-roster rate must render 0%%, got %.400q", body)
	}
	if strings.Contains(body, `id="rate">0.0</span>`) {
		t.Error("zero-roster rate must not render 0.0")
	}
	jsonRec := adminGet(s, "/admin/dashboard.json", cookie)
	if !strings.Contains(jsonRec.Body.String(), `"rate":0,`) && !strings.Contains(jsonRec.Body.String(), `"rate":0}`) {
		t.Errorf("zero-roster JSON rate must be the int 0: %.300q", jsonRec.Body.String())
	}
}
