package repo_test

import (
	"context"
	"testing"
	"time"

	"attendancething/internal/repo"
)

// Prune must act on exactly what PrunePreviewCounts counts at the same
// instant (same predicates, strict <), scrub values to "", and leave
// boundary rows untouched.
func TestPruneAppliesPreviewCountsAndBoundaries(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	day := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	eventID, err := s.CreateEvent(ctx, sampleEvent("PruneApply", day))
	if err != nil {
		t.Fatal(err)
	}
	adminID, err := s.CreateAdminUser(ctx, repo.AdminUser{
		Username: "prune-apply", PasswordHash: "h", FullName: "P", Role: "super_admin",
		Active: true, CreatedAt: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := testNow
	cutoff := now.AddDate(0, 0, -30)
	for _, at := range []time.Time{cutoff.Add(-time.Second), cutoff, now} {
		if err := s.RecordFailedAttempt(ctx, repo.FailedAttempt{
			EventID: eventID, StudentNumber: "X", SessionHash: "h", IPAddress: "1.2.3.4", AttemptedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	mkSess := func(token string, firstSeen time.Time, ip, ua string) int64 {
		id, err := s.CreateSession(ctx, repo.AttendanceSession{
			EventID: eventID, SessionTokenHash: token, CSRFTokenHash: "c",
			IPAddress: ip, UserAgentHash: ua, FirstSeen: firstSeen,
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	oldID := mkSess("old", cutoff.Add(-time.Second), "1.2.3.4", "ua-hash")
	blankID := mkSess("blank", cutoff.Add(-time.Hour), "", "")
	atID := mkSess("at", cutoff, "5.6.7.8", "ua2")
	for i, exp := range []time.Time{now.Add(-time.Second), now, now.Add(time.Hour)} {
		if _, err := s.CreateLoginSession(ctx, repo.LoginSession{
			TokenHash: "lh-apply-" + string(rune('a'+i)), CSRFTokenHash: "c",
			AdminUserID: adminID, ExpiresAt: exp, CreatedAt: cutoff,
		}); err != nil {
			t.Fatal(err)
		}
	}

	preview, err := s.PrunePreviewCounts(ctx, now, 30)
	if err != nil {
		t.Fatal(err)
	}
	if preview.FailedAttempts != 1 || preview.SessionsToScrub != 2 || preview.ExpiredLoginSessions != 1 {
		t.Fatalf("preview = %+v, want 1/2/1", preview)
	}
	got, err := s.Prune(ctx, now, 30)
	if err != nil {
		t.Fatal(err)
	}
	if got != preview {
		t.Fatalf("prune counts = %+v, want preview %+v (counts match by construction)", got, preview)
	}
	// Scrubbed values are blank; the boundary session keeps its values.
	for id, wantIP := range map[int64]string{oldID: "", blankID: "", atID: "5.6.7.8"} {
		sess, err := s.GetSessionByID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if sess.IPAddress != wantIP {
			t.Errorf("session %d ip = %q, want %q", id, sess.IPAddress, wantIP)
		}
		if wantIP == "" && sess.UserAgentHash != "" {
			t.Errorf("session %d ua = %q, want scrubbed \"\"", id, sess.UserAgentHash)
		}
	}
	// Second run at the same instant: deletes are zero; the scrub
	// UPDATE re-counts the still-old (already blank) sessions, exactly
	// Python's rowcount semantics (preview parity, §9-106).
	again, err := s.Prune(ctx, now, 30)
	if err != nil {
		t.Fatal(err)
	}
	if again.FailedAttempts != 0 || again.ExpiredLoginSessions != 0 || again.SessionsToScrub != 2 {
		t.Fatalf("second prune = %+v, want 0/2/0 (deletes zero, scrub recounts)", again)
	}
	// Preview after pruning agrees: only the scrub recount remains.
	pv, err := s.PrunePreviewCounts(ctx, now, 30)
	if err != nil {
		t.Fatal(err)
	}
	if pv.FailedAttempts != 0 || pv.SessionsToScrub != 2 || pv.ExpiredLoginSessions != 0 {
		t.Fatalf("post-prune preview = %+v, want 0/2/0", pv)
	}
}
