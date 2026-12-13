package http

import (
	"database/sql"
	"errors"
	stdhttp "net/http"
	"net/url"
	"strings"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/db"
	"attendancething/internal/repo"
)

// Checkout (§4, PR-09 items 80-82). The resolved checkout window is the
// event's explicit checkout pair when both bounds are set, otherwise the
// event attendance window (the spec's fallback). A half-set pair (only
// possible via direct DB writes; the forms enforce both-or-neither) is
// treated as no explicit window and also falls back. Because every event
// carries an attendance window, the resolved window is never absent for a
// resolved event; the spec's "no checkout endpoint when the window is
// entirely null" therefore maps to the unresolvable-event case, which
// answers 404 (§9 ambiguity resolution).
func resolvedCheckoutWindow(ev *repo.Event) (open, close time.Time) {
	if ev.CheckoutOpen != nil && ev.CheckoutClose != nil {
		return *ev.CheckoutOpen, *ev.CheckoutClose
	}
	return ev.AttendanceOpen, ev.AttendanceClose
}

// Checkout display states on the result page (item 81).
const (
	checkoutDone      = "done"
	checkoutAvailable = "available"
	checkoutTooEarly  = "too_early"
	checkoutClosed    = "closed"
)

// checkoutView computes the result-page checkout state and its message:
// done once time_out is set, available while now is inside the resolved
// window, too-early before it, closed after it.
func (s *Server) checkoutView(ev *repo.Event, att repo.Attendance, now time.Time) (state, message string) {
	if att.TimeOut != nil {
		return checkoutDone, ""
	}
	open, close := resolvedCheckoutWindow(ev)
	loc := s.locationOrUTC()
	switch {
	case now.Before(open):
		return checkoutTooEarly, "Checkout opens at " + localTimeText(open, loc) + "."
	case now.After(close):
		return checkoutClosed, "Checkout has closed."
	default:
		return checkoutAvailable, ""
	}
}

// checkoutActionFor preserves a ?e pin on the checkout POST target, the
// same way formActionFor keeps it on check-in submits.
func checkoutActionFor(pin string) string {
	if pin = strings.TrimSpace(pin); pin != "" {
		return "/attendance/checkout?e=" + url.QueryEscape(pin)
	}
	return "/attendance/checkout"
}

// checkoutAuditMetadata is the attendance_checkout audit payload in key
// order (an ordered struct, never a map): event/student ids and the
// recorded time_out as naive UTC text. No secrets (§9).
type checkoutAuditMetadata struct {
	EventID   int64  `json:"event_id"`
	StudentID int64  `json:"student_id"`
	TimeOut   string `json:"time_out"`
}

const msgCheckoutUnavailable = "Checkout is not available."

// attendanceCheckout is POST /attendance/checkout (item 80): the same
// device session that checked in (attendance_session cookie — required,
// never minted here), current-event resolution identical to check-in
// (?e pin honored), an existing attendance row for the session's student,
// and now inside the resolved checkout window. It sets time_out only:
// status is unchanged and the device session stays used/locked, so a
// checkout can never unlock another check-in from this device (item 82).
// A second checkout is idempotent — the done result page, no new audit
// (§9). Missing/invalid session, missing attendance row and an
// unresolvable event all answer the same clean 404 (no oracle).
func (s *Server) attendanceCheckout(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	now := s.now()
	ctx := r.Context()
	ip := clientIP(r)
	events, err := s.store.ListActiveEventsOnDate(ctx, todayText(now, s.locationOrUTC()))
	if err != nil {
		s.logger.Error("list today events", "error", err)
		s.internalError(w)
		return
	}
	event := resolveCurrentEvent(events, r.URL.Query().Get("e"), now)
	if event == nil {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgCheckoutUnavailable)
		return
	}
	rawToken, rawCSRF := "", ""
	if c, err := r.Cookie(publicSessionCookieName); err == nil {
		rawToken = c.Value
	}
	if c, err := r.Cookie(publicCSRFCookieName); err == nil {
		rawCSRF = c.Value
	}
	notFound := func() {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgCheckoutUnavailable)
	}
	if rawToken == "" {
		notFound()
		return
	}
	session, err := s.store.GetSessionByTokenHash(ctx, event.ID, auth.Digest(rawToken))
	switch {
	case errors.Is(err, sql.ErrNoRows):
		notFound()
		return
	case err != nil:
		s.logger.Error("checkout session lookup", "error", err)
		s.internalError(w)
		return
	}
	if !now.Before(session.FirstSeen.Add(auth.PublicSessionLifetime)) ||
		!session.Used || session.StudentID == nil {
		notFound()
		return
	}
	att, err := s.store.GetAttendance(ctx, event.ID, *session.StudentID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		notFound()
		return
	case err != nil:
		s.logger.Error("checkout attendance lookup", "error", err)
		s.internalError(w)
		return
	}
	s.setPublicCookies(w, rawToken, rawCSRF)
	pin := r.URL.Query().Get("e")
	render := func(status int, att repo.Attendance, message string) {
		s.renderResult(ctx, w, status, event, att, rawCSRF, pin, message)
	}
	// CSRF first (check-in parity): a forged form learns nothing and
	// writes nothing — no audit, like the check-in CSRF layer (§9-49).
	if !auth.MatchesDigest(session.CSRFTokenHash, r.PostFormValue("csrf")) {
		render(stdhttp.StatusBadRequest, att, msgFormExpired)
		return
	}
	// Already checked out: friendly done page, no duplicate audit.
	if att.TimeOut != nil {
		render(stdhttp.StatusOK, att, "")
		return
	}
	open, close := resolvedCheckoutWindow(event)
	if now.Before(open) {
		render(stdhttp.StatusBadRequest, att, "")
		return
	}
	if now.After(close) {
		render(stdhttp.StatusBadRequest, att, "")
		return
	}
	if err := s.store.UpdateAttendanceTimeOut(ctx, att.ID, now); err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			// Lost a concurrent checkout race: show the done state.
			fresh, rerr := s.store.GetAttendance(ctx, event.ID, *session.StudentID)
			if rerr != nil {
				s.logger.Error("checkout race re-read", "error", rerr)
				s.internalError(w)
				return
			}
			render(stdhttp.StatusOK, fresh, "")
			return
		}
		s.logger.Error("record checkout", "error", err)
		s.internalError(w)
		return
	}
	s.auditAttendance(ctx, "attendance_checkout", "success", event.ID, session.StudentID, &session.ID, ip,
		metadataAny(checkoutAuditMetadata{
			EventID: event.ID, StudentID: *session.StudentID, TimeOut: db.FormatTime(now),
		}))
	att.TimeOut = &now
	att.UpdatedAt = now
	render(stdhttp.StatusOK, att, "")
}
