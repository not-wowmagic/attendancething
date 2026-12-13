package web

import (
	"bytes"
	"io/fs"
	"strings"
	"testing"
)

func TestStaticFSContainsTokens(t *testing.T) {
	b, err := fs.ReadFile(StaticFS(), "css/app.css")
	if err != nil {
		t.Fatalf("ReadFile css/app.css: %v", err)
	}
	css := strings.ReplaceAll(string(b), "\r\n", "\n")
	for _, want := range []string{
		"--color-primary: #123b5d", "--color-bg:", "--color-text:", "--color-surface:",
		"--color-muted:", "--color-danger:", "--color-success:", "--color-warning:",
		"--color-focus:", "--color-chart-1:", "--space-05: 0.25rem", "--space-6: 4rem",
		"--radius-sm:", "--radius:", "--shadow:", "--font-sans:",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css missing token %q", want)
		}
	}
	// No hex colour outside the :root token block, and no external refs
	// (fully offline: system font stack, self-hosted CSS/JS only).
	rootEnd := strings.Index(css, "\n}\n")
	if rootEnd < 0 {
		t.Fatal("app.css missing :root block terminator")
	}
	rest := css[rootEnd:]
	for _, bad := range []string{"#fff", "#999", "http://", "https://", "@import", "url(", "rgb("} {
		if strings.Contains(rest, bad) {
			t.Errorf("app.css component CSS contains %q outside :root (tokens only consume)", bad)
		}
	}
	// PR-12 item 107: no interactive control below the 44px touch floor.
	for _, bad := range []string{"min-height: 38px", "min-height: 40px"} {
		if strings.Contains(css, bad) {
			t.Errorf("app.css still contains sub-44 touch target %q", bad)
		}
	}
	// PR-12 item 106: reduced-motion kills transitions; forced-colors
	// redraws meaning-bearing boundaries with system colours.
	for _, want := range []string{
		"@media (prefers-reduced-motion: reduce)", "transition: none !important",
		"@media (forced-colors: active)", "Highlight", "CanvasText", "ButtonFace",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("app.css missing motion/forced-colors rule %q", want)
		}
	}
}

func TestLoginTemplatesRender(t *testing.T) {
	tmpl, err := LoginTemplates()
	if err != nil {
		t.Fatalf("LoginTemplates: %v", err)
	}
	var buf bytes.Buffer
	data := struct{ Error string }{Error: "Invalid username or password."}
	if err := tmpl.ExecuteTemplate(&buf, "base", data); err != nil {
		t.Fatalf("ExecuteTemplate: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"Admin sign in", "AUTHORIZED STAFF ONLY", "Invalid username or password.",
		`name="username"`, `name="password"`, `action="/admin/login"`, "/static/css/app.css",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("login page missing %q:\n%.400q", want, out)
		}
	}
	// PR-12 item 104: no autofocus -- the skip link must be the first Tab
	// stop on the login page too (supersedes the PR-11 §9-117 retention).
	if strings.Contains(out, "autofocus") {
		t.Error("login page must not autofocus (skip link must be first in tab order)")
	}
	// The error-page set must stay independent (no title/content collision).
	errTmpl, err := Templates()
	if err != nil {
		t.Fatalf("Templates: %v", err)
	}
	var errBuf bytes.Buffer
	data2 := struct {
		Code    int
		Title   string
		Message string
	}{Code: 404, Title: "Not found", Message: "nope"}
	if err := errTmpl.ExecuteTemplate(&errBuf, "base", data2); err != nil {
		t.Fatalf("ExecuteTemplate error set: %v", err)
	}
	if !strings.Contains(errBuf.String(), "404") || strings.Contains(errBuf.String(), "Admin sign in") {
		t.Fatalf("error set contaminated by login definitions: %.300q", errBuf.String())
	}
}

