package repo_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"attendancething/internal/repo"
)

func TestAdminUsersLoginSessionsAuditBackups(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()

	adminID, err := s.CreateAdminUser(ctx, repo.AdminUser{
		Username: "admin", PasswordHash: "hash", FullName: "Demo Admin",
		Role: "super_admin", Active: true, CreatedAt: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateAdminUser(ctx, repo.AdminUser{
		Username: "admin", PasswordHash: "x", FullName: "Dup", Role: "viewer", Active: true, CreatedAt: testNow,
	}); !errors.Is(err, repo.ErrUniqueViolation) {
		t.Fatalf("dup username err = %v, want ErrUniqueViolation", err)
	}
	u, err := s.GetAdminUserByUsername(ctx, "admin")
	if err != nil || u.ID != adminID || !u.Active {
		t.Fatalf("admin = %+v, %v", u, err)
	}
	if err := s.SetAdminUserPasswordHash(ctx, adminID, "newhash"); err != nil {
		t.Fatal(err)
	}
	u, _ = s.GetAdminUserByID(ctx, adminID)
	u.Role = "viewer"
	if err := s.UpdateAdminUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	users, _ := s.ListAdminUsers(ctx)
	if len(users) != 1 || users[0].PasswordHash != "newhash" {
		t.Fatalf("users = %+v", users)
	}

	// Login session: expiry honored via injected now (Python: expires_at > now).
	exp := testNow.Add(time.Hour)
	sessID, err := s.CreateLoginSession(ctx, repo.LoginSession{
		TokenHash: "tokhash", CSRFTokenHash: "csrfhash", AdminUserID: adminID,
		ExpiresAt: exp, CreatedAt: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	ls, err := s.GetLoginSessionByTokenHash(ctx, "tokhash", testNow)
	if err != nil || ls.ID != sessID {
		t.Fatalf("session = %+v, %v", ls, err)
	}
	if _, err := s.GetLoginSessionByTokenHash(ctx, "tokhash", exp); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("at-expiry err = %v, want ErrNoRows (strict >)", err)
	}
	if n, err := s.DeleteExpiredLoginSessions(ctx, exp); err != nil || n != 1 {
		t.Fatalf("delete expired n=%d err=%v", n, err)
	}
	if err := s.DeleteLoginSession(ctx, sessID); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("delete gone session err = %v, want ErrNotFound", err)
	}

	// Audit: append + filter + pagination, newest first.
	for i, act := range []string{"a1", "a2", "a3"} {
		_, err := s.AppendAudit(ctx, repo.AuditLog{
			Timestamp: testNow.Add(time.Duration(i) * time.Minute),
			Action:    act, Result: "success", AdminUserID: &adminID, IPAddress: "127.0.0.1",
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	all, err := s.ListAudit(ctx, repo.AuditFilter{}, 0, 0)
	if err != nil || len(all) != 3 || all[0].Action != "a3" || all[0].MetadataJSON != "{}" {
		t.Fatalf("audit all = %+v, %v", all, err)
	}
	page, _ := s.ListAudit(ctx, repo.AuditFilter{AdminUserID: &adminID}, 1, 1)
	if len(page) != 1 || page[0].Action != "a2" {
		t.Fatalf("audit page = %+v, want [a2]", page)
	}
	none, _ := s.ListAudit(ctx, repo.AuditFilter{Action: "nope"}, 0, 0)
	if len(none) != 0 {
		t.Fatalf("audit none = %v", none)
	}
	byResult, _ := s.ListAudit(ctx, repo.AuditFilter{Result: "success"}, 0, 0)
	if len(byResult) != 3 {
		t.Fatalf("audit byResult = %d, want 3", len(byResult))
	}
	fakeID := int64(999)
	byEvent, _ := s.ListAudit(ctx, repo.AuditFilter{EventID: &fakeID}, 0, 0)
	if len(byEvent) != 0 {
		t.Fatalf("audit byEvent = %v, want empty", byEvent)
	}
	byStudent, _ := s.ListAudit(ctx, repo.AuditFilter{StudentID: &fakeID}, 0, 0)
	if len(byStudent) != 0 {
		t.Fatalf("audit byStudent = %v, want empty", byStudent)
	}

	// Offset-only pagination (limit<=0 = unlimited, offset still applies).
	offOnly, err := s.ListAudit(ctx, repo.AuditFilter{}, 0, 2)
	if err != nil || len(offOnly) != 1 || offOnly[0].Action != "a1" {
		t.Fatalf("offset-only = %+v, %v, want [a1]", offOnly, err)
	}
	// Zero-value Active create reads back active (Python default=True).
	zeroID, err := s.CreateAdminUser(ctx, repo.AdminUser{
		Username: "zero", PasswordHash: "h", FullName: "Zero", CreatedAt: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	zeroUser, err := s.GetAdminUserByID(ctx, zeroID)
	if err != nil || !zeroUser.Active || zeroUser.Role != "viewer" {
		t.Fatalf("zero-value admin = %+v, %v, want Active=true Role=viewer", zeroUser, err)
	}

	// Backups.
	if _, err := s.CreateBackupRecord(ctx, repo.BackupRecord{
		Filename: "backups/2026-01-01/000000.db", CreatedBy: &adminID, CreatedAt: testNow,
	}); err != nil {
		t.Fatal(err)
	}
	backups, _ := s.ListBackupRecords(ctx, 0)
	if len(backups) != 1 || backups[0].Reason != "manual" {
		t.Fatalf("backups = %+v", backups)
	}
}
