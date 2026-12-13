package repo

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// BulkCriteria selects active students for bulk-assign (PR-10): exact-match
// program / year level / section, combined with AND. WholeRoster overrides
// the criteria (the UI requires it as an explicit tick). At least one
// criterion or WholeRoster must be set — the handler enforces Valid before
// any preview or apply runs.
type BulkCriteria struct {
	Program     string
	YearLevel   string
	Section     string
	WholeRoster bool
}

// Valid reports whether the criteria are safe to run: whole-roster ticked,
// or at least one exact-match criterion present.
func (c BulkCriteria) Valid() bool {
	return c.WholeRoster || c.Program != "" || c.YearLevel != "" || c.Section != ""
}

// bulkStudentWhere builds the matched-students predicate shared by preview
// and apply, so the two can never disagree on what matches. Aliased `s.` for
// the students table; the NOT IN participant subquery is added by callers.
func bulkStudentWhere(c BulkCriteria) (string, []any) {
	conds := []string{"s.status = 'active'"}
	args := []any{}
	if !c.WholeRoster {
		if c.Program != "" {
			conds = append(conds, "s.program = ?")
			args = append(args, c.Program)
		}
		if c.YearLevel != "" {
			conds = append(conds, "s.year_level = ?")
			args = append(args, c.YearLevel)
		}
		if c.Section != "" {
			conds = append(conds, "s.section = ?")
			args = append(args, c.Section)
		}
	}
	return strings.Join(conds, " AND "), args
}

// BulkBreakdownRow is one dimension value's share of a preview: how many
// matched students carry the value, how many of those are already enrolled,
// and how many would be added.
type BulkBreakdownRow struct {
	Value           string
	Matched         int
	AlreadyAssigned int
	ToAdd           int
}

// BulkPreview is the read-only result of matching criteria against an event:
// totals plus a per-dimension breakdown (program, year level, section).
type BulkPreview struct {
	Criteria        BulkCriteria
	Matched         int
	AlreadyAssigned int
	ToAdd           int
	ByProgram       []BulkBreakdownRow
	ByYearLevel     []BulkBreakdownRow
	BySection       []BulkBreakdownRow
}

func breakdownRows(m map[string]*BulkBreakdownRow) []BulkBreakdownRow {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]BulkBreakdownRow, 0, len(keys))
	for _, k := range keys {
		out = append(out, *m[k])
	}
	return out
}

// BulkPreviewCounts matches criteria (active students only) against the
// event's current participants without mutating anything.
func (s *Store) BulkPreviewCounts(ctx context.Context, eventID int64, c BulkCriteria) (BulkPreview, error) {
	where, args := bulkStudentWhere(c)
	query := `SELECT s.program, s.year_level, s.section,
		EXISTS(SELECT 1 FROM event_participants p WHERE p.event_id = ? AND p.student_id = s.id)
		FROM students s WHERE ` + where + ` ORDER BY s.id`
	rows, err := s.sqldb.QueryContext(ctx, query, append([]any{eventID}, args...)...)
	if err != nil {
		return BulkPreview{}, fmt.Errorf("bulk preview: %w", err)
	}
	defer rows.Close()
	pv := BulkPreview{Criteria: c}
	byProgram := map[string]*BulkBreakdownRow{}
	byYear := map[string]*BulkBreakdownRow{}
	bySection := map[string]*BulkBreakdownRow{}
	bump := func(m map[string]*BulkBreakdownRow, value string, already int) {
		row, ok := m[value]
		if !ok {
			row = &BulkBreakdownRow{Value: value}
			m[value] = row
		}
		row.Matched++
		row.AlreadyAssigned += already
		row.ToAdd = row.Matched - row.AlreadyAssigned
	}
	for rows.Next() {
		var program, year, section string
		var already int
		if err := rows.Scan(&program, &year, &section, &already); err != nil {
			return BulkPreview{}, opErr("bulk preview", err)
		}
		pv.Matched++
		pv.AlreadyAssigned += already
		bump(byProgram, program, already)
		bump(byYear, year, already)
		bump(bySection, section, already)
	}
	if err := rows.Err(); err != nil {
		return BulkPreview{}, fmt.Errorf("bulk preview: %w", err)
	}
	pv.ToAdd = pv.Matched - pv.AlreadyAssigned
	pv.ByProgram = breakdownRows(byProgram)
	pv.ByYearLevel = breakdownRows(byYear)
	pv.BySection = breakdownRows(bySection)
	return pv, nil
}

