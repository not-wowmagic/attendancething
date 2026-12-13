package repo

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"attendancething/internal/db"
)

// Event mirrors app/models.py Event (incl. dormant description/checkout
// fields, which Python stores but no route reads — ledger D8).
type Event struct {
	ID              int64
	Name            string
	Description     string
	Venue           string
	EventDate       time.Time // date only; stored YYYY-MM-DD
	AttendanceOpen  time.Time
	EventStart      time.Time
	LateAfter       time.Time
	AttendanceClose time.Time
	CheckoutOpen    *time.Time
	CheckoutClose   *time.Time
	Status          string
	CreatedBy       *int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

const eventCols = `id, name, description, venue, event_date, attendance_open, event_start,
	late_after, attendance_close, checkout_open, checkout_close, status, created_by,
	created_at, updated_at`

func scanEvent(row interface{ Scan(...any) error }) (Event, error) {
	var ev Event
	var dateStr sql.NullString
	var openS, startS, lateS, closeS, createdS, updatedS string
	var coOpen, coClose sql.NullString
	var createdBy sql.NullInt64
	if err := row.Scan(&ev.ID, &ev.Name, &ev.Description, &ev.Venue, &dateStr,
		&openS, &startS, &lateS, &closeS, &coOpen, &coClose, &ev.Status, &createdBy,
		&createdS, &updatedS); err != nil {
		return Event{}, opErr("scan event", err)
	}
	var err error
	if dateStr.Valid && dateStr.String != "" {
		// event_date may come back RFC3339-timestamped (DATE-affinity quirk);
		// keep only the date part.
		s := dateStr.String
		if len(s) > 10 {
			// RFC3339 full timestamp starts with YYYY-MM-DDTHH...
			ev.EventDate, err = db.ParseDate(s[:10])
		} else {
			ev.EventDate, err = db.ParseDate(s)
		}
		if err != nil {
			return Event{}, opErr("scan event", err)
		}
	}
	if ev.AttendanceOpen, err = db.ParseTime(openS); err != nil {
		return Event{}, opErr("scan event", err)
	}
	if ev.EventStart, err = db.ParseTime(startS); err != nil {
		return Event{}, opErr("scan event", err)
	}
	if ev.LateAfter, err = db.ParseTime(lateS); err != nil {
		return Event{}, opErr("scan event", err)
	}
	if ev.AttendanceClose, err = db.ParseTime(closeS); err != nil {
		return Event{}, opErr("scan event", err)
	}
	if ev.CheckoutOpen, err = parseTimePtrField(coOpen); err != nil {
		return Event{}, opErr("scan event", err)
	}
	if ev.CheckoutClose, err = parseTimePtrField(coClose); err != nil {
		return Event{}, opErr("scan event", err)
	}
	if createdBy.Valid {
		v := createdBy.Int64
		ev.CreatedBy = &v
	}
	if ev.CreatedAt, err = db.ParseTime(createdS); err != nil {
		return Event{}, opErr("scan event", err)
	}
	if ev.UpdatedAt, err = db.ParseTime(updatedS); err != nil {
		return Event{}, opErr("scan event", err)
	}
	return ev, nil
}

func idPtrArg(id *int64) any {
	if id == nil {
		return nil
	}
	return *id
}

// CreateEvent inserts an event (status defaults "active", description "").
func (s *Store) CreateEvent(ctx context.Context, ev Event) (int64, error) {
	if ev.Status == "" {
		ev.Status = "active"
	}
	res, err := s.exec(ctx, `INSERT INTO events (name, description, venue, event_date,
		attendance_open, event_start, late_after, attendance_close, checkout_open,
		checkout_close, status, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.Name, ev.Description, ev.Venue, db.FormatDate(ev.EventDate),
		db.FormatTime(ev.AttendanceOpen), db.FormatTime(ev.EventStart),
		db.FormatTime(ev.LateAfter), db.FormatTime(ev.AttendanceClose),
		timePtrArg(ev.CheckoutOpen), timePtrArg(ev.CheckoutClose),
		ev.Status, idPtrArg(ev.CreatedBy), timeArg(ev.CreatedAt), timeArg(ev.UpdatedAt))
	if err != nil {
		return 0, wrap("create event", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("create event: %w", err)
	}
	return id, nil
}

// GetEventByID returns sql.ErrNoRows when absent.
func (s *Store) GetEventByID(ctx context.Context, id int64) (Event, error) {
	row := s.sqldb.QueryRowContext(ctx, "SELECT "+eventCols+" FROM events WHERE id = ?", id)
	return scanEvent(row)
}

// UpdateEvent writes all mutable fields and always bumps updated_at to now
// (Python onupdate=utcnow). ErrNotFound when no row matches.
func (s *Store) UpdateEvent(ctx context.Context, ev Event) error {
	res, err := s.exec(ctx, `UPDATE events SET name=?, description=?, venue=?, event_date=?,
		attendance_open=?, event_start=?, late_after=?, attendance_close=?, checkout_open=?,
		checkout_close=?, status=?, created_by=?, updated_at=? WHERE id=?`,
		ev.Name, ev.Description, ev.Venue, db.FormatDate(ev.EventDate),
		db.FormatTime(ev.AttendanceOpen), db.FormatTime(ev.EventStart),
		db.FormatTime(ev.LateAfter), db.FormatTime(ev.AttendanceClose),
		timePtrArg(ev.CheckoutOpen), timePtrArg(ev.CheckoutClose),
		ev.Status, idPtrArg(ev.CreatedBy), timeArg(time.Time{}), ev.ID)
	if err != nil {
		return wrap("update event", err)
	}
	n, err := rowsAffected(res)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteEvent hard-deletes by id.
func (s *Store) DeleteEvent(ctx context.Context, id int64) error {
	res, err := s.exec(ctx, "DELETE FROM events WHERE id = ?", id)
	if err != nil {
		return wrap("delete event", err)
	}
	n, err := rowsAffected(res)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListEvents mirrors GET /admin/events ordering (event_date DESC).
func (s *Store) ListEvents(ctx context.Context) ([]Event, error) {
	rows, err := s.sqldb.QueryContext(ctx, "SELECT "+eventCols+" FROM events ORDER BY event_date DESC, id DESC")
	if err != nil {
		return nil, fmt.Errorf("list events: %w", err)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, opErr("list events", err)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// IsOpenAt reports whether now lies inside [AttendanceOpen, AttendanceClose]
// (inclusive), the window predicate the public form and submit path share.
func (e Event) IsOpenAt(now time.Time) bool {
	return !now.Before(e.AttendanceOpen) && !now.After(e.AttendanceClose)
}

// CheckoutWindow returns the resolved check-out window (PR-09): the
// explicit checkout pair when both bounds are set, otherwise the event
// attendance window (the spec's fallback). A half-set pair — only
// possible via direct DB writes; the forms enforce both-or-neither —
// falls back like an unset pair.
func (e Event) CheckoutWindow() (open, close time.Time) {
	if e.CheckoutOpen != nil && e.CheckoutClose != nil {
		return *e.CheckoutOpen, *e.CheckoutClose
	}
	return e.AttendanceOpen, e.AttendanceClose
}

// ListActiveEventsOnDate returns today's active events ordered by
// attendance_open then id (data access for the PR-05 current-event
// resolution in internal/http, which picks by window/pin).
func (s *Store) ListActiveEventsOnDate(ctx context.Context, dateText string) ([]Event, error) {
	rows, err := s.sqldb.QueryContext(ctx, `SELECT `+eventCols+` FROM events
		WHERE status = 'active' AND event_date = ? ORDER BY attendance_open, id`, dateText)
	if err != nil {
		return nil, fmt.Errorf("list active events on date: %w", err)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, opErr("list active events on date", err)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// --- Participants -----------------------------------------------------------

// AddParticipant inserts one (event, student) row; the UNIQUE constraint is
// the authority and surfaces as ErrUniqueViolation.
func (s *Store) AddParticipant(ctx context.Context, eventID, studentID int64) error {
	_, err := s.exec(ctx, "INSERT INTO event_participants (event_id, student_id) VALUES (?, ?)", eventID, studentID)
	if err != nil {
		return wrap("add participant", err)
	}
	return nil
}

// IsParticipant reports whether the pair exists.
func (s *Store) IsParticipant(ctx context.Context, eventID, studentID int64) (bool, error) {
	var n int
	err := s.sqldb.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM event_participants WHERE event_id = ? AND student_id = ?",
		eventID, studentID).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("is participant: %w", err)
	}
	return n > 0, nil
}

// ListParticipantIDs returns student ids enrolled in the event, by id.
func (s *Store) ListParticipantIDs(ctx context.Context, eventID int64) ([]int64, error) {
	rows, err := s.sqldb.QueryContext(ctx,
		"SELECT student_id FROM event_participants WHERE event_id = ? ORDER BY student_id", eventID)
	if err != nil {
		return nil, fmt.Errorf("list participants: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, opErr("list participants", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// AssignAllActive enrolls every active student not already enrolled
// (mirrors POST /admin/events/{id}/assign-all). Returns rows added.
func (s *Store) AssignAllActive(ctx context.Context, eventID int64) (int64, error) {
	res, err := s.exec(ctx, `INSERT INTO event_participants (event_id, student_id)
		SELECT ?, id FROM students WHERE status = 'active'
		AND id NOT IN (SELECT student_id FROM event_participants WHERE event_id = ?)`, eventID, eventID)
	if err != nil {
		return 0, wrap("assign all active", err)
	}
	return res.RowsAffected()
}

// RemoveParticipant deletes one enrollment.
func (s *Store) RemoveParticipant(ctx context.Context, eventID, studentID int64) error {
	res, err := s.exec(ctx, "DELETE FROM event_participants WHERE event_id = ? AND student_id = ?",
		eventID, studentID)
	if err != nil {
		return wrap("remove participant", err)
	}
	n, err := rowsAffected(res)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Event codes ------------------------------------------------------------

// EventCode mirrors app/models.py EventCode.
type EventCode struct {
	ID         int64
	EventID    int64
	CodeHash   string
	ValidFrom  time.Time
	ValidUntil time.Time
	Enabled    bool
}

const eventCodeCols = "id, event_id, code_hash, valid_from, valid_until, enabled"

func scanEventCode(row interface{ Scan(...any) error }) (EventCode, error) {
	var c EventCode
	var fromS, untilS string
	var enabled int
	if err := row.Scan(&c.ID, &c.EventID, &c.CodeHash, &fromS, &untilS, &enabled); err != nil {
		return EventCode{}, opErr("scan event code", err)
	}
	var err error
	if c.ValidFrom, err = db.ParseTime(fromS); err != nil {
		return EventCode{}, opErr("scan event code", err)
	}
	if c.ValidUntil, err = db.ParseTime(untilS); err != nil {
		return EventCode{}, opErr("scan event code", err)
	}
	c.Enabled = enabled != 0
	return c, nil
}

// CreateEventCode inserts a code row. Python parity: enabled always starts
// true (the Python column default; create/rotate routes omit it) — disable
// afterwards via DisableEventCode(s).
func (s *Store) CreateEventCode(ctx context.Context, c EventCode) (int64, error) {
	res, err := s.exec(ctx, `INSERT INTO event_codes (event_id, code_hash, valid_from, valid_until, enabled)
		VALUES (?, ?, ?, ?, ?)`,
		c.EventID, c.CodeHash, db.FormatTime(c.ValidFrom), db.FormatTime(c.ValidUntil), boolArg(true))
	if err != nil {
		return 0, wrap("create event code", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("create event code: %w", err)
	}
	return id, nil
}

// ListEventCodes returns all codes for the event, oldest first.
func (s *Store) ListEventCodes(ctx context.Context, eventID int64) ([]EventCode, error) {
	rows, err := s.sqldb.QueryContext(ctx,
		"SELECT "+eventCodeCols+" FROM event_codes WHERE event_id = ? ORDER BY id", eventID)
	if err != nil {
		return nil, fmt.Errorf("list event codes: %w", err)
	}
	defer rows.Close()
	var out []EventCode
	for rows.Next() {
		c, err := scanEventCode(rows)
		if err != nil {
			return nil, opErr("list event codes", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// EnabledCodesInWindow returns enabled codes whose [valid_from, valid_until]
// window contains now (data access for PR-05 verification).
func (s *Store) EnabledCodesInWindow(ctx context.Context, eventID int64, now time.Time) ([]EventCode, error) {
	rows, err := s.sqldb.QueryContext(ctx,
		"SELECT "+eventCodeCols+` FROM event_codes
		 WHERE event_id = ? AND enabled = 1 AND valid_from <= ? AND valid_until >= ? ORDER BY id`,
		eventID, db.FormatTime(now), db.FormatTime(now))
	if err != nil {
		return nil, fmt.Errorf("enabled codes in window: %w", err)
	}
	defer rows.Close()
	var out []EventCode
	for rows.Next() {
		c, err := scanEventCode(rows)
		if err != nil {
			return nil, opErr("enabled codes in window", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DisableEventCode disables one code row.
func (s *Store) DisableEventCode(ctx context.Context, id int64) error {
	res, err := s.exec(ctx, "UPDATE event_codes SET enabled = 0 WHERE id = ?", id)
	if err != nil {
		return wrap("disable event code", err)
	}
	n, err := rowsAffected(res)
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DisableEnabledCodes disables all enabled codes for the event and clamps
// valid_until to until (rotate-code data access; Python sets
// min(valid_until, now) the same way). Returns rows changed.
func (s *Store) DisableEnabledCodes(ctx context.Context, eventID int64, until time.Time) (int64, error) {
	res, err := s.exec(ctx, `UPDATE event_codes SET enabled = 0,
		valid_until = MIN(valid_until, ?) WHERE event_id = ? AND enabled = 1`,
		db.FormatTime(until), eventID)
	if err != nil {
		return 0, wrap("disable enabled codes", err)
	}
	return res.RowsAffected()
}

// DisableAllCodes disables every code for the event without touching the
// validity window (POST /admin/events/{id}/close: Python sets status closed
// and enabled=False only, app/main.py:301-303).
func (s *Store) DisableAllCodes(ctx context.Context, eventID int64) (int64, error) {
	res, err := s.exec(ctx, "UPDATE event_codes SET enabled = 0 WHERE event_id = ? AND enabled = 1", eventID)
	if err != nil {
		return 0, wrap("disable all codes", err)
	}
	return res.RowsAffected()
}

// ExtendEnabledCodeWindow widens enabled codes' validity to at least the
// event's (new) window without ever shortening it. Editing a schedule must
// not silently invalidate a code the students already hold; extending a
// window is the only direction that can keep that promise while avoiding a
// code that expires inside its own event. Returns rows changed.
func (s *Store) ExtendEnabledCodeWindow(ctx context.Context, eventID int64, open, close time.Time) (int64, error) {
	res, err := s.exec(ctx, `UPDATE event_codes
		SET valid_from = MIN(valid_from, ?), valid_until = MAX(valid_until, ?)
		WHERE event_id = ? AND enabled = 1 AND (valid_from > ? OR valid_until < ?)`,
		db.FormatTime(open), db.FormatTime(close), eventID,
		db.FormatTime(open), db.FormatTime(close))
	if err != nil {
		return 0, wrap("extend code window", err)
	}
	return res.RowsAffected()
}
