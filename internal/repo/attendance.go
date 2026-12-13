package repo

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"attendancething/internal/db"
)

// Attendance mirrors app/models.py Attendance.
type Attendance struct {
	ID           int64
	EventID      int64
	StudentID    int64
	TimeIn       time.Time
	TimeOut      *time.Time
	Status       string
	Method       string
	SessionID    *int64
	ManualReason string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

const attendanceCols = `id, event_id, student_id, time_in, time_out, status, method,
	session_id, manual_reason, created_at, updated_at`

func scanAttendance(row interface{ Scan(...any) error }) (Attendance, error) {
	var a Attendance
	var inS, createdS, updatedS string
	var outS sql.NullString
	var sessionID sql.NullInt64
	if err := row.Scan(&a.ID, &a.EventID, &a.StudentID, &inS, &outS, &a.Status,
		&a.Method, &sessionID, &a.ManualReason, &createdS, &updatedS); err != nil {
		return Attendance{}, opErr("scan attendance", err)
	}
	var err error
	if a.TimeIn, err = db.ParseTime(inS); err != nil {
		return Attendance{}, opErr("scan attendance", err)
	}
	if a.TimeOut, err = parseTimePtrField(outS); err != nil {
		return Attendance{}, opErr("scan attendance", err)
	}
	if sessionID.Valid {
		v := sessionID.Int64
		a.SessionID = &v
	}
	if a.CreatedAt, err = db.ParseTime(createdS); err != nil {
		return Attendance{}, opErr("scan attendance", err)
	}
	if a.UpdatedAt, err = db.ParseTime(updatedS); err != nil {
		return Attendance{}, opErr("scan attendance", err)
	}
	return a, nil
}

// CreateAttendance inserts a row; duplicate (event_id, student_id) surfaces
// as ErrUniqueViolation (the DB constraint is the authority).
func (s *Store) CreateAttendance(ctx context.Context, a Attendance) (int64, error) {
	if a.Method == "" {
		a.Method = "automatic"
	}
	res, err := s.exec(ctx, `INSERT INTO attendance (event_id, student_id, time_in, time_out,
		status, method, session_id, manual_reason, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.EventID, a.StudentID, db.FormatTime(a.TimeIn), timePtrArg(a.TimeOut),
		a.Status, a.Method, idPtrArg(a.SessionID), a.ManualReason,
		timeArg(a.CreatedAt), timeArg(a.UpdatedAt))
	if err != nil {
		return 0, wrap("create attendance", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("create attendance: %w", err)
	}
	return id, nil
}

// GetAttendance returns the row for (event, student); sql.ErrNoRows absent.
func (s *Store) GetAttendance(ctx context.Context, eventID, studentID int64) (Attendance, error) {
	row := s.sqldb.QueryRowContext(ctx, "SELECT "+attendanceCols+
		" FROM attendance WHERE event_id = ? AND student_id = ?", eventID, studentID)
	return scanAttendance(row)
}

// ListRecentAttendance returns the latest rows for an event (dashboard order).
func (s *Store) ListRecentAttendance(ctx context.Context, eventID int64, limit int) ([]Attendance, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.sqldb.QueryContext(ctx, "SELECT "+attendanceCols+
		" FROM attendance WHERE event_id = ? ORDER BY time_in DESC LIMIT ?", eventID, limit)
	if err != nil {
		return nil, fmt.Errorf("list recent attendance: %w", err)
	}
	defer rows.Close()
	var out []Attendance
	for rows.Next() {
		a, err := scanAttendance(rows)
		if err != nil {
			return nil, opErr("list recent attendance", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateAttendanceManual mirrors the manual-attendance route's field writes.
func (s *Store) UpdateAttendanceManual(ctx context.Context, id int64, status, reason string) error {
	res, err := s.exec(ctx, `UPDATE attendance SET status=?, method='manual', manual_reason=?,
		updated_at=? WHERE id=?`, status, reason, timeArg(time.Time{}), id)
	if err != nil {
		return wrap("update attendance manual", err)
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

// UpdateAttendanceTimeOut records checkout on one attendance row (PR-09):
// sets time_out and bumps updated_at, leaving status/method untouched. The
// time_out IS NULL guard makes a second checkout a no-row update
// (ErrNotFound) so the handler can answer idempotently without a duplicate
// audit.
func (s *Store) UpdateAttendanceTimeOut(ctx context.Context, id int64, at time.Time) error {
	res, err := s.exec(ctx, `UPDATE attendance SET time_out=?, updated_at=?
		WHERE id=? AND time_out IS NULL`, db.FormatTime(at), timeArg(time.Time{}), id)
	if err != nil {
		return wrap("update attendance time_out", err)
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

// CountAttendanceByStatus counts rows for (event, status) — dashboard counts.
func (s *Store) CountAttendanceByStatus(ctx context.Context, eventID int64, status string) (int, error) {
	var n int
	err := s.sqldb.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM attendance WHERE event_id = ? AND status = ?", eventID, status).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count attendance: %w", err)
	}
	return n, nil
}

// --- Device sessions --------------------------------------------------------

// AttendanceSession mirrors app/models.py AttendanceSession.
type AttendanceSession struct {
	ID               int64
	EventID          int64
	SessionTokenHash string
	CSRFTokenHash    string
	StudentID        *int64
	IPAddress        string
	UserAgentHash    string
	FirstSeen        time.Time
	SubmittedAt      *time.Time
	Used             bool
	OverrideAllowed  bool
}

const sessionCols = `id, event_id, session_token_hash, csrf_token_hash, student_id,
	ip_address, user_agent_hash, first_seen, submitted_at, used, override_allowed`

func scanSession(row interface{ Scan(...any) error }) (AttendanceSession, error) {
	var sess AttendanceSession
	var studentID sql.NullInt64
	var firstS string
	var submittedS sql.NullString
	var used, override int
	if err := row.Scan(&sess.ID, &sess.EventID, &sess.SessionTokenHash, &sess.CSRFTokenHash,
		&studentID, &sess.IPAddress, &sess.UserAgentHash, &firstS, &submittedS,
		&used, &override); err != nil {
		return AttendanceSession{}, opErr("scan attendance session", err)
	}
	var err error
	if studentID.Valid {
		v := studentID.Int64
		sess.StudentID = &v
	}
	if sess.FirstSeen, err = db.ParseTime(firstS); err != nil {
		return AttendanceSession{}, opErr("scan attendance session", err)
	}
	if sess.SubmittedAt, err = parseTimePtrField(submittedS); err != nil {
		return AttendanceSession{}, opErr("scan attendance session", err)
	}
	sess.Used = used != 0
	sess.OverrideAllowed = override != 0
	return sess, nil
}

// CreateSession inserts a device session.
func (s *Store) CreateSession(ctx context.Context, sess AttendanceSession) (int64, error) {
	res, err := s.exec(ctx, `INSERT INTO attendance_sessions (event_id, session_token_hash,
		csrf_token_hash, student_id, ip_address, user_agent_hash, first_seen, submitted_at,
		used, override_allowed) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sess.EventID, sess.SessionTokenHash, sess.CSRFTokenHash, idPtrArg(sess.StudentID),
		sess.IPAddress, sess.UserAgentHash, timeArg(sess.FirstSeen),
		timePtrArg(sess.SubmittedAt), boolArg(sess.Used), boolArg(sess.OverrideAllowed))
	if err != nil {
		return 0, wrap("create session", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("create session: %w", err)
	}
	return id, nil
}

// GetSessionByTokenHash mirrors get_or_create_public_session lookup.
func (s *Store) GetSessionByTokenHash(ctx context.Context, eventID int64, hash string) (AttendanceSession, error) {
	row := s.sqldb.QueryRowContext(ctx, "SELECT "+sessionCols+
		" FROM attendance_sessions WHERE event_id = ? AND session_token_hash = ?", eventID, hash)
	return scanSession(row)
}

// GetSessionByID returns sql.ErrNoRows when absent.
func (s *Store) GetSessionByID(ctx context.Context, id int64) (AttendanceSession, error) {
	row := s.sqldb.QueryRowContext(ctx, "SELECT "+sessionCols+" FROM attendance_sessions WHERE id = ?", id)
	return scanSession(row)
}

// MarkSessionUsed records a successful submission on the session.
func (s *Store) MarkSessionUsed(ctx context.Context, id, studentID int64, at time.Time) error {
	res, err := s.exec(ctx, `UPDATE attendance_sessions
		SET used=1, override_allowed=0, student_id=?, submitted_at=? WHERE id=?`,
		studentID, db.FormatTime(at), id)
	if err != nil {
		return wrap("mark session used", err)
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

// SetSessionOverride sets override_allowed (admin device-session override).
func (s *Store) SetSessionOverride(ctx context.Context, id int64, allowed bool) error {
	res, err := s.exec(ctx, "UPDATE attendance_sessions SET override_allowed=? WHERE id=?",
		boolArg(allowed), id)
	if err != nil {
		return wrap("set session override", err)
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

// ListUsedSessions mirrors GET /admin/sessions (used only, newest first).
func (s *Store) ListUsedSessions(ctx context.Context, limit int) ([]AttendanceSession, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.sqldb.QueryContext(ctx, "SELECT "+sessionCols+
		" FROM attendance_sessions WHERE used = 1 ORDER BY submitted_at DESC LIMIT ?", limit)
	if err != nil {
		return nil, fmt.Errorf("list used sessions: %w", err)
	}
	defer rows.Close()
	var out []AttendanceSession
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, opErr("list used sessions", err)
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// --- Failed attempts / rate limiting ----------------------------------------

// FailedAttempt mirrors app/models.py FailedAttempt.
type FailedAttempt struct {
	ID            int64
	EventID       int64
	StudentNumber string
	SessionHash   string
	IPAddress     string
	AttemptedAt   time.Time
}

// RecordFailedAttempt inserts one failure row (record_failure data access).
func (s *Store) RecordFailedAttempt(ctx context.Context, fa FailedAttempt) error {
	_, err := s.exec(ctx, `INSERT INTO failed_attempts (event_id, student_number, session_hash,
		ip_address, attempted_at) VALUES (?, ?, ?, ?, ?)`,
		fa.EventID, fa.StudentNumber, fa.SessionHash, fa.IPAddress, timeArg(fa.AttemptedAt))
	if err != nil {
		return wrap("record failed attempt", err)
	}
	return nil
}

// CountFailedAttempts mirrors attendance_service.check_rate_limit's count:
// event match, attempted_at >= since, and (identity OR session OR IP match).
func (s *Store) CountFailedAttempts(ctx context.Context, eventID int64, identity, sessionHash, ip string, since time.Time) (int, error) {
	var n int
	err := s.sqldb.QueryRowContext(ctx, `SELECT COUNT(*) FROM failed_attempts
		WHERE event_id = ? AND attempted_at >= ?
		AND (student_number = ? OR session_hash = ? OR ip_address = ?)`,
		eventID, db.FormatTime(since), identity, sessionHash, ip).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count failed attempts: %w", err)
	}
	return n, nil
}

// RateLimited reports whether the Python predicate trips at `now`:
// count >= 5 within the trailing 10 minutes (since = now - 10m, inclusive).
func (s *Store) RateLimited(ctx context.Context, eventID int64, identity, sessionHash, ip string, now time.Time) (bool, error) {
	n, err := s.CountFailedAttempts(ctx, eventID, identity, sessionHash, ip, now.Add(-10*time.Minute))
	if err != nil {
		return false, err
	}
	return n >= 5, nil
}
