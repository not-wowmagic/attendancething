package http

import (
	"bytes"
	"encoding/json"
	"log/slog"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"attendancething/internal/config"
	"attendancething/internal/migrate"
	"attendancething/web"
)

func testServer(t *testing.T) (*Server, *bytes.Buffer) {
	t.Helper()
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatalf("Templates: %v", err)
	}
	loginTmpl, err := web.LoginTemplates()
	if err != nil {
		t.Fatalf("LoginTemplates: %v", err)
	}
	attTmpl, err := web.AttendanceTemplates()
	if err != nil {
		t.Fatalf("AttendanceTemplates: %v", err)
	}
	resultTmpl, err := web.ResultTemplates()
	if err != nil {
		t.Fatalf("ResultTemplates: %v", err)
	}
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	cfg := config.Config{Location: time.UTC}
	return New(cfg, web.StaticFS(), tmpl, loginTmpl, attTmpl, resultTmpl, testAdminTemplates(t), logger, nil), &buf
}

func get(t *testing.T, s *Server, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(stdhttp.MethodGet, path, nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestHealth(t *testing.T) {
	// PR-14 readiness: a migrated DB answers 200 with db ok + schema version.
	s, _ := newAuthServer(t)
	rec := get(t, s, "/health")
	if rec.Code != 200 {
		t.Fatalf("health status = %d, body %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q", ct)
	}
	var body healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	migs, err := migrate.DefaultMigrations()
	if err != nil {
		t.Fatal(err)
	}
	wantVersion := migs[len(migs)-1].Version
	if body.Status != "ok" || !body.Offline || body.DB != "ok" || body.SchemaVersion != wantVersion {
		t.Fatalf("body = %+v, want status/db ok + schema_version %d + offline", body, wantVersion)
	}
	if _, err := time.Parse(time.RFC3339, body.Time); err != nil {
		t.Fatalf("time %q: %v", body.Time, err)
	}
}

func TestProbesRedirectToRoot(t *testing.T) {
	s, _ := testServer(t)
	for _, p := range probePaths {
		rec := get(t, s, p)
		if rec.Code != 302 || rec.Header().Get("Location") != "/" {
			t.Errorf("%s = %d Location %q, want 302 /", p, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestSecurityHeaders(t *testing.T) {
	s, _ := testServer(t)
	rec := get(t, s, "/health")
	h := rec.Header()
	if h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("nosniff = %q", h.Get("X-Content-Type-Options"))
	}
	if h.Get("X-Frame-Options") != "DENY" {
		t.Errorf("X-Frame-Options = %q", h.Get("X-Frame-Options"))
	}
	if h.Get("Referrer-Policy") == "" {
		t.Error("Referrer-Policy missing")
	}
	csp := h.Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("CSP = %q", csp)
	}
}

func TestStaticFromEmbed(t *testing.T) {
	s, _ := testServer(t)
	rec := get(t, s, "/static/css/app.css")
	if rec.Code != 200 {
		t.Fatalf("static status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, ":root") || !strings.Contains(body, "--color-primary") {
		t.Fatalf("static body missing tokens: %.200q", body)
	}
}

func TestUnknownPath404Page(t *testing.T) {
	s, _ := testServer(t)
	rec := get(t, s, "/bogus")
	if rec.Code != 404 {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<!doctype html>") || !strings.Contains(body, "404") {
		t.Fatalf("404 body = %.300q", body)
	}
}

func TestErrorPage500(t *testing.T) {
	s, _ := testServer(t)
	rec := httptest.NewRecorder()
	s.writeError(rec, 500, "Internal error", "Something went wrong.")
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), "500") {
		t.Fatalf("status = %d body %.200q", rec.Code, rec.Body.String())
	}
}

func TestPanicRecovery500(t *testing.T) {
	s, buf := testServer(t)
	// Cross the same registerRoutes/wrap seam Handler uses, plus a panicking route.
	mux := stdhttp.NewServeMux()
	s.registerRoutes(mux)
	mux.HandleFunc("GET /panic", func(w stdhttp.ResponseWriter, r *stdhttp.Request) { panic("boom") })
	h := s.wrap(mux)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(stdhttp.MethodGet, "/panic", nil))
	if rec.Code != 500 {
		t.Fatalf("panic status = %d, want 500", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<!doctype html>") || !strings.Contains(body, "500") {
		t.Fatalf("panic body = %.200q, want templated 500 page", body)
	}
	if !strings.Contains(buf.String(), "status=500") {
		t.Fatalf("log missing status=500: %q", buf.String())
	}
}

func TestStaticDirAndMissing404(t *testing.T) {
	s, _ := testServer(t)
	for _, p := range []string{"/static/", "/static/css/", "/static/nope.css"} {
		rec := get(t, s, p)
		if rec.Code != 404 || !strings.Contains(rec.Body.String(), "<!doctype html>") {
			t.Errorf("%s = %d body %.120q, want templated 404", p, rec.Code, rec.Body.String())
		}
	}
}

func TestWriteErrorWithoutTemplates(t *testing.T) {
	s := New(config.Config{Location: time.UTC}, web.StaticFS(), nil, nil, nil, nil, nil, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), nil)
	rec := httptest.NewRecorder()
	s.writeError(rec, 404, "Not found", "nope")
	if rec.Code != 404 {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestRequestLogStructured(t *testing.T) {
	s, _ := newAuthServer(t)
	var buf bytes.Buffer
	s.logger = slog.New(slog.NewTextHandler(&buf, nil))
	get(t, s, "/health")
	out := buf.String()
	for _, want := range []string{"msg=request", "method=GET", "path=/health", "status=200", "level=INFO", "time="} {
		if !strings.Contains(out, want) {
			t.Errorf("log %q missing %q", out, want)
		}
	}
}
