package http

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	stdhttp "net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"attendancething/internal/repo"

	_ "modernc.org/sqlite" // driver for read-only integrity checks of backup files
)

// Backups admin surface (PR-10): list (GET /admin/backups), download
// (GET /admin/backups/{id}/download) and verify
// (POST /admin/backups/{id}/verify), all event_admin+ — the same minimum as
// creating a backup (POST /admin/backup, PR-08). Restore stays CLI-only
// (PR-13); this page only prints the instructions. Integrity is never
// checked on list load (N files × full scan); the column stays
// "not checked" until the per-row Verify action runs it once and flashes
// the result back (no migration: backups has no integrity column).

const msgBackupNotFound = "Backup not found"

type backupRow struct {
	ID          int64
	Filename    string
	SizeText    string
	CreatedText string
	Reason      string
	Integrity   string // "not checked", or the flashed verify verdict for this row
}

type backupsPageData struct {
	User       repo.AdminUser
	CSRF       string
	Active     string
	Backups    []backupRow
	Pager      pager
	VerifyText string
}

// backupFilePath resolves a backups row to its on-disk path for download/
// verify, refusing anything that escapes the backups root: rows store a
// forward-slash relative name ("backups/YYYY-MM-DD/HHMMSS.db") resolved
// against the parent of the backups root, and the result must stay inside
// the root (lexically, after cleaning; absolute names refused outright).
// When the target exists, symlinks are resolved on both sides and the
// inside-root check re-runs on the real paths (sol-loop R1 S3), so a
// symlinked component cannot smuggle the file outside.
func (s *Server) backupFilePath(rec repo.BackupRecord) (string, bool) {
	return s.resolveBackupPath(rec, true)
}

// backupListPath is backupFilePath without the symlink resolution/Stat:
// the list page stats each file exactly once (for its size) and never
// serves content, so the lexical check suffices there (code-review
// Standards: one Stat per row on list load, §9-104).
func (s *Server) backupListPath(rec repo.BackupRecord) (string, bool) {
	return s.resolveBackupPath(rec, false)
}

func (s *Server) resolveBackupPath(rec repo.BackupRecord, checkLinks bool) (string, bool) {
	root := backupRootFor(s.cfg.DatabasePath)
	clean := filepath.Clean(filepath.FromSlash(rec.Filename))
	if filepath.IsAbs(clean) || clean == "." {
		return "", false
	}
	full := filepath.Join(filepath.Dir(root), clean)
	rel, err := filepath.Rel(root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	if checkLinks {
		if evalRoot, err1 := filepath.EvalSymlinks(root); err1 == nil {
			if evalFull, err2 := filepath.EvalSymlinks(full); err2 == nil {
				rel, err := filepath.Rel(evalRoot, evalFull)
				if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					return "", false
				}
				return evalFull, true
			}
		}
	}
	return full, true
}

// backupSizeText renders a file size for the list (the one Stat per row);
// a missing file is shown as such rather than hiding the row.
func backupSizeText(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return "missing"
	}
	size := info.Size()
	units := []string{"B", "KiB", "MiB", "GiB"}
	n := float64(size)
	i := 0
	for n >= 1024 && i < len(units)-1 {
		n /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", size)
	}
	return fmt.Sprintf("%.1f %s", n, units[i])
}

// backupsPage is GET /admin/backups (event_admin+).
func (s *Server) backupsPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, _, _ := adminFromContext(r)
	q := r.URL.Query()
	p := parsePagination(q)
	records, total, err := s.store.ListBackupRecordsPage(r.Context(), p.PerPage, p.offset())
	if err != nil {
		s.logger.Error("list backups", "error", err)
		s.internalError(w)
		return
	}
	if clamped := p.withTotal(total); clamped.offset() != p.offset() {
		if records, _, err = s.store.ListBackupRecordsPage(r.Context(), clamped.PerPage, clamped.offset()); err != nil {
			s.logger.Error("list backups", "error", err)
			s.internalError(w)
			return
		}
	}
	verifyID := parseVerifyID(q.Get("verify_id"))
	verifyStatus := q.Get("verify")
	loc := s.locationOrUTC()
	rows := make([]backupRow, 0, len(records))
	for _, rec := range records {
		integrity := "not checked"
		if rec.ID == verifyID {
			if verdict, known := verifyVerdicts[verifyStatus]; known {
				integrity = verdict
			}
		}
		path, inside := s.backupListPath(rec)
		sizeText := "missing"
		if inside {
			sizeText = backupSizeText(path)
		}
		rows = append(rows, backupRow{
			ID: rec.ID, Filename: rec.Filename, SizeText: sizeText,
			CreatedText: localTimeText(rec.CreatedAt, loc), Reason: rec.Reason,
			Integrity: integrity,
		})
	}
	pg := newPager(p, total, "/admin/backups", q)
	pg.Label = "backups"
	s.renderAdmin(w, s.adminTemplate(adminBackupsPage), backupsPageData{
		User: user, CSRF: rawCSRF(r), Active: "backups",
		Backups: rows, Pager: pg,
		VerifyText: verifyBannerText(verifyStatus),
	})
}

