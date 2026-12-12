package http

import (
	"encoding/json"
	"errors"
	stdhttp "net/http"
	"strconv"
	"strings"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// Events messages. The first four are Python's verbatim strings
// (app/main.py:244,252,283,300); the rest are §9-defined because Python
// returns FastAPI's generic 422 before any copy is chosen.
const (
	msgEventTimesOrder    = "Event times must be in opening, start, late, closing order" // app/main.py:252
	msgEventCode          = "Event code must be at least 6 digits"                       // app/main.py:244,280
	msgEventNotFound      = "Event not found"                                            // app/main.py:300
	msgActiveEventMissing = "Active event not found"                                     // app/main.py:283
	msgEventRequired      = "Event name and venue are required."
	msgEventInvalidTime   = "Enter a valid event date and times."
	msgCheckoutPair       = "Provide both checkout times or neither."
	msgCheckoutOrder      = "Checkout times must be in opening, closing order."
)

type eventRow struct {
	ID          int64
	Name        string
	Venue       string
	DateText    string
	Status      string
	StatusTitle string
}

type eventsPageData struct {
	User   repo.AdminUser
	CSRF   string
	Active string
	Events []eventRow
}

// eventInput is the parsed create/edit form.
type eventInput struct {
	Name            string
	Venue           string
	Description     string
	EventDate       time.Time
	AttendanceOpen  time.Time
	EventStart      time.Time
	LateAfter       time.Time
	AttendanceClose time.Time
	CheckoutOpen    *time.Time
	CheckoutClose   *time.Time
}

// validateEventCode mirrors Python's `len(code) < 6 or not code.isdigit()`
// (app/main.py:243-244) with one narrowing: only ASCII digits are accepted
// (§9 default), because Python's isdigit() also takes non-ASCII digit
// scripts that the HTML pattern [0-9]{6,} cannot produce.
func validateEventCode(raw string) (string, bool) {
	code := strings.TrimSpace(raw)
	if len(code) < 6 {
		return "", false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return "", false
		}
	}
	return code, true
}

// parseLocalInput reads a datetime-local value as wall time in the configured
// zone (Python's to_utc_naive: datetime.fromisoformat(...).replace(tzinfo=tz)
// → UTC naive, app/main.py:40-42).
func parseLocalInput(raw string, loc *time.Location) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02T15:04:05"} {
		if t, err := time.ParseInLocation(layout, raw, loc); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, errors.New("unrecognised datetime-local value")
}

// parseEventInput validates the create/edit fields: required name/venue,
// parseable date and times, Python's opening ≤ start ≤ late ≤ closing chain
// (app/main.py:251-252), and optional checkout pair ordering (§9: Python
// never validates checkout because no route uses it).
func (s *Server) parseEventInput(r *stdhttp.Request) (eventInput, string) {
	loc := s.locationOrUTC()
	in := eventInput{
		Name:        strings.TrimSpace(r.PostFormValue("name")),
		Venue:       strings.TrimSpace(r.PostFormValue("venue")),
		Description: strings.TrimSpace(r.PostFormValue("description")),
	}
	if in.Name == "" || in.Venue == "" {
		return in, msgEventRequired
	}
	date, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(r.PostFormValue("event_date")), time.UTC)
	if err != nil {
		return in, msgEventInvalidTime
	}
	in.EventDate = date
	for _, f := range []struct {
		field string
		dst   *time.Time
	}{
		{"attendance_open", &in.AttendanceOpen},
		{"event_start", &in.EventStart},
		{"late_after", &in.LateAfter},
		{"attendance_close", &in.AttendanceClose},
	} {
		t, err := parseLocalInput(r.PostFormValue(f.field), loc)
		if err != nil {
			return in, msgEventInvalidTime
		}
		*f.dst = t
	}
	if in.AttendanceOpen.After(in.EventStart) || in.EventStart.After(in.LateAfter) ||
		in.LateAfter.After(in.AttendanceClose) {
		return in, msgEventTimesOrder
	}
	rawOpen := strings.TrimSpace(r.PostFormValue("checkout_open"))
	rawClose := strings.TrimSpace(r.PostFormValue("checkout_close"))
	if (rawOpen == "") != (rawClose == "") {
		return in, msgCheckoutPair
	}
	if rawOpen != "" {
		open, err := parseLocalInput(rawOpen, loc)
		if err != nil {
			return in, msgEventInvalidTime
		}
		close, err := parseLocalInput(rawClose, loc)
		if err != nil {
			return in, msgEventInvalidTime
		}
		if open.After(close) {
			return in, msgCheckoutOrder
		}
		in.CheckoutOpen, in.CheckoutClose = &open, &close
	}
	return in, ""
}

