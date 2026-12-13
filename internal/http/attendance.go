package http

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	stdhttp "net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/db"
	"attendancething/internal/repo"
)

// Public cookie names are Python's (app/main.py:116-117).
const (
	publicSessionCookieName = "attendance_session"
	publicCSRFCookieName    = "attendance_csrf"
)

// Public-form messages, verbatim from Python.
const (
	msgNoEventToday     = "No attendance event is scheduled today."                              // app/main.py:99
	msgNotOpen          = "Attendance is not open yet."                                          // app/main.py:114 / attendance_service.py:100
	msgClosed           = "Attendance is already closed."                                        // app/main.py:114 / attendance_service.py:102
	msgDeviceAlready    = "This device has already been used for this event."                    // app/main.py:111
	msgOverrideApproved = "A staff member approved one additional submission from this device."  // app/main.py:114
	msgFormExpired      = "This form expired. Refresh the page and try again."                   // attendance_service.py:98
	msgRateLimited      = "Too many incorrect attempts. Wait 10 minutes and try again."          // attendance_service.py:81
	msgDeviceSubmitted  = "Attendance was already submitted from this device for this event."    // attendance_service.py:111
	msgStudentNotFound  = "We couldn't find a matching student. Check the spelling and section." // attendance_service.py:121
	msgAmbiguous        = "More than one student matches. Please ask attendance staff for help." // attendance_service.py:124
	msgNotEligible      = "This student is not eligible for this event."                         // attendance_service.py:133
	msgDuplicate        = "Attendance is already recorded for this student."                     // attendance_service.py:142

	// msgPinCodeInvalid is the single generic message for a wrong or
	// malformed PIN and a wrong/expired/disabled/not-yet-valid event code
	// (§4 items 43-44: identical response shape and text, no field
	// oracle). New over Python (D1/D2); audit action names below are
	// §9-defined.
	msgPinCodeInvalid = "We couldn't verify your PIN or event code. Check both and try again."
)

// pinPattern is the 6-digit PIN format (§4 item 43; Python import/regenerate
// enforce >= 6 digits — app/main.py:334,355 — and the form field is
// maxlength 6, so exactly six).
var pinPattern = regexp.MustCompile(`^[0-9]{6}$`)

type attendancePageData struct {
	Event         *repo.Event
	EventDateText string
	Message       string
	Error         bool
	Locked        bool
	CSRF          string
	FirstName     string
	LastName      string
	Section       string
	Sections      []string
	FormAction    string
}

type resultPageData struct {
	Event           *repo.Event
	StudentName     string
	Section         string
	TimeInText      string
	TimeOutText     string
	StatusUpper     string
	StatusClass     string
	Message         string
	CheckoutState   string
	CheckoutMessage string
	CheckoutCSRF    string
	CheckoutAction  string
}

// locationOrUTC guards hand-built Configs without a Location (serve always
// sets one via config.Load).
func (s *Server) locationOrUTC() *time.Location {
	if s.cfg.Location == nil {
		return time.UTC
	}
	return s.cfg.Location
}

func todayText(now time.Time, loc *time.Location) string {
	return db.FormatDate(now.In(loc))
}

