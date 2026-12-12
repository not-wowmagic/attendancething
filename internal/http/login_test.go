package http

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	stdhttp "net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/config"
	"attendancething/internal/db"
	"attendancething/internal/migrate"
	"attendancething/internal/repo"
	"attendancething/web"
)

const loginTestPassword = "correct-test-password"

// seedLoginUser creates a user with a real argon2 hash of password.
func seedLoginUser(t *testing.T, store *repo.Store, username, role, password string, active bool) int64 {
	t.Helper()
	ctx := context.Background()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.CreateAdminUser(ctx, repo.AdminUser{
		Username: username, PasswordHash: hash, FullName: username,
		Role: role, Active: true, CreatedAt: authTestNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !active {
		user, err := store.GetAdminUserByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		user.Active = false
		if err := store.UpdateAdminUser(ctx, user); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func postForm(s *Server, path string, values url.Values, cookies ...*stdhttp.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(stdhttp.MethodPost, path, strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func loginCookies(t *testing.T, rec *httptest.ResponseRecorder) (session, csrf *stdhttp.Cookie) {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		switch c.Name {
		case sessionCookieName:
			session = c
		case csrfCookieName:
			csrf = c
		}
	}
	if session == nil || csrf == nil {
		t.Fatalf("missing admin cookies in %v (status %d)", rec.Header().Values("Set-Cookie"), rec.Code)
	}
	return session, csrf
}

func auditRows(t *testing.T, store *repo.Store, action string) []repo.AuditLog {
	t.Helper()
	rows, err := store.ListAudit(context.Background(), repo.AuditFilter{Action: action}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return rows // newest first
}

func TestLoginPageRenders(t *testing.T) {
	s, _ := newAuthServer(t)
	req := httptest.NewRequest(stdhttp.MethodGet, "/admin/login", nil)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("GET /admin/login = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Admin sign in", `name="username"`, `name="password"`, "Sign in"} {
		if !strings.Contains(body, want) {
			t.Errorf("login page missing %q", want)
		}
	}
}

func TestLoginSuccess(t *testing.T) {
	s, store := newAuthServer(t)
	userID := seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)
	rec := postForm(s, "/admin/login", url.Values{"username": {"admin"}, "password": {loginTestPassword}})
	if rec.Code != stdhttp.StatusSeeOther || rec.Header().Get("Location") != "/admin" {
		t.Fatalf("login = %d Location %q, want 303 /admin; body %.200q", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	session, csrf := loginCookies(t, rec)
	for _, c := range []*stdhttp.Cookie{session, csrf} {
		if !c.HttpOnly || c.SameSite != stdhttp.SameSiteStrictMode || c.Path != "/" || c.MaxAge != 43200 {
			t.Errorf("cookie %+v attrs wrong (HttpOnly/SameSite=Strict/Path=/ MaxAge=43200)", c)
		}
		if c.Secure {
			t.Error("Secure must be off when ATTENDANCE_SECURE_COOKIES is false")
		}
	}
	if session.Value == csrf.Value || len(session.Value) != 43 {
		t.Fatal("session/csrf tokens must be distinct 43-char values")
	}
	// Stored hashed at rest with a 12h expiry (Python app/security.py:46).
	row, err := store.GetLoginSessionByTokenHash(context.Background(), auth.Digest(session.Value), authTestNow)
	if err != nil {
		t.Fatal(err)
	}
	if row.TokenHash == session.Value || row.TokenHash != auth.Digest(session.Value) {
		t.Fatal("session must be stored as the token digest, never the raw token")
	}
	if row.CSRFTokenHash != auth.Digest(csrf.Value) || row.AdminUserID != userID {
		t.Fatalf("session row = %+v", row)
	}
	if !row.ExpiresAt.Equal(authTestNow.Add(auth.SessionLifetime)) {
		t.Fatalf("expires = %v, want %v", row.ExpiresAt, authTestNow.Add(auth.SessionLifetime))
	}
	rows := auditRows(t, store, "admin_login")
	if len(rows) != 1 || rows[0].Result != "success" || rows[0].AdminUserID == nil || *rows[0].AdminUserID != userID {
		t.Fatalf("audit rows = %+v, want one success for user %d", rows, userID)
	}
	if strings.Contains(rows[0].MetadataJSON, session.Value) {
		t.Fatal("audit metadata must never contain the raw token")
	}
}

func TestLoginSecureCookieFlag(t *testing.T) {
	s, store := newAuthServer(t)
	s.cfg.SecureCookies = true
	seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)
	rec := postForm(s, "/admin/login", url.Values{"username": {"admin"}, "password": {loginTestPassword}})
	if rec.Code != 303 {
		t.Fatalf("login = %d", rec.Code)
	}
	session, _ := loginCookies(t, rec)
	if !session.Secure {
		t.Fatal("Secure must be on when ATTENDANCE_SECURE_COOKIES is true")
	}
}

func TestLoginFailuresGeneric401(t *testing.T) {
	s, store := newAuthServer(t)
	seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)
	seedLoginUser(t, store, "inactive", auth.RoleViewer, loginTestPassword, false)
	cases := []struct{ name, username, password string }{
		{"wrong password", "admin", "wrong-password"},
		{"unknown user", "nosuchuser", "whatever-pass"},
		{"inactive user", "inactive", loginTestPassword},
	}
	for _, c := range cases {
		rec := postForm(s, "/admin/login", url.Values{"username": {c.username}, "password": {c.password}})
		if rec.Code != stdhttp.StatusUnauthorized {
			t.Errorf("%s: status = %d, want 401; body %.200q", c.name, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "Invalid username or password.") {
			t.Errorf("%s: body missing generic message %.200q", c.name, rec.Body.String())
		}
		if vals := rec.Header().Values("Set-Cookie"); len(vals) != 0 {
			t.Errorf("%s: failed login must set no cookies, got %v", c.name, vals)
		}
	}
	rows := auditRows(t, store, "admin_login")
	if len(rows) != 3 {
		t.Fatalf("rejected audit rows = %d, want 3", len(rows))
	}
	for _, row := range rows {
		if row.Result != "rejected" || row.AdminUserID != nil {
			t.Errorf("rejected row = %+v", row)
		}
	}
	// Python records the (raw) submitted username truncated to 80 runes.
	found := false
	for _, row := range rows {
		if strings.Contains(row.MetadataJSON, `"nosuchuser"`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("rejected audit metadata = %v, want username recorded (Python parity)", rows)
	}
}

func TestLoginTrimsUsernameAndMalformedHashFailsClosed(t *testing.T) {
	s, store := newAuthServer(t)
	seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)
	ctx := context.Background()
	_, err := store.CreateAdminUser(ctx, repo.AdminUser{
		Username: "broken", PasswordHash: "not-a-phc", FullName: "Broken",
		Role: auth.RoleViewer, Active: true, CreatedAt: authTestNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := postForm(s, "/admin/login", url.Values{"username": {"  admin  "}, "password": {loginTestPassword}})
	if rec.Code != 303 {
		t.Fatalf("trimmed username login = %d, want 303 (Python strip parity)", rec.Code)
	}
	rec = postForm(s, "/admin/login", url.Values{"username": {"broken"}, "password": {loginTestPassword}})
	if rec.Code != 401 {
		t.Fatalf("malformed stored hash login = %d, want generic 401 (fail closed)", rec.Code)
	}
}

func TestLogoutFlowCSRFAndInvalidation(t *testing.T) {
	s, store := newAuthServer(t)
	seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)
	rec := postForm(s, "/admin/login", url.Values{"username": {"admin"}, "password": {loginTestPassword}})
	session, csrf := loginCookies(t, rec)

	// Bad CSRF: 403 and the session survives.
	rec = postForm(s, "/admin/logout", url.Values{"csrf": {"bogus"}}, session, csrf)
	if rec.Code != 403 {
		t.Fatalf("logout bad csrf = %d, want 403", rec.Code)
	}
	if rec := serveMatrix(s, "GET", "/admin", session.Value); rec.Code != 200 {
		t.Fatalf("session must survive bad-csrf logout, matrix = %d", rec.Code)
	}
	// Missing CSRF: 403 as well.
	rec = postForm(s, "/admin/logout", url.Values{}, session, csrf)
	if rec.Code != 403 {
		t.Fatalf("logout missing csrf = %d, want 403", rec.Code)
	}

	// Valid logout: 303 to login, cookies cleared, session row deleted.
	rec = postForm(s, "/admin/logout", url.Values{"csrf": {csrf.Value}}, session, csrf)
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
		t.Fatalf("logout = %d Location %q, want 303 /admin/login", rec.Code, rec.Header().Get("Location"))
	}
	cleared := strings.Join(rec.Header().Values("Set-Cookie"), "\n")
	if !strings.Contains(cleared, "admin_session=") || !strings.Contains(cleared, "Max-Age=0") {
		t.Fatalf("logout must clear cookies, got %q", cleared)
	}
	if _, err := store.GetLoginSessionByTokenHash(context.Background(), auth.Digest(session.Value), authTestNow); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("old session must be dead server-side, err = %v", err)
	}
	if rec := serveMatrix(s, "GET", "/admin", session.Value); rec.Code != 303 {
		t.Fatalf("replayed old cookie = %d, want 303 to login", rec.Code)
	}
	rows := auditRows(t, store, "admin_logout")
	if len(rows) != 1 || rows[0].Result != "success" {
		t.Fatalf("logout audit = %+v, want one success", rows)
	}
}

func TestLogoutAnonymousRedirectsNot403(t *testing.T) {
	s, _ := newAuthServer(t)
	rec := postForm(s, "/admin/logout", url.Values{"csrf": {"anything"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
		t.Fatalf("anonymous logout = %d Location %q, want 303 /admin/login (Python parity)", rec.Code, rec.Header().Get("Location"))
	}
}

func TestCSRFRotationOnLogin(t *testing.T) {
	s, store := newAuthServer(t)
	seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)
	rec1 := postForm(s, "/admin/login", url.Values{"username": {"admin"}, "password": {loginTestPassword}})
	session1, csrf1 := loginCookies(t, rec1)
	rec2 := postForm(s, "/admin/login", url.Values{"username": {"admin"}, "password": {loginTestPassword}})
	session2, csrf2 := loginCookies(t, rec2)
	if session1.Value == session2.Value || csrf1.Value == csrf2.Value {
		t.Fatal("re-login must rotate session and CSRF tokens")
	}
	// Stale (pre-rotation) CSRF against the new session is rejected.
	rec := postForm(s, "/admin/logout", url.Values{"csrf": {csrf1.Value}}, session2, csrf2)
	if rec.Code != 403 {
		t.Fatalf("stale csrf logout = %d, want 403", rec.Code)
	}
	rec = postForm(s, "/admin/logout", url.Values{"csrf": {csrf2.Value}}, session2, csrf2)
	if rec.Code != 303 {
		t.Fatalf("rotated csrf logout = %d, want 303", rec.Code)
	}
}

func TestLoginRateLimitAndWindowExpiry(t *testing.T) {
	s, store := newAuthServer(t)
	clock := authTestNow
	s.now = func() time.Time { return clock }
	seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)

	for i := 1; i <= auth.MaxLoginFailures; i++ {
		rec := postForm(s, "/admin/login", url.Values{"username": {"admin"}, "password": {"wrong-password"}})
		if rec.Code != 401 {
			t.Fatalf("failure %d = %d, want generic 401", i, rec.Code)
		}
	}
	// 6th attempt: even the correct password gets the generic 401.
	rec := postForm(s, "/admin/login", url.Values{"username": {"admin"}, "password": {loginTestPassword}})
	if rec.Code != 401 || !strings.Contains(rec.Body.String(), "Invalid username or password.") {
		t.Fatalf("rate-limited attempt = %d body %.120q, want generic 401", rec.Code, rec.Body.String())
	}
	rows := auditRows(t, store, "rate_limit_triggered")
	if len(rows) != 1 || rows[0].Result != "rejected" || !strings.Contains(rows[0].MetadataJSON, `"scope":"admin_login"`) {
		t.Fatalf("rate-limit audit = %+v, want one rejected admin_login-scoped row", rows)
	}
	// A different IP is a different key: correct login works immediately.
	req := httptest.NewRequest(stdhttp.MethodPost, "/admin/login",
		strings.NewReader(url.Values{"username": {"admin"}, "password": {loginTestPassword}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "10.0.0.99:1234"
	rec2 := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec2, req)
	if rec2.Code != 303 {
		t.Fatalf("other-IP login = %d, want 303 (limiter is per username+IP)", rec2.Code)
	}
	// After the window passes the original key is free again. Seeded
	// expiry used the fixed clock; move both clocks together.
	clock = authTestNow.Add(auth.LoginFailureWindow + time.Second)
	rec = postForm(s, "/admin/login", url.Values{"username": {"admin"}, "password": {loginTestPassword}})
	if rec.Code != 303 {
		t.Fatalf("post-window login = %d, want 303", rec.Code)
	}
}

func TestSuccessfulLoginResetsLimiter(t *testing.T) {
	s, store := newAuthServer(t)
	seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)
	wrong := url.Values{"username": {"admin"}, "password": {"wrong-password"}}
	for i := 0; i < 4; i++ {
		if rec := postForm(s, "/admin/login", wrong); rec.Code != 401 {
			t.Fatalf("failure %d = %d, want 401", i+1, rec.Code)
		}
	}
	if rec := postForm(s, "/admin/login", url.Values{"username": {"admin"}, "password": {loginTestPassword}}); rec.Code != 303 {
		t.Fatalf("correct login after 4 failures = %d, want 303", rec.Code)
	}
	for i := 0; i < 4; i++ {
		postForm(s, "/admin/login", wrong)
	}
	if rec := postForm(s, "/admin/login", url.Values{"username": {"admin"}, "password": {loginTestPassword}}); rec.Code != 303 {
		t.Fatalf("success must reset the failure count; got %d, want 303", rec.Code)
	}
}

func TestLoginConcurrentBurstIsRateLimitedAtomically(t *testing.T) {
	s, store := newAuthServer(t)
	seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)
	const burst = 12
	start := make(chan struct{})
	codes := make(chan int, burst)
	var wg sync.WaitGroup
	for i := 0; i < burst; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			req := httptest.NewRequest(stdhttp.MethodPost, "/admin/login",
				strings.NewReader(url.Values{"username": {"admin"}, "password": {"wrong-password"}}.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			rec := httptest.NewRecorder()
			s.Handler().ServeHTTP(rec, req)
			codes <- rec.Code
		}()
	}
	close(start)
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != 401 {
			t.Fatalf("burst attempt = %d, want generic 401", code)
		}
	}
	// Exactly MaxLoginFailures attempts may reach password verification
	// (admin_login/rejected audits); the rest are denied at reserve time
	// (rate_limit_triggered audits) — never more than the budget verifies.
	if rows := auditRows(t, store, "admin_login"); len(rows) != auth.MaxLoginFailures {
		t.Fatalf("verified-failure audits = %d, want %d (burst must not exceed the budget)", len(rows), auth.MaxLoginFailures)
	}
	if rows := auditRows(t, store, "rate_limit_triggered"); len(rows) != burst-auth.MaxLoginFailures {
		t.Fatalf("rate-limit audits = %d, want %d", len(rows), burst-auth.MaxLoginFailures)
	}
}

func TestLoginCredentialsInQueryRejected(t *testing.T) {
	s, store := newAuthServer(t)
	seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)
	// Credentials in the URL query must not authenticate (body-only POST
	// form parsing, Python Form(...) parity).
	target := "/admin/login?" + url.Values{"username": {"admin"}, "password": {loginTestPassword}}.Encode()
	req := httptest.NewRequest(stdhttp.MethodPost, target, strings.NewReader(""))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("query-credentials login = %d, want generic 401 (body-only form)", rec.Code)
	}
	if vals := rec.Header().Values("Set-Cookie"); len(vals) != 0 {
		t.Fatalf("query-credentials login set cookies %v, want none", vals)
	}
}

func TestLogoutCSRFInQueryRejected(t *testing.T) {
	s, store := newAuthServer(t)
	seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)
	rec := postForm(s, "/admin/login", url.Values{"username": {"admin"}, "password": {loginTestPassword}})
	session, csrf := loginCookies(t, rec)
	// Valid CSRF in the query (not the body) must not pass.
	req := httptest.NewRequest(stdhttp.MethodPost, "/admin/logout?csrf="+url.QueryEscape(csrf.Value), strings.NewReader(""))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(session)
	req.AddCookie(csrf)
	rec2 := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec2, req)
	if rec2.Code != 403 {
		t.Fatalf("query-csrf logout = %d, want 403 (body-only form)", rec2.Code)
	}
	if rec := serveMatrix(s, "GET", "/admin", session.Value); rec.Code != 200 {
		t.Fatalf("session must survive query-csrf logout, matrix = %d", rec.Code)
	}
}

