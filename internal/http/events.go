package http

import (
	"context"
	"database/sql"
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
	msgCheckoutBeforeOpen = "Checkout must start at or after attendance opens."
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
	// Error + preserved form values re-render the create form inline on
	// validation failure (PR-11 item 99; status stays 400). The event
	// code is never echoed back.
	Error           string
	Invalid         map[string]bool // PR-12: fields the error concerns (aria-invalid)
	Name            string
	Venue           string
	Description     string
	EventDate       string
	AttendanceOpen  string
	EventStart      string
	LateAfter       string
	AttendanceClose string
	CheckoutOpen    string
	CheckoutClose   string
	AssignAll       bool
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
// never validates checkout because no route uses it). The returned invalid
// set names exactly the field(s) the message concerns (PR-12 item 105:
// aria-invalid is emitted per concerned field, never blanket).
func (s *Server) parseEventInput(r *stdhttp.Request) (eventInput, string, map[string]bool) {
	loc := s.locationOrUTC()
	in := eventInput{
		Name:        strings.TrimSpace(r.PostFormValue("name")),
		Venue:       strings.TrimSpace(r.PostFormValue("venue")),
		Description: strings.TrimSpace(r.PostFormValue("description")),
	}
	if in.Name == "" || in.Venue == "" {
		inv := map[string]bool{}
		if in.Name == "" {
			inv["name"] = true
		}
		if in.Venue == "" {
			inv["venue"] = true
		}
		return in, msgEventRequired, inv
	}
	date, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(r.PostFormValue("event_date")), time.UTC)
	if err != nil {
		return in, msgEventInvalidTime, map[string]bool{"event_date": true}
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
			return in, msgEventInvalidTime, map[string]bool{f.field: true}
		}
		*f.dst = t
	}
	if in.AttendanceOpen.After(in.EventStart) || in.EventStart.After(in.LateAfter) ||
		in.LateAfter.After(in.AttendanceClose) {
		return in, msgEventTimesOrder, map[string]bool{
			"attendance_open": true, "event_start": true,
			"late_after": true, "attendance_close": true}
	}
	rawOpen := strings.TrimSpace(r.PostFormValue("checkout_open"))
	rawClose := strings.TrimSpace(r.PostFormValue("checkout_close"))
	if (rawOpen == "") != (rawClose == "") {
		return in, msgCheckoutPair, map[string]bool{"checkout_open": true, "checkout_close": true}
	}
	if rawOpen != "" {
		open, err := parseLocalInput(rawOpen, loc)
		if err != nil {
			return in, msgEventInvalidTime, map[string]bool{"checkout_open": true}
		}
		close, err := parseLocalInput(rawClose, loc)
		if err != nil {
			return in, msgEventInvalidTime, map[string]bool{"checkout_close": true}
		}
		if open.After(close) {
			return in, msgCheckoutOrder, map[string]bool{"checkout_open": true, "checkout_close": true}
		}
		// PR-09 (item 79): checkout cannot open before check-in opens.
		// No upper relation to the attendance window is imposed —
		// checkout legitimately runs past attendance_close (students
		// leave after check-in ends), and a null pair falls back to the
		// event window at checkout time (§9).
		if open.Before(in.AttendanceOpen) {
			return in, msgCheckoutBeforeOpen, map[string]bool{"checkout_open": true, "attendance_open": true}
		}
		in.CheckoutOpen, in.CheckoutClose = &open, &close
	}
	return in, "", map[string]bool{}
}

// eventFromInput builds the repo row for a new event; applyEventInput is the
// matching edit-path mapper (one field list, never two).
func eventFromInput(in eventInput, userID int64, now time.Time) repo.Event {
	ev := repo.Event{CreatedBy: &userID, Status: "active", CreatedAt: now, UpdatedAt: now}
	applyEventInput(&ev, in)
	return ev
}