// publicForm handles GET / (app/main.py:95-118) with the §4 item 38
// current-event resolution replacing Python's current_event: no event ->
// unavailable page with no session/cookies (Python parity); otherwise the
// device session is got-or-created and both cookies are (re)set.
func (s *Server) publicForm(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	now := s.now()
	loc := s.locationOrUTC()
	ctx := r.Context()
	events, err := s.store.ListActiveEventsOnDate(ctx, todayText(now, loc))
	if err != nil {
		s.logger.Error("list today events", "error", err)
		s.internalError(w)
		return
	}
	event := resolveCurrentEvent(events, r.URL.Query().Get("e"), now)
	if event == nil {
		s.renderAttendance(w, stdhttp.StatusOK, attendancePageData{Message: msgNoEventToday})
		return
	}
	session, rawToken, rawCSRF, err := s.getOrCreatePublicSession(ctx, event, r, now)
	if err != nil {
		s.logger.Error("public session", "error", err)
		s.internalError(w)
		return
	}
	s.setPublicCookies(w, rawToken, rawCSRF)
	formAction := formActionFor(r)
	data := attendancePageData{
		Event:         event,
		EventDateText: eventDateText(event),
		CSRF:          rawCSRF,
		FormAction:    formAction,
	}
	// Used device: show the prior result for THIS student and event (spec
	// §4-40), else the locked already-used state. Keying on the row's
	// student rather than session_id matters after a consumed override
	// re-points the session at a second student: the older attendance row
	// still carries the same session_id, and Python's session_id lookup
	// would re-render the wrong student (ledger D19).
	if session.Used && !session.OverrideAllowed {
		if session.StudentID == nil {
			data.Message = msgDeviceAlready
			data.Locked = true
			s.renderAttendance(w, stdhttp.StatusOK, data)
			return
		}
		att, err := s.store.GetAttendance(ctx, event.ID, *session.StudentID)
		switch {
		case err == nil:
			s.renderResult(ctx, w, stdhttp.StatusOK, event, att, rawCSRF, "")
			return
		case errors.Is(err, sql.ErrNoRows):
			data.Message = msgDeviceAlready
			data.Locked = true
			s.renderAttendance(w, stdhttp.StatusOK, data)
			return
		default:
			s.logger.Error("attendance for used session", "error", err)
			s.internalError(w)
			return
		}
	}
	switch {
	case session.OverrideAllowed:
		// Python: the override message replaces window messages and the
		// form stays unlocked; POST still enforces the window.
		data.Message = msgOverrideApproved
	case now.Before(event.AttendanceOpen):
		data.Message = msgNotOpen
		data.Locked = true
	case now.After(event.AttendanceClose):
		data.Message = msgClosed
		data.Locked = true
	}
	if !data.Locked {
		sections, err := s.store.DistinctActiveSections(ctx)
		if err != nil {
			s.logger.Error("distinct sections", "error", err)
			s.internalError(w)
			return
		}
		data.Sections = sections
	}
	s.renderAttendance(w, stdhttp.StatusOK, data)
}

