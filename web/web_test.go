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
