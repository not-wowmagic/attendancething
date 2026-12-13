package http

import (
	"context"
	"fmt"
	stdhttp "net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

func mustMakeUser(t *testing.T, store *repo.Store, username, role string, active bool) repo.AdminUser {
	t.Helper()
	ctx := context.Background()
	id, err := store.CreateAdminUser(ctx, repo.AdminUser{
		Username: username, PasswordHash: "unused-hash", FullName: username, Role: role, CreatedAt: authTestNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	u, err := store.GetAdminUserByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if u.Active != active {
		u.Active = active
		if err := store.UpdateAdminUser(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	return u
}

func seedLoginFor(t *testing.T, store *repo.Store, userID int64, rawToken string) {
	t.Helper()
	if _, err := store.CreateLoginSession(context.Background(), repo.LoginSession{
		TokenHash: auth.Digest(rawToken), CSRFTokenHash: auth.Digest("csrf-for-" + rawToken),
		AdminUserID: userID, ExpiresAt: authTestNow.Add(auth.SessionLifetime).Add(time.Hour), CreatedAt: authTestNow,
	}); err != nil {
		t.Fatal(err)
	}
}

func togglePath(id int64) string {
	return fmt.Sprintf("/admin/users/%d/toggle-active", id)
}

func TestToggleDeactivateKillsSessionsAndActivateRestores(t *testing.T) {
	s, store := newAuthServer(t)
	adminCookie := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, usersAdminToken)
	target := mustMakeUser(t, store, "viewer1", auth.RoleViewer, true)
	seedLoginFor(t, store, target.ID, "target-token")
	targetCookie := &stdhttp.Cookie{Name: sessionCookieName, Value: "target-token"}

	// Sanity: target's session works before deactivation.
	if rec := adminGet(s, "/admin", targetCookie); rec.Code != 200 {
		t.Fatalf("target pre-toggle /admin = %d, want 200", rec.Code)
	}
	rec := adminPost(s, togglePath(target.ID), adminCookie, url.Values{})
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/users" {
		t.Fatalf("deactivate = %d Location %q body %.200q", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	after, err := store.GetAdminUserByID(context.Background(), target.ID)
	if err != nil || after.Active {
		t.Fatalf("after deactivate = %+v err=%v", after, err)
	}
	// Sessions are deleted: the old cookie no longer resolves.
	if rec := adminGet(s, "/admin", targetCookie); rec.Code != 303 {
		t.Fatalf("deactivated session /admin = %d, want 303 login", rec.Code)
	}
	rows := auditActions(t, store, "admin_user_deactivated")
	if len(rows) != 1 || rows[0].MetadataJSON != fmt.Sprintf(`{"target_user_id":%d}`, target.ID) {
		t.Fatalf("deactivate audits = %+v", rows)
	}
	// Reactivate: flag flips, audit lands, sessions are NOT resurrected.
	rec = adminPost(s, togglePath(target.ID), adminCookie, url.Values{})
	if rec.Code != 303 {
		t.Fatalf("activate = %d", rec.Code)
	}
	after, _ = store.GetAdminUserByID(context.Background(), target.ID)
	if !after.Active {
		t.Fatal("reactivate did not set active")
	}
	if rec := adminGet(s, "/admin", targetCookie); rec.Code != 303 {
		t.Fatalf("old session after reactivate = %d, want 303 (no resurrection)", rec.Code)
	}
	if rows := auditActions(t, store, "admin_user_activated"); len(rows) != 1 {
		t.Fatalf("activate audits = %d", len(rows))
	}
}

func TestToggleRefusesSelfAndLastSuper(t *testing.T) {
	// Self-deactivation refused (a peer super_admin exists).
	s, store := newAuthServer(t)
	adminCookie := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, usersAdminToken)
	admin, err := store.GetAdminUserByUsername(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}
	mustMakeUser(t, store, "peer", auth.RoleSuperAdmin, true)
	rec := adminPost(s, togglePath(admin.ID), adminCookie, url.Values{})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgDeactivateSelf) {
		t.Fatalf("self deactivate = %d %.200q, want 400 self copy", rec.Code, rec.Body.String())
	}
	after, _ := store.GetAdminUserByID(context.Background(), admin.ID)
	if !after.Active {
		t.Fatal("self-deactivate persisted despite refusal")
	}
	// The peer super_admin can be deactivated (one remains).
	peer, err := store.GetAdminUserByUsername(context.Background(), "peer")
	if err != nil {
		t.Fatal(err)
	}
	rec = adminPost(s, togglePath(peer.ID), adminCookie, url.Values{})
	if rec.Code != 303 {
		t.Fatalf("peer deactivate = %d %.200q, want 303", rec.Code, rec.Body.String())
	}
	// Now the caller is the last active super_admin: the last-super copy wins.
	rec = adminPost(s, togglePath(admin.ID), adminCookie, url.Values{})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgDeactivateLastSuper) {
		t.Fatalf("last-super deactivate = %d %.200q, want 400 last-super copy", rec.Code, rec.Body.String())
	}
	if rows := auditActions(t, store, "admin_user_deactivated"); len(rows) != 1 {
		t.Fatalf("deactivate audits = %d, want 1 (peer only)", len(rows))
	}
}

func TestTogglePreservesPasswordHash(t *testing.T) {
	s, store := newAuthServer(t)
	adminCookie := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, usersAdminToken)
	target := mustMakeUser(t, store, "viewer1", auth.RoleViewer, true)
	hash, err := auth.HashPassword("target-password-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAdminUserPasswordHash(context.Background(), target.ID, hash); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // deactivate, then reactivate
		if rec := adminPost(s, togglePath(target.ID), adminCookie, url.Values{}); rec.Code != 303 {
			t.Fatalf("toggle %d = %d", i, rec.Code)
		}
	}
	after, _ := store.GetAdminUserByID(context.Background(), target.ID)
	if after.PasswordHash != hash {
		t.Fatal("toggle rewrote the password hash from a stale snapshot")
	}
}

// Two super admins deactivating EACH OTHER concurrently must not both
// succeed: the guards run inside the transaction, so exactly one wins
// and at least one active super_admin remains (sol-loop R1 S3). Each
// round uses a fresh server holding ONLY the racing pair, so the
// last-super guard is the only thing that can save the loser.
func TestToggleConcurrentMutualDeactivationKeepsOneSuper(t *testing.T) {
	for round := 0; round < 3; round++ {
		s, store := newAuthServer(t)
		x := mustMakeUser(t, store, "racea", auth.RoleSuperAdmin, true)
		y := mustMakeUser(t, store, "raceb", auth.RoleSuperAdmin, true)
		seedLoginFor(t, store, x.ID, "tok-x")
		seedLoginFor(t, store, y.ID, "tok-y")
		cx := &stdhttp.Cookie{Name: sessionCookieName, Value: "tok-x"}
		cy := &stdhttp.Cookie{Name: sessionCookieName, Value: "tok-y"}
		codes := make(chan int, 2)
		go func() { codes <- adminPost(s, togglePath(y.ID), cx, url.Values{}).Code }()
		go func() { codes <- adminPost(s, togglePath(x.ID), cy, url.Values{}).Code }()
		c1, c2 := <-codes, <-codes
		// One caller wins; the other either loses its session mid-flight
		// (303 to login) or hits the last-super guard (400).
		for i, c := range []int{c1, c2} {
			if c != 303 && c != 400 {
				t.Fatalf("round %d code%d = %d, want 303 or 400", round, i+1, c)
			}
		}
		n, err := store.CountActiveSuperAdmins(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("round %d: active super admins = %d, want exactly 1", round, n)
		}
	}
}

func TestToggleUnknownAndRoleDenial(t *testing.T) {
	s, store := newAuthServer(t)
	adminCookie := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, usersAdminToken)
	rec := adminPost(s, togglePath(9999), adminCookie, url.Values{})
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), msgAdminUserNotFound) {
		t.Fatalf("toggle unknown = %d %.200q, want 404 copy", rec.Code, rec.Body.String())
	}
	eventCookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-toggle-event")
	target := mustMakeUser(t, store, "viewer1", auth.RoleViewer, true)
	rec = adminPost(s, togglePath(target.ID), eventCookie, url.Values{})
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
		t.Fatalf("event_admin toggle = %d Location %q, want 303 login", rec.Code, rec.Header().Get("Location"))
	}
	after, _ := store.GetAdminUserByID(context.Background(), target.ID)
	if !after.Active {
		t.Fatal("denied toggle flipped the flag")
	}
}
