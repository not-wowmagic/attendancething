package http

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	stdhttp "net/http"
	"strings"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// loginErrorMessage is Python's generic login failure (app/main.py:166),
// identical for unknown username, wrong password, inactive account, and
// rate-limited attempts.
const loginErrorMessage = "Invalid username or password."

type loginPageData struct {
	Error string
}

// internalError renders the templated 500 page (single spelling for every
// login/logout failure path).
func (s *Server) internalError(w stdhttp.ResponseWriter) {
	s.writeError(w, stdhttp.StatusInternalServerError,
		"Internal error", "Something went wrong. Please try again later.")
}

// dummyVerify runs one discarded argon2 verification against DummyPHC so
// failure paths that skip the real verify (unknown/inactive accounts,
// rate-limited denials) pay the same KDF cost as a wrong password.
func dummyVerify(password string) {
	_ = auth.VerifyPassword(auth.DummyPHC, password)
}

// loginPage renders GET /admin/login (app/main.py:155-157: always the
// page, authenticated or not).
func (s *Server) loginPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	s.renderLogin(w, stdhttp.StatusOK, "")
}

func (s *Server) renderLogin(w stdhttp.ResponseWriter, status int, errMsg string) {
	if s.loginTmpl == nil {
		s.internalError(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.loginTmpl.ExecuteTemplate(w, "base", loginPageData{Error: errMsg}); err != nil {
		s.logger.Error("render login page", "error", err)
	}
}

// loginPost handles POST /admin/login (app/main.py:160-173), plus two
// PR-04 hardening deltas over Python: a dummy argon2 verify for
// unknown/inactive users (Python short-circuits before verifying) and
// the login rate limiter (Python has none, divergence D11). Python
// performs no CSRF check on login; the session/CSRF pair minted here
// rotates on every login, so any pre-login token is stale afterwards.
// Form fields are read body-only (PostFormValue, Python Form(...)
// parity — URL-query credentials are ignored); missing fields take the
// same generic failure path instead of Python's 422, so the response
// never reveals which field was absent.
func (s *Server) loginPost(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	now := s.now()
	rawUsername := r.PostFormValue("username")
	password := r.PostFormValue("password")
	username := strings.TrimSpace(rawUsername) // Python strips before lookup
	ip := clientIP(r)
	key := auth.LoginLimiterKey(username, ip)

	// Reserve the attempt atomically before any verification, so a
	// concurrent burst cannot all pass the check during the argon2 window
	// and exceed the budget. Success resets the key below; credential
	// failures stay counted; post-admission internal errors Withdraw
	// the reservation (server faults never consume failure budget).
	if !s.limiter.BeginAttempt(key, now) {
		// Same discarded dummy verify as the unknown-user path, so a
		// rate-limited response is not timing-distinguishable.
		dummyVerify(password)
		s.audit(r.Context(), "rate_limit_triggered", "rejected", nil, ip,
			metadataJSON(map[string]string{"scope": "admin_login", "identity_hash": auth.Digest(username)}))
		s.renderLogin(w, stdhttp.StatusUnauthorized, loginErrorMessage)
		return
	}

	ctx := r.Context()
	user, err := s.store.GetAdminUserByUsername(ctx, username)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.limiter.Withdraw(key, now)
		s.logger.Error("login lookup", "error", err)
		s.internalError(w)
		return
	}
	authenticated := false
	if err == nil && user.Active {
		authenticated = auth.VerifyPassword(user.PasswordHash, password)
	} else {
		// Anti-enumeration: unknown or inactive accounts still pay a full
		// argon2 verify against the dummy PHC; the result is discarded.
		dummyVerify(password)
	}
	if !authenticated {
		// Already counted by BeginAttempt above.
		s.audit(ctx, "admin_login", "rejected", nil, ip,
			metadataJSON(map[string]string{"username": truncateRunes(rawUsername, 80)}))
		s.renderLogin(w, stdhttp.StatusUnauthorized, loginErrorMessage)
		return
	}

	token, err := auth.NewToken()
	if err != nil {
		s.limiter.Withdraw(key, now)
		s.logger.Error("mint session token", "error", err)
		s.internalError(w)
		return
	}
	csrf, err := auth.NewToken()
	if err != nil {
		s.limiter.Withdraw(key, now)
		s.logger.Error("mint csrf token", "error", err)
		s.internalError(w)
		return
	}
	if _, err := s.store.CreateLoginSession(ctx, repo.LoginSession{
		TokenHash: auth.Digest(token), CSRFTokenHash: auth.Digest(csrf),
		AdminUserID: user.ID, ExpiresAt: now.Add(auth.SessionLifetime), CreatedAt: now,
	}); err != nil {
		s.limiter.Withdraw(key, now)
		s.logger.Error("create login session", "error", err)
		s.internalError(w)
		return
	}
	s.limiter.Reset(key)
	s.audit(ctx, "admin_login", "success", &user.ID, ip, "{}")
	s.setAdminCookies(w, token, csrf)
	stdhttp.Redirect(w, r, "/admin", stdhttp.StatusSeeOther)
}

// logoutPost handles POST /admin/logout (app/main.py:176-186): RequireRole
// (viewer) and SessionAuth run first (anonymous gets the 303 login
// redirect), then the session-bound CSRF hash check, server-side session
// deletion, audit, cookie clearing, and a 303 to the login page. The
// delete runs before the success audit (Python audits first) so a failed
// delete never persists a false success row; a delete failure is a 500
// with the session left intact.
func (s *Server) logoutPost(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	user, session, ok := adminFromContext(r)
	if !ok {
		stdhttp.Redirect(w, r, "/admin/login", stdhttp.StatusSeeOther)
		return
	}
	if !auth.MatchesDigest(session.CSRFTokenHash, r.PostFormValue("csrf")) {
		s.writeError(w, stdhttp.StatusForbidden, "Forbidden", "Invalid CSRF token")
		return
	}
	ctx := r.Context()
	if err := s.store.DeleteLoginSession(ctx, session.ID); err != nil && !errors.Is(err, repo.ErrNotFound) {
		s.logger.Error("delete login session", "error", err)
		s.internalError(w)
		return
	}
	s.audit(ctx, "admin_logout", "success", &user.ID, clientIP(r), "{}")
	s.clearAdminCookies(w)
	stdhttp.Redirect(w, r, "/admin/login", stdhttp.StatusSeeOther)
}

// setAdminCookies sets the session+CSRF pair with Python's attributes
// (app/main.py:171-172): HttpOnly, SameSite=Strict, Path=/, Secure from
// ATTENDANCE_SECURE_COOKIES, Max-Age matching the 12h session lifetime.
func (s *Server) setAdminCookies(w stdhttp.ResponseWriter, token, csrf string) {
	maxAge := int(auth.SessionLifetime / time.Second)
	for _, c := range []stdhttp.Cookie{
		{Name: sessionCookieName, Value: token},
		{Name: csrfCookieName, Value: csrf},
	} {
		c.Path = "/"
		c.MaxAge = maxAge
		c.HttpOnly = true
		c.SameSite = stdhttp.SameSiteStrictMode
		c.Secure = s.cfg.SecureCookies
		stdhttp.SetCookie(w, &c)
	}
}

func (s *Server) clearAdminCookies(w stdhttp.ResponseWriter) {
	for _, name := range []string{sessionCookieName, csrfCookieName} {
		stdhttp.SetCookie(w, &stdhttp.Cookie{
			Name: name, Value: "", Path: "/", MaxAge: -1,
			Expires:  time.Unix(0, 0).UTC(),
			HttpOnly: true, SameSite: stdhttp.SameSiteStrictMode, Secure: s.cfg.SecureCookies,
		})
	}
}

// audit appends one audit row; failures are logged, never surfaced to the
// client (the auth response must stay generic).
func (s *Server) audit(ctx context.Context, action, result string, userID *int64, ip, metadata string) {
	if _, err := s.store.AppendAudit(ctx, repo.AuditLog{
		Timestamp: s.now(), AdminUserID: userID, IPAddress: ip,
		Action: action, Result: result, MetadataJSON: metadata,
	}); err != nil {
		s.logger.Error("append audit", "action", action, "error", err)
	}
}

func metadataJSON(details map[string]string) string {
	b, _ := json.Marshal(details) // map[string]string cannot fail to marshal
	return string(b)
}

// truncateRunes caps s at n runes (Python username[:80] on the raw form
// value, app/main.py:164).
func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) > n {
		return string(runes[:n])
	}
	return s
}