// serverForDB builds a Server + Store over an already-open, already-
// migrated DB handle (the caller retains/closes sqldb as the test needs).
func serverForDB(t *testing.T, sqldb *sql.DB) (*Server, *repo.Store) {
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
	store := repo.New(sqldb)
	s := New(config.Config{Location: time.UTC}, web.StaticFS(), tmpl, loginTmpl, attTmpl, resultTmpl,
		testAdminTemplates(t), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), store)
	s.now = func() time.Time { return authTestNow }
	return s, store
}

func TestLogoutDeleteFailureWritesNoSuccessAudit(t *testing.T) {
	// Build a server retaining the *sql.DB so a trigger can make session
	// deletion fail while audit appends would succeed.
	sqldb, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqldb.Close() })
	if err := migrate.Apply(context.Background(), sqldb); err != nil {
		t.Fatal(err)
	}
	s, store := serverForDB(t, sqldb)
	seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)
	rec := postForm(s, "/admin/login", url.Values{"username": {"admin"}, "password": {loginTestPassword}})
	session, csrf := loginCookies(t, rec)
	if _, err := sqldb.Exec(`CREATE TRIGGER fail_session_delete BEFORE DELETE ON login_sessions
		BEGIN SELECT RAISE(ABORT, 'delete blocked'); END;`); err != nil {
		t.Fatal(err)
	}
	rec = postForm(s, "/admin/logout", url.Values{"csrf": {csrf.Value}}, session, csrf)
	if rec.Code != 500 {
		t.Fatalf("logout with failing delete = %d, want 500", rec.Code)
	}
	if rows := auditRows(t, store, "admin_logout"); len(rows) != 0 {
		t.Fatalf("failed delete must not persist a success audit, got %+v", rows)
	}
}

