package repo_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"attendancething/internal/repo"
)

func TestAttendanceSessionAndRateLimit(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	day := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	evID, err := s.CreateEvent(ctx, sampleEvent("E", day))
	if err != nil {
		t.Fatal(err)
	}
	stID := mustStudent(t, s, sampleStudent("2026000001", "A", "One", "BSIT", "1-1"))

	sessID, err := s.CreateSession(ctx, repo.AttendanceSession{
		EventID: evID, SessionTokenHash: "sesshash", CSRFTokenHash: "csrfhash",
		IPAddress: "127.0.0.1", UserAgentHash: "ua", FirstSeen: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.GetSessionByTokenHash(ctx, evID, "sesshash")
	if err != nil || sess.ID != sessID || sess.Used {
		t.Fatalf("sess = %+v, %v", sess, err)
	}
	if err := s.MarkSessionUsed(ctx, sessID, stID, testNow); err != nil {
		t.Fatal(err)
	}
	sess, _ = s.GetSessionByID(ctx, sessID)
	if !sess.Used || sess.StudentID == nil || *sess.StudentID != stID || sess.SubmittedAt == nil {
		t.Fatalf("after mark used: %+v", sess)
	}
	if err := s.SetSessionOverride(ctx, sessID, true); err != nil {
		t.Fatal(err)
	}

	att := repo.Attendance{EventID: evID, StudentID: stID, TimeIn: testNow,
		Status: "present", SessionID: &sessID, CreatedAt: testNow, UpdatedAt: testNow}
	attID, err := s.CreateAttendance(ctx, att)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAttendance(ctx, att); !errors.Is(err, repo.ErrUniqueViolation) {
		t.Fatalf("dup attendance err = %v, want ErrUniqueViolation", err)
	}
	got, err := s.GetAttendance(ctx, evID, stID)
	if err != nil || got.ID != attID || got.Method != "automatic" {
		t.Fatalf("got = %+v, %v", got, err)
	}
	bySess, err := s.GetAttendanceBySession(ctx, sessID)
	if err != nil || bySess.ID != attID {
		t.Fatalf("bySess = %+v, %v", bySess, err)
	}
	if err := s.UpdateAttendanceManual(ctx, attID, "excused", "sick note"); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetAttendance(ctx, evID, stID)
	if got.Status != "excused" || got.Method != "manual" || got.ManualReason != "sick note" {
		t.Fatalf("manual = %+v", got)
	}
	if n, _ := s.CountAttendanceByStatus(ctx, evID, "excused"); n != 1 {
		t.Fatalf("excused count = %d", n)
	}
	used, _ := s.ListUsedSessions(ctx, 0)
	if len(used) != 1 {
		t.Fatalf("used sessions = %v", len(used))
	}

	// Rate limit: Python predicate (attendance_service.check_rate_limit):
	// event AND attempted_at >= now-10m AND (identity OR session OR ip); trip at >=5.
	now := testNow
	mk := func(identity, sessHash, ip string, at time.Time) {
		if err := s.RecordFailedAttempt(ctx, repo.FailedAttempt{
			EventID: evID, StudentNumber: identity, SessionHash: sessHash,
			IPAddress: ip, AttemptedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 4; i++ {
		mk("id-x", "sesshash", "10.0.0.9", now.Add(-time.Minute))
	}
	limited, err := s.RateLimited(ctx, evID, "id-x", "other", "192.168.1.1", now)
	if err != nil || limited {
		t.Fatalf("4 attempts limited=%v err=%v, want false", limited, err)
	}
	mk("id-x", "sesshash", "10.0.0.9", now.Add(-time.Minute))
	limited, _ = s.RateLimited(ctx, evID, "id-x", "other", "192.168.1.1", now)
	if !limited {
		t.Fatal("5 attempts should trip rate limit")
	}
	// OR-scopes: session-hash-only and ip-only matches also count.
	if n, _ := s.CountFailedAttempts(ctx, evID, "nobody", "sesshash", "nobody-ip", now.Add(-10*time.Minute)); n != 5 {
		t.Fatalf("session-scope count = %d, want 5", n)
	}
	// Boundary: an attempt exactly at since counts (Python >=); one second
	// before now-10m does not.
	mk("edge", "s-edge", "1.1.1.1", now.Add(-10*time.Minute))
	mk("edge", "s-edge", "1.1.1.1", now.Add(-10*time.Minute-time.Second))
	if n, _ := s.CountFailedAttempts(ctx, evID, "edge", "none", "none", now.Add(-10*time.Minute)); n != 1 {
		t.Fatalf("boundary count = %d, want 1", n)
	}
	// Ten minutes later the window has slid past all of them.
	limited, _ = s.RateLimited(ctx, evID, "id-x", "sesshash", "10.0.0.9", now.Add(11*time.Minute))
	if limited {
		t.Fatal("window should have slid past")
	}
}
