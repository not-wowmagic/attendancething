package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"attendancething/internal/repo"
)

func TestPruneDryRunThenRealRunParity(t *testing.T) {
	t.Setenv("ATTENDANCE_SESSION_RETENTION_DAYS", "30")
	dbPath := filepath.Join(t.TempDir(), "data", "attendance.db")
	ctx := context.Background()
	sqldb, store, err := openMigrated(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()

	now := time.Now().UTC().Truncate(time.Second)
	old := now.AddDate(0, 0, -31)
	recent := now.AddDate(0, 0, -29)
	eventID, err := store.CreateEvent(ctx, repo.Event{
		Name: "PruneCLI", Venue: "Hall", EventDate: now,
		AttendanceOpen: now, EventStart: now, LateAfter: now, AttendanceClose: now,
		CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	adminID, err := store.CreateAdminUser(ctx, repo.AdminUser{
		Username: "prune-cli", PasswordHash: "h", FullName: "P", Role: "super_admin",
		Active: true, CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{old, recent} {
		if err := store.RecordFailedAttempt(ctx, repo.FailedAttempt{
			EventID: eventID, StudentNumber: "X", SessionHash: "h", IPAddress: "1.2.3.4", AttemptedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	mkSess := func(token string, firstSeen time.Time, ip string) int64 {
		id, err := store.CreateSession(ctx, repo.AttendanceSession{
			EventID: eventID, SessionTokenHash: token, CSRFTokenHash: "c",
			IPAddress: ip, UserAgentHash: "ua", FirstSeen: firstSeen,
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	mkSess("old-ip", old, "1.2.3.4")
	mkSess("old-blank", old, "")
	recentID := mkSess("recent", recent, "9.9.9.9")
	for i, exp := range []time.Time{now.Add(-time.Hour), now.Add(time.Hour)} {
		token := "lh-cli-expired"
		if i == 1 {
			token = "lh-cli-future"
		}
		if _, err := store.CreateLoginSession(ctx, repo.LoginSession{
			TokenHash: token, CSRFTokenHash: "c", AdminUserID: adminID,
			ExpiresAt: exp, CreatedAt: old,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Dry-run: Python-shaped counts with the dry-run prefix, no writes.
	code, stdout, stderr := runCLI("prune", "--dry-run", "--db", dbPath)
	if code != 0 {
		t.Fatalf("dry-run = %d stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "dry-run scrubbed attendance_sessions=2 deleted_failed_attempts=1 expired_logins=1") {
		t.Fatalf("dry-run stdout = %q", stdout)
	}
	preview, err := store.PrunePreviewCounts(ctx, now, 30)
	if err != nil || preview.SessionsToScrub != 2 || preview.FailedAttempts != 1 || preview.ExpiredLoginSessions != 1 {
		t.Fatalf("preview after dry-run = %+v err %v, want unchanged 2/1/1", preview, err)
	}

	// Real run: Python's exact output line; counts equal the preview.
	code, stdout, stderr = runCLI("prune", "--db", dbPath)
	if code != 0 {
		t.Fatalf("prune = %d stderr %q", code, stderr)
	}
	if strings.TrimSpace(stdout) != "scrubbed attendance_sessions=2 deleted_failed_attempts=1 expired_logins=1" {
		t.Fatalf("prune stdout = %q", stdout)
	}
	if sess, _ := store.GetSessionByID(ctx, recentID); sess.IPAddress != "9.9.9.9" {
		t.Fatalf("recent session must be untouched, ip = %q", sess.IPAddress)
	}

	// Second run: both DELETEs are zero; the scrub count still matches
	// the preview because Python's UPDATE re-counts already-blank old
	// sessions (rowcount parity, ledger §9-106 — not literal zeros).
	code, stdout, _ = runCLI("prune", "--db", dbPath)
	if code != 0 {
		t.Fatalf("second prune = %d", code)
	}
	if strings.TrimSpace(stdout) != "scrubbed attendance_sessions=2 deleted_failed_attempts=0 expired_logins=0" {
		t.Fatalf("second prune stdout = %q", stdout)
	}

	if code, _, _ := runCLI("prune", "extra", "--db", dbPath); code != 2 {
		t.Fatalf("prune extra arg = %d, want 2", code)
	}

	// --dry-run against a missing database refuses without creating it
	// (no migrate side effects on a preview).
	missing := filepath.Join(t.TempDir(), "data", "attendance.db")
	if code, _, stderr := runCLI("prune", "--dry-run", "--db", missing); code != 1 || !strings.Contains(stderr, "does not exist") {
		t.Fatalf("dry-run missing db = %d stderr %q, want 1", code, stderr)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("dry-run created the missing database (stat err %v)", err)
	}
}
