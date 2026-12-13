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

// querier is the subset of *sql.DB and *sql.Tx the repos use, so a Store can
// be bound to either (db.WithTx callers get a transactional Store).
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Store wraps the database handle for all repos. sqldb is a *sql.DB or the
// *sql.Tx of a Tx-bound Store; base is the pool Tx starts transactions on.
type Store struct {
	sqldb querier
	base  *sql.DB
	inTx  bool
}

// New builds a Store over a database handle.
func New(sqldb *sql.DB) *Store { return &Store{sqldb: sqldb, base: sqldb} }

// DB returns the underlying pool (nil for a Tx-bound store). The health
// readiness probe needs it to read the migration version without a second
// handle.
func (s *Store) DB() *sql.DB { return s.base }

// Ping checks the database pool answers (health readiness, PR-14 item 123).
func (s *Store) Ping(ctx context.Context) error {
	if s.base == nil {
		return fmt.Errorf("ping database: not open")
	}
	if err := s.base.PingContext(ctx); err != nil {
		return fmt.Errorf("ping database: %w", err)
	}
	return nil
}

// SchemaVersion returns the highest applied migration version, or 0 when
// the schema_version table exists but is empty. A missing table (fresh or
// Python-created DB) is an error the caller maps to "migrations pending".
func (s *Store) SchemaVersion(ctx context.Context) (int, error) {
	if s.base == nil {
		return 0, fmt.Errorf("schema version: not open")
	}
	var v int
	if err := s.base.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(version), 0) FROM schema_version").Scan(&v); err != nil {
		return 0, fmt.Errorf("schema version: %w", err)
	}
	return v, nil
}

// Tx runs fn with a Store bound to one transaction: commits when fn returns
// nil, rolls back otherwise. Multi-write handlers (event create/replace,
// close, rotate) use it so no partial state survives a failed step. Busy
// retry is disabled inside a transaction: retrying a statement could not
// tell whether the transaction is still usable, so the error propagates.
func (s *Store) Tx(ctx context.Context, fn func(*Store) error) error {
	if s.inTx || s.base == nil {
		return fmt.Errorf("nested transaction")
	}
	return db.WithTx(ctx, s.base, func(tx *sql.Tx) error {
		return fn(&Store{sqldb: tx, inTx: true})
	})
}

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

// exec runs a write with bounded busy-retry (no retry inside a caller's
// transaction; see Tx).
func (s *Store) exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if s.inTx {
		return s.sqldb.ExecContext(ctx, query, args...)
	}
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