func (s *Server) renderAttendance(w stdhttp.ResponseWriter, status int, data attendancePageData) {
	if s.attTmpl == nil {
		s.internalError(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.attTmpl.ExecuteTemplate(w, "base", data); err != nil {
		s.logger.Error("render attendance page", "error", err)
	}
}

// renderResult renders the confirmation page with its PR-09 checkout
// state (done/available/too-early/closed, checkout.go). csrf is the raw
// public CSRF cookie value for the checkout form; the checkout action is
// always pinned to the resolved event (checkoutActionFor); message is an
// optional error line (bad CSRF).
func (s *Server) renderResult(ctx context.Context, w stdhttp.ResponseWriter, status int, event *repo.Event, att repo.Attendance, csrf, message string) {
	if s.resultTmpl == nil {
		s.internalError(w)
		return
	}
	student, err := s.store.GetStudentByID(ctx, att.StudentID)
	if err != nil {
		s.logger.Error("result student", "error", err)
		s.internalError(w)
		return
	}
	loc := s.locationOrUTC()
	state, stateMessage := s.checkoutView(event, att, s.now())
	timeOutText := optionalTimeText(att.TimeOut, loc)
	data := resultPageData{
		Event:           event,
		StudentName:     student.FullName(),
		Section:         student.Section,
		TimeInText:      att.TimeIn.In(loc).Format(timeOfDayLayout),
		TimeOutText:     timeOutText,
		StatusUpper:     strings.ToUpper(att.Status),
		StatusClass:     att.Status,
		Message:         message,
		CheckoutState:   state,
		CheckoutMessage: stateMessage,
		CheckoutCSRF:    csrf,
		CheckoutAction:  checkoutActionFor(event.ID),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.resultTmpl.ExecuteTemplate(w, "base", data); err != nil {
		s.logger.Error("render result page", "error", err)
	}
}

// getOrCreatePublicSession mirrors get_or_create_public_session
// (app/attendance_service.py:46-64): a presented token matching an
// unexpired session row for this event is reused (raw token and presented
// CSRF cookie value pass through); otherwise a fresh hashed pair is minted.
// Python rows have no expiry; Go treats first_seen+24h (the cookie
// lifetime) as expiry, so a stale cookie mints a new session (§9 default).
func (s *Server) getOrCreatePublicSession(ctx context.Context, event *repo.Event, r *stdhttp.Request, now time.Time) (repo.AttendanceSession, string, string, error) {
	rawToken, rawCSRF := "", ""
	if c, err := r.Cookie(publicSessionCookieName); err == nil {
		rawToken = c.Value
	}
	if c, err := r.Cookie(publicCSRFCookieName); err == nil {
		rawCSRF = c.Value
	}
	if rawToken != "" {
		sess, err := s.store.GetSessionByTokenHash(ctx, event.ID, auth.Digest(rawToken))
		switch {
		case err == nil && now.Before(sess.FirstSeen.Add(auth.PublicSessionLifetime)):
			return sess, rawToken, rawCSRF, nil
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return repo.AttendanceSession{}, "", "", err
		}
		// Absent or expired: fall through and mint a fresh pair.
	}
	token, err := auth.NewToken()
	if err != nil {
		return repo.AttendanceSession{}, "", "", fmt.Errorf("mint public token: %w", err)
	}
	csrf, err := auth.NewToken()
	if err != nil {
		return repo.AttendanceSession{}, "", "", fmt.Errorf("mint public csrf: %w", err)
	}
	sess := repo.AttendanceSession{
		EventID:          event.ID,
		SessionTokenHash: auth.Digest(token),
		CSRFTokenHash:    auth.Digest(csrf),
		IPAddress:        clientIP(r),
		UserAgentHash:    auth.Digest(truncateRunes(r.UserAgent(), 1000)),
		FirstSeen:        now,
	}
	id, err := s.store.CreateSession(ctx, sess)
	if err != nil {
		return repo.AttendanceSession{}, "", "", err
	}
	sess.ID = id
	return sess, token, csrf, nil
}

// setPublicCookies sets the attendance_session/attendance_csrf pair with
// Python's attributes (app/main.py:116-117): HttpOnly, SameSite=Strict,
// Path=/, Secure from ATTENDANCE_SECURE_COOKIES, Max-Age=86400.
func (s *Server) setPublicCookies(w stdhttp.ResponseWriter, token, csrf string) {
	s.setCookiePair(w, publicSessionCookieName, token, publicCSRFCookieName, csrf,
		int(auth.PublicSessionLifetime/time.Second))
}

// setCookiePair writes the session+CSRF cookie pair shared by the admin and
// public flows (Python sets both with identical attributes per flow).
func (s *Server) setCookiePair(w stdhttp.ResponseWriter, sessionName, token, csrfName, csrf string, maxAge int) {
	for _, c := range []stdhttp.Cookie{
		{Name: sessionName, Value: token},
		{Name: csrfName, Value: csrf},
	} {
		c.Path = "/"
		c.MaxAge = maxAge
		c.HttpOnly = true
		c.SameSite = stdhttp.SameSiteStrictMode
		c.Secure = s.cfg.SecureCookies
		stdhttp.SetCookie(w, &c)
	}
}

// resolveCurrentEvent picks the event for the public form from today's
// active events (spec §4 item 38; Python's current_event in app/main.py:63-65
// only ever took today's latest opener, with no window or pin logic).
//
// A pin (?e=<id>) selects among today's events only and never bypasses the
// window checks the handlers apply afterwards; a pin naming no today-active
// event resolves to none rather than silently switching events. Without a
// pin: an event whose [attendance_open, attendance_close] contains now
// (latest opener wins ties, mirroring Python's ordering), else the earliest
// upcoming event, else none.
func resolveCurrentEvent(events []repo.Event, pin string, now time.Time) *repo.Event {
	if pin = strings.TrimSpace(pin); pin != "" {
		id, err := strconv.ParseInt(pin, 10, 64)
		if err != nil {
			return nil
		}
		for i := range events {
			if events[i].ID == id {
				return &events[i]
			}
		}
		return nil
	}
	var open, upcoming *repo.Event
	for i := range events {
		ev := &events[i]
		switch {
		case ev.IsOpenAt(now):
			if open == nil || ev.AttendanceOpen.After(open.AttendanceOpen) ||
				(ev.AttendanceOpen.Equal(open.AttendanceOpen) && ev.ID > open.ID) {
				open = ev
			}
		case now.Before(ev.AttendanceOpen):
			if upcoming == nil || ev.AttendanceOpen.Before(upcoming.AttendanceOpen) ||
				(ev.AttendanceOpen.Equal(upcoming.AttendanceOpen) && ev.ID < upcoming.ID) {
				upcoming = ev
			}
		}
	}
	if open != nil {
		return open
	}
	return upcoming
}

// eventDateText renders the date-only event_date. event_date is built by
// db.ParseDate as midnight UTC, so it must NOT be converted into the
// display zone: any zone west of UTC would show the previous day.
func eventDateText(event *repo.Event) string {
	return event.EventDate.Format("January 02, 2006")
}

// pinAction appends a numeric ?e pin to a base path (the one ?e builder
// for resolved-event URLs: QR payload, checkout action; escapes are
// trivially safe because the id is an int64). formActionFor keeps its
// raw-string path because it runs before an event is resolved and must
// preserve non-numeric pins verbatim for the resolver to reject.
func pinAction(base string, eventID int64) string {
	return base + "?e=" + strconv.FormatInt(eventID, 10)
}

// formActionFor preserves a ?e pin on the POST target so a pinned event
// stays pinned across the submit (the pin never bypasses server checks).
func formActionFor(r *stdhttp.Request) string {
	if pin := strings.TrimSpace(r.URL.Query().Get("e")); pin != "" {
		return "/attendance?e=" + url.QueryEscape(pin)
	}
	return "/attendance"
}

// identityKey mirrors Python's rate-limit identity (attendance_service.py:103):
// the trimmed, casefolded first|last|section triple. Go's ToLower is the
// casefold here; the one known divergence is ß (Python casefold ß→ss, Go
// leaves ß), which only affects collisions between differently-spelled
// attempts, never legitimate matches (identity matching uses EqualFold).
func identityKey(first, last, section string) string {
	parts := []string{first, last, section}
	for i, p := range parts {
		parts[i] = strings.ToLower(strings.TrimSpace(p))
	}
	return strings.Join(parts, "|")
}

// auditAttendance appends an attendance audit row (event/student/session
// ids set as Python's audit() calls do); failures are logged, never surfaced.
func (s *Server) auditAttendance(ctx context.Context, action, result string, eventID int64, studentID, sessionID *int64, ip, metadata string) {
	if _, err := s.store.AppendAudit(ctx, repo.AuditLog{
		Timestamp: s.now(), StudentID: studentID, EventID: &eventID, SessionID: sessionID,
		IPAddress: ip, Action: action, Result: result, MetadataJSON: metadata,
	}); err != nil {
		s.logger.Error("append attendance audit", "action", action, "error", err)
	}
}

// verifyStudentPIN enforces the 6-digit format and verifies the argon2 PHC
// hash stored in students.attendance_pin_hash (internal/auth parses the
// parameters from the stored string). Any failure records one failed
// attempt plus an attendance_invalid_attempt/rejected audit (§9-defined
// reasons) and returns the generic message; ok=false means the caller must
// render msgPinCodeInvalid.
func (s *Server) verifyStudentPIN(ctx context.Context, event *repo.Event, session repo.AttendanceSession, student repo.Student, identity, ip string, now time.Time, pin string) bool {
	if !pinPattern.MatchString(pin) {
		s.recordFailure(ctx, event, session, identity, ip, now, "pin_format_invalid")
		return false
	}
	if !auth.VerifyPassword(student.AttendancePINHash, pin) {
		s.recordFailure(ctx, event, session, identity, ip, now, "pin_invalid")
		return false
	}
	return true
}

// verifyEventCode accepts a code matching any enabled event_codes row for
// the event whose [valid_from, valid_until] window contains now. Python
// stores code_hash = SHA-256 hex of the trimmed code (app/main.py:242-255,
// app/security.py:30-31), so Go compares the digest of the submitted code
// against each stored hash in constant time (auth.MatchesDigest), which
// keeps Python-seeded codes verifiable after migration.
func (s *Server) verifyEventCode(ctx context.Context, event *repo.Event, now time.Time, submitted string) (bool, error) {
	code := strings.TrimSpace(submitted)
	if code == "" {
		return false, nil
	}
	codes, err := s.store.EnabledCodesInWindow(ctx, event.ID, now)
	if err != nil {
		return false, err
	}
	for _, c := range codes {
		if auth.MatchesDigest(c.CodeHash, code) {
			return true, nil
		}
	}
	return false, nil
}

// recordFailure mirrors record_failure (attendance_service.py:84-91): one
// failed_attempts row plus an attendance_invalid_attempt/rejected audit.
func (s *Server) recordFailure(ctx context.Context, event *repo.Event, session repo.AttendanceSession, identity, ip string, now time.Time, reason string) {
	if err := s.store.RecordFailedAttempt(ctx, repo.FailedAttempt{
		EventID: event.ID, StudentNumber: identity, SessionHash: session.SessionTokenHash,
		IPAddress: ip, AttemptedAt: now,
	}); err != nil {
		s.logger.Error("record failed attempt", "error", err)
	}
	s.auditAttendance(ctx, "attendance_invalid_attempt", "rejected", event.ID, nil, &session.ID, ip,
		metadataJSON(map[string]string{"reason": reason}))
}

// attendanceSubmit handles POST /attendance (app/main.py:121-152 +
// submit_attendance, app/attendance_service.py:94-166). Pipeline:
//
//	 1 CSRF -> 2 window -> 3 rate limit -> 4 device lock -> 5 identity ->
//	 6 PIN -> 7 event code -> 8 eligibility -> 9 duplicate pre-check ->
//	10 insert (unique race -> duplicate response)
//
// Steps 1-5 and 8-10 are Python's order; 6-7 are the new §4-43/44 checks,
// placed after identity and before eligibility as the spec requires. Every
// response re-sets the public cookie pair except the no-event 409 (Python
// sets cookies only after an event resolves).
func (s *Server) attendanceSubmit(w stdhttp.ResponseWriter, r *stdhttp.Request) {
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
		s.renderAttendance(w, stdhttp.StatusConflict, attendancePageData{Message: msgNoEventToday})
		return
	}
	session, rawToken, rawCSRF, err := s.getOrCreatePublicSession(ctx, event, r, now)
	if err != nil {
		s.logger.Error("public session", "error", err)
		s.internalError(w)
		return
	}
	s.setPublicCookies(w, rawToken, rawCSRF)

	first := r.PostFormValue("first_name")
	last := r.PostFormValue("last_name")
	section := r.PostFormValue("section")
	// renderError re-renders the form preserving the non-secret inputs
	// (PIN/event code are never echoed), mirroring app/main.py:143-149:
	// 429 only for rate_limited, Retry-After when set, locked only for
	// device_used/duplicate/closed.
	renderError := func(status int, message string, locked bool, retryAfter int) {
		sections, err := s.store.DistinctActiveSections(ctx)
		if err != nil {
			s.logger.Error("distinct sections", "error", err)
			s.internalError(w)
			return
		}
		if retryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		}
		s.renderAttendance(w, status, attendancePageData{
			Event: event, EventDateText: eventDateText(event),
			Message: message, Error: true, Locked: locked, CSRF: rawCSRF,
			FirstName: first, LastName: last, Section: section, Sections: sections,
			FormAction: formActionFor(r),
		})
	}

	// 1. CSRF (attendance_service.py:97-98). No audit/failure record.
	if !auth.MatchesDigest(session.CSRFTokenHash, r.PostFormValue("csrf")) {
		renderError(stdhttp.StatusBadRequest, msgFormExpired, false, 0)
		return
	}
	// 2. Window (attendance_service.py:99-102). No audit/failure record.
	if now.Before(event.AttendanceOpen) {
		renderError(stdhttp.StatusBadRequest, msgNotOpen, false, 0)
		return
	}
	if now.After(event.AttendanceClose) {
		renderError(stdhttp.StatusBadRequest, msgClosed, true, 0)
		return
	}
	identity := identityKey(first, last, section)
	// 3. Rate limit (attendance_service.py:67-81): 5 failures in the
	// trailing 10 minutes across identity OR session OR IP.
	limited, err := s.store.RateLimited(ctx, event.ID, identity, session.SessionTokenHash, ip, now)
	if err != nil {
		s.logger.Error("rate limit check", "error", err)
		s.internalError(w)
		return
	}
	if limited {
		s.auditAttendance(ctx, "rate_limit_triggered", "rejected", event.ID, nil, nil, ip,
			metadataJSON(map[string]string{"scope": "attendance", "identity_hash": auth.Digest(identity)}))
		renderError(stdhttp.StatusTooManyRequests, msgRateLimited, false, 600)
		return
	}
	// 4. Device lock (attendance_service.py:106-111).
	if session.Used && !session.OverrideAllowed {
		s.auditAttendance(ctx, "device_reuse_attempt", "rejected", event.ID, session.StudentID, &session.ID, ip, "{}")
		renderError(stdhttp.StatusBadRequest, msgDeviceSubmitted, true, 0)
		return
	}
	// 5. Identity: unique active student matching all three fields
	// case-insensitively (attendance_service.py:113-125; Go EqualFold
	// replaces SQL ILIKE — see ledger).
	students, err := s.store.ListActiveStudents(ctx)
	if err != nil {
		s.logger.Error("list active students", "error", err)
		s.internalError(w)
		return
	}
	var matched []repo.Student
	for _, st := range students {
		if strings.EqualFold(strings.TrimSpace(first), strings.TrimSpace(st.FirstName)) &&
			strings.EqualFold(strings.TrimSpace(last), strings.TrimSpace(st.LastName)) &&
			strings.EqualFold(strings.TrimSpace(section), strings.TrimSpace(st.Section)) {
			matched = append(matched, st)
		}
	}
	if len(matched) == 0 {
		s.recordFailure(ctx, event, session, identity, ip, now, "student_not_found")
		renderError(stdhttp.StatusBadRequest, msgStudentNotFound, false, 0)
		return
	}
	if len(matched) > 1 {
		s.recordFailure(ctx, event, session, identity, ip, now, "ambiguous_student")
		renderError(stdhttp.StatusBadRequest, msgAmbiguous, false, 0)
		return
	}
	student := matched[0]

	// 6. PIN (item 43, new enforcement over Python). Format first (no KDF
	// spend), then argon2 PHC verify against the stored hash. Only a unique
	// identity match reaches the verify, so not-found/ambiguous paths never
	// pay the KDF (they record a failure and are rate-limited anyway; timing
	// note in the ledger). Every failure takes the one generic message.
	if !s.verifyStudentPIN(ctx, event, session, student, identity, ip, now, r.PostFormValue("attendance_pin")) {
		renderError(stdhttp.StatusBadRequest, msgPinCodeInvalid, false, 0)
		return
	}
	// 7. Event code (item 44, new enforcement over Python).
	ok, err := s.verifyEventCode(ctx, event, now, r.PostFormValue("event_code"))
	if err != nil {
		s.logger.Error("verify event code", "error", err)
		s.internalError(w)
		return
	}
	if !ok {
		s.recordFailure(ctx, event, session, identity, ip, now, "event_code_invalid")
		renderError(stdhttp.StatusBadRequest, msgPinCodeInvalid, false, 0)
		return
	}

	// 8. Eligibility (attendance_service.py:127-133).
	eligible, err := s.store.IsParticipant(ctx, event.ID, student.ID)
	if err != nil {
		s.logger.Error("is participant", "error", err)
		s.internalError(w)
		return
	}
	if !eligible {
		s.auditAttendance(ctx, "attendance_submission", "not_eligible", event.ID, &student.ID, &session.ID, ip, "{}")
		renderError(stdhttp.StatusBadRequest, msgNotEligible, false, 0)
		return
	}
	// 9. Duplicate pre-check (attendance_service.py:135-142).
	if _, err := s.store.GetAttendance(ctx, event.ID, student.ID); err == nil {
		s.auditAttendance(ctx, "duplicate_attendance_attempt", "rejected", event.ID, &student.ID, &session.ID, ip, "{}")
		renderError(stdhttp.StatusBadRequest, msgDuplicate, true, 0)
		return
	} else if !errors.Is(err, sql.ErrNoRows) {
		s.logger.Error("get attendance", "error", err)
		s.internalError(w)
		return
	}
	// 10. Insert (attendance_service.py:144-166): late strictly after
	// late_after; a unique-violation race maps to the duplicate response
	// with no success audit and the session left unused (rollback parity).
	status := "present"
	if now.After(event.LateAfter) {
		status = "late"
	}
	if _, err := s.store.CreateAttendance(ctx, repo.Attendance{
		EventID: event.ID, StudentID: student.ID, TimeIn: now,
		Status: status, Method: "automatic", SessionID: &session.ID,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		if errors.Is(err, repo.ErrUniqueViolation) {
			renderError(stdhttp.StatusBadRequest, msgDuplicate, true, 0)
			return
		}
		s.logger.Error("create attendance", "error", err)
		s.internalError(w)
		return
	}
	if err := s.store.MarkSessionUsed(ctx, session.ID, student.ID, now); err != nil {
		s.logger.Error("mark session used", "error", err)
		s.internalError(w)
		return
	}
	s.auditAttendance(ctx, "attendance_submitted", "success", event.ID, &student.ID, &session.ID, ip,
		metadataJSON(map[string]string{"status": status}))
	// The result page needs only the values just written, so no re-read.
	s.renderResult(ctx, w, stdhttp.StatusOK, event, repo.Attendance{
		EventID: event.ID, StudentID: student.ID, TimeIn: now, Status: status,
		Method: "automatic", SessionID: &session.ID,
	}, rawCSRF, "")
}
