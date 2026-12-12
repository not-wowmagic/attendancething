package http

import (
	"context"
	"database/sql"
	"errors"
	"net"
	stdhttp "net/http"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// Cookie names are Python's (app/main.py:69,171-172).
const (
	sessionCookieName = "admin_session"
	csrfCookieName    = "admin_csrf"
)

type contextKey int

const (
	userContextKey contextKey = iota
	sessionContextKey
)

// SessionAuth loads the admin user from the admin_session cookie (via the
// login_sessions row) into the request context. Missing, expired, or
// invalid sessions proceed as anonymous; RequireRole decides access.
func (s *Server) SessionAuth(next stdhttp.Handler) stdhttp.Handler {
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		if user, session, ok := s.loadSession(r); ok {
			ctx := context.WithValue(r.Context(), userContextKey, user)
			ctx = context.WithValue(ctx, sessionContextKey, session)
			r = r.WithContext(ctx)
		}
		next.ServeHTTP(w, r)
	})
}

// RequireRole gates a handler to sessions whose user meets the minimum
// role (viewer < attendance_staff < event_admin < super_admin, Python
// app/security.py:60). Mirrors Python admin_context (app/main.py:68-72):
// anonymous and authenticated-but-insufficient requests alike get a 303
// redirect to /admin/login, never a bare 403 (PR-01 divergence D11).
//
// Composition order matters: SessionAuth MUST wrap RequireRole —
// SessionAuth(RequireRole(min, handler)) — because RequireRole reads the
// user SessionAuth loads. Composed the other way round it fails closed
// (every request redirected), never open.
func (s *Server) RequireRole(minimum string, next stdhttp.Handler) stdhttp.Handler {
	return stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		user, _, ok := adminFromContext(r)
		if !ok || !auth.HasRole(user.Role, user.Active, minimum) {
			stdhttp.Redirect(w, r, "/admin/login", stdhttp.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// loadSession resolves the session cookie to its user. Expiry is the
// injected clock's now: rows expired at or before now do not match
// (Python get_admin_session, app/security.py:52-57).
func (s *Server) loadSession(r *stdhttp.Request) (repo.AdminUser, repo.LoginSession, bool) {
	if s.store == nil {
		return repo.AdminUser{}, repo.LoginSession{}, false
	}
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return repo.AdminUser{}, repo.LoginSession{}, false
	}
	ctx := r.Context()
	session, err := s.store.GetLoginSessionByTokenHash(ctx, auth.Digest(cookie.Value), s.now())
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			s.logger.Error("load session", "error", err)
		}
		return repo.AdminUser{}, repo.LoginSession{}, false
	}
	user, err := s.store.GetAdminUserByID(ctx, session.AdminUserID)
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			s.logger.Error("load session user", "error", err)
		}
		return repo.AdminUser{}, repo.LoginSession{}, false
	}
	return user, session, true
}

// adminFromContext returns the session user loaded by SessionAuth.
func adminFromContext(r *stdhttp.Request) (repo.AdminUser, repo.LoginSession, bool) {
	user, ok := r.Context().Value(userContextKey).(repo.AdminUser)
	if !ok {
		return repo.AdminUser{}, repo.LoginSession{}, false
	}
	session, _ := r.Context().Value(sessionContextKey).(repo.LoginSession)
	return user, session, true
}

// clientIP mirrors Python client_ip (app/main.py:59-60): host part of the
// remote address, truncated to 64 characters.
func clientIP(r *stdhttp.Request) string {
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	runes := []rune(host)
	if len(runes) > 64 {
		host = string(runes[:64])
	}
	return host
}
