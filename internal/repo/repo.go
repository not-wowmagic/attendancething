// Package repo is data access only: no HTTP handlers, no auth logic, no
// PIN/code verification (those land in PR-04+ handlers). Struct fields mirror
// the Python SQLAlchemy models (app/models.py); timestamps are naive UTC
// text; booleans are stored 0/1 like SQLAlchemy's Boolean columns.
package repo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"attendancething/internal/db"
)

// ErrUniqueViolation is wrapped around any SQLite UNIQUE-constraint error so
// handlers (PR-05+) can map it without string matching.
var ErrUniqueViolation = errors.New("unique constraint violation")

// ErrNotFound is returned by update/delete helpers when no row matched.
var ErrNotFound = errors.New("not found")

// Store wraps the database handle for all repos.
type Store struct {
	sqldb *sql.DB
}

// New builds a Store.
func New(sqldb *sql.DB) *Store { return &Store{sqldb: sqldb} }

// wrap maps SQLite constraint errors to ErrUniqueViolation.
func wrap(op string, err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return fmt.Errorf("%w: %s: %w", ErrUniqueViolation, op, err)
	}
	return fmt.Errorf("%s: %w", op, err)
}

// opErr wraps err with the operation name, preserving sql.ErrNoRows
// pass-through for single-row lookups (see §9 default 25).
func opErr(op string, err error) error {
	if err == nil || errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return fmt.Errorf("%s: %w", op, err)
}

// exec runs a write with bounded busy-retry.
func (s *Store) exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	var res sql.Result
	err := db.WithRetry(ctx, db.RetryConfig{}, func() error {
		var e error
		res, e = s.sqldb.ExecContext(ctx, query, args...)
		return e
	})
	return res, err
}

func timeArg(t time.Time) string {
	if t.IsZero() {
		t = time.Now().UTC()
	}
	return db.FormatTime(t)
}

func timePtrArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return db.FormatTime(*t)
}

func parseTimePtrField(s sql.NullString) (*time.Time, error) {
	if !s.Valid || s.String == "" {
		return nil, nil
	}
	t, err := db.ParseTime(s.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func boolArg(b bool) int {
	if b {
		return 1
	}
	return 0
}

func rowsAffected(res sql.Result) (int64, error) {
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("rows affected: %w", err)
	}
	return n, nil
}