// adminUserSession returns the authenticated user and session the
// SessionAuth/RequireRole middleware put in the context.
func adminUserSession(r *stdhttp.Request) (repo.AdminUser, repo.LoginSession, bool) {
	return adminFromContext(r)
}

// checkAdminCSRF mirrors Python's check_admin_csrf (app/main.py:75-77):
// session-bound digest comparison, 403 "Invalid CSRF token".
func (s *Server) checkAdminCSRF(w stdhttp.ResponseWriter, r *stdhttp.Request, session repo.LoginSession) bool {
	if !auth.MatchesDigest(session.CSRFTokenHash, r.PostFormValue("csrf")) {
		s.writeError(w, stdhttp.StatusForbidden, "Forbidden", "Invalid CSRF token")
		return false
	}
	return true
}

// metadataAny marshals compact JSON, matching Python's audit()
// json.dumps(..., separators=(",", ":")) (attendance_service.py:30).
func metadataAny(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// eventsPage is GET /admin/events (app/main.py:226-230): the create form
// and the event list, event_admin and above.
func (s *Server) eventsPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, _, _ := adminUserSession(r)
	events, err := s.store.ListEvents(r.Context())
	if err != nil {
		s.logger.Error("list events", "error", err)
		s.internalError(w)
		return
	}
	rows := make([]eventRow, 0, len(events))
	for _, ev := range events {
		rows = append(rows, eventRow{
			ID: ev.ID, Name: ev.Name, Venue: ev.Venue,
			DateText: eventDateISO(ev), Status: ev.Status, StatusTitle: titleCase(ev.Status),
		})
	}
	s.renderAdmin(w, s.adminTemplate(adminEventsPage),
		eventsPageData{User: user, CSRF: rawCSRF(r), Active: "events", Events: rows})
}

// eventsCreate is POST /admin/events (app/main.py:233-260): validate the
// code first, then times, then insert event + hashed code + optional
// assign-all + audit in one transaction.
func (s *Server) eventsCreate(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, session, _ := adminUserSession(r)
	if !s.checkAdminCSRF(w, r, session) {
		return
	}
	code, ok := validateEventCode(r.PostFormValue("event_code"))
	if !ok {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgEventCode)
		return
	}
	in, msg := s.parseEventInput(r)
	if msg != "" {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msg)
		return
	}
	now := s.now()
	assignAll := r.PostFormValue("assign_all") == "true"
	ev := repo.Event{
		Name: in.Name, Venue: in.Venue, Description: in.Description, EventDate: in.EventDate,
		AttendanceOpen: in.AttendanceOpen, EventStart: in.EventStart,
		LateAfter: in.LateAfter, AttendanceClose: in.AttendanceClose,
		CheckoutOpen: in.CheckoutOpen, CheckoutClose: in.CheckoutClose,
		Status: "active", CreatedBy: &user.ID, CreatedAt: now, UpdatedAt: now,
	}
	err := s.store.Tx(r.Context(), func(tx *repo.Store) error {
		id, err := tx.CreateEvent(r.Context(), ev)
		if err != nil {
			return err
		}
		if _, err := tx.CreateEventCode(r.Context(), repo.EventCode{
			EventID: id, CodeHash: auth.Digest(code),
			ValidFrom: in.AttendanceOpen, ValidUntil: in.AttendanceClose,
		}); err != nil {
			return err
		}
		if assignAll {
			if _, err := tx.AssignAllActive(r.Context(), id); err != nil {
				return err
			}
		}
		_, err = tx.AppendAudit(r.Context(), repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, EventID: &id, IPAddress: clientIP(r),
			Action: "event_created", Result: "success",
			MetadataJSON: metadataAny(map[string]bool{"assigned_all": assignAll}),
		})
		return err
	})
	if err != nil {
		s.logger.Error("create event", "error", err)
		s.internalError(w)
		return
	}
	stdhttp.Redirect(w, r, "/admin/events", stdhttp.StatusSeeOther)
}

// eventID parses the {id} path segment.
func eventID(r *stdhttp.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}