func applyEventInput(ev *repo.Event, in eventInput) {
	ev.Name, ev.Venue, ev.Description, ev.EventDate = in.Name, in.Venue, in.Description, in.EventDate
	ev.AttendanceOpen, ev.EventStart, ev.LateAfter, ev.AttendanceClose = in.AttendanceOpen, in.EventStart, in.LateAfter, in.AttendanceClose
	ev.CheckoutOpen, ev.CheckoutClose = in.CheckoutOpen, in.CheckoutClose
}

// beginEventAction applies the shared POST gate for the /admin/events/{id}
// actions: database available, session CSRF valid, path id parseable. It
// writes the response itself when the gate fails.
func (s *Server) beginEventAction(w stdhttp.ResponseWriter, r *stdhttp.Request) (repo.AdminUser, int64, bool) {
	if s.store == nil {
		s.internalError(w)
		return repo.AdminUser{}, 0, false
	}
	user, session, _ := adminFromContext(r)
	if !s.checkAdminCSRF(w, r, session) {
		return repo.AdminUser{}, 0, false
	}
	id, ok := pathID(r)
	if !ok {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgEventNotFound)
		return repo.AdminUser{}, 0, false
	}
	return user, id, true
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
	user, _, _ := adminFromContext(r)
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
		eventsPageData{User: user, CSRF: rawCSRF(r), Active: "events", Events: rows, Invalid: map[string]bool{}})
}

// eventsCreate is POST /admin/events (app/main.py:233-260): validate the
// code first, then times, then insert event + hashed code + optional
// assign-all + audit in one transaction.
func (s *Server) eventsCreate(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, session, _ := adminFromContext(r)
	if !s.checkAdminCSRF(w, r, session) {
		return
	}
	code, ok := validateEventCode(r.PostFormValue("event_code"))
	if !ok {
		s.renderEventCreateError(w, r, user, msgEventCode, map[string]bool{"event_code": true})
		return
	}
	in, msg, invalid := s.parseEventInput(r)
	if msg != "" {
		s.renderEventCreateError(w, r, user, msg, invalid)
		return
	}
	now := s.now()
	assignAll := r.PostFormValue("assign_all") == "true"
	ev := eventFromInput(in, user.ID, now)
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

// renderEventCreateError re-renders the events page at 400 with the
// validation summary at the top and the submitted (non-secret) values
// preserved (PR-11 item 99). The event list reloads exactly as the GET does.
func (s *Server) renderEventCreateError(w stdhttp.ResponseWriter, r *stdhttp.Request, user repo.AdminUser, msg string, invalid map[string]bool) {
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
	s.renderAdminStatus(w, s.adminTemplate(adminEventsPage), eventsPageData{
		User: user, CSRF: rawCSRF(r), Active: "events", Events: rows, Error: msg, Invalid: invalid,
		Name: r.PostFormValue("name"), Venue: r.PostFormValue("venue"),
		Description: r.PostFormValue("description"), EventDate: r.PostFormValue("event_date"),
		AttendanceOpen: r.PostFormValue("attendance_open"), EventStart: r.PostFormValue("event_start"),
		LateAfter: r.PostFormValue("late_after"), AttendanceClose: r.PostFormValue("attendance_close"),
		CheckoutOpen: r.PostFormValue("checkout_open"), CheckoutClose: r.PostFormValue("checkout_close"),
		AssignAll: r.PostFormValue("assign_all") == "true",
	}, stdhttp.StatusBadRequest)
}

// errActiveEventMissing maps rotate-code's "not found or not active" branch
// to Python's 404 (app/main.py:281-283).
var errActiveEventMissing = errors.New("active event not found")

type eventDetailPageData struct {
	User         repo.AdminUser
	CSRF         string
	Active       string
	Event        eventView
	Participants []participantRow
	Pager        pager
}

// eventDetail is GET /admin/events/{id} (new route, §9 default): schedule in
// the configured zone, dashboard counts and the action forms.
func (s *Server) eventDetail(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	id, ok := pathID(r)
	if !ok {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgEventNotFound)
		return
	}
	ev, dash, err := s.loadEvent(r.Context(), id)
	if err != nil {
		s.eventError(w, "event detail", err)
		return
	}
	user, _, _ := adminFromContext(r)
	view := eventViewOf(ev, s.locationOrUTC())
	view.Expected, view.Present, view.Late = dash.Expected, dash.Present, dash.Late
	// Participants list with the shared pager (PR-10): ?page=&per_page= on
	// the detail URL, clamped like every other list (§9-64 family).
	q := r.URL.Query()
	p := parsePagination(q)
	parts, total, err := s.store.ListEventParticipantsPage(r.Context(), id, p.PerPage, p.offset())
	if err != nil {
		s.logger.Error("list event participants", "error", err)
		s.internalError(w)
		return
	}
	if clamped := p.withTotal(total); clamped.offset() != p.offset() {
		if parts, _, err = s.store.ListEventParticipantsPage(r.Context(), id, clamped.PerPage, clamped.offset()); err != nil {
			s.logger.Error("list event participants", "error", err)
			s.internalError(w)
			return
		}
	}
	rows := make([]participantRow, 0, len(parts))
	for _, part := range parts {
		rows = append(rows, participantRow{
			StudentID: part.StudentID, FullName: part.FullName(), Number: part.StudentNumber,
			Program: part.Program, YearSection: part.YearLevel + " / " + part.Section,
			StatusTitle: titleCase(part.Status), CheckedIn: part.CheckedIn,
		})
	}
	pg := newPager(p, total, "/admin/events/"+strconv.FormatInt(id, 10), q)
	pg.Label = "participants"
	s.renderAdmin(w, s.adminTemplate(adminEventDetailPage), eventDetailPageData{
		User: user, CSRF: rawCSRF(r), Active: "events", Event: view,
		Participants: rows, Pager: pg,
	})
}