func parseVerifyID(raw string) int64 {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0
	}
	return id
}

// verifyVerdicts maps the flashed ?verify= status to the row cell text;
// verifyBannerText maps it to the banner sentence. One table per shape,
// shared by the list render (code-review Standards: no repeated switches).
var verifyVerdicts = map[string]string{
	"ok": "ok", "failed": "failed", "missing": "missing",
}

var verifyBanners = map[string]string{
	"ok":      "Integrity check result: ok",
	"failed":  "Integrity check result: failed",
	"missing": "Integrity check result: backup file missing",
}

func verifyBannerText(status string) string {
	return verifyBanners[status]
}

type backupDownloadMeta struct {
	BackupID int64  `json:"backup_id"`
	Filename string `json:"filename"`
}

// backupDownload is GET /admin/backups/{id}/download (event_admin+): the
// file is resolved from the DB row only (never a user-supplied path),
// verified inside the backups root, audited BEFORE serving, and streamed
// as an attachment with no-store.
func (s *Server) backupDownload(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	id, ok := pathID(r)
	if !ok {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgBackupNotFound)
		return
	}
	rec, err := s.store.GetBackupRecord(r.Context(), id)
	if err != nil {
		s.backupError(w, "backup download", err)
		return
	}
	path, inside := s.backupFilePath(rec)
	if !inside {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgBackupNotFound)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.writeError(w, stdhttp.StatusNotFound, "Not found", msgBackupNotFound)
			return
		}
		s.logger.Error("open backup file", "error", err)
		s.internalError(w)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgBackupNotFound)
		return
	}
	user, _, _ := adminFromContext(r)
	now := s.now()
	if _, err := s.store.AppendAudit(r.Context(), repo.AuditLog{
		Timestamp: now, AdminUserID: &user.ID, IPAddress: clientIP(r),
		Action: "backup_downloaded", Result: "success",
		MetadataJSON: metadataAny(backupDownloadMeta{BackupID: rec.ID, Filename: rec.Filename}),
	}); err != nil {
		s.logger.Error("audit backup download", "error", err)
		s.internalError(w)
		return
	}
	name := filepath.Base(path)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(name, `"`, "")))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", info.Size()))
	w.WriteHeader(stdhttp.StatusOK)
	if _, err := io.Copy(w, f); err != nil {
		s.logger.Error("stream backup download", "error", err)
	}
}

// backupError renders the backup 404 for a missing row and a templated 500
// for anything else.
func (s *Server) backupError(w stdhttp.ResponseWriter, op string, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgBackupNotFound)
		return
	}
	s.logger.Error(op, "error", err)
	s.internalError(w)
}

// backupVerify is POST /admin/backups/{id}/verify (event_admin+, CSRF):
// opens the backup file read-only (its own handle; the main DB is never
// touched), runs PRAGMA integrity_check, then PRG-redirects to the list
// with the one-time result flashed in the query string. A corrupt or
// garbage file and a missing file both land as clean flashed verdicts —
// never a 500.
func (s *Server) backupVerify(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	_, session, _ := adminFromContext(r)
	if !s.checkAdminCSRF(w, r, session) {
		return
	}
	id, ok := pathID(r)
	if !ok {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgBackupNotFound)
		return
	}
	rec, err := s.store.GetBackupRecord(r.Context(), id)
	if err != nil {
		s.backupError(w, "backup verify", err)
		return
	}
	path, inside := s.backupFilePath(rec)
	if !inside {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgBackupNotFound)
		return
	}
	status := verifyBackupFile(path)
	// Carry the list pager state (sol-loop R1 S2): verifying a row on
	// page 2+ must flash back onto the page that shows the row.
	p := parsePagination(r.PostForm)
	q := url.Values{
		"verify":    {status},
		"verify_id": {fmt.Sprint(id)},
	}
	if p.Page > 1 {
		q.Set("page", fmt.Sprint(p.Page))
	}
	if p.PerPage != defaultPerPage {
		q.Set("per_page", fmt.Sprint(p.PerPage))
	}
	stdhttp.Redirect(w, r, "/admin/backups?"+q.Encode(), stdhttp.StatusSeeOther)
}

// verifyBackupFile runs PRAGMA integrity_check on one file opened
// read-only and reports "ok", "failed" (corrupt/garbage/unreadable), or
// "missing" (no such file). It never panics on bad content.
func verifyBackupFile(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "missing"
		}
		return "failed"
	}
	// A 0-byte file passes integrity_check trivially (SQLite treats it as
	// an empty database) but it is a truncated backup, not a healthy one
	// (sol-loop R1 S1).
	if info.Size() == 0 {
		return "failed"
	}
	dsn := "file:" + filepath.ToSlash(path) + "?mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return "failed"
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	rows, err := db.Query("PRAGMA integrity_check")
	if err != nil {
		return "failed"
	}
	defer rows.Close()
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return "failed"
		}
		if v != "ok" {
			return "failed"
		}
	}
	if err := rows.Err(); err != nil {
		return "failed"
	}
	return "ok"
}
