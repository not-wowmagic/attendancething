package repo

import (
	"context"
	"fmt"
	"time"

	"attendancething/internal/db"
)

// PrunePreview holds the counts the Python prune script would act on at one
// instant (scripts/prune_sessions.py), derived exactly from that script:
//
//   - failed_attempts: DELETE WHERE attempted_at < cutoff
//   - attendance_sessions: UPDATE ip_address="", user_agent_hash=""
//     WHERE first_seen < cutoff (Python counts every matched row,
//     including already-blank ones — preview matches that rowcount exactly)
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

// pruneCutoff is now minus retentionDays in UTC. UTC AddDate, not a
// Duration multiply: retentionDays above ~106751 would overflow
// time.Duration (sol-loop R1 S6), and AddDate in a local zone would
// shift the cutoff by a DST delta across transitions (R2 S8) —
// Python's timedelta on naive UTC is exact 24h days.
func pruneCutoff(now time.Time, retentionDays int) time.Time {
	return now.UTC().AddDate(0, 0, -retentionDays)
}

// Prune applies the retention prune at `now` (scripts/prune_sessions.py:14-21,
// PR-10 preview parity): it executes exactly the three statements
// PrunePreviewCounts counts, in Python's order, inside one transaction
// when called on the root store. The scrub UPDATE counts every matched
// row including already-blank ones (Python rowcount), so a second run
// re-counts old sessions as scrubbed while both DELETEs report zero.
// Login expiry is strict < now here (unlike DeleteExpiredLoginSessions,
// which uses <= for its own callers).
func (s *Store) Prune(ctx context.Context, now time.Time, retentionDays int) (PrunePreview, error) {
	cutoff := pruneCutoff(now, retentionDays)
	if !s.inTx {
		var out PrunePreview
		err := s.Tx(ctx, func(tx *Store) error {
			var err error
			out, err = tx.Prune(ctx, now, retentionDays)
			return err
		})
		if err != nil {
			return PrunePreview{}, err
		}
		return out, nil
	}
	pv := PrunePreview{Cutoff: cutoff}
	stmts := []struct {
		sql string
		arg string
		dst *int
	}{
		{"DELETE FROM failed_attempts WHERE attempted_at < ?", db.FormatTime(cutoff), &pv.FailedAttempts},
		{"UPDATE attendance_sessions SET ip_address = '', user_agent_hash = '' WHERE first_seen < ?",
			db.FormatTime(cutoff), &pv.SessionsToScrub},
		{"DELETE FROM login_sessions WHERE expires_at < ?", db.FormatTime(now), &pv.ExpiredLoginSessions},
	}
	for _, st := range stmts {
		res, err := s.exec(ctx, st.sql, st.arg)
		if err != nil {
			return PrunePreview{}, wrap("prune", err)
		}
		n, err := rowsAffected(res)
		if err != nil {
			return PrunePreview{}, err
		}
		*st.dst = int(n)
	}
	return pv, nil
}

// PrunePreviewCounts counts what a prune run at `now` would delete/scrub.
// All bounds are strict `<` comparisons, exactly as in the Python script.
func (s *Store) PrunePreviewCounts(ctx context.Context, now time.Time, retentionDays int) (PrunePreview, error) {
	cutoff := pruneCutoff(now, retentionDays)
	pv := PrunePreview{Cutoff: cutoff}
	queries := []struct {
		sql string
		arg string
		dst *int
	}{
		{"SELECT COUNT(*) FROM failed_attempts WHERE attempted_at < ?", db.FormatTime(cutoff), &pv.FailedAttempts},
		{"SELECT COUNT(*) FROM attendance_sessions WHERE first_seen < ?",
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