func TestAttendanceAndResultTemplatesRender(t *testing.T) {
	type event struct{ Name, Venue string }
	base := func() map[string]any {
		return map[string]any{
			"Event": event{Name: "Seed Event", Venue: "Gymnasium"}, "EventDateText": "December 13, 2026",
			"Message": "", "Error": false, "Locked": false, "CSRF": "csrf-token",
			"FirstName": "", "LastName": "", "Section": "1-1", "Sections": []string{"1-1", "1-2"},
			"FormAction": "/attendance",
		}
	}
	att, err := AttendanceTemplates()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := att.ExecuteTemplate(&buf, "base", base()); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"Seed Event", "Gymnasium", `action="/attendance"`, `name="first_name"`, `name="last_name"`,
		`name="section"`, `value="1-1" selected`, `name="attendance_pin"`, `name="event_code"`,
		`name="csrf" value="csrf-token"`, "data-submit-form", "/static/js/form.js", "Submit attendance",
		`pattern="[0-9]{6}"`, `autocomplete="one-time-code"`, `inputmode="numeric"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("attendance page missing %q:\n%.400q", want, out)
		}
	}
	// Empty roster: free-text section input fallback (never hardcoded sections).
	data := base()
	data["Sections"] = []string{}
	buf.Reset()
	if err := att.ExecuteTemplate(&buf, "base", data); err != nil {
		t.Fatal(err)
	}
	if out = buf.String(); !strings.Contains(out, `<input id="section" name="section"`) || strings.Contains(out, "<select") {
		t.Fatalf("empty-roster fallback wrong:\n%.400q", out)
	}
	// No event: unavailable heading, no form.
	data = base()
	data["Event"] = nil
	buf.Reset()
	if err := att.ExecuteTemplate(&buf, "base", data); err != nil {
		t.Fatal(err)
	}
	if out = buf.String(); !strings.Contains(out, "Attendance unavailable") || strings.Contains(out, "<form") {
		t.Fatalf("no-event render wrong:\n%.400q", out)
	}
	// Form JS is embedded static (Python form.js pattern, served once).
	js, err := fs.ReadFile(StaticFS(), "js/form.js")
	if err != nil || !strings.Contains(string(js), "data-submit-form") {
		t.Fatalf("form.js = %v %q", err, js)
	}
	// Result page (Python result.html copy).
	res, err := ResultTemplates()
	if err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	err = res.ExecuteTemplate(&buf, "base", map[string]any{
		"Event": event{Name: "Seed Event"}, "StudentName": "Gabriel M Wong", "Section": "1-1",
		"TimeInText": "08:00:00 AM", "TimeOutText": "", "StatusUpper": "PRESENT", "StatusClass": "present",
		"Message": "", "CheckoutState": "available", "CheckoutMessage": "",
		"CheckoutCSRF": "csrf-token", "CheckoutAction": "/attendance/checkout",
	})
	if err != nil {
		t.Fatal(err)
	}
	out = buf.String()
	for _, want := range []string{"Attendance recorded", "Gabriel M Wong", "Section 1-1", "08:00:00 AM", "PRESENT", "locked for Seed Event",
		`action="/attendance/checkout"`, `name="csrf" value="csrf-token"`, "Check out"} {
		if !strings.Contains(out, want) {
			t.Errorf("result page missing %q:\n%.400q", want, out)
		}
	}
}

func TestAdminTemplatesParseAndRender(t *testing.T) {
	pages, err := AdminTemplates()
	if err != nil {
		t.Fatalf("AdminTemplates: %v", err)
	}
	user := map[string]any{"Role": "event_admin", "FullName": "Test Event Admin"}
	event := map[string]any{
		"ID": int64(1), "Name": "Seed Event", "Venue": "Gymnasium", "Description": "Demo",
		"DateText": "2026-12-13", "Status": "active", "StatusTitle": "Active",
		"OpenText": "Dec 13, 2026 08:00:00 AM", "StartText": "Dec 13, 2026 08:30:00 AM",
		"LateText": "Dec 13, 2026 09:00:00 AM", "CloseText": "Dec 13, 2026 10:00:00 AM",
		"CheckoutOpenText": "", "CheckoutCloseText": "",
		"Expected": 2, "Present": 1, "Late": 0,
	}
	dash := map[string]any{
		"User": user, "CSRF": "csrf-token", "Active": "dashboard",
		"Event": event, "Events": []map[string]any{{"ID": int64(1), "Name": "Seed Event", "DateText": "2026-12-13"}},
		"SelectedID": int64(1), "Expected": 2, "Present": 1, "Late": 0, "Remaining": 1,
		"RateText": "50.0", "ServerTime": "08:00:00 AM",
		"Recent": []map[string]any{{"Name": "Ana Cruz", "Number": "2026000002", "TimeText": "08:00:00 AM", "TimeOutText": "08:30:00 AM", "Status": "present", "StatusTitle": "Present"}},
		"Groups": []map[string]any{{"Name": "BSIT", "Count": 1}},
	}
	var buf bytes.Buffer
	if err := pages.Dashboard.ExecuteTemplate(&buf, "base", dash); err != nil {
		t.Fatalf("dashboard render: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"Seed Event", "Gymnasium", `id="expected"`, `id="present"`, `id="late"`, `id="remaining"`,
		`id="rate"`, "50.0", `id="recent-body"`, "Ana Cruz", `id="program-groups"`, "BSIT",
		`id="server-time"`, `/static/js/dashboard.js`, `name="event_id"`, "Switch event",
		`id="dashboard-live"`, `aria-live="polite"`, `data-label="Student"`,
		`action="/admin/logout"`, `aria-current="page"`, `href="/admin/events"`,
		`class="skip-link" href="#main"`, "<footer", `id="main"`, `tabindex="-1"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dashboard missing %q:\n%.400q", want, out)
		}
	}

	events := map[string]any{
		"User": user, "CSRF": "csrf-token", "Active": "events", "Invalid": map[string]bool{},
		"Events": []map[string]any{{"ID": int64(1), "Name": "Seed Event", "Venue": "Gymnasium",
			"DateText": "2026-12-13", "StatusTitle": "Active"}},
	}
	buf.Reset()
	if err := pages.Events.ExecuteTemplate(&buf, "base", events); err != nil {
		t.Fatalf("events render: %v", err)
	}
	out = buf.String()
	for _, want := range []string{
		"Create event", `action="/admin/events"`, `name="event_date"`, `name="attendance_open"`,
		`name="event_start"`, `name="late_after"`, `name="attendance_close"`,
		`name="event_code"`, `name="assign_all"`, "All events", `href="/admin/events/1"`,
		"<fieldset>", "<legend>Event details</legend>", "<legend>Schedule windows</legend>",
		"<legend>Checkout</legend>", "<legend>Assignment</legend>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("events page missing %q:\n%.400q", want, out)
		}
	}
	buf.Reset()
	emptyEvents := map[string]any{"User": user, "CSRF": "csrf-token", "Active": "events", "Invalid": map[string]bool{}}
	if err := pages.Events.ExecuteTemplate(&buf, "base", emptyEvents); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "No events created.") {
		t.Error("empty events page missing its empty state")
	}

	buf.Reset()
	if err := pages.EventDetail.ExecuteTemplate(&buf, "base", map[string]any{
		"User": user, "CSRF": "csrf-token", "Active": "events", "Event": event,
		"Participants": []map[string]any{{
			"StudentID": int64(2), "FullName": "Ana Cruz", "Number": "2026000002",
			"Program": "BSIT", "YearSection": "1 / 1-1", "StatusTitle": "Active", "CheckedIn": false,
		}},
		"Pager": map[string]any{"Page": 1, "Pages": 1, "PerPage": 50, "Total": 1, "Label": "participants"},
	}); err != nil {
		t.Fatalf("detail render: %v", err)
	}
	out = buf.String()
	for _, want := range []string{
		"Seed Event", "Schedule", "Attendance opens", "Edit event", "Event actions",
		`action="/admin/events/1/assign-all"`, `action="/admin/events/1/rotate-code"`,
		`action="/admin/events/1/close"`, "Times shown in the configured event timezone.",
		"data-confirm=", "/static/js/confirm.js", `data-label="Student"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("detail page missing %q:\n%.400q", want, out)
		}
	}

	buf.Reset()
	if err := pages.Poster.ExecuteTemplate(&buf, "base", map[string]any{
		"User": user, "CSRF": "csrf-token", "Active": "events", "Event": event,
		"CheckinURL": "http://example.com/?e=1",
	}); err != nil {
		t.Fatalf("poster render: %v", err)
	}
	out = buf.String()
	for _, want := range []string{
		"Seed Event", "Gymnasium", `<img class="poster-qr" src="/admin/events/1/qr.png"`,
		"Scan the code with your phone camera.", "http://example.com/?e=1",
		"/static/js/poster.js", "Print poster",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("poster page missing %q:\n%.400q", want, out)
		}
	}
	// The print stylesheet hides the admin chrome.
	css, err := fs.ReadFile(StaticFS(), "css/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"@media print", "@page", "A4 portrait", ".no-print"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("app.css missing print rule %q", want)
		}
	}

	buf.Reset()
	if err := pages.EventForm.ExecuteTemplate(&buf, "base", map[string]any{
		"User": user, "CSRF": "csrf-token", "Active": "events", "EventID": int64(1), "Invalid": map[string]bool{},
		"Name": "Seed Event", "Venue": "Gymnasium", "Description": "", "EventDate": "2026-12-13",
		"AttendanceOpen": "2026-12-13T08:00", "EventStart": "2026-12-13T09:00",
		"LateAfter": "2026-12-13T09:15", "AttendanceClose": "2026-12-13T12:00",
		"CheckoutOpen": "2026-12-13T12:00", "CheckoutClose": "2026-12-13T13:00",
	}); err != nil {
		t.Fatalf("form render: %v", err)
	}
	out = buf.String()
	for _, want := range []string{
		"Edit event", `action="/admin/events/1/edit"`, `value="Seed Event"`, `value="Gymnasium"`,
		`value="2026-12-13T08:00"`, "never rotates or invalidates its event codes",
		`name="checkout_open" value="2026-12-13T12:00"`, `name="checkout_close" value="2026-12-13T13:00"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("event form missing %q:\n%.400q", want, out)
		}
	}

	buf.Reset()
	if err := pages.Students.ExecuteTemplate(&buf, "base", map[string]any{
		"User": user, "CSRF": "csrf-token", "Active": "students",
		"Q": "wong", "Section": "1-1", "Sections": []string{"1-1", "1-2"},
		"Students": []map[string]any{{
			"ID": int64(1), "Number": "2026000001", "FullName": "Gabriel M Wong",
			"Program": "BSIT", "YearSection": "1 / 1-1", "StatusTitle": "Active",
		}},
		"Pager": map[string]any{
			"Page": 1, "Pages": 2, "PerPage": 50, "Total": 3, "Label": "students",
			"NextURL": "/admin/students?page=2", "PrevURL": "",
		},
	}); err != nil {
		t.Fatalf("students render: %v", err)
	}
	out = buf.String()
	for _, want := range []string{
		"Students", `name="q"`, `value="wong"`, "Gabriel M Wong", `name="section"`,
		`<option value="1-1" selected>`, `rel="next"`, "Page 1 of 2", "3 students",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("students page missing %q:\n%.400q", want, out)
		}
	}

	// Role gating: a viewer never sees the Events nav link.
	viewer := map[string]any{"Role": "viewer"}
	buf.Reset()
	dash["User"] = viewer
	if err := pages.Dashboard.ExecuteTemplate(&buf, "base", dash); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), `href="/admin/events"`) {
		t.Error("viewer dashboard must not link to events")
	}
	if strings.Contains(buf.String(), `href="/admin/students"`) {
		t.Error("viewer dashboard must not link to students")
	}
}

