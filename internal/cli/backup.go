package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"attendancething/internal/backup"
	"attendancething/internal/repo"
)

// runBackup implements `attendancething backup [--db PATH]`
// (scripts/backup.py:5-9, app/backup_service.py:13-25): an online
// VACUUM INTO copy through the shared internal/backup code the
// dashboard handler uses, plus a backups row
// with Python's reason "scheduled" and no creator. Python performs no
// post-backup integrity check, so none is added here (tests verify
// the created file externally). Prints the backup path, like Python.
func runBackup(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("backup")
	dbPath := fs.String("db", "", "database path (default from ATTENDANCE_DATABASE_URL or data/attendance.db)")
	if code := parseFlags(fs, args, "backup", stdout, stderr); code >= 0 {
		return code
	}
	if code := rejectArgs(fs, "backup", stdout, stderr); code >= 0 {
		return code
	}
	cfg, logger, code := loadConfig(stderr, *dbPath)
	if code >= 0 {
		return code
	}
	ctx := context.Background()
	sqldb, store, err := openMigrated(ctx, cfg.DatabasePath)
	if err != nil {
		return failRuntime(stderr, err)
	}
	defer sqldb.Close()

	now := time.Now()
	target, filename, err := backup.Create(ctx, store, cfg.DatabasePath, now, cfg.Location)
	if err != nil {
		return failRuntime(stderr, err)
	}
	if _, err := store.CreateBackupRecord(ctx, repo.BackupRecord{
		Filename: filename, CreatedAt: now, Reason: "scheduled",
	}); err != nil {
		// No row references the copy: remove it rather than orphan a
		// .db file with no backups row (handler parity).
		_ = os.Remove(target)
		return failRuntime(stderr, err)
	}
	logger.Info("backup created", "path", target, "filename", filename, "reason", "scheduled")
	fmt.Fprintln(stdout, target)
	return exitOK
}
