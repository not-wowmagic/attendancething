package http

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"log/slog"
	stdhttp "net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strconv"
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

var authTestNow = time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)

// routeMinimums mirrors the PR-01 #5 role matrix: each admin route's
// minimum role as enforced by admin_context in app/main.py (file:line in
// the trailing comment). Handlers land PR-05..08 and re-test per #57/#75.
var routeMinimums = []struct {
	method, path, minimum string
}{
	{"GET", "/admin", "viewer"},                                      // app/main.py:207
	{"GET", "/admin/dashboard.json", "viewer"},                       // app/main.py:214
	{"GET", "/admin/events/1/report.csv", "viewer"},                  // app/main.py:390
	{"GET", "/admin/events/1/report.pdf", "viewer"},                  // app/main.py:405
	{"GET", "/admin/students", "attendance_staff"},                   // app/main.py:311
	{"GET", "/admin/students/1/edit", "attendance_staff"},            // new route (PR-07 §9)
	{"POST", "/admin/students/1/edit", "attendance_staff"},           // new route (PR-07 §9)
	{"GET", "/admin/students/1/pin", "event_admin"},                  // new route (PR-07 §9)
	{"GET", "/admin/students/import/errors", "attendance_staff"},     // new route (PR-07 §9)
	{"GET", "/admin/students/import/result", "event_admin"},          // new route (PR-07 §9)
	{"GET", "/admin/events", "event_admin"},                          // app/main.py:228
	{"GET", "/admin/events/1", "event_admin"},                        // new route (PR-06 §9)
	{"GET", "/admin/events/1/qr.png", "event_admin"},                 // new route (PR-09 §9)
	{"GET", "/admin/events/1/poster", "event_admin"},                 // new route (PR-09 §9)
	{"GET", "/admin/events/1/edit", "event_admin"},                   // new route (PR-06 §9)
	{"POST", "/admin/events/1/edit", "event_admin"},                  // new route (PR-06 §9)
	{"GET", "/admin/sessions", "event_admin"},                        // app/main.py:456
	{"GET", "/admin/users", "super_admin"},                           // app/main.py:482
	{"GET", "/admin/audit", "super_admin"},                           // app/main.py:508
	{"POST", "/admin/logout", "viewer"},                              // app/main.py:178
	{"POST", "/admin/events", "event_admin"},                         // app/main.py:240
	{"POST", "/admin/events/1/assign-all", "event_admin"},            // app/main.py:265
	{"POST", "/admin/events/1/rotate-code", "event_admin"},           // app/main.py:276
	{"POST", "/admin/events/1/close", "event_admin"},                 // app/main.py:296
	{"POST", "/admin/students/import", "event_admin"},                // app/main.py:322
	{"POST", "/admin/students/1/regenerate-pin", "event_admin"},      // app/main.py:350
	{"POST", "/admin/manual-attendance", "attendance_staff"},         // app/main.py:365
	{"POST", "/admin/backup", "event_admin"},                         // app/main.py:446
	{"POST", "/admin/sessions/1/override", "event_admin"},            // app/main.py:465
	{"POST", "/admin/users", "super_admin"},                          // app/main.py:490
	{"POST", "/admin/users/1/toggle-active", "super_admin"},          // new route (PR-08 §9)
	{"POST", "/admin/users/1/password-reset", "super_admin"},         // new route (PR-08 §9)
	{"GET", "/admin/account/password", "viewer"},                     // new route (PR-08 §9)
	{"POST", "/admin/account/password", "viewer"},                    // new route (PR-08 §9)
	{"GET", "/admin/events/1/bulk-assign", "event_admin"},            // new route (PR-10 §9)
	{"POST", "/admin/events/1/bulk-assign", "event_admin"},           // new route (PR-10 §9)
	{"POST", "/admin/events/1/bulk-assign/apply", "event_admin"},     // new route (PR-10 §9)
	{"POST", "/admin/events/1/participants/1/remove", "event_admin"}, // new route (PR-10 §9)
	{"GET", "/admin/backups", "event_admin"},                         // new route (PR-10 §9)
	{"GET", "/admin/backups/1/download", "event_admin"},              // new route (PR-10 §9)
	{"POST", "/admin/backups/1/verify", "event_admin"},               // new route (PR-10 §9)
	{"GET", "/admin/maintenance/prune-preview", "super_admin"},       // new route (PR-10 §9)
}

