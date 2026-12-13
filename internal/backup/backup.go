// Package backup owns the SQLite backup file mechanics shared by the
// dashboard handler (POST /admin/backup) and the CLI (`backup` command):
// target naming under backups/YYYY-MM-DD/HHMMSS.db, the VACUUM INTO copy
// with partial-file cleanup, and read-only integrity verification.
// Recording the backups row (and, for the handler, the audit) stays with
// the caller so each surface keeps its own reason and actor.
package backup

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite" // driver for VACUUM handles and read-only integrity checks
)

// Vacuumer copies the whole database to a target path (repo.Store).
type Vacuumer interface {
	VacuumInto(ctx context.Context, targetPath string) error
}

// RootFor derives the backups directory from the configured DB path:
// <parent-of-db-dir>/backups (data/attendance.db -> ./backups, matching
// Python's project-root layout).
func RootFor(dbPath string) string {
	dir := filepath.Dir(dbPath)
	return filepath.Join(filepath.Dir(dir), "backups")
}

// TargetFor names the next backup file for the given local date and time
// (Python's %Y-%m-%d/%H%M%S layout), uniquified against existing files
// with -2, -3, … suffixes. The loop advances only while Stat SUCCEEDS
// (the file exists); any Stat error — missing file, a blocked path
// component (ENOTDIR/EACCES) — returns the current candidate so
// MkdirAll/VACUUM INTO surface the real failure instead of spinning
// forever (on Linux a regular file at the backups root makes every
// suffixed Stat fail with ENOTDIR, which os.IsNotExist does not match).
func TargetFor(root, dateStr, timeStr string) string {
	dir := filepath.Join(root, dateStr)
	stem := filepath.Join(dir, timeStr)
	target := stem + ".db"
	for i := 2; ; i++ {
		if _, err := os.Stat(target); err != nil {
			return target
		}
		target = fmt.Sprintf("%s-%d.db", stem, i)
	}
}

// Create copies the database behind v into the next backups/… file for
// now (named in loc; UTC when loc is nil) and returns the target path
// plus the forward-slash record filename ("backups/YYYY-MM-DD/HHMMSS.db").
// Callers that must serialize concurrent creators hold their own mutex
// around Create (the HTTP handler does; the CLI is single-process).
// A failed copy removes only a target verified absent at pick time —
// never a pre-existing backup a Stat-error path may have named.
func Create(ctx context.Context, v Vacuumer, dbPath string, now time.Time, loc *time.Location) (target, filename string, err error) {
	if loc == nil {
		loc = time.UTC
	}
	root := RootFor(dbPath)
	local := now.In(loc)
	target = TargetFor(root, local.Format("2006-01-02"), local.Format("150405"))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", "", err
	}
	_, statErr := os.Stat(target)
	verifiedAbsent := os.IsNotExist(statErr)
	if err := v.VacuumInto(ctx, target); err != nil {
		if verifiedAbsent {
			_ = os.Remove(target)
		}
		return "", "", err
	}
	rel, err := filepath.Rel(filepath.Dir(root), target)
	if err != nil {
		rel = target
	}
	return target, filepath.ToSlash(rel), nil
}

// Verify runs PRAGMA integrity_check on one file opened read-only and
// reports "ok", "failed" (corrupt/garbage/unreadable), or "missing"
// (no such file). It never panics on bad content.
func Verify(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "missing"
		}
		return "failed"
	}
	// A 0-byte file passes integrity_check trivially (SQLite treats it as
	// an empty database) but it is a truncated backup, not a healthy one.
	if info.Size() == 0 {
		return "failed"
	}
	dsn := "file:" + filepath.ToSlash(path) + "?mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return "failed"
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rows, err := db.Query("PRAGMA integrity_check")
	if err != nil {
		return "failed"
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return "failed"
		}
		if v != "ok" {
			return "failed"
		}
	}
	if err := rows.Err(); err != nil {
		return "failed"
	}
	return "ok"
}
