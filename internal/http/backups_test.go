package http

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// makeBackupViaHandler creates one real backup (row + file) through
// POST /admin/backup and returns its record.
func makeBackupViaHandler(t *testing.T, s *Server, store *repo.Store, cookieName string) repo.BackupRecord {
	t.Helper()
	cookie := seedAdminToken(t, store, cookieName, auth.RoleEventAdmin, "tok-"+cookieName)
	rec := adminPost(s, "/admin/backup", cookie, url.Values{})
	if rec.Code != 303 {
		t.Fatalf("create backup = %d %.200q", rec.Code, rec.Body.String())
	}
	records, err := store.ListBackupRecords(context.Background(), 0)
	if err != nil || len(records) != 1 {
		t.Fatalf("records = %v err %v", records, err)
	}
	return records[0]
}

func TestBackupsListDownloadVerifyOK(t *testing.T) {
	s, store, root := newBackupServer(t)
	rec0 := makeBackupViaHandler(t, s, store, "eventadmin")
	adminCookie := seedAdminToken(t, store, "eventadmin2", auth.RoleEventAdmin, "tok-eventadmin2")

	// List: row shown with size, "not checked", restore instructions present.
	rec := adminGet(s, "/admin/backups", adminCookie)
	if rec.Code != 200 {
		t.Fatalf("list = %d %.200q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"Backups", "080000.db", "manual", "not checked",
		"attendancething.exe restore backups/", "--confirm", "Stop the server first",
		"pre-restore", "/admin/backups/" + fmt.Sprint(rec0.ID) + "/download",
		"/admin/backups/" + fmt.Sprint(rec0.ID) + "/verify"} {
		if !strings.Contains(body, want) {
			t.Errorf("backups page missing %q", want)
		}
	}
	if strings.Contains(body, "verify=ok") {
		t.Error("list load must not run integrity checks (no pre-verified status)")
	}
	filePath := filepath.Join(root, filepath.FromSlash(rec0.Filename))
	fileBytes, err := os.ReadFile(filePath)
	if err != nil {
		t.Fatal(err)
	}

	// Download: octet-stream attachment, no-store, exact bytes, audit exact.
	rec = adminGet(s, fmt.Sprintf("/admin/backups/%d/download", rec0.ID), adminCookie)
	if rec.Code != 200 {
		t.Fatalf("download = %d %.200q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/octet-stream" {
		t.Errorf("download CT = %q", ct)
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, `attachment; filename="080000.db"`) {
		t.Errorf("download disposition = %q", cd)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("download cache-control = %q", cc)
	}
	if rec.Body.String() != string(fileBytes) {
		t.Errorf("download bytes differ (%d vs %d)", rec.Body.Len(), len(fileBytes))
	}
	rows := auditActions(t, store, "backup_downloaded")
	wantMeta := fmt.Sprintf(`{"backup_id":%d,"filename":%q}`, rec0.ID, rec0.Filename)
	if len(rows) != 1 || rows[0].MetadataJSON != wantMeta {
		t.Fatalf("download audits = %+v want meta %s", rows, wantMeta)
	}

	// Verify ok: PRG flash, then list shows ok for that row only.
	rec = adminPost(s, fmt.Sprintf("/admin/backups/%d/verify", rec0.ID), adminCookie, url.Values{})
	wantLoc := fmt.Sprintf("/admin/backups?verify=ok&verify_id=%d", rec0.ID)
	if rec.Code != 303 || rec.Header().Get("Location") != wantLoc {
		t.Fatalf("verify = %d Location %q want %q", rec.Code, rec.Header().Get("Location"), wantLoc)
	}
	rec = adminGet(s, wantLoc, adminCookie)
	if !strings.Contains(rec.Body.String(), "Integrity check result: ok") || !strings.Contains(rec.Body.String(), `data-label="Integrity">ok</td>`) {
		t.Fatalf("verify flash missing: %.400q", rec.Body.String())
	}
	// Verify is not audited as a download/create (only download audits).
	if rows := auditActions(t, store, "backup_downloaded"); len(rows) != 1 {
		t.Fatalf("verify changed download audits: %+v", rows)
	}
}

func TestBackupVerifyZeroBytePagerCarryAndSymlink(t *testing.T) {
	s, store, root := newBackupServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "tok-zb")
	ctx := context.Background()
	// A real backup first (id 1) so the two synthetic rows below sort ahead
	// of it and it lands alone on page 3 at per_page=1 for the pager check.
	if rec := adminPost(s, "/admin/backup", cookie, url.Values{}); rec.Code != 303 {
		t.Fatalf("setup backup = %d", rec.Code)
	}
	// Zero-byte backup file: integrity_check passes trivially on an empty
	// file, but the verdict must be failed (truncated backup, S1).
	emptyPath := filepath.Join(root, "backups", "2026-12-13", "000001.db")
	if err := os.MkdirAll(filepath.Dir(emptyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(emptyPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	emptyID, err := store.CreateBackupRecord(ctx, repo.BackupRecord{
		Filename: "backups/2026-12-13/000001.db", CreatedAt: authTestNow, Reason: "manual",
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := adminPost(s, fmt.Sprintf("/admin/backups/%d/verify", emptyID), cookie, url.Values{})
	if rec.Code != 303 || !strings.Contains(rec.Header().Get("Location"), "verify=failed") {
		t.Fatalf("zero-byte verify = %d Location %q, want failed", rec.Code, rec.Header().Get("Location"))
	}
	// Symlink inside backups/ pointing outside must not be followed (S3).
	secretPath := filepath.Join(root, "link-secret.db")
	if err := os.WriteFile(secretPath, []byte("LINK-SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(root, "backups", "2026-12-13", "link.db")
	if err := os.Symlink(secretPath, linkPath); err != nil {
		// Windows without the symlink privilege: skip only these
		// assertions (Linux CI exercises them); the pager check below
		// still runs.
		t.Logf("cannot create symlink here, skipping symlink assertions: %v", err)
	} else {
		linkID, err := store.CreateBackupRecord(ctx, repo.BackupRecord{
			Filename: "backups/2026-12-13/link.db", CreatedAt: authTestNow, Reason: "manual",
		})
		if err != nil {
			t.Fatal(err)
		}
		rec = adminGet(s, fmt.Sprintf("/admin/backups/%d/download", linkID), cookie)
		if rec.Code != 404 || strings.Contains(rec.Body.String(), "LINK-SECRET") {
			t.Fatalf("symlink download = %d %.200q, want 404 without secret", rec.Code, rec.Body.String())
		}
		if rec := adminPost(s, fmt.Sprintf("/admin/backups/%d/verify", linkID), cookie, url.Values{}); rec.Code != 404 {
			t.Fatalf("symlink verify = %d, want 404", rec.Code)
		}
	}
	// Pager carry (S2): verifying from page 3 flashes back to page 3,
	// where the oldest (real) backup row renders its verdict cell.
	records, _ := store.ListBackupRecords(ctx, 0)
	oldest := records[len(records)-1]
	rec = adminPost(s, fmt.Sprintf("/admin/backups/%d/verify", oldest.ID), cookie,
		url.Values{"page": {"3"}, "per_page": {"1"}})
	loc := rec.Header().Get("Location")
	if rec.Code != 303 || !strings.Contains(loc, "page=3") || !strings.Contains(loc, "per_page=1") {
		t.Fatalf("pager verify = %d Location %q, want page=3&per_page=1 carried", rec.Code, loc)
	}
	rec = adminGet(s, loc, cookie)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `data-label="Integrity">ok</td>`) {
		t.Fatalf("pager flash row verdict missing: %d %.300q", rec.Code, rec.Body.String())
	}
}

func TestBackupVerifyCorruptMissingTraversalAndDenials(t *testing.T) {
	s, store, root := newBackupServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "tok-ev")
	ctx := context.Background()
	adminID, err := store.CreateAdminUser(ctx, repo.AdminUser{
		Username: "maker", PasswordHash: "h", FullName: "M", Role: "super_admin",
		Active: true, CreatedAt: authTestNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	mkRow := func(filename string) int64 {
		t.Helper()
		id, err := store.CreateBackupRecord(ctx, repo.BackupRecord{
			Filename: filename, CreatedAt: authTestNow, CreatedBy: &adminID, Reason: "manual",
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	// Corrupt garbage file inside backups/.
	garbagePath := filepath.Join(root, "backups", "2026-12-13", "999999.db")
	if err := os.MkdirAll(filepath.Dir(garbagePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(garbagePath, []byte("this is not a sqlite database at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	corruptID := mkRow("backups/2026-12-13/999999.db")
	// Missing file row.
	missingID := mkRow("backups/2026-12-13/111111.db")
	// Traversal rows: secret outside the backups root.
	secretPath := filepath.Join(root, "outside-secret.db")
	if err := os.WriteFile(secretPath, []byte("SECRET-OUTSIDE"), 0o644); err != nil {
		t.Fatal(err)
	}
	travID := mkRow("../outside-secret.db")
	absID := mkRow(secretPath)

	// Corrupt verify → clean failed flash, no 500/panic text.
	rec := adminPost(s, fmt.Sprintf("/admin/backups/%d/verify", corruptID), cookie, url.Values{})
	if rec.Code != 303 || !strings.Contains(rec.Header().Get("Location"), "verify=failed") {
		t.Fatalf("corrupt verify = %d Location %q %.200q", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	rec = adminGet(s, rec.Header().Get("Location"), cookie)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Integrity check result: failed") {
		t.Fatalf("corrupt flash = %d %.300q", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "goroutine") || strings.Contains(rec.Body.String(), "panic") {
		t.Fatal("corrupt verify leaked a stack trace")
	}
	// Missing verify → missing flash.
	rec = adminPost(s, fmt.Sprintf("/admin/backups/%d/verify", missingID), cookie, url.Values{})
	if rec.Code != 303 || !strings.Contains(rec.Header().Get("Location"), "verify=missing") {
		t.Fatalf("missing verify = %d Location %q", rec.Code, rec.Header().Get("Location"))
	}
	// Traversal/absolute downloads → 404, secret never served.
	for _, id := range []int64{travID, absID} {
		rec := adminGet(s, fmt.Sprintf("/admin/backups/%d/download", id), cookie)
		if rec.Code != 404 || strings.Contains(rec.Body.String(), "SECRET-OUTSIDE") {
			t.Fatalf("traversal download id=%d = %d %.200q", id, rec.Code, rec.Body.String())
		}
		rec = adminPost(s, fmt.Sprintf("/admin/backups/%d/verify", id), cookie, url.Values{})
		if rec.Code != 404 {
			t.Fatalf("traversal verify id=%d = %d, want 404", id, rec.Code)
		}
	}
	// Missing-file download → 404.
	if rec := adminGet(s, fmt.Sprintf("/admin/backups/%d/download", missingID), cookie); rec.Code != 404 {
		t.Fatalf("missing download = %d, want 404", rec.Code)
	}
	// Unknown ids → 404.
	if rec := adminGet(s, "/admin/backups/9999/download", cookie); rec.Code != 404 {
		t.Fatalf("unknown download = %d, want 404", rec.Code)
	}
	if rec := adminPost(s, "/admin/backups/9999/verify", cookie, url.Values{}); rec.Code != 404 {
		t.Fatalf("unknown verify = %d, want 404", rec.Code)
	}
	// Role denials: viewer + staff on list/download/verify.
	for _, role := range []string{auth.RoleViewer, auth.RoleStaff} {
		c := seedAdminToken(t, store, "bk-"+role, role, "tok-bk-"+role)
		if rec := adminGet(s, "/admin/backups", c); rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("%s list = %d %q, want 303 login", role, rec.Code, rec.Header().Get("Location"))
		}
		if rec := adminGet(s, fmt.Sprintf("/admin/backups/%d/download", corruptID), c); rec.Code != 303 {
			t.Errorf("%s download = %d, want 303 login", role, rec.Code)
		}
		if rec := adminPost(s, fmt.Sprintf("/admin/backups/%d/verify", corruptID), c, url.Values{}); rec.Code != 303 {
			t.Errorf("%s verify = %d, want 303 login", role, rec.Code)
		}
	}
	// Bad CSRF on verify → 403.
	rec = adminPost(s, fmt.Sprintf("/admin/backups/%d/verify", corruptID), cookie, url.Values{"csrf": {"bogus"}})
	if rec.Code != 403 {
		t.Fatalf("verify bad csrf = %d, want 403", rec.Code)
	}
	// No download audit for any denied/traversal attempt above.
	if rows := auditActions(t, store, "backup_downloaded"); len(rows) != 0 {
		t.Fatalf("denied downloads audited: %+v", rows)
	}
}
