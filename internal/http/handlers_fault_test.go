package http

import (
	"bytes"
	"context"
	"log/slog"
	stdhttp "net/http"
	"net/http/httptest"
	"net/url"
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

// newNilStoreServer builds a Server with no database (handlers must 500
// cleanly, never panic) and no admin templates unless asked.
func newFaultServer(t *testing.T, store *repo.Store, withTemplates bool) *Server {
	t.Helper()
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
	var admin *web.AdminPages
	if withTemplates {
		admin = testAdminTemplates(t)
	}
	s := New(config.Config{Location: authTestNow.Location()}, web.StaticFS(), tmpl, loginTmpl, attTmpl, resultTmpl,
		admin, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), store)
	s.now = func() time.Time { return authTestNow }
	return s
}

// faultRequest builds a form POST request with an injected admin context
// (the handlers under test read it directly; routing/middleware behavior
// is covered by the role-matrix tests).
func faultRequest(path string, form url.Values, user repo.AdminUser, session repo.LoginSession) *stdhttp.Request {
	req := httptest.NewRequest(stdhttp.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	ctx := context.WithValue(req.Context(), userContextKey, user)
	ctx = context.WithValue(ctx, sessionContextKey, session)
	return req.WithContext(ctx)
}

// fakeAdminContext is a caller/session pair whose CSRF token is "csrf".
func fakeAdminContext() (repo.AdminUser, repo.LoginSession) {
	return repo.AdminUser{ID: 7, Username: "admin", Role: auth.RoleSuperAdmin, Active: true},
		repo.LoginSession{ID: 9, CSRFTokenHash: auth.Digest("csrf"), AdminUserID: 7}
}

func TestNewHandlersNilStore500(t *testing.T) {
	s := newFaultServer(t, nil, true)
	user, session := fakeAdminContext()
	gets := []struct {
		name string
		fn   func(*Server, stdhttp.ResponseWriter, *stdhttp.Request)
		path string
	}{
		{"csvReport", (*Server).csvReport, "/admin/events/1/report.csv"},
		{"pdfReport", (*Server).pdfReport, "/admin/events/1/report.pdf"},
		{"eventQR", (*Server).eventQR, "/admin/events/1/qr.png"},
		{"eventPoster", (*Server).eventPoster, "/admin/events/1/poster"},
		{"attendanceCheckout", (*Server).attendanceCheckout, "/attendance/checkout"},
		{"sessionsPage", (*Server).sessionsPage, "/admin/sessions"},
		{"usersPage", (*Server).usersPage, "/admin/users"},
		{"auditPage", (*Server).auditPage, "/admin/audit"},
	}
	for _, tc := range gets {
		req := httptest.NewRequest(stdhttp.MethodGet, tc.path, nil)
		req.SetPathValue("id", "1")
		rec := httptest.NewRecorder()
		tc.fn(s, rec, req)
		if rec.Code != 500 {
			t.Errorf("nil-store %s = %d, want 500", tc.name, rec.Code)
		}
	}
	posts := []struct {
		name string
		fn   func(*Server, stdhttp.ResponseWriter, *stdhttp.Request)
		path string
		form url.Values
	}{
		{"sessionOverride", (*Server).sessionOverride, "/admin/sessions/1/override", url.Values{"csrf": {"csrf"}, "reason": {"verified shared device"}}},
		{"createUser", (*Server).createUser, "/admin/users", url.Values{"csrf": {"csrf"}, "username": {"x"}, "full_name": {"X"}, "role": {"viewer"}, "password": {"password-12345"}}},
		{"toggleUserActive", (*Server).toggleUserActive, "/admin/users/1/toggle-active", url.Values{"csrf": {"csrf"}}},
		{"adminPasswordReset", (*Server).adminPasswordReset, "/admin/users/1/password-reset", url.Values{"csrf": {"csrf"}, "password": {"password-12345"}}},
		{"accountPasswordPost", (*Server).accountPasswordPost, "/admin/account/password", url.Values{"csrf": {"csrf"}}},
		{"backup", (*Server).backup, "/admin/backup", url.Values{"csrf": {"csrf"}}},
	}
	for _, tc := range posts {
		req := faultRequest(tc.path, tc.form, user, session)
		req.SetPathValue("id", "1")
		rec := httptest.NewRecorder()
		tc.fn(s, rec, req)
		if rec.Code != 500 {
			t.Errorf("nil-store %s = %d, want 500", tc.name, rec.Code)
		}
	}
	// Missing admin templates render the templated 500 (account page).
	bare := newFaultServer(t, nil, false)
	req := httptest.NewRequest(stdhttp.MethodGet, "/admin/account/password", nil)
	ctx := context.WithValue(req.Context(), userContextKey, user)
	ctx = context.WithValue(ctx, sessionContextKey, session)
	rec := httptest.NewRecorder()
	bare.accountPasswordPage(rec, req.WithContext(ctx))
	if rec.Code != 500 {
		t.Errorf("account page without templates = %d, want 500", rec.Code)
	}
}

func TestNewHandlersClosedDB500(t *testing.T) {
	sqldb, err := db.Open(filepath.Join(t.TempDir(), "closed.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.Apply(context.Background(), sqldb); err != nil {
		t.Fatal(err)
	}
	store := repo.New(sqldb)
	if err := sqldb.Close(); err != nil {
		t.Fatal(err)
	}
	s := newFaultServer(t, store, true)
	user, session := fakeAdminContext()
	hash, err := auth.HashPassword("current-password-1")
	if err != nil {
		t.Fatal(err)
	}
	user.PasswordHash = hash

	gets := []struct {
		name string
		fn   func(*Server, stdhttp.ResponseWriter, *stdhttp.Request)
		path string
	}{
		{"csvReport", (*Server).csvReport, "/admin/events/1/report.csv"},
		{"pdfReport", (*Server).pdfReport, "/admin/events/1/report.pdf"},
		{"eventQR", (*Server).eventQR, "/admin/events/1/qr.png"},
		{"eventPoster", (*Server).eventPoster, "/admin/events/1/poster"},
		{"attendanceCheckout", (*Server).attendanceCheckout, "/attendance/checkout"},
		{"sessionsPage", (*Server).sessionsPage, "/admin/sessions"},
		{"usersPage", (*Server).usersPage, "/admin/users"},
		{"auditPage", (*Server).auditPage, "/admin/audit"},
	}
	for _, tc := range gets {
		req := httptest.NewRequest(stdhttp.MethodGet, tc.path, nil)
		req.SetPathValue("id", "1")
		rec := httptest.NewRecorder()
		tc.fn(s, rec, req)
		if rec.Code != 500 {
			t.Errorf("closed-db %s = %d, want 500", tc.name, rec.Code)
		}
	}
	posts := []struct {
		name string
		fn   func(*Server, stdhttp.ResponseWriter, *stdhttp.Request)
		path string
		form url.Values
	}{
		{"sessionOverride", (*Server).sessionOverride, "/admin/sessions/1/override", url.Values{"csrf": {"csrf"}, "reason": {"verified shared device"}}},
		{"toggleUserActive", (*Server).toggleUserActive, "/admin/users/1/toggle-active", url.Values{"csrf": {"csrf"}}},
		{"adminPasswordReset", (*Server).adminPasswordReset, "/admin/users/1/password-reset", url.Values{"csrf": {"csrf"}, "password": {"password-12345"}}},
		{"accountPasswordPost", (*Server).accountPasswordPost, "/admin/account/password", url.Values{
			"csrf": {"csrf"}, "current_password": {"current-password-1"},
			"new_password": {"new-password-123"}, "confirm_password": {"new-password-123"},
		}},
	}
	for _, tc := range posts {
		req := faultRequest(tc.path, tc.form, user, session)
		req.SetPathValue("id", "1")
		rec := httptest.NewRecorder()
		tc.fn(s, rec, req)
		if rec.Code != 500 {
			t.Errorf("closed-db %s = %d, want 500", tc.name, rec.Code)
		}
	}
}