var matrixRoles = []struct{ username, role string }{
	{"viewer", auth.RoleViewer},
	{"staff", auth.RoleStaff},
	{"eventadmin", auth.RoleEventAdmin},
	{"admin", auth.RoleSuperAdmin},
}

// testAdminTemplates parses the admin page sets for a test server.
func testAdminTemplates(t *testing.T) *web.AdminPages {
	t.Helper()
	pages, err := web.AdminTemplates()
	if err != nil {
		t.Fatalf("AdminTemplates: %v", err)
	}
	return pages
}

// newAuthServer builds a Server over a fresh migrated DB at a fixed clock.
func newAuthServer(t *testing.T) (*Server, *repo.Store) {
	t.Helper()
	sqldb, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqldb.Close() })
	if err := migrate.Apply(context.Background(), sqldb); err != nil {
		t.Fatal(err)
	}
	store := repo.New(sqldb)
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
	s := New(config.Config{Location: time.UTC}, web.StaticFS(), tmpl, loginTmpl, attTmpl, resultTmpl,
		testAdminTemplates(t), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), store)
	s.now = func() time.Time { return authTestNow }
	return s, store
}

// seedSessionUser creates a user plus a login session for rawToken.
func seedSessionUser(t *testing.T, store *repo.Store, username, role string, active bool, rawToken string, expiresAt time.Time) {
	t.Helper()
	ctx := context.Background()
	id, err := store.CreateAdminUser(ctx, repo.AdminUser{
		Username: username, PasswordHash: "unused-hash", FullName: username,
		Role: role, Active: active, CreatedAt: authTestNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !active {
		// Repo create always activates (Python default=True); deactivate
		// through the update path like the real admin UI flow would.
		user, err := store.GetAdminUserByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		user.Active = false
		if err := store.UpdateAdminUser(ctx, user); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.CreateLoginSession(ctx, repo.LoginSession{
		TokenHash: auth.Digest(rawToken), CSRFTokenHash: auth.Digest("csrf-for-" + rawToken),
		AdminUserID: id, ExpiresAt: expiresAt, CreatedAt: authTestNow,
	}); err != nil {
		t.Fatal(err)
	}
}

func dummyHandler(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	user, _, ok := adminFromContext(r)
	if !ok {
		stdhttp.Error(w, "anonymous", stdhttp.StatusTeapot)
		return
	}
	_, _ = w.Write([]byte("ok:" + user.Username))
}

func matrixMux(s *Server) *stdhttp.ServeMux {
	mux := stdhttp.NewServeMux()
	for _, rt := range routeMinimums {
		mux.Handle(rt.method+" "+rt.path, s.SessionAuth(s.RequireRole(rt.minimum, stdhttp.HandlerFunc(dummyHandler))))
	}
	return mux
}

func serveMatrix(s *Server, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if token != "" {
		req.AddCookie(&stdhttp.Cookie{Name: sessionCookieName, Value: token})
	}
	rec := httptest.NewRecorder()
	matrixMux(s).ServeHTTP(rec, req)
	return rec
}

// TestRouteMinimumsCoverEveryAdminRoute keeps the role matrix honest as the
// router grows: it parses server.go's route registrations and fails when a
// protected /admin route has no routeMinimums entry (the matrix is only as
// good as its list). /admin/login is the one public admin path.
func TestRouteMinimumsCoverEveryAdminRoute(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "server.go", nil, 0)
	if err != nil {
		t.Fatalf("parse server.go: %v", err)
	}
	registered := map[string]bool{}
	normalize := func(p string) string {
		return regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(p, "1")
	}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || (sel.Sel.Name != "Handle" && sel.Sel.Name != "HandleFunc") {
			return true
		}
		if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "mux" {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			// Non-literal patterns exist (the probe loop builds "GET "+p);
			// admin routes are registered as literals or not at all.
			return true
		}
		pattern, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatalf("unquote %s: %v", lit.Value, err)
		}
		if method, path, ok := strings.Cut(pattern, " "); ok && strings.HasPrefix(path, "/admin") && path != "/admin/login" {
			registered[method+" "+normalize(path)] = true
		}
		return true
	})
	if len(registered) < 40 {
		t.Fatalf("parsed only %d protected admin routes; the parser or the router shape changed", len(registered))
	}
	covered := map[string]bool{}
	for _, rt := range routeMinimums {
		covered[rt.method+" "+normalize(rt.path)] = true
	}
	for pattern := range registered {
		if !covered[pattern] {
			t.Errorf("%s is registered but missing from routeMinimums (add its minimum role)", pattern)
		}
	}
	for pattern := range covered {
		if !registered[pattern] {
			t.Errorf("routeMinimums lists %s but server.go does not register it", pattern)
		}
	}
}

