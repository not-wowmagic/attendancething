package http

import (
	"database/sql"
	"errors"
	stdhttp "net/http"
	"strings"
	"unicode/utf8"

	"attendancething/internal/repo"
)

// Device-session overrides (spec item 69): Python's USED-sessions list
// (app/main.py:454-460, inner joins, newest first) now server-side paged,
// and the one-more-attempt override (app/main.py:463-477) with its ≥8-rune
// reason and device_session_override audit. The public side already
// enforces exactly-one-more since PR-05.

// Override copy (Python verbatim, app/main.py:467-471).
const (
	msgOverrideReason     = "A specific override reason is required"
	msgUsedSessionMissing = "Used attendance session not found"
)

type sessionRow struct {
	ID              int64
	StudentName     string
	StudentNumber   string
	EventName       string
	SubmittedText   string
	IP              string
	OverrideAllowed bool
}

type sessionsPageData struct {
	User     repo.AdminUser
	CSRF     string
	Active   string
	Sessions []sessionRow
	Pager    pager
}

// sessionsPage is GET /admin/sessions (event_admin+, app/main.py:456).
func (s *Server) sessionsPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, _, _ := adminFromContext(r)
	q := r.URL.Query()
	p := parsePagination(q)
	rows, total, err := s.store.ListUsedSessionsPage(r.Context(), p.PerPage, p.offset())
	if err != nil {
		s.logger.Error("list used sessions", "error", err)
		s.internalError(w)
		return
	}
	if clamped := p.withTotal(total); clamped.offset() != p.offset() {
		if rows, _, err = s.store.ListUsedSessionsPage(r.Context(), clamped.PerPage, clamped.offset()); err != nil {
			s.logger.Error("list used sessions", "error", err)
			s.internalError(w)
			return
		}
	}
	loc := s.locationOrUTC()
	out := make([]sessionRow, 0, len(rows))
	for _, row := range rows {
		submitted := "-"
		if row.Session.SubmittedAt != nil {
			submitted = localTimeText(*row.Session.SubmittedAt, loc)
		}
		out = append(out, sessionRow{
			ID: row.Session.ID, StudentName: row.StudentName, StudentNumber: row.StudentNumber,
			EventName: row.EventName, SubmittedText: submitted, IP: row.Session.IPAddress,
			OverrideAllowed: row.Session.OverrideAllowed,
		})
	}
	pg := newPager(p, total, "/admin/sessions", q)
	pg.Label = "used sessions"
	s.renderAdmin(w, s.adminTemplate(adminSessionsPage), sessionsPageData{
		User: user, CSRF: rawCSRF(r), Active: "sessions", Sessions: out, Pager: pg,
	})
}

// sessionOverride is POST /admin/sessions/{id}/override
// (app/main.py:463-477): CSRF, trimmed reason of at least eight runes
// (Python len() on code points), used-session existence, exactly one more
// public attempt, audited as device_session_override.
func (s *Server) sessionOverride(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, session, _ := adminFromContext(r)
	if !s.checkAdminCSRF(w, r, session) {
		return
	}
	id, ok := pathID(r)
	if !ok {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgUsedSessionMissing)
		return
	}
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	if utf8.RuneCountInString(reason) < 8 {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgOverrideReason)
		return
	}
	ctx := r.Context()
	sess, err := s.store.GetSessionByID(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.logger.Error("load session for override", "error", err)
		s.internalError(w)
		return
	}
	if err != nil || !sess.Used {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgUsedSessionMissing)
		return
	}
	now := s.now()
	err = s.store.Tx(ctx, func(tx *repo.Store) error {
		if err := tx.SetSessionOverride(ctx, id, true); err != nil {
			return err
		}
		_, err := tx.AppendAudit(ctx, repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, StudentID: sess.StudentID,
			EventID: &sess.EventID, SessionID: &id, IPAddress: clientIP(r),
			Action: "device_session_override", Result: "success",
			MetadataJSON: metadataAny(map[string]string{"reason": reason}),
		})
		return err
	})
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			s.writeError(w, stdhttp.StatusNotFound, "Not found", msgUsedSessionMissing)
			return
		}
		s.logger.Error("override session", "error", err)
		s.internalError(w)
		return
	}
	stdhttp.Redirect(w, r, "/admin/sessions", stdhttp.StatusSeeOther)
}
