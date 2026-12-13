package http

import (
	stdhttp "net/http"
	"os"

	"attendancething/internal/backup"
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

// Backup file mechanics (root derivation, uniquified naming, VACUUM
// INTO with partial cleanup) live in internal/backup so the CLI backup
// command copies through the exact same code.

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
	// Serialize target-picking + VACUUM: two concurrent same-second
	// backups could otherwise pick the same name, and the loser's
	// partial-file cleanup would delete the winner's backup (sol-loop
	// R1 S2). Single-process app, so a mutex is the whole fix.
	s.backupMu.Lock()
	target, filename, vacErr := backup.Create(ctx, s.store, s.cfg.DatabasePath, now, s.locationOrUTC())
	s.backupMu.Unlock()
	if vacErr != nil {
		s.logger.Error("create backup copy", "error", vacErr)
		s.internalError(w)
		return
	}
	err := s.store.Tx(ctx, func(tx *repo.Store) error {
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
