package repo

import (
	"context"
	"fmt"
	"time"

	"attendancething/internal/db"
)

// GetBackupRecord returns one backups row; sql.ErrNoRows when absent.
func (s *Store) GetBackupRecord(ctx context.Context, id int64) (BackupRecord, error) {
	row := s.sqldb.QueryRowContext(ctx, "SELECT "+backupCols+" FROM backups WHERE id = ?", id)
	return scanBackup(row)
}

// ListBackupRecordsPage returns one page of backups (newest first) plus the
// unpaginated total.
func (s *Store) ListBackupRecordsPage(ctx context.Context, limit, offset int) ([]BackupRecord, int, error) {
	var total int
	if err := s.sqldb.QueryRowContext(ctx, "SELECT COUNT(*) FROM backups").Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count backup records: %w", err)
	}
	if limit <= 0 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.sqldb.QueryContext(ctx,
		"SELECT "+backupCols+" FROM backups ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?", limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list backup records page: %w", err)
	}
	defer rows.Close()
	var out []BackupRecord
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			return nil, 0, opErr("list backup records page", err)
		}
		out = append(out, b)
	}
	return out, total, rows.Err()
}

// PrunePreview holds the counts the Python prune script would act on at one
// instant (scripts/prune_sessions.py), derived exactly from that script:
//
//   - failed_attempts: DELETE WHERE attempted_at < cutoff
//   - attendance_sessions: UPDATE ip_address="", user_agent_hash=""
//     WHERE first_seen < cutoff — preview counts only rows that still carry
//     an IP or user-agent hash (already-blank rows would be no-op updates)
//   - login_sessions: DELETE WHERE expires_at < now (strict)
//
// cutoff = now − retentionDays (Python: utcnow() − timedelta(days=…), and
// ATTENDANCE_SESSION_RETENTION_DAYS, default 30). Backups are never pruned
// by the Python script, so they are not counted here.
type PrunePreview struct {
	Cutoff               time.Time
	FailedAttempts       int
	SessionsToScrub      int
	ExpiredLoginSessions int
}

// PrunePreviewCounts counts what a prune run at `now` would delete/scrub.
// All bounds are strict `<` comparisons, exactly as in the Python script.
func (s *Store) PrunePreviewCounts(ctx context.Context, now time.Time, retentionDays int) (PrunePreview, error) {
	// UTC AddDate, not a Duration multiply: retentionDays above ~106751
	// would overflow time.Duration (sol-loop R1 S6), and AddDate in a
	// local zone would shift the cutoff by a DST delta across transitions
	// (R2 S8) — Python's timedelta on naive UTC is exact 24h days.
	cutoff := now.UTC().AddDate(0, 0, -retentionDays)
	pv := PrunePreview{Cutoff: cutoff}
	queries := []struct {
		sql string
		arg string
		dst *int
	}{
		{"SELECT COUNT(*) FROM failed_attempts WHERE attempted_at < ?", db.FormatTime(cutoff), &pv.FailedAttempts},
		{"SELECT COUNT(*) FROM attendance_sessions WHERE first_seen < ? AND (ip_address <> '' OR user_agent_hash <> '')",
			db.FormatTime(cutoff), &pv.SessionsToScrub},
		{"SELECT COUNT(*) FROM login_sessions WHERE expires_at < ?", db.FormatTime(now), &pv.ExpiredLoginSessions},
	}
	for _, q := range queries {
		if err := s.sqldb.QueryRowContext(ctx, q.sql, q.arg).Scan(q.dst); err != nil {
			return PrunePreview{}, fmt.Errorf("prune preview count: %w", err)
		}
	}
	return pv, nil
}
