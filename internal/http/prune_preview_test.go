package http

import (
	"context"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

func TestPrunePreviewZerosAndRoles(t *testing.T) {
	s, store := newAuthServer(t)
	s.cfg.SessionRetentionDays = 30
	super := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, "tok-prune-super")

	rec := adminGet(s, "/admin/maintenance/prune-preview", super)
	if rec.Code != 200 {
		t.Fatalf("prune preview = %d %.200q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"Prune preview", "30 days", "Failed check-in attempts", "Deleted", "IP and user-agent scrubbed"} {
		if !strings.Contains(body, want) {
			t.Errorf("prune page missing %q", want)
		}
	}
	// Empty tables → all zero counts (three Rows cells).
	if n := strings.Count(body, `data-label="Rows">0</td>`); n != 3 {
		t.Fatalf("zero cells = %d, want 3; body %.400q", n, body)
	}

	// Below super_admin (and anonymous): 303 to login.
	for _, role := range []string{auth.RoleViewer, auth.RoleStaff, auth.RoleEventAdmin} {
		c := seedAdminToken(t, store, "pp-"+role, role, "tok-pp-"+role)
		rec := adminGet(s, "/admin/maintenance/prune-preview", c)
		if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("%s prune preview = %d %q, want 303 login", role, rec.Code, rec.Header().Get("Location"))
		}
	}
	if rec := adminGet(s, "/admin/maintenance/prune-preview", nil); rec.Code != 303 {
		t.Errorf("anonymous prune preview = %d, want 303", rec.Code)
	}
}

func TestPrunePreviewBoundaryCountsRendered(t *testing.T) {
	s, store := newAuthServer(t)
	s.cfg.SessionRetentionDays = 30
	super := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, "tok-prune-super2")
	ctx := context.Background()
	ev := seedNamedEvent(t, store, "Prune Event", -30*time.Minute, time.Hour)
	now := authTestNow
	cutoff := now.AddDate(0, 0, -30)
	// 2 old failed attempts (strictly < cutoff), 1 exactly at cutoff kept.
	for _, at := range []time.Time{cutoff.Add(-time.Hour), cutoff.Add(-time.Second), cutoff} {
		if err := store.RecordFailedAttempt(ctx, repo.FailedAttempt{
			EventID: ev.ID, StudentNumber: "X", SessionHash: "h", IPAddress: "1.1.1.1", AttemptedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// 2 old device sessions: one with IP, one already blank — Python's
	// UPDATE rowcount includes both, and so does the preview.
	for _, sess := range []repo.AttendanceSession{
		{EventID: ev.ID, SessionTokenHash: "old-ip", CSRFTokenHash: "c", IPAddress: "1.1.1.1", UserAgentHash: "ua", FirstSeen: cutoff.Add(-time.Hour)},
		{EventID: ev.ID, SessionTokenHash: "old-blank", CSRFTokenHash: "c", IPAddress: "", UserAgentHash: "", FirstSeen: cutoff.Add(-time.Hour)},
	} {
		if _, err := store.CreateSession(ctx, sess); err != nil {
			t.Fatal(err)
		}
	}
	// Login sessions (seedAdminToken's own super session expires in future):
	// 1 expired strictly before now counts; one expiring exactly now does not.
	adminUser, err := store.GetAdminUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	for _, ls := range []repo.LoginSession{
		{TokenHash: auth.Digest("expired-pp"), CSRFTokenHash: "c", AdminUserID: adminUser.ID, ExpiresAt: now.Add(-time.Second), CreatedAt: cutoff},
		{TokenHash: auth.Digest("edge-pp"), CSRFTokenHash: "c", AdminUserID: adminUser.ID, ExpiresAt: now, CreatedAt: cutoff},
	} {
		if _, err := store.CreateLoginSession(ctx, ls); err != nil {
			t.Fatal(err)
		}
	}
	rec := adminGet(s, "/admin/maintenance/prune-preview", super)
	if rec.Code != 200 {
		t.Fatalf("prune preview = %d %.200q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	// Counts are exactly failed=2, scrub=2 (blank old session included,
	// Python rowcount), expired logins=1.
	if n := strings.Count(body, `data-label="Rows">2</td>`); n != 2 {
		t.Fatalf("count-2 cells = %d, want 2 (failed attempts + scrub); body %.500q", n, body)
	}
	if n := strings.Count(body, `data-label="Rows">1</td>`); n != 1 {
		t.Fatalf("count-1 cells = %d, want 1 (expired logins); body %.500q", n, body)
	}
}
