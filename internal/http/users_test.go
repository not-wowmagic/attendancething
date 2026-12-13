package http

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"attendancething/internal/auth"
)

const usersAdminToken = "token-users-admin"

func createUserForm(username string) url.Values {
	return url.Values{
		"username": {username}, "full_name": {"New Hire"}, "role": {"viewer"},
		"password": {"newhire-test-password"},
	}
}

func TestCreateUserSuccessAuditAndList(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, usersAdminToken)
	rec := adminPost(s, "/admin/users", cookie, createUserForm("newhire"))
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/users" {
		t.Fatalf("create = %d Location %q body %.200q", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	created, err := store.GetAdminUserByUsername(context.Background(), "newhire")
	if err != nil {
		t.Fatal(err)
	}
	if created.Role != "viewer" || !created.Active {
		t.Fatalf("created = %+v", created)
	}
	if !auth.VerifyPassword(created.PasswordHash, "newhire-test-password") {
		t.Fatal("stored hash does not verify the submitted password")
	}
	rows := auditActions(t, store, "admin_user_created")
	if len(rows) != 1 {
		t.Fatalf("audits = %d", len(rows))
	}
	wantMeta := fmt.Sprintf(`{"created_user_id":%d,"role":"viewer"}`, created.ID)
	if rows[0].MetadataJSON != wantMeta {
		t.Fatalf("meta = %s want %s", rows[0].MetadataJSON, wantMeta)
	}
	if rows[0].IPAddress != "" {
		t.Fatalf("ip = %q, want empty (Python omits it)", rows[0].IPAddress)
	}
	// The created password must never appear in the audit trail or page.
	for _, a := range auditActions(t, store, "admin_user_created") {
		if strings.Contains(a.MetadataJSON, "newhire-test-password") {
			t.Fatal("password in audit metadata")
		}
	}
	page := adminGet(s, "/admin/users", cookie)
	body := page.Body.String()
	if page.Code != 200 || !strings.Contains(body, "New Hire") || !strings.Contains(body, "newhire · Viewer") || !strings.Contains(body, "Active") {
		t.Fatalf("users page = %d missing seeded rows: %.400q", page.Code, body)
	}
	if !strings.Contains(body, `action="/admin/users"`) {
		t.Error("create form missing")
	}
	// Whitespace is trimmed like Python (.strip()).
	rec = adminPost(s, "/admin/users", cookie, url.Values{
		"username": {"  spaced  "}, "full_name": {"  Spaced User  "}, "role": {"attendance_staff"},
		"password": {"spaced-test-password"},
	})
	if rec.Code != 303 {
		t.Fatalf("spaced create = %d %.200q", rec.Code, rec.Body.String())
	}
	spaced, err := store.GetAdminUserByUsername(context.Background(), "spaced")
	if err != nil || spaced.FullName != "Spaced User" || spaced.Role != "attendance_staff" {
		t.Fatalf("spaced = %+v err=%v", spaced, err)
	}
}

func TestCreateUserValidationOrderAndCopies(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, usersAdminToken)
	badRole := createUserForm("another")
	badRole.Set("role", "boss")
	rec := adminPost(s, "/admin/users", cookie, badRole)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgInvalidRole) {
		t.Fatalf("bad role = %d %.200q, want 400 Invalid role", rec.Code, rec.Body.String())
	}
	short := createUserForm("another")
	short.Set("password", "short")
	rec = adminPost(s, "/admin/users", cookie, short)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "Admin passwords must contain at least 12 characters") {
		t.Fatalf("short pw = %d %.200q", rec.Code, rec.Body.String())
	}
	// Boundary: 11 runes rejected, 12 accepted (multibyte counts as runes).
	eleven := createUserForm("eleven")
	eleven.Set("password", "ééééééééééé") // 11 runes
	rec = adminPost(s, "/admin/users", cookie, eleven)
	if rec.Code != 400 {
		t.Fatalf("11-rune pw = %d, want 400", rec.Code)
	}
	twelve := createUserForm("twelve")
	twelve.Set("password", "éééééééééééé") // 12 runes
	rec = adminPost(s, "/admin/users", cookie, twelve)
	if rec.Code != 303 {
		t.Fatalf("12-rune pw = %d %.200q, want 303", rec.Code, rec.Body.String())
	}
	// Duplicate username → 409 Python copy ("admin" is the seeded caller).
	dup := createUserForm("admin")
	rec = adminPost(s, "/admin/users", cookie, dup)
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), msgUsernameExists) {
		t.Fatalf("duplicate = %d %.200q, want 409 copy", rec.Code, rec.Body.String())
	}
	// Duplicate still loses to the password policy (Python order).
	dupShort := createUserForm("admin")
	dupShort.Set("password", "short")
	rec = adminPost(s, "/admin/users", cookie, dupShort)
	if rec.Code != 400 {
		t.Fatalf("duplicate+short = %d, want 400 policy first", rec.Code)
	}
	// Validation order is Python's: a bad role beats a blank username.
	rec = adminPost(s, "/admin/users", cookie, url.Values{
		"username": {"  "}, "full_name": {"Nobody"}, "role": {"boss"}, "password": {"nobody-test-pass"},
	})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgInvalidRole) {
		t.Fatalf("blank+bad-role = %d %.200q, want Invalid role first (Python order)", rec.Code, rec.Body.String())
	}
	// Empty username/full name.
	rec = adminPost(s, "/admin/users", cookie, url.Values{
		"username": {"  "}, "full_name": {"Nobody"}, "role": {"viewer"}, "password": {"nobody-test-pass"},
	})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgUsernameNameNeeded) {
		t.Fatalf("empty username = %d %.200q", rec.Code, rec.Body.String())
	}
	// None of the failed attempts created rows beyond "twelve".
	if _, err := store.GetAdminUserByUsername(context.Background(), "another"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("failed creates persisted: %v", err)
	}
	if rows := auditActions(t, store, "admin_user_created"); len(rows) != 1 {
		t.Fatalf("created audits = %d, want 1 (only twelve)", len(rows))
	}
}

func TestUsersDeniedBelowSuperAdmin(t *testing.T) {
	s, store := newAuthServer(t)
	for _, role := range []string{auth.RoleViewer, auth.RoleStaff, auth.RoleEventAdmin} {
		token := "token-users-" + role
		cookie := seedAdminToken(t, store, "u-"+role, role, token)
		get := adminGet(s, "/admin/users", cookie)
		if get.Code != 303 || get.Header().Get("Location") != "/admin/login" {
			t.Errorf("%s GET users = %d Location %q, want 303 login", role, get.Code, get.Header().Get("Location"))
		}
		post := adminPost(s, "/admin/users", cookie, createUserForm("sneaky"))
		if post.Code != 303 || post.Header().Get("Location") != "/admin/login" {
			t.Errorf("%s POST users = %d Location %q, want 303 login", role, post.Code, post.Header().Get("Location"))
		}
	}
	if _, err := store.GetAdminUserByUsername(context.Background(), "sneaky"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("denied create persisted a user")
	}
}
