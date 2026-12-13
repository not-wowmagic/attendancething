package http

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/backup"
	"attendancething/internal/config"
	"attendancething/internal/db"
	"attendancething/internal/migrate"
	"attendancething/internal/repo"
	"attendancething/web"
)

// newBackupServer builds a server whose database lives at
// <tmp>/data/attendance.db — deliberately NOT the process CWD's
// data/attendance.db Python hardcoded (D9) — so a passing backup proves
// the configured path is used.
func newBackupServer(t *testing.T) (*Server, *repo.Store, string) {
	t.Helper()
	root := t.TempDir()
	dbPath := filepath.Join(root, "data", "attendance.db")
	sqldb, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqldb.Close() })
	if err := migrate.Apply(context.Background(), sqldb); err != nil {
		t.Fatal(err)
	}
	store := repo.New(sqldb)
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	loginTmpl, err := web.LoginTemplates()
	if err != nil {
		t.Fatal(err)
	}
	attTmpl, err := web.AttendanceTemplates()
	if err != nil {
		t.Fatal(err)
	}
	resultTmpl, err := web.ResultTemplates()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DatabasePath: dbPath, Location: time.UTC}
	s := New(cfg, web.StaticFS(), tmpl, loginTmpl, attTmpl, resultTmpl,
		testAdminTemplates(t), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), store)
	s.now = func() time.Time { return authTestNow }
	return s, store, root
}

func openBackup(t *testing.T, path string) {
	t.Helper()
	bk, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer bk.Close()
	var integ string
	if err := bk.QueryRowContext(context.Background(), "PRAGMA integrity_check").Scan(&integ); err != nil {
		t.Fatal(err)
	}
	if integ != "ok" {
		t.Fatalf("backup integrity = %q, want ok", integ)
	}
	var users int
	if err := bk.QueryRowContext(context.Background(), "SELECT COUNT(*) FROM admin_users").Scan(&users); err != nil {
		t.Fatal(err)
	}
	if users < 1 {
		t.Fatalf("backup lost admin_users rows: %d", users)
	}
}

func TestBackupCreatesCopyRecordAndAudit(t *testing.T) {
	s, store, root := newBackupServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-backup-event")
	rec := adminPost(s, "/admin/backup", cookie, url.Values{})
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin" {
		t.Fatalf("backup = %d Location %q body %.200q", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	// Fixed clock: 2026-12-13 08:00 UTC (configured zone is UTC here).
	wantRel := filepath.Join("backups", "2026-12-13", "080000.db")
	target := filepath.Join(root, wantRel)
	info, err := os.Stat(target)
	if err != nil || info.Size() == 0 {
		t.Fatalf("backup file missing at %s: %v", target, err)
	}
	openBackup(t, target)
	records, err := store.ListBackupRecords(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}
	r := records[0]
	if r.Filename != "backups/2026-12-13/080000.db" || r.Reason != "manual" || r.CreatedBy == nil {
		t.Fatalf("record = %+v", r)
	}
	rows := auditActions(t, store, "backup_created")
	if len(rows) != 1 || rows[0].Result != "success" {
		t.Fatalf("backup audits = %+v", rows)
	}
	// Same-second second backup uniquifies instead of overwriting.
	rec = adminPost(s, "/admin/backup", cookie, url.Values{})
	if rec.Code != 303 {
		t.Fatalf("second backup = %d %.200q", rec.Code, rec.Body.String())
	}
	target2 := filepath.Join(root, "backups", "2026-12-13", "080000-2.db")
	if _, err := os.Stat(target2); err != nil {
		t.Fatalf("uniquified backup missing: %v", err)
	}
	openBackup(t, target2)
	if records, _ = store.ListBackupRecords(context.Background(), 0); len(records) != 2 {
		t.Fatalf("records after second = %d, want 2", len(records))
	}
}

// Regression (sol-loop R1 S1): with a regular file at the backups root,
// Stat on any candidate fails with a non-IsNotExist error (ENOTDIR on
// Linux); the shared TargetFor must return promptly, not spin suffixes.
// (The dedicated regression test lives in internal/backup; this pins
// that the handler resolves names through the same function.)
func TestBackupTargetForBlockedRootReturns(t *testing.T) {
	root := filepath.Join(t.TempDir(), "backups")
	if err := os.WriteFile(root, []byte("blocked"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- backup.TargetFor(root, "2026-12-13", "080000") }()
	select {
	case got := <-done:
		want := filepath.Join(root, "2026-12-13", "080000.db")
		if got != want {
			t.Fatalf("target = %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("TargetFor spun on a blocked root (ENOTDIR loop)")
	}
}

func TestBackupRoleDenialAndFailure500(t *testing.T) {
	s, store, root := newBackupServer(t)
	// Viewer and staff are below event_admin: 303 to login, nothing created.
	for _, role := range []string{auth.RoleViewer, auth.RoleStaff} {
		cookie := seedAdminToken(t, store, "u-"+role, role, "token-backup-"+role)
		rec := adminPost(s, "/admin/backup", cookie, url.Values{})
		if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("%s backup = %d Location %q, want 303 login", role, rec.Code, rec.Header().Get("Location"))
		}
	}
	if records, _ := store.ListBackupRecords(context.Background(), 0); len(records) != 0 {
		t.Fatalf("denied backups recorded: %d", len(records))
	}
	// A blockage at the backups root (a regular file there) → templated 500, no record.
	if err := os.WriteFile(filepath.Join(root, "backups"), []byte("blocked"), 0o644); err != nil {
		t.Fatal(err)
	}
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-backup-event2")
	rec := adminPost(s, "/admin/backup", cookie, url.Values{})
	if rec.Code != 500 {
		t.Fatalf("blocked backup = %d, want 500", rec.Code)
	}
	if records, _ := store.ListBackupRecords(context.Background(), 0); len(records) != 0 {
		t.Fatalf("failed backup recorded: %d rows", len(records))
	}
	if rows := auditActions(t, store, "backup_created"); len(rows) != 0 {
		t.Fatalf("failed backup audited: %+v", rows)
	}
}
