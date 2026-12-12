// Package migrate applies embedded SQL migrations transactionally.
//
// Semantics:
//   - A schema_version(version, name, applied_at) meta table records the
//     applied version. Each migration (including its version-row update) is
//     all-or-nothing in a single transaction (via db.WithTx).
//   - Fresh empty DB: migrations apply in version order from v1.
//   - Python-created DB (SQLAlchemy create_all left NO version table):
//     if every baseline table exists but schema_version does not, the runner
//     verifies the baseline tables and stamps v1 WITHOUT re-running CREATEs
//     (no row loss, no error), then applies any later migrations normally.
//     If only some baseline tables exist, it fails cleanly instead of
//     guessing.
//   - DB version newer than the maximum embedded migration: refused with
//     ErrNewerVersion (no downgrade attempt, no writes).
//   - Corrupt/non-SQLite file: clean wrapped error, no panic, no writes
//     (the first sqlite_master query fails before any transaction begins).
package migrate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	"attendancething/internal/db"
	"attendancething/migrations"
)

// ErrNewerVersion is returned when the DB version exceeds the embedded max.
var ErrNewerVersion = errors.New("database schema version is newer than embedded migrations")

// baselineTables is the exact table set of migration v1 (Python schema).
var baselineTables = []string{
	"students", "admin_users", "events", "event_participants", "event_codes",
	"attendance_sessions", "failed_attempts", "attendance", "login_sessions",
	"audit_logs", "backups",
}

// Migration is one ordered SQL migration.
type Migration struct {
	Version int
	Name    string
	SQL     string
}

// DefaultMigrations loads the embedded migrations in version order.
func DefaultMigrations() ([]Migration, error) {
	entries, err := fs.ReadDir(migrations.FS, ".")
	if err != nil {
		return nil, fmt.Errorf("read embedded migrations: %w", err)
	}
	var out []Migration
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		base := strings.TrimSuffix(e.Name(), ".sql")
		numStr, name, ok := strings.Cut(base, "_")
		if !ok {
			return nil, fmt.Errorf("migration file %q: want NNNN_name.sql", e.Name())
		}
		v, err := strconv.Atoi(numStr)
		if err != nil {
			return nil, fmt.Errorf("migration file %q: bad version number: %w", e.Name(), err)
		}
		data, err := fs.ReadFile(migrations.FS, e.Name())
		if err != nil {
			return nil, fmt.Errorf("read migration %q: %w", e.Name(), err)
		}
		out = append(out, Migration{Version: v, Name: name, SQL: string(data)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

const schemaVersionDDL = `CREATE TABLE IF NOT EXISTS schema_version (
	version INTEGER PRIMARY KEY,
	name TEXT NOT NULL,
	applied_at TEXT NOT NULL
)`

// Version returns the recorded schema version; found=false when no
// schema_version table/row exists yet (fresh or Python-created DB).
func Version(ctx context.Context, sqldb *sql.DB) (version int, found bool, err error) {
	if err := probe(ctx, sqldb); err != nil {
		return 0, false, err
	}
	exists, err := tableExists(ctx, sqldb, "schema_version")
	if err != nil || !exists {
		return 0, false, err
	}
	var v int
	err = sqldb.QueryRowContext(ctx, "SELECT version FROM schema_version ORDER BY version DESC LIMIT 1").Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("read schema_version: %w", err)
	}
	return v, true, nil
}

func probe(ctx context.Context, sqldb *sql.DB) error {
	var name string
	if err := sqldb.QueryRowContext(ctx, "SELECT name FROM sqlite_master LIMIT 1").Scan(&name); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil // empty DB: sqlite_master has no rows, which is fine
		}
		return fmt.Errorf("database is not a readable SQLite file: %w", err)
	}
	return nil
}

func tableExists(ctx context.Context, sqldb *sql.DB, name string) (bool, error) {
	var n int
	if err := sqldb.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?", name).Scan(&n); err != nil {
		return false, fmt.Errorf("inspect schema: %w", err)
	}
	return n > 0, nil
}

func existingTables(ctx context.Context, sqldb *sql.DB) (map[string]bool, error) {
	rows, err := sqldb.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type='table'")
	if err != nil {
		return nil, fmt.Errorf("inspect schema: %w", err)
	}
	defer rows.Close()
	got := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, fmt.Errorf("inspect schema: %w", err)
		}
		got[n] = true
	}
	return got, rows.Err()
}

