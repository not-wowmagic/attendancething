package http

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Security headers (implemented in PR-02, server.go securityHeaders) must
// be present with exact values on every route class, including the login
// page, redirects, and templated error pages.
func TestSecurityHeadersExactOnRoutes(t *testing.T) {
	s, _ := newAuthServer(t)
	cases := []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
	}{
		{"health", "GET", "/health", "", 200},
		{"login page", "GET", "/admin/login", "", 200},
		{"not found", "GET", "/bogus", "", 404},
		{"login failure", "POST", "/admin/login",
			url.Values{"username": {"nosuch"}, "password": {"x"}}.Encode(), 401},
		{"logout redirect", "POST", "/admin/logout", "csrf=x", 303},
		{"static", "GET", "/static/css/app.css", "", 200},
	}
	for _, c := range cases {
		var body *strings.Reader
		if c.body != "" {
			body = strings.NewReader(c.body)
		} else {
			body = strings.NewReader("")
		}
		req := httptest.NewRequest(c.method, c.path, body)
		if c.body != "" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != c.wantStatus {
			t.Errorf("%s: status = %d, want %d", c.name, rec.Code, c.wantStatus)
			continue
		}
		h := rec.Header()
		if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options = %q, want nosniff", c.name, got)
		}
		if got := h.Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("%s: X-Frame-Options = %q, want DENY", c.name, got)
		}
		if got := h.Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s: Referrer-Policy = %q, want no-referrer", c.name, got)
		}
		wantCSP := "default-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'"
		if got := h.Get("Content-Security-Policy"); got != wantCSP {
			t.Errorf("%s: Content-Security-Policy = %q, want %q", c.name, got, wantCSP)
		}
	}
}