func (s *Server) loadEvent(ctx context.Context, id int64) (repo.Event, repo.Dashboard, error) {
	ev, err := s.store.GetEventByID(ctx, id)
	if err != nil {
		return repo.Event{}, repo.Dashboard{}, err
	}
	dash, err := s.store.DashboardData(ctx, id)
	if err != nil {
		return repo.Event{}, repo.Dashboard{}, err
	}
	return ev, dash, nil
}

// eventByPathID is the shared nil-store → path-id → load →404/500
// skeleton for the single-event GET pages (QR, poster, edit form).
// eventDetail keeps loadEvent because it also needs dashboard counts.
func (s *Server) eventByPathID(w stdhttp.ResponseWriter, r *stdhttp.Request, op string) (repo.Event, bool) {
	if s.store == nil {
		s.internalError(w)
		return repo.Event{}, false
	}
	id, ok := pathID(r)
	if !ok {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgEventNotFound)
		return repo.Event{}, false
	}
	ev, err := s.store.GetEventByID(r.Context(), id)
	if err != nil {
		s.eventError(w, op, err)
		return repo.Event{}, false
	}
	return ev, true
}

// eventError renders a templated 404 for a missing event and a templated 500
// for anything else (no stack leaks).
func (s *Server) eventError(w stdhttp.ResponseWriter, op string, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgEventNotFound)
		return
	}
	s.logger.Error(op, "error", err)
	s.internalError(w)
}

// eventClose is POST /admin/events/{id}/close (app/main.py:294-306): status
// closed, every enabled code disabled (validity windows untouched), audit.
// Repeat closes succeed and audit again, like Python.
func (s *Server) eventClose(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	user, id, ok := s.beginEventAction(w, r)
	if !ok {
		return
	}
	now := s.now()
	err := s.store.Tx(r.Context(), func(tx *repo.Store) error {
		ev, err := tx.GetEventByID(r.Context(), id)
		if err != nil {
			return err
		}
		ev.Status = "closed"
		if err := tx.UpdateEvent(r.Context(), ev); err != nil {
			return err
		}
		if _, err := tx.DisableAllCodes(r.Context(), id); err != nil {
			return err
		}
		_, err = tx.AppendAudit(r.Context(), repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, EventID: &id, IPAddress: clientIP(r),
			Action: "event_closed", Result: "success", MetadataJSON: "{}",
		})
		return err
	})
	if err != nil {
		s.eventError(w, "close event", err)
		return
	}
	stdhttp.Redirect(w, r, "/admin/events", stdhttp.StatusSeeOther)
}

