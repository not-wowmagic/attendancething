package repo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// CountStudents returns the total student count (the CLI seed command's
// Python-parity pre-check: scripts/seed_demo.py counts every student row).
func (s *Store) CountStudents(ctx context.Context) (int, error) {
	var n int
	if err := s.sqldb.QueryRowContext(ctx, "SELECT COUNT(*) FROM students").Scan(&n); err != nil {
		return 0, fmt.Errorf("count students: %w", err)
	}
	return n, nil
}

// AllStudentIDs returns every student id in id order (the Python seed
// enrolls ALL students in the demo event, regardless of status).
func (s *Store) AllStudentIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.sqldb.QueryContext(ctx, "SELECT id FROM students ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("all student ids: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, opErr("all student ids", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// FindEventIDByNameDate returns the id of the event with this exact name
// on this exact date (YYYY-MM-DD), if one exists.
func (s *Store) FindEventIDByNameDate(ctx context.Context, name, dateText string) (int64, bool, error) {
	var id int64
	err := s.sqldb.QueryRowContext(ctx,
		"SELECT id FROM events WHERE name = ? AND event_date = ? ORDER BY id LIMIT 1", name, dateText).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("find event by name and date: %w", err)
	}
	return id, true, nil
}

// FindEventIDByName returns the id of the first event with this exact
// name, if one exists.
func (s *Store) FindEventIDByName(ctx context.Context, name string) (int64, bool, error) {
	var id int64
	err := s.sqldb.QueryRowContext(ctx,
		"SELECT id FROM events WHERE name = ? ORDER BY id LIMIT 1", name).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("find event by name: %w", err)
	}
	return id, true, nil
}

// CountAttendance returns the attendance row count for one event.
func (s *Store) CountAttendance(ctx context.Context, eventID int64) (int, error) {
	var n int
	if err := s.sqldb.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM attendance WHERE event_id = ?", eventID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count attendance: %w", err)
	}
	return n, nil
}
