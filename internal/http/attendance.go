package http

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	stdhttp "net/http"
	"net/url"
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
	msgNoEventToday     = "No attendance event is scheduled today."                             // app/main.py:99
	msgNotOpen          = "Attendance is not open yet."                                         // app/main.py:114 / attendance_service.py:100
	msgClosed           = "Attendance is already closed."                                       // app/main.py:114 / attendance_service.py:102
	msgDeviceAlready    = "This device has already been used for this event."                   // app/main.py:111
	msgOverrideApproved = "A staff member approved one additional submission from this device." // app/main.py:114
)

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
	Event       *repo.Event
	StudentName string
	Section     string
	TimeInText  string
	StatusUpper string
	StatusClass string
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
	formAction := "/attendance"
	if pin := strings.TrimSpace(r.URL.Query().Get("e")); pin != "" {
		formAction += "?e=" + url.QueryEscape(pin)
	}
	data := attendancePageData{
		Event:         event,
		EventDateText: event.EventDate.In(loc).Format("January 02, 2006"),
		CSRF:          rawCSRF,
		FormAction:    formAction,
	}
	if session.Used && !session.OverrideAllowed {
		att, err := s.store.GetAttendanceBySession(ctx, session.ID)
		switch {
		case err == nil:
			s.renderResult(ctx, w, stdhttp.StatusOK, event, att)
			return
		case errors.Is(err, sql.ErrNoRows):
			data.Message = msgDeviceAlready
			data.Locked = true
			s.renderAttendance(w, stdhttp.StatusOK, data)
			return
		default:
			s.logger.Error("attendance by session", "error", err)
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

func (s *Server) renderResult(ctx context.Context, w stdhttp.ResponseWriter, status int, event *repo.Event, att repo.Attendance) {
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
	data := resultPageData{
		Event:       event,
		StudentName: student.FullName(),
		Section:     student.Section,
		TimeInText:  att.TimeIn.In(s.locationOrUTC()).Format("03:04:05 PM"),
		StatusUpper: strings.ToUpper(att.Status),
		StatusClass: att.Status,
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
	maxAge := int(auth.PublicSessionLifetime / time.Second)
	for _, c := range []stdhttp.Cookie{
		{Name: publicSessionCookieName, Value: token},
		{Name: publicCSRFCookieName, Value: csrf},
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
		case !now.Before(ev.AttendanceOpen) && !now.After(ev.AttendanceClose):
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