// eventRotateCode is POST /admin/events/{id}/rotate-code
// (app/main.py:274-291): validate the new code, disable the old rows
// immediately (valid_until clamped to now), insert the new hash and audit.
func (s *Server) eventRotateCode(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	user, id, ok := s.beginEventAction(w, r)
	if !ok {
		return
	}
	code, ok := validateEventCode(r.PostFormValue("event_code"))
	if !ok {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgEventCode)
		return
	}
	now := s.now()
	err := s.store.Tx(r.Context(), func(tx *repo.Store) error {
		ev, err := tx.GetEventByID(r.Context(), id)
		if err != nil {
			return err
		}
		if ev.Status != "active" {
			return errActiveEventMissing
		}
		if _, err := tx.DisableEnabledCodes(r.Context(), id, now); err != nil {
			return err
		}
		if _, err := tx.CreateEventCode(r.Context(), repo.EventCode{
			EventID: id, CodeHash: auth.Digest(code), ValidFrom: now, ValidUntil: ev.AttendanceClose,
		}); err != nil {
			return err
		}
		_, err = tx.AppendAudit(r.Context(), repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, EventID: &id, IPAddress: clientIP(r),
			Action: "event_code_changed", Result: "success", MetadataJSON: "{}",
		})
		return err
	})
	switch {
	case errors.Is(err, errActiveEventMissing):
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgActiveEventMissing)
		return
	case err != nil:
		s.eventError(w, "rotate event code", err)
		return
	}
	stdhttp.Redirect(w, r, "/admin/events", stdhttp.StatusSeeOther)
}

// eventAssignAll is POST /admin/events/{id}/assign-all
// (app/main.py:263-271): enroll every active student not already enrolled,
// audit mode + added count. Duplicate-safe by the NOT IN predicate.
func (s *Server) eventAssignAll(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	user, id, ok := s.beginEventAction(w, r)
	if !ok {
		return
	}
	now := s.now()
	err := s.store.Tx(r.Context(), func(tx *repo.Store) error {
		if _, err := tx.GetEventByID(r.Context(), id); err != nil {
			return err
		}
		added, err := tx.AssignAllActive(r.Context(), id)
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(r.Context(), repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, EventID: &id,
			Action: "event_participants_assigned", Result: "success",
			MetadataJSON: metadataAny(map[string]any{"mode": "all_active", "added": added}),
		})
		return err
	})
	if err != nil {
		s.eventError(w, "assign all", err)
		return
	}
	stdhttp.Redirect(w, r, "/admin/events", stdhttp.StatusSeeOther)
}

type eventFormPageData struct {
	User            repo.AdminUser
	CSRF            string
	Active          string
	Error           string
	Invalid         map[string]bool // PR-12: fields the error concerns (aria-invalid)
	EventID         int64
	Name            string
	Venue           string
	Description     string
	EventDate       string
	AttendanceOpen  string
	EventStart      string
	LateAfter       string
	AttendanceClose string
	CheckoutOpen    string
	CheckoutClose   string
}

// localInputValuePtr renders an optional stored instant for a form field;
// nil (no checkout window) renders blank, which posts back as a null pair.
func localInputValuePtr(t *time.Time, loc *time.Location) string {
	if t == nil {
		return ""
	}
	return localInputValue(*t, loc)
}

// localInputValue renders a stored naive-UTC instant as the datetime-local
// value a browser edits in the configured zone (inverse of parseLocalInput).
// Seconds are kept when present so saving an edit never silently truncates a
// stored window the admin did not touch (the edit inputs use step="1").
func localInputValue(t time.Time, loc *time.Location) string {
	local := t.In(loc)
	if local.Second() != 0 || local.Nanosecond() != 0 {
		return local.Format("2006-01-02T15:04:05")
	}
	return local.Format("2006-01-02T15:04")
}

