package repo_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"attendancething/internal/repo"
)

func TestVacuumIntoCopiesAndRefusesExisting(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	if _, err := s.CreateAdminUser(ctx, repo.AdminUser{
		Username: "spike", PasswordHash: "h", FullName: "Spike User", Role: "viewer", CreatedAt: testNow,
	}); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "copy.db")
	if err := s.VacuumInto(ctx, target); err != nil {
		t.Fatal(err)
	}
	bk, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	defer bk.Close()
	var integ string
	if err := bk.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integ); err != nil {
		t.Fatal(err)
	}
	var users int
	if err := bk.QueryRowContext(ctx, "SELECT COUNT(*) FROM admin_users").Scan(&users); err != nil {
		t.Fatal(err)
	}
	if integ != "ok" || users != 1 {
		t.Fatalf("copy integrity=%q users=%d, want ok/1", integ, users)
	}
	// SQLite semantics: VACUUM INTO refuses an existing target (the HTTP
	// layer uniquifies names before calling).
	if err := s.VacuumInto(ctx, target); err == nil {
		t.Fatal("second VACUUM INTO to existing file unexpectedly succeeded")
	}
	// Missing parent directory is an error, not a panic (the HTTP layer
	// MkdirAlls first).
	if err := s.VacuumInto(ctx, filepath.Join(t.TempDir(), "nope", "copy.db")); err == nil {
		t.Fatal("VACUUM INTO with missing parent unexpectedly succeeded")
	}
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("copy vanished: %v", err)
	}
}

func TestSetAdminUserActiveFlipsOnlyActive(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	id, err := s.CreateAdminUser(ctx, repo.AdminUser{
		Username: "flip", PasswordHash: "hash-1", FullName: "Flip User", Role: "viewer", CreatedAt: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetAdminUserPasswordHash(ctx, id, "hash-2"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAdminUserActive(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	u, err := s.GetAdminUserByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if u.Active || u.PasswordHash != "hash-2" {
		t.Fatalf("after flip = %+v, want inactive with hash preserved", u)
	}
	if err := s.SetAdminUserActive(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetAdminUserActive(ctx, 9999, true); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("missing user flip err = %v, want ErrNotFound", err)
	}
}
