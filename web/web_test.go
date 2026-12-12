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
