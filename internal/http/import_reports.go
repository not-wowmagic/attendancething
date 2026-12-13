// Rejected-row report storage and CSV download (spec item 66). The POST
// import keeps its report in memory under a random token bound to the admin
// who imported, and the report page links a GET download. In-memory is the
// same tradeoff as the login limiter: a single local binary, a short TTL, and
// nothing durable worth keeping once the admin has fixed the file.
package http

import (
	"encoding/csv"
	stdhttp "net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

const (
	importReportTTL       = 30 * time.Minute
	importReportFilename  = "student-import-errors.csv"
	msgImportReportAbsent = "This import report is no longer available. Import the CSV again to see its rejected rows."
)

// importReportData is one import's outcome plus the upload header, so the
// result page can re-render safely on refresh and the download can echo the
// original columns.
type importReportData struct {
	OwnerID   int64
	CreatedAt time.Time
	Header    []string
	Rows      []importErrorRow
	Created   int
	Updated   int
	Skipped   int
}

// importReportStore holds reports keyed by an unguessable token.
type importReportStore struct {
	mu      sync.Mutex
	reports map[string]importReportData
}

func newImportReportStore() *importReportStore {
	return &importReportStore{reports: map[string]importReportData{}}
}

// put stores a report and returns its URL token. Expired reports are pruned
// on every insert so the map cannot grow without bound.
func (st *importReportStore) put(report importReportData, now time.Time) (string, error) {
	token, err := auth.NewToken()
	if err != nil {
		return "", err
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	for key, existing := range st.reports {
		if now.Sub(existing.CreatedAt) > importReportTTL {
			delete(st.reports, key)
		}
	}
	st.reports[token] = report
	return token, nil
}

// get returns a report only to the admin who created it; expired or unknown
// tokens are indistinguishable (no ownership oracle).
func (st *importReportStore) get(token string, ownerID int64, now time.Time) (importReportData, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	report, ok := st.reports[token]
	if !ok || report.OwnerID != ownerID || now.Sub(report.CreatedAt) > importReportTTL {
		return importReportData{}, false
	}
	return report, true
}

// csvCell neutralizes spreadsheet formula execution: a value starting with
// = + - @ (or a tab/CR) is stored as text by prefixing a single quote.
func csvCell(value string) string {
	if value == "" {
		return ""
	}
	switch value[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + value
	}
	return value
}

// importErrorsCSV renders the rejected rows as RFC 4180 CSV: the original
// header plus an "error" column, the original values (PIN column redacted to
// an empty cell), and the reason. Never includes a PIN value.
func importErrorsCSV(report importReportData) (string, error) {
	var buf strings.Builder
	writer := csv.NewWriter(&buf)
	writer.UseCRLF = true
	header := append(append([]string(nil), report.Header...), "error")
	if err := writer.Write(header); err != nil {
		return "", err
	}
	for _, row := range report.Rows {
		record := make([]string, 0, len(header))
		for i, name := range report.Header {
			value := ""
			if i < len(row.Raw) {
				value = row.Raw[i]
			}
			if strings.EqualFold(name, "pin") {
				value = "" // never echo PIN values, even when present
			}
			record = append(record, csvCell(value))
		}
		record = append(record, csvCell(row.Reason))
		if err := writer.Write(record); err != nil {
			return "", err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// studentImportErrors is GET /admin/students/import/errors?report=<token>
// (new route, spec item 66): staff+ download of the rejected rows, owner
// bound, audited as Python's report_exported action (app/main.py:398).
func (s *Server) studentImportErrors(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil || s.importReports == nil {
		s.internalError(w)
		return
	}
	user, _, _ := adminFromContext(r)
	token := strings.TrimSpace(r.URL.Query().Get("report"))
	report, ok := s.importReports.get(token, user.ID, s.now())
	if !ok {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgImportReportAbsent)
		return
	}
	body, err := importErrorsCSV(report)
	if err != nil {
		s.logger.Error("build import error csv", "error", err)
		s.internalError(w)
		return
	}
	now := s.now()
	err = s.store.Tx(r.Context(), func(tx *repo.Store) error {
		_, err := tx.AppendAudit(r.Context(), repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, IPAddress: clientIP(r),
			Action: "report_exported", Result: "success",
			MetadataJSON: metadataAny(map[string]any{
				"format": "csv", "report": "student_import_errors", "rows": len(report.Rows),
			}),
		})
		return err
	})
	if err != nil {
		s.logger.Error("audit import error export", "error", err)
		s.internalError(w)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+importReportFilename+`"`)
	w.Header().Set("Cache-Control", "no-store")
	if _, err := w.Write([]byte(body)); err != nil {
		s.logger.Error("write import error csv", "error", err)
	}
}

// csvDownloadURL is the report page's link to the rejected-row download.
func csvDownloadURL(token string) string {
	return "/admin/students/import/errors?report=" + url.QueryEscape(token)
}

// importResultURL is the PRG landing page for one import outcome.
func importResultURL(token string) string {
	return "/admin/students/import/result?report=" + url.QueryEscape(token)
}

// studentImportResult is GET /admin/students/import/result?report=<token>
// (new route): the POST import's read-only outcome page. A refresh
// re-renders the stored counts instead of re-importing the file (the same
// PRG reason the PIN page uses).
func (s *Server) studentImportResult(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil || s.importReports == nil {
		s.internalError(w)
		return
	}
	user, _, _ := adminFromContext(r)
	token := strings.TrimSpace(r.URL.Query().Get("report"))
	report, ok := s.importReports.get(token, user.ID, s.now())
	if !ok {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgImportReportAbsent)
		return
	}
	data := importResultData{
		User: user, CSRF: rawCSRF(r), Active: "students",
		Created: report.Created, Updated: report.Updated, Skipped: report.Skipped,
		Rejected: len(report.Rows), Errors: report.Rows,
	}
	if len(report.Rows) > 0 {
		data.ReportURL = csvDownloadURL(token)
	}
	w.Header().Set("Cache-Control", "no-store")
	s.renderAdmin(w, s.adminTemplate(adminStudentsImportPage), data)
}