func TestRoleMatrix(t *testing.T) {
	s, store := newAuthServer(t)
	tokens := map[string]string{}
	for _, r := range matrixRoles {
		raw := "token-" + r.username
		seedSessionUser(t, store, r.username, r.role, true, raw, authTestNow.Add(auth.SessionLifetime))
		tokens[r.role] = raw
	}
	for _, rt := range routeMinimums {
		for _, r := range matrixRoles {
			rec := serveMatrix(s, rt.method, rt.path, tokens[r.role])
			if auth.RoleLevel(r.role) >= auth.RoleLevel(rt.minimum) {
				if rec.Code != 200 || rec.Body.String() != "ok:"+r.username {
					t.Errorf("%s %s as %s = %d %q, want 200 ok:%s", rt.method, rt.path, r.role, rec.Code, rec.Body.String(), r.username)
				}
			} else {
				// Python parity: insufficient role is a 303 to login, never 403.
				if rec.Code != stdhttp.StatusSeeOther || rec.Header().Get("Location") != "/admin/login" {
					t.Errorf("%s %s as %s = %d Location %q, want 303 /admin/login", rt.method, rt.path, r.role, rec.Code, rec.Header().Get("Location"))
				}
			}
		}
		rec := serveMatrix(s, rt.method, rt.path, "")
		if rec.Code != stdhttp.StatusSeeOther || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("anonymous %s %s = %d Location %q, want 303 /admin/login", rt.method, rt.path, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestExpiredInactiveAndUnknownSessionsRedirect(t *testing.T) {
	s, store := newAuthServer(t)
	seedSessionUser(t, store, "admin", auth.RoleSuperAdmin, true, "expired-token", authTestNow.Add(-time.Minute))
	seedSessionUser(t, store, "ghost", auth.RoleSuperAdmin, false, "inactive-token", authTestNow.Add(auth.SessionLifetime))
	for _, token := range []string{"expired-token", "inactive-token", "nosuchtoken"} {
		rec := serveMatrix(s, "GET", "/admin", token)
		if rec.Code != stdhttp.StatusSeeOther || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("token %q = %d Location %q, want 303 /admin/login", token, rec.Code, rec.Header().Get("Location"))
		}
	}
	// Boundary: a session expiring exactly now is dead (expires_at > now).
	seedSessionUser(t, store, "edge", auth.RoleViewer, true, "edge-token", authTestNow)
	rec := serveMatrix(s, "GET", "/admin", "edge-token")
	if rec.Code != stdhttp.StatusSeeOther {
		t.Errorf("at-expiry token = %d, want 303", rec.Code)
	}
}