// Apply brings the DB to the maximum embedded version using the default
// embedded migrations. It is the entry point CLI PR-13 and serve wiring use.
func Apply(ctx context.Context, sqldb *sql.DB) error {
	migs, err := DefaultMigrations()
	if err != nil {
		return err
	}
	return ApplyMigrations(ctx, sqldb, migs)
}

// ApplyMigrations applies migs (must be version-ordered, contiguous from 1)
// to sqldb per the package semantics. Exported taking an explicit list so
// tests can register a failing migration without shipping bad SQL.
func ApplyMigrations(ctx context.Context, sqldb *sql.DB, migs []Migration) error {
	if len(migs) == 0 {
		return errors.New("no migrations")
	}
	for i, m := range migs {
		if m.Version != i+1 {
			return fmt.Errorf("migration at index %d has version %d, want %d (contiguous from 1)", i, m.Version, i+1)
		}
		if m.Name == "" {
			return fmt.Errorf("migration v%d has empty name", m.Version)
		}
	}
	maxV := migs[len(migs)-1].Version
	if err := probe(ctx, sqldb); err != nil {
		return err
	}
	current, found, err := Version(ctx, sqldb)
	if err != nil {
		return err
	}
	if found {
		if current > maxV {
			return fmt.Errorf("%w: db=%d embedded max=%d", ErrNewerVersion, current, maxV)
		}
		if current == maxV {
			return nil
		}
		return applyFrom(ctx, sqldb, migs, current)
	}
	// No version table: fresh DB or Python-created DB.
	tables, err := existingTables(ctx, sqldb)
	if err != nil {
		return err
	}
	present := 0
	for _, t := range baselineTables {
		if tables[t] {
			present++
		}
	}
	switch {
	case present == 0:
		return applyFrom(ctx, sqldb, migs, 0)
	case present == len(baselineTables):
		// Python DB at baseline shape: stamp v1 without re-running CREATEs,
		// then apply any later migrations (none embedded today).
		if err := stamp(ctx, sqldb, migs[0]); err != nil {
			return err
		}
		return applyFrom(ctx, sqldb, migs, 1)
	default:
		return fmt.Errorf("partial baseline schema: %d of %d baseline tables present and no schema_version; refusing to guess", present, len(baselineTables))
	}
}

func applyFrom(ctx context.Context, sqldb *sql.DB, migs []Migration, current int) error {
	for _, m := range migs {
		if m.Version <= current {
			continue
		}
		if err := applyOne(ctx, sqldb, m); err != nil {
			return err
		}
	}
	return nil
}

func applyOne(ctx context.Context, sqldb *sql.DB, m Migration) error {
	err := db.WithTx(ctx, sqldb, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, schemaVersionDDL); err != nil {
			return fmt.Errorf("apply v%d %s: %w", m.Version, m.Name, err)
		}
		if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
			return fmt.Errorf("apply v%d %s: %w", m.Version, m.Name, err)
		}
		return insertVersion(ctx, tx, m)
	})
	if err != nil {
		return fmt.Errorf("apply v%d %s: %w", m.Version, m.Name, err)
	}
	return nil
}

func stamp(ctx context.Context, sqldb *sql.DB, m Migration) error {
	err := db.WithTx(ctx, sqldb, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, schemaVersionDDL); err != nil {
			return fmt.Errorf("stamp v%d: %w", m.Version, err)
		}
		return insertVersion(ctx, tx, m)
	})
	if err != nil {
		return fmt.Errorf("stamp v%d: %w", m.Version, err)
	}
	return nil
}

func insertVersion(ctx context.Context, tx *sql.Tx, m Migration) error {
	appliedAt := db.FormatTime(time.Now())
	if _, err := tx.ExecContext(ctx, "INSERT INTO schema_version (version, name, applied_at) VALUES (?, ?, ?)",
		m.Version, m.Name, appliedAt); err != nil {
		return fmt.Errorf("record v%d: %w", m.Version, err)
	}
	return nil
}

// Pending returns the migrations not yet applied (for CLI `migrate` help/
// status in PR-13). A Python DB with no version table reports all pending
// even though Apply would stamp v1 without re-running it.
func Pending(ctx context.Context, sqldb *sql.DB, migs []Migration) ([]Migration, error) {
	current, found, err := Version(ctx, sqldb)
	if err != nil {
		return nil, err
	}
	if !found {
		current = 0
	}
	var out []Migration
	for _, m := range migs {
		if m.Version > current {
			out = append(out, m)
		}
	}
	return out, nil
}