func TestLoginErrorBranches(t *testing.T) {
	// Nil store: login fails closed with the templated 500.
	noStore, _ := testServer(t)
	rec := postForm(noStore, "/admin/login", url.Values{"username": {"admin"}, "password": {"x"}})
	if rec.Code != 500 {
		t.Fatalf("nil-store login = %d, want 500", rec.Code)
	}
	// Nil login template: page render falls back to the templated 500.
	s, store := newAuthServer(t)
	seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)
	s.loginTmpl = nil
	req := httptest.NewRequest(stdhttp.MethodGet, "/admin/login", nil)
	rec2 := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec2, req)
	if rec2.Code != 500 {
		t.Fatalf("nil login template = %d, want 500", rec2.Code)
	}
}

func TestLoginClosedDB500(t *testing.T) {
	sqldb, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.Apply(context.Background(), sqldb); err != nil {
		t.Fatal(err)
	}
	s, _ := serverForDB(t, sqldb)
	_ = sqldb.Close() // every lookup now errors (not ErrNoRows)
	// Internal errors must not consume limiter budget: every attempt
	// stays a 500 (never flips to the limited 401), however many times
	// it is retried.
	for i := 1; i <= auth.MaxLoginFailures+1; i++ {
		rec := postForm(s, "/admin/login", url.Values{"username": {"admin"}, "password": {loginTestPassword}})
		if rec.Code != 500 {
			t.Fatalf("closed-DB login attempt %d = %d, want templated 500 (reservation must be withdrawn on internal error)", i, rec.Code)
		}
	}
}

