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
	if !strings.Contains(string(b), "--color-primary: #123b5d") {
		t.Fatal("app.css missing --color-primary token from Python palette")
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
		"TimeInText": "08:00:00 AM", "StatusUpper": "PRESENT", "StatusClass": "present",
	})
	if err != nil {
		t.Fatal(err)
	}
	out = buf.String()
	for _, want := range []string{"Attendance recorded", "Gabriel M Wong", "Section 1-1", "08:00:00 AM", "PRESENT", "locked for Seed Event"} {
		if !strings.Contains(out, want) {
			t.Errorf("result page missing %q:\n%.400q", want, out)
		}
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
}