// eventEditPage is GET /admin/events/{id}/edit (new route, spec item 53;
// Python has no edit route).
func (s *Server) eventEditPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	ev, ok := s.eventByPathID(w, r, "event edit page")
	if !ok {
		return
	}
	user, _, _ := adminFromContext(r)
	loc := s.locationOrUTC()
	data := eventFormPageData{
		User: user, CSRF: rawCSRF(r), Active: "events", EventID: ev.ID, Invalid: map[string]bool{},
		Name: ev.Name, Venue: ev.Venue, Description: ev.Description,
		EventDate:       eventDateISO(ev),
		AttendanceOpen:  localInputValue(ev.AttendanceOpen, loc),
		EventStart:      localInputValue(ev.EventStart, loc),
		LateAfter:       localInputValue(ev.LateAfter, loc),
		AttendanceClose: localInputValue(ev.AttendanceClose, loc),
		CheckoutOpen:    localInputValuePtr(ev.CheckoutOpen, loc),
		CheckoutClose:   localInputValuePtr(ev.CheckoutClose, loc),
	}

	s.renderAdmin(w, s.adminTemplate(adminEventFormPage), data)
}

// eventEditPost is POST /admin/events/{id}/edit: the same field validation
// as create (items 51/53). Edit never rotates, replaces or disables a code;
// it can only widen an enabled code's validity to the new event window
// (ExtendEnabledCodeWindow), never shorten it.
func (s *Server) eventEditPost(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	user, id, ok := s.beginEventAction(w, r)
	if !ok {
		return
	}
	in, msg, invalid := s.parseEventInput(r)
	if msg != "" {
		// Inline validation summary with preserved values (item 99);
		// status stays 400 like the templated error before it.
		s.renderAdminStatus(w, s.adminTemplate(adminEventFormPage), eventFormPageData{
			User: user, CSRF: rawCSRF(r), Active: "events", Error: msg, Invalid: invalid, EventID: id,
			Name: r.PostFormValue("name"), Venue: r.PostFormValue("venue"),
			Description: r.PostFormValue("description"), EventDate: r.PostFormValue("event_date"),
			AttendanceOpen: r.PostFormValue("attendance_open"), EventStart: r.PostFormValue("event_start"),
			LateAfter: r.PostFormValue("late_after"), AttendanceClose: r.PostFormValue("attendance_close"),
			CheckoutOpen: r.PostFormValue("checkout_open"), CheckoutClose: r.PostFormValue("checkout_close"),
		}, stdhttp.StatusBadRequest)
		return
	}
	now := s.now()
	// PR-09 surfaces the checkout inputs: a posted pair (even blank, which
	// clears the window to null) wins. An edit that posts neither key —
	// programmatic callers built before the inputs existed — preserves
	// the stored window instead of erasing it (§9, PR-06 dormant rule).
	_, hasOpen := r.PostForm["checkout_open"]
	_, hasClose := r.PostForm["checkout_close"]
	postedCheckout := hasOpen || hasClose
	err := s.store.Tx(r.Context(), func(tx *repo.Store) error {
		ev, err := tx.GetEventByID(r.Context(), id)
		if err != nil {
			return err
		}
		existingOpen, existingClose := ev.CheckoutOpen, ev.CheckoutClose
		applyEventInput(&ev, in)
		if !postedCheckout {
			ev.CheckoutOpen, ev.CheckoutClose = existingOpen, existingClose
		}
		if err := tx.UpdateEvent(r.Context(), ev); err != nil {
			return err
		}
		// Widening the schedule must not leave an enabled code expiring
		// inside the event; never shorten an existing code window.
		if _, err := tx.ExtendEnabledCodeWindow(r.Context(), id, in.AttendanceOpen, in.AttendanceClose); err != nil {
			return err
		}
		_, err = tx.AppendAudit(r.Context(), repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, EventID: &id, IPAddress: clientIP(r),
			Action: "event_updated", Result: "success", MetadataJSON: "{}",
		})
		return err
	})
	if err != nil {
		s.eventError(w, "edit event", err)
		return
	}
	stdhttp.Redirect(w, r, "/admin/events/"+strconv.FormatInt(id, 10), stdhttp.StatusSeeOther)
}