func TestLogoutHandlerDirectBranches(t *testing.T) {
	s, store := newAuthServer(t)
	// No session in context (middleware bypassed): defensive 303.
	req := httptest.NewRequest(stdhttp.MethodPost, "/admin/logout", nil)
	rec := httptest.NewRecorder()
	s.logoutPost(rec, req)
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
		t.Fatalf("context-less logout = %d %q, want 303 /admin/login", rec.Code, rec.Header().Get("Location"))
	}
	// Session row already gone (ErrNotFound on delete): still 303 + clear.
	userID := seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)
	ctx := context.WithValue(context.Background(), userContextKey, repo.AdminUser{ID: userID, Username: "admin", Role: auth.RoleSuperAdmin, Active: true})
	ctx = context.WithValue(ctx, sessionContextKey, repo.LoginSession{ID: 9999, CSRFTokenHash: auth.Digest("csrf-token")})
	req2 := httptest.NewRequest(stdhttp.MethodPost, "/admin/logout", strings.NewReader(url.Values{"csrf": {"csrf-token"}}.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req2 = req2.WithContext(ctx)
	rec2 := httptest.NewRecorder()
	s.logoutPost(rec2, req2)
	if rec2.Code != 303 || rec2.Header().Get("Location") != "/admin/login" {
		t.Fatalf("stale-row logout = %d %q, want 303 /admin/login", rec2.Code, rec2.Header().Get("Location"))
	}
}

func TestLongUsernameAuditTruncationAndOddRemoteAddr(t *testing.T) {
	s, store := newAuthServer(t)
	long := strings.Repeat("u", 100)
	req := httptest.NewRequest(stdhttp.MethodPost, "/admin/login",
		strings.NewReader(url.Values{"username": {long}, "password": {"x"}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "no-port-addr" // clientIP fallback branch
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("long-username login = %d, want 401", rec.Code)
	}
	rows := auditRows(t, store, "admin_login")
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	var meta struct{ Username string }
	if err := json.Unmarshal([]byte(rows[0].MetadataJSON), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Username != strings.Repeat("u", 80) {
		t.Fatalf("audit username = %d runes, want truncated to 80 (Python parity)", len([]rune(meta.Username)))
	}
	if rows[0].IPAddress != "no-port-addr" {
		t.Fatalf("audit ip = %q, want the fallback remote addr", rows[0].IPAddress)
	}
}

// closedDBServer builds a Server whose DB is already closed, so every
// store call errors (audit/session error branches).
func closedDBServer(t *testing.T) *Server {
	t.Helper()
	sqldb, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := migrate.Apply(context.Background(), sqldb); err != nil {
		t.Fatal(err)
	}
	s, _ := serverForDB(t, sqldb)
	_ = sqldb.Close()
	return s
}

func TestSessionLoadAndLogoutAuditErrorBranches(t *testing.T) {
	s := closedDBServer(t)
	// Session load hits a DB error: anonymous (dummy sees no user), no panic.
	req := httptest.NewRequest(stdhttp.MethodGet, "/admin", nil)
	req.AddCookie(&stdhttp.Cookie{Name: sessionCookieName, Value: "anything"})
	rec := httptest.NewRecorder()
	s.SessionAuth(stdhttp.HandlerFunc(dummyHandler)).ServeHTTP(rec, req)
	if rec.Code != stdhttp.StatusTeapot {
		t.Fatalf("closed-DB session load = %d, want anonymous dummy (418)", rec.Code)
	}
	// Logout with a fabricated session over a closed DB: audit append
	// fails (logged), the delete then fails and the handler 500s.
	ctx := context.WithValue(context.Background(), userContextKey, repo.AdminUser{ID: 1, Username: "admin", Role: auth.RoleSuperAdmin, Active: true})
	ctx = context.WithValue(ctx, sessionContextKey, repo.LoginSession{ID: 7, CSRFTokenHash: auth.Digest("csrf-token")})
	req2 := httptest.NewRequest(stdhttp.MethodPost, "/admin/logout", strings.NewReader(url.Values{"csrf": {"csrf-token"}}.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req2 = req2.WithContext(ctx)
	rec2 := httptest.NewRecorder()
	s.logoutPost(rec2, req2)
	if rec2.Code != 500 {
		t.Fatalf("closed-DB logout = %d, want 500", rec2.Code)
	}
}

func TestLoginTimingBudget(t *testing.T) {
	s, store := newAuthServer(t)
	seedLoginUser(t, store, "admin", auth.RoleSuperAdmin, loginTestPassword, true)
	measure := func(values url.Values) time.Duration {
		start := time.Now()
		postForm(s, "/admin/login", values)
		return time.Since(start)
	}
	var wrong []time.Duration
	for i := 0; i < auth.MaxLoginFailures; i++ { // 5 attempts stay under the limiter trip for the 6th
		wrong = append(wrong, measure(url.Values{"username": {"admin"}, "password": {"wrong-password"}}))
	}
	var unknown []time.Duration
	for i := 0; i < 3; i++ {
		unknown = append(unknown, measure(url.Values{"username": {"nosuchuser"}, "password": {"whatever-pass"}}))
	}
	for _, d := range append(wrong, unknown...) {
		if d >= 500*time.Millisecond {
			t.Fatalf("login verify path %v >= 500ms budget (wrong=%v unknown=%v)", d, wrong, unknown)
		}
	}
	sort.Slice(wrong, func(i, j int) bool { return wrong[i] < wrong[j] })
	t.Logf("login timing: wrong-password median=%v all=%v; unknown-user dummy all=%v", wrong[len(wrong)/2], wrong, unknown)
}