func TestDashboardJSStaticDiscipline(t *testing.T) {
	js, err := fs.ReadFile(StaticFS(), "js/dashboard.js")
	if err != nil {
		t.Fatalf("dashboard.js: %v", err)
	}
	body := string(js)
	for _, want := range []string{"cache: 'no-store'", "5000", "textContent", "setInterval",
		"URLSearchParams", "event_id", "encodeURIComponent", "time_out",
		"dashboard-live", "30000", "data-label", "bar-fill"} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard.js missing %q", want)
		}
	}
	if strings.Contains(body, "innerHTML =") || strings.Contains(body, "innerHTML=") {
		t.Error("dashboard.js must never assign innerHTML (escaped/text-only rendering)")
	}
}

func TestTemplatesRenderBase(t *testing.T) {
	tmpl, err := Templates()
	if err != nil {
		t.Fatalf("Templates: %v", err)
	}
	var buf bytes.Buffer
	data := struct {
		Code    int
		Title   string
		Message string
	}{Code: 404, Title: "Not found", Message: "nope"}
	if err := tmpl.ExecuteTemplate(&buf, "base", data); err != nil {
		t.Fatalf("ExecuteTemplate: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "<!doctype html>") || !strings.Contains(out, "404") || !strings.Contains(out, "/static/css/app.css") {
		t.Fatalf("rendered = %.300q", out)
	}
	// App shell (PR-11 item 95): skip link to main, header/footer landmarks.
	for _, want := range []string{
		`class="skip-link" href="#main"`, `id="main"`, "<header", "<footer", `tabindex="-1"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("base shell missing %q:\n%.400q", want, out)
		}
	}
}

// PR-12 items 105/109: every table header carries scope="col", and form
// error summaries are associated with their fields (aria-invalid +
// aria-describedby="form-error") with a link into the form.
func TestA11yScopeAndErrorAssociation(t *testing.T) {
	pages, err := AdminTemplates()
	if err != nil {
		t.Fatalf("AdminTemplates: %v", err)
	}
	user := map[string]any{"Role": "event_admin", "FullName": "Test Event Admin"}
	var buf bytes.Buffer
	if err := pages.Dashboard.ExecuteTemplate(&buf, "base", map[string]any{
		"User": user, "CSRF": "csrf-token", "Active": "dashboard",
		"Event": nil, "Events": []map[string]any{}, "SelectedID": int64(0),
		"Expected": 0, "Present": 0, "Late": 0, "Remaining": 0,
		"RateText": "0", "ServerTime": "08:00:00 AM",
		"Recent": []map[string]any{{"Name": "Ana Cruz", "Number": "2026000002", "TimeText": "08:00:00 AM", "TimeOutText": "", "Status": "present", "StatusTitle": "Present"}},
		"Groups": []map[string]any{},
	}); err != nil {
		t.Fatalf("dashboard render: %v", err)
	}
	if !strings.Contains(buf.String(), `<th scope="col">Student</th>`) {
		t.Errorf("dashboard thead missing scope=col:\n%.400q", buf.String())
	}
	buf.Reset()
	if err := pages.Events.ExecuteTemplate(&buf, "base", map[string]any{
		"User": user, "CSRF": "csrf-token", "Active": "events",
		"Error": "Check the schedule order.", "Events": []map[string]any{},
		"Invalid": map[string]bool{"attendance_open": true, "event_start": true},
	}); err != nil {
		t.Fatalf("events render: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		`id="form-error"`, `aria-invalid="true" aria-describedby="form-error"`,
		`href="#name"`, `name="attendance_open"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("events error render missing %q:\n%.400q", want, out)
		}
	}
	// sol-loop R2 S2: aria-invalid only on the concerned fields, never blanket.
	if n := strings.Count(out, `aria-invalid="true"`); n != 2 {
		t.Errorf("events error render aria-invalid count = %d, want 2 (attendance_open+event_start only)", n)
	}
	buf.Reset()
	if err := pages.BulkAssign.ExecuteTemplate(&buf, "base", map[string]any{
		"User": user, "CSRF": "csrf-token", "Active": "events", "EventID": int64(1),
		"EventName": "Seed Event", "Error": "Pick at least one criterion.",
		"Programs": []string{"BSIT"}, "Years": []string{"1"}, "Sections": []string{"1-1"},
		"Selected": map[string]any{"Program": "", "YearLevel": "", "Section": "", "WholeRoster": false},
	}); err != nil {
		t.Fatalf("bulk render: %v", err)
	}
	if !strings.Contains(buf.String(), `id="program" aria-invalid="true" aria-describedby="form-error"`) {
		t.Errorf("bulk error render missing field association:\n%.400q", buf.String())
	}
}