// ApplyBulkAssign enrolls every matched active student not already enrolled
// and reports (added, skipped) where skipped = matched − added (already
// enrolled). Idempotent: the NOT IN predicate makes re-runs add none.
// Callers run it inside a transaction with the audit row.
func (s *Store) ApplyBulkAssign(ctx context.Context, eventID int64, c BulkCriteria) (added, skipped int64, err error) {
	where, args := bulkStudentWhere(c)
	var matched int64
	if err := s.sqldb.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM students s WHERE "+where, args...).Scan(&matched); err != nil {
		return 0, 0, fmt.Errorf("bulk apply count: %w", err)
	}
	query := `INSERT INTO event_participants (event_id, student_id)
		SELECT ?, s.id FROM students s WHERE ` + where + `
		AND s.id NOT IN (SELECT student_id FROM event_participants WHERE event_id = ?)`
	res, err := s.exec(ctx, query, append(append([]any{eventID}, args...), eventID)...)
	if err != nil {
		return 0, 0, wrap("bulk apply", err)
	}
	added, err = res.RowsAffected()
	if err != nil {
		return 0, 0, fmt.Errorf("bulk apply: %w", err)
	}
	return added, matched - added, nil
}

// DistinctBulkOptions returns the distinct non-empty program / year_level /
// section values of ACTIVE students (bulk-assign form selects). Inactive
// students contribute nothing: they can never match.
func (s *Store) DistinctBulkOptions(ctx context.Context) (programs, years, sections []string, err error) {
	for _, q := range []struct {
		column string
		dst    *[]string
	}{
		{"program", &programs},
		{"year_level", &years},
		{"section", &sections},
	} {
		vals, err := s.distinctActiveColumn(ctx, q.column)
		if err != nil {
			return nil, nil, nil, err
		}
		*q.dst = vals
	}
	return programs, years, sections, nil
}

func (s *Store) distinctActiveColumn(ctx context.Context, column string) ([]string, error) {
	rows, err := s.sqldb.QueryContext(ctx,
		"SELECT DISTINCT "+column+" FROM students WHERE status = 'active' AND "+column+" <> '' ORDER BY "+column)
	if err != nil {
		return nil, fmt.Errorf("distinct bulk options: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, opErr("distinct bulk options", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// EventParticipantRow is one enrolled student on the event detail page,
// with whether an attendance row already exists (checked-in students
// cannot be removed from the event).
type EventParticipantRow struct {
	StudentID     int64
	StudentNumber string
	FirstName     string
	MiddleName    string
	LastName      string
	Program       string
	YearLevel     string
	Section       string
	Status        string
	CheckedIn     bool
}

// FullName mirrors Student.FullName for the detail list.
func (r EventParticipantRow) FullName() string {
	return Student{FirstName: r.FirstName, MiddleName: r.MiddleName, LastName: r.LastName}.FullName()
}

// ListEventParticipantsPage returns one page of an event's participants
// (last/first name order, id tiebreak) plus the unpaginated total.
func (s *Store) ListEventParticipantsPage(ctx context.Context, eventID int64, limit, offset int) ([]EventParticipantRow, int, error) {
	var total int
	if err := s.sqldb.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM event_participants WHERE event_id = ?", eventID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count event participants: %w", err)
	}
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.sqldb.QueryContext(ctx, `SELECT s.id, s.student_number, s.first_name, s.middle_name,
		s.last_name, s.program, s.year_level, s.section, s.status,
		EXISTS(SELECT 1 FROM attendance a WHERE a.event_id = ? AND a.student_id = s.id)
		FROM event_participants p JOIN students s ON s.id = p.student_id
		WHERE p.event_id = ? ORDER BY s.last_name, s.first_name, s.id LIMIT ? OFFSET ?`,
		eventID, eventID, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list event participants: %w", err)
	}
	defer rows.Close()
	var out []EventParticipantRow
	for rows.Next() {
		var r EventParticipantRow
		var checked int
		if err := rows.Scan(&r.StudentID, &r.StudentNumber, &r.FirstName, &r.MiddleName,
			&r.LastName, &r.Program, &r.YearLevel, &r.Section, &r.Status, &checked); err != nil {
			return nil, 0, opErr("list event participants", err)
		}
		r.CheckedIn = checked != 0
		out = append(out, r)
	}
	return out, total, rows.Err()
}
