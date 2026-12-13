package repo

import (
	"context"
	"fmt"
	"strings"
	"time"

	"attendancething/internal/db"
)

// Student mirrors app/models.py Student.
type Student struct {
	ID                int64
	StudentNumber     string
	FirstName         string
	MiddleName        string
	LastName          string
	Program           string
	YearLevel         string
	Section           string
	AttendancePINHash string
	Status            string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// FullName mirrors the Python property: non-empty parts joined by spaces.
func (s Student) FullName() string {
	out := ""
	for _, p := range []string{s.FirstName, s.MiddleName, s.LastName} {
		if p != "" {
			if out != "" {
				out += " "
			}
			out += p
		}
	}
	return out
}

const studentCols = `id, student_number, first_name, middle_name, last_name, program,
	year_level, section, attendance_pin_hash, status, created_at, updated_at`

func scanStudent(row interface{ Scan(...any) error }) (Student, error) {
	var s Student
	var created, updated string
	err := row.Scan(&s.ID, &s.StudentNumber, &s.FirstName, &s.MiddleName, &s.LastName,
		&s.Program, &s.YearLevel, &s.Section, &s.AttendancePINHash, &s.Status, &created, &updated)
	if err != nil {
		return Student{}, opErr("scan student", err)
	}
	if s.CreatedAt, err = db.ParseTime(created); err != nil {
		return Student{}, opErr("scan student", err)
	}
	if s.UpdatedAt, err = db.ParseTime(updated); err != nil {
		return Student{}, opErr("scan student", err)
	}
	return s, nil
}

// CreateStudent inserts a student (status defaults to "active" like Python).
func (s *Store) CreateStudent(ctx context.Context, st Student) (int64, error) {
	if st.Status == "" {
		st.Status = "active"
	}
	res, err := s.exec(ctx, `INSERT INTO students (student_number, first_name, middle_name, last_name,
		program, year_level, section, attendance_pin_hash, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		st.StudentNumber, st.FirstName, st.MiddleName, st.LastName, st.Program,
		st.YearLevel, st.Section, st.AttendancePINHash, st.Status,
		timeArg(st.CreatedAt), timeArg(st.UpdatedAt))
	if err != nil {
		return 0, wrap("create student", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("create student: %w", err)
	}
	return id, nil
}

// GetStudentByID returns sql.ErrNoRows when absent.
func (s *Store) GetStudentByID(ctx context.Context, id int64) (Student, error) {
	row := s.sqldb.QueryRowContext(ctx, "SELECT "+studentCols+" FROM students WHERE id = ?", id)
	st, err := scanStudent(row)
	if err != nil {
		return Student{}, opErr("scan student", err)
	}
	return st, nil
}

// GetStudentByNumber returns sql.ErrNoRows when absent.
func (s *Store) GetStudentByNumber(ctx context.Context, number string) (Student, error) {
	row := s.sqldb.QueryRowContext(ctx, "SELECT "+studentCols+" FROM students WHERE student_number = ?", number)
	return scanStudent(row)
}

// UpdateStudent writes all mutable fields and always bumps updated_at to now
// (Python onupdate=utcnow). Returns ErrNotFound when no row matches.
func (s *Store) UpdateStudent(ctx context.Context, st Student) error {
	res, err := s.exec(ctx, `UPDATE students SET student_number=?, first_name=?, middle_name=?,
		last_name=?, program=?, year_level=?, section=?, attendance_pin_hash=?, status=?, updated_at=?
		WHERE id=?`,
		st.StudentNumber, st.FirstName, st.MiddleName, st.LastName, st.Program,
		st.YearLevel, st.Section, st.AttendancePINHash, st.Status,
		timeArg(time.Time{}), st.ID)
	if err != nil {
		return wrap("update student", err)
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

// SetStudentPINHash replaces the stored PIN hash (regenerate-pin data access;
// hashing itself is PR-04).
func (s *Store) SetStudentPINHash(ctx context.Context, id int64, hash string) error {
	res, err := s.exec(ctx, "UPDATE students SET attendance_pin_hash=?, updated_at=? WHERE id=?",
		hash, timeArg(time.Time{}), id)
	if err != nil {
		return wrap("set student pin hash", err)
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

// DeleteStudent hard-deletes by id (FKs may refuse when referenced).
func (s *Store) DeleteStudent(ctx context.Context, id int64) error {
	res, err := s.exec(ctx, "DELETE FROM students WHERE id = ?", id)
	if err != nil {
		return wrap("delete student", err)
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

// StudentQuery is the students list filter set: a free-text term matched
// against the Python fields, plus an optional exact section filter.
type StudentQuery struct {
	Term    string
	Section string
}

// SearchStudentsPage mirrors GET /admin/students' filters: substring match
// (SQL LIKE, Python's ilike on SQLite) over
// student_number/first_name/last_name/program/section, ordered by
// last_name, first_name (id breaks ties so pagination is stable). It also
// returns the unpaginated total so the HTTP layer can size its pager.
// Python truncated at LIMIT 100; paging replaces that (spec §4 pagination).
func (s *Store) SearchStudentsPage(ctx context.Context, filter StudentQuery, limit, offset int) ([]Student, int, error) {
	conds := []string{}
	args := []any{}
	if term := strings.TrimSpace(filter.Term); term != "" { // Python: q.strip()
		like := "%" + term + "%"
		conds = append(conds, `(student_number LIKE ? OR first_name LIKE ? OR last_name LIKE ?
			OR program LIKE ? OR section LIKE ?)`)
		args = append(args, like, like, like, like, like)
	}
	if section := strings.TrimSpace(filter.Section); section != "" {
		conds = append(conds, "section = ?")
		args = append(args, section)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int
	if err := s.sqldb.QueryRowContext(ctx, "SELECT COUNT(*) FROM students"+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count students: %w", err)
	}
	if limit <= 0 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	query := "SELECT " + studentCols + " FROM students" + where +
		" ORDER BY last_name, first_name, id LIMIT ? OFFSET ?"
	rows, err := s.sqldb.QueryContext(ctx, query, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("search students: %w", err)
	}
	defer rows.Close()
	var out []Student
	for rows.Next() {
		st, err := scanStudent(rows)
		if err != nil {
			return nil, 0, opErr("search students", err)
		}
		out = append(out, st)
	}
	return out, total, rows.Err()
}

// SectionOptions returns the non-empty sections staff may pick in a form:
// sections of active students plus, when eventID > 0, the sections of that
// event's participants (spec §4: active students + current event
// participants). Participants can be inactive, so their section still
// appears without widening the public form's active-only list.
func (s *Store) SectionOptions(ctx context.Context, eventID int64) ([]string, error) {
	query := "SELECT DISTINCT section FROM students WHERE status = 'active' AND section <> ''"
	args := []any{}
	if eventID > 0 {
		query += ` UNION SELECT DISTINCT s.section FROM students s
			JOIN event_participants p ON p.student_id = s.id
			WHERE p.event_id = ? AND s.section <> ''`
		args = append(args, eventID)
	}
	query += " ORDER BY section"
	rows, err := s.sqldb.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("section options: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var sec string
		if err := rows.Scan(&sec); err != nil {
			return nil, opErr("section options", err)
		}
		out = append(out, sec)
	}
	return out, rows.Err()
}

// ActiveStudentIDs returns ids of students with status "active" (assign-all).
func (s *Store) ActiveStudentIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.sqldb.QueryContext(ctx, "SELECT id FROM students WHERE status = 'active' ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("active student ids: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, opErr("active student ids", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ListActiveStudents returns full rows for active students by id (data
// access for PR-05 identity matching, which compares names in Go).
func (s *Store) ListActiveStudents(ctx context.Context) ([]Student, error) {
	rows, err := s.sqldb.QueryContext(ctx,
		"SELECT "+studentCols+" FROM students WHERE status = 'active' ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("list active students: %w", err)
	}
	defer rows.Close()
	var out []Student
	for rows.Next() {
		st, err := scanStudent(rows)
		if err != nil {
			return nil, opErr("list active students", err)
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// DistinctActiveSections returns sorted distinct sections of active students.
// Blank sections are excluded: the public form uses this list for its
// select, and an empty value would collide with the "Select your section"
// placeholder option.
func (s *Store) DistinctActiveSections(ctx context.Context) ([]string, error) {
	rows, err := s.sqldb.QueryContext(ctx,
		"SELECT DISTINCT section FROM students WHERE status = 'active' AND section <> '' ORDER BY section")
	if err != nil {
		return nil, fmt.Errorf("distinct sections: %w", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var sec string
		if err := rows.Scan(&sec); err != nil {
			return nil, opErr("distinct active sections", err)
		}
		out = append(out, sec)
	}
	return out, rows.Err()
}
