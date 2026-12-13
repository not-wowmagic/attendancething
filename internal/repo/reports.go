package repo

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"attendancething/internal/db"
)

// ReportRow is one row of an event attendance report (Python report_rows,
// app/main.py:382-385): a participant with their attendance row when one
// exists. TimeIn/Status/Method are zero/empty for absent participants; the
// HTTP layer formats them per format (CSV vs PDF empty markers differ).
type ReportRow struct {
	StudentNumber string
	FullName      string
	Program       string
	YearLevel     string
	Section       string
	TimeIn        *time.Time
	Status        string
	Method        string
}

// ForEachReportRow streams an event's report rows in Python's order
// (last_name, first_name; id breaks ties so export order is stable) without
// buffering the whole report: fn runs per row and the first fn error stops
// the stream. An unknown event simply yields no rows (Python's CSV report
// never checks the event exists; the PDF handler checks separately).
func (s *Store) ForEachReportRow(ctx context.Context, eventID int64, fn func(ReportRow) error) error {
	rows, err := s.sqldb.QueryContext(ctx, `SELECT s.student_number, s.first_name, s.middle_name,
		s.last_name, s.program, s.year_level, s.section,
		a.time_in, a.status, a.method
		FROM students s
		JOIN event_participants p ON p.student_id = s.id
		LEFT JOIN attendance a ON a.student_id = s.id AND a.event_id = ?
		WHERE p.event_id = ?
		ORDER BY s.last_name, s.first_name, s.id`, eventID, eventID)
	if err != nil {
		return fmt.Errorf("report rows: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var st Student
		var timeInS, status, method sql.NullString
		if err := rows.Scan(&st.StudentNumber, &st.FirstName, &st.MiddleName, &st.LastName,
			&st.Program, &st.YearLevel, &st.Section, &timeInS, &status, &method); err != nil {
			return opErr("report rows", err)
		}
		row := ReportRow{
			StudentNumber: st.StudentNumber, FullName: st.FullName(), Program: st.Program,
			YearLevel: st.YearLevel, Section: st.Section,
			Status: status.String, Method: method.String,
		}
		if timeInS.Valid && timeInS.String != "" {
			t, err := db.ParseTime(timeInS.String)
			if err != nil {
				return opErr("report rows", err)
			}
			row.TimeIn = &t
		}
		if err := fn(row); err != nil {
			return err
		}
	}
	return rows.Err()
}

// UsedSessionRow joins a used device session with its student and event
// (Python's GET /admin/sessions inner joins, app/main.py:457-459). Sessions
// without a student never appear, exactly as in Python.
type UsedSessionRow struct {
	Session       AttendanceSession
	StudentNumber string
	StudentName   string
	EventName     string
}

// ListUsedSessionsPage returns one page of used sessions newest-first plus
// the unpaginated total (spec §4 pagination replaces Python's LIMIT 200).
func (s *Store) ListUsedSessionsPage(ctx context.Context, limit, offset int) ([]UsedSessionRow, int, error) {
	where := "FROM attendance_sessions a JOIN students s ON s.id = a.student_id JOIN events e ON e.id = a.event_id WHERE a.used = 1"
	var total int
	if err := s.sqldb.QueryRowContext(ctx, "SELECT COUNT(*) "+where).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count used sessions: %w", err)
	}
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.sqldb.QueryContext(ctx, `SELECT `+sessionColsPrefixed("a")+`,
		s.student_number, s.first_name, s.middle_name, s.last_name, e.name
		`+where+` ORDER BY a.submitted_at DESC, a.id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list used sessions page: %w", err)
	}
	defer rows.Close()
	var out []UsedSessionRow
	for rows.Next() {
		var r UsedSessionRow
		var first, middle, last string
		if err := scanUsedSessionRow(rows, &r, &first, &middle, &last); err != nil {
			return nil, 0, opErr("list used sessions page", err)
		}
		st := Student{FirstName: first, MiddleName: middle, LastName: last}
		r.StudentName = st.FullName()
		out = append(out, r)
	}
	return out, total, rows.Err()
}

// sessionColsPrefixed is sessionCols with an owning alias for joins.
func sessionColsPrefixed(alias string) string {
	prefixed := ""
	for i, c := range []string{"id", "event_id", "session_token_hash", "csrf_token_hash", "student_id", "ip_address", "user_agent_hash", "first_seen", "submitted_at", "used", "override_allowed"} {
		if i > 0 {
			prefixed += ", "
		}
		prefixed += alias + "." + c
	}
	return prefixed
}

func scanUsedSessionRow(row interface{ Scan(...any) error }, r *UsedSessionRow, first, middle, last *string) error {
	var sess AttendanceSession
	var studentID sql.NullInt64
	var firstS string
	var submittedS sql.NullString
	var used, override int
	if err := row.Scan(&sess.ID, &sess.EventID, &sess.SessionTokenHash, &sess.CSRFTokenHash,
		&studentID, &sess.IPAddress, &sess.UserAgentHash, &firstS, &submittedS,
		&used, &override, &r.StudentNumber, first, middle, last, &r.EventName); err != nil {
		return err
	}
	if studentID.Valid {
		v := studentID.Int64
		sess.StudentID = &v
	}
	t, err := db.ParseTime(firstS)
	if err != nil {
		return err
	}
	sess.FirstSeen = t
	if sess.SubmittedAt, err = parseTimePtrField(submittedS); err != nil {
		return err
	}
	sess.Used = used != 0
	sess.OverrideAllowed = override != 0
	r.Session = sess
	return nil
}
