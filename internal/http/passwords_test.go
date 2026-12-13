package http

import (
	"context"
	"fmt"
	stdhttp "net/http"
	"net/url"
	"strings"
	"testing"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

func passwordUserCookie(t *testing.T, store *repo.Store, username, role, password, token string) (repo.AdminUser, *stdhttp.Cookie) {
	t.Helper()
	id := seedLoginUser(t, store, username, role, password, true)
	seedLoginFor(t, store, id, token)
	user, err := store.GetAdminUserByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return user, &stdhttp.Cookie{Name: sessionCookieName, Value: token}
}

func TestAccountPasswordChangeFlowAndSessionInvalidation(t *testing.T) {
	s, store := newAuthServer(t)
	user, cookie := passwordUserCookie(t, store, "viewer1", auth.RoleViewer, "old-password-123", "pw-current")
	seedLoginFor(t, store, user.ID, "pw-other")
	otherCookie := &stdhttp.Cookie{Name: sessionCookieName, Value: "pw-other"}

	// GET renders the form for a viewer (minimum role).
	rec := adminGet(s, "/admin/account/password", cookie)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `name="current_password"`) {
		t.Fatalf("GET password = %d %.300q", rec.Code, rec.Body.String())
	}
	// Wrong current password → 400 re-render, hash untouched.
	rec = adminPost(s, "/admin/account/password", cookie, url.Values{
		"current_password": {"not-the-password"}, "new_password": {"new-password-123"}, "confirm_password": {"new-password-123"},
	})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgCurrentPasswordWrong) {
		t.Fatalf("wrong current = %d %.300q", rec.Code, rec.Body.String())
	}
	// Short new password → policy copy.
	rec = adminPost(s, "/admin/account/password", cookie, url.Values{
		"current_password": {"old-password-123"}, "new_password": {"short"}, "confirm_password": {"short"},
	})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "Admin passwords must contain at least 12 characters") {
		t.Fatalf("short new = %d %.300q", rec.Code, rec.Body.String())
	}
	// Mismatched confirmation.
	rec = adminPost(s, "/admin/account/password", cookie, url.Values{
		"current_password": {"old-password-123"}, "new_password": {"new-password-123"}, "confirm_password": {"new-password-124"},
	})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgPasswordsMismatch) {
		t.Fatalf("mismatch = %d %.300q", rec.Code, rec.Body.String())
	}
	if rows := auditActions(t, store, "password_changed"); len(rows) != 0 {
		t.Fatalf("failed changes audited success: %+v", rows)
	}
	// Success: PRG notice, hash rotated, other session killed, current kept.
	rec = adminPost(s, "/admin/account/password", cookie, url.Values{
		"current_password": {"old-password-123"}, "new_password": {"new-password-123"}, "confirm_password": {"new-password-123"},
	})
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/account/password?changed=1" {
		t.Fatalf("change = %d Location %q body %.200q", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	after, _ := store.GetAdminUserByID(context.Background(), user.ID)
	if !auth.VerifyPassword(after.PasswordHash, "new-password-123") || auth.VerifyPassword(after.PasswordHash, "old-password-123") {
		t.Fatal("hash not rotated to the new password")
	}
	if rec := adminGet(s, "/admin/account/password?changed=1", cookie); rec.Code != 200 || !strings.Contains(rec.Body.String(), msgPasswordChanged) {
		t.Fatalf("current session after change = %d, want 200 kept", rec.Code)
	}
	if rec := adminGet(s, "/admin", otherCookie); rec.Code != 303 {
		t.Fatalf("other session after change = %d, want 303 invalidated", rec.Code)
	}
	rows := auditActions(t, store, "password_changed")
	if len(rows) != 1 || rows[0].MetadataJSON != fmt.Sprintf(`{"target_user_id":%d}`, user.ID) {
		t.Fatalf("change audits = %+v", rows)
	}
	if strings.Contains(rows[0].MetadataJSON, "new-password-123") {
		t.Fatal("password leaked into audit metadata")
	}
	// The old password no longer logs in; the new one does.
	rec = postForm(s, "/admin/login", url.Values{"username": {"viewer1"}, "password": {"old-password-123"}})
	if rec.Code != 401 {
		t.Fatalf("old pw login = %d, want 401", rec.Code)
	}
	rec = postForm(s, "/admin/login", url.Values{"username": {"viewer1"}, "password": {"new-password-123"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin" {
		t.Fatalf("new pw login = %d Location %q, want 303 /admin", rec.Code, rec.Header().Get("Location"))
	}
}

func TestAdminPasswordResetFlow(t *testing.T) {
	s, store := newAuthServer(t)
	adminCookie := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, usersAdminToken)
	target, targetCookie := passwordUserCookie(t, store, "staff1", auth.RoleStaff, "staff-old-pass-1", "reset-target-token")
	path := fmt.Sprintf("/admin/users/%d/password-reset", target.ID)

	// Short password → policy copy; unknown user → 404.
	rec := adminPost(s, path, adminCookie, url.Values{"password": {"short"}})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "Admin passwords must contain at least 12 characters") {
		t.Fatalf("short reset = %d %.200q", rec.Code, rec.Body.String())
	}
	rec = adminPost(s, "/admin/users/9999/password-reset", adminCookie, url.Values{"password": {"reset-password-1"}})
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), msgAdminUserNotFound) {
		t.Fatalf("unknown reset = %d %.200q, want 404", rec.Code, rec.Body.String())
	}
	// Event admin is denied by role.
	eventCookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-reset-event")
	rec = adminPost(s, path, eventCookie, url.Values{"password": {"reset-password-1"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
		t.Fatalf("event_admin reset = %d, want 303 login", rec.Code)
	}
	// Success.
	rec = adminPost(s, path, adminCookie, url.Values{"password": {"reset-password-1"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/users" {
		t.Fatalf("reset = %d Location %q body %.200q", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	after, _ := store.GetAdminUserByID(context.Background(), target.ID)
	if !auth.VerifyPassword(after.PasswordHash, "reset-password-1") {
		t.Fatal("reset hash does not verify the new password")
	}
	if rec := adminGet(s, "/admin", targetCookie); rec.Code != 303 {
		t.Fatalf("target session after reset = %d, want 303 invalidated", rec.Code)
	}
	rows := auditActions(t, store, "password_reset")
	if len(rows) != 1 || rows[0].MetadataJSON != fmt.Sprintf(`{"target_user_id":%d}`, target.ID) {
		t.Fatalf("reset audits = %+v", rows)
	}
	// New password logs in end to end.
	rec = postForm(s, "/admin/login", url.Values{"username": {"staff1"}, "password": {"reset-password-1"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin" {
		t.Fatalf("login with reset pw = %d, want 303 /admin", rec.Code)
	}
}
