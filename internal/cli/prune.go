package cli

import (
	"context"
	"fmt"
	"io"
	"time"
)

// runPrune implements `attendancething prune [--db PATH] [--dry-run]`
// (scripts/prune_sessions.py). Counts come from the same repo
// predicates as the PR-10 prune preview — PrunePreviewCounts for
// --dry-run, Store.Prune for the real run — so CLI counts and the
// preview page cannot drift. The printed line is Python's, verbatim.
func runPrune(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("prune")
	dbPath := fs.String("db", "", "database path (default from ATTENDANCE_DATABASE_URL or data/attendance.db)")
	dryRun := fs.Bool("dry-run", false, "report counts only (the PR-10 prune preview)")
	if code := parseFlags(fs, args, "prune", stdout, stderr); code >= 0 {
		return code
	}
	if code := rejectArgs(fs, "prune", stdout, stderr); code >= 0 {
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
	var pv struct {
		FailedAttempts       int
		SessionsToScrub      int
		ExpiredLoginSessions int
	}
	if *dryRun {
		preview, err := store.PrunePreviewCounts(ctx, now, cfg.SessionRetentionDays)
		if err != nil {
			return failRuntime(stderr, err)
		}
		pv.FailedAttempts = preview.FailedAttempts
		pv.SessionsToScrub = preview.SessionsToScrub
		pv.ExpiredLoginSessions = preview.ExpiredLoginSessions
		fmt.Fprintf(stdout, "dry-run scrubbed attendance_sessions=%d deleted_failed_attempts=%d expired_logins=%d\n",
			pv.SessionsToScrub, pv.FailedAttempts, pv.ExpiredLoginSessions)
	} else {
		counts, err := store.Prune(ctx, now, cfg.SessionRetentionDays)
		if err != nil {
			return failRuntime(stderr, err)
		}
		pv.FailedAttempts = counts.FailedAttempts
		pv.SessionsToScrub = counts.SessionsToScrub
		pv.ExpiredLoginSessions = counts.ExpiredLoginSessions
		fmt.Fprintf(stdout, "scrubbed attendance_sessions=%d deleted_failed_attempts=%d expired_logins=%d\n",
			pv.SessionsToScrub, pv.FailedAttempts, pv.ExpiredLoginSessions)
	}
	logger.Info("prune complete",
		"dry_run", *dryRun,
		"attendance_sessions", pv.SessionsToScrub,
		"deleted_failed_attempts", pv.FailedAttempts,
		"expired_logins", pv.ExpiredLoginSessions,
		"retention_days", cfg.SessionRetentionDays)
	return exitOK
}
