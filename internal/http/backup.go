package http

import (
	"fmt"
	stdhttp "net/http"
	"os"
	"path/filepath"

	"attendancething/internal/repo"
)

// Dashboard backup (spec item 74): POST /admin/backup (event_admin+,
// app/main.py:444-451) copies the database with VACUUM INTO into
// backups/YYYY-MM-DD/HHMMSS.db beside the configured database (Python's
// layout, app/backup_service.py:18-23) and records a backups row with
// reason "manual" plus the backup_created audit. Two deliberate fixes
// over Python: the source is the CONFIGURED database path (Python
// hardcodes ROOT/data/attendance.db, divergence D9), and a same-second
// name collision gets a -2/-3 suffix instead of silently overwriting
// (VACUUM INTO refuses existing files). Record + audit commit atomically.

// backupRootFor derives the backups directory from the configured DB
// path: <parent-of-db-dir>/backups (data/attendance.db → ./backups,
// matching Python's project-root layout).
func backupRootFor(dbPath string) string {
	dir := filepath.Dir(dbPath)
	return filepath.Join(filepath.Dir(dir), "backups")
}

// backupTargetFor names the next backup file for the given local date
// and time (Python's %Y-%m-%d/%H%M%S layout), uniquified against existing
// files with -2, -3, … suffixes. The loop advances only while Stat
// SUCCEEDS (the file exists); any Stat error — missing file, a blocked
// path component (ENOTDIR/EACCES) — returns the current candidate so
// MkdirAll/VACUUM INTO surface the real failure as a 500 instead of
// spinning forever (sol-loop R1 S1: on Linux a regular file at the
// backups root makes every suffixed Stat fail with ENOTDIR, which
// os.IsNotExist does not match).
func backupTargetFor(root, dateStr, timeStr string) string {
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

// backup is POST /admin/backup (app/main.py:444-451). The VACUUM runs on
// the root store outside any transaction; row + audit then commit in one
// transaction. A failed VACUUM answers the templated 500 and removes any
// partial file.
func (s *Server) backup(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, session, _ := adminFromContext(r)
	if !s.checkAdminCSRF(w, r, session) {
		return
	}
	ctx := r.Context()
	now := s.now()
	root := backupRootFor(s.cfg.DatabasePath)
	local := now.In(s.locationOrUTC())
	// Serialize target-picking + VACUUM: two concurrent same-second
	// backups could otherwise pick the same name, and the loser's
	// partial-file cleanup would delete the winner's backup (sol-loop
	// R1 S2). Single-process app, so a mutex is the whole fix.
	s.backupMu.Lock()
	target := backupTargetFor(root, local.Format("2006-01-02"), local.Format("150405"))
	vacErr := os.MkdirAll(filepath.Dir(target), 0o755)
	if vacErr == nil {
		// Partial-file cleanup stays INSIDE the lock and removes only a
		// candidate verified absent at pick time — never a pre-existing
		// backup a Stat-error path may have named (sol-loop R2 S5).
		_, statErr := os.Stat(target)
		verifiedAbsent := os.IsNotExist(statErr)
		vacErr = s.store.VacuumInto(ctx, target)
		if vacErr != nil && verifiedAbsent {
			_ = os.Remove(target)
		}
	}
	s.backupMu.Unlock()
	if vacErr != nil {
		s.logger.Error("create backup copy", "error", vacErr)
		s.internalError(w)
		return
	}
	rel, err := filepath.Rel(filepath.Dir(root), target)
	if err != nil {
		rel = target
	}
	filename := filepath.ToSlash(rel)
	err = s.store.Tx(ctx, func(tx *repo.Store) error {
		if _, err := tx.CreateBackupRecord(ctx, repo.BackupRecord{
			Filename: filename, CreatedAt: now, CreatedBy: &user.ID, Reason: "manual",
		}); err != nil {
			return err
		}
		_, err := tx.AppendAudit(ctx, repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, IPAddress: clientIP(r),
			Action: "backup_created", Result: "success", MetadataJSON: "{}",
		})
		return err
	})
	if err != nil {
		// The copy was created by this request under the mutex and no
		// record references it: remove it rather than orphan a .db file
		// with no backups row (code-review Spec).
		_ = os.Remove(target)
		s.logger.Error("record backup", "error", err)
		s.internalError(w)
		return
	}
	stdhttp.Redirect(w, r, "/admin", stdhttp.StatusSeeOther)
}
