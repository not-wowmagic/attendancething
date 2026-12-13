package http

import (
	"encoding/csv"
	stdhttp "net/http"
	"strconv"
	"time"

	"attendancething/internal/repo"
)

// Event attendance reports (spec items 67-68). Both formats stream from
// repo.ForEachReportRow — no full-report buffer — and audit every export
// as Python's report_exported (app/main.py:398,439). Columns are Python's
// exact set and order; the Time Out column stays with PR-09 (§9), which
// owns checkout. No PIN, hash or code value is ever written to a report.
var (
	csvReportHeader = []string{"Student Number", "Name", "Program", "Year Level", "Section", "Time In", "Status", "Method"}
	pdfReportHeader = []string{"Student Number", "Name", "Program", "Year", "Section", "Time In", "Status", "Method"}
)

// reportCells is the shared row projection; emptyTime and the absent
// method marker are the format's own (CSV "" vs PDF "-", app/main.py:395-397
// vs 420-422), as is the time layout (full local_time vs "%I:%M %p").
func reportCells(row repo.ReportRow, loc *time.Location, timeLayout, emptyTime, emptyMethod string) []string {
	timeIn := emptyTime
	if row.TimeIn != nil {
		timeIn = row.TimeIn.In(loc).Format(timeLayout)
	}
	status := "Absent"
	if row.Status != "" {
		status = titleCase(row.Status)
	}
	method := emptyMethod
	if row.Method != "" {
		method = titleCase(row.Method)
	}
	return []string{row.StudentNumber, row.FullName, row.Program, row.YearLevel, row.Section, timeIn, status, method}
}

// csvReport is GET /admin/events/{id}/report.csv (app/main.py:388-400):
// viewer minimum, streamed CRLF CSV (Python csv module parity: minimal
// quoting, CRLF terminators), Python's filename pattern, report_exported
// audit. Python never checks the event exists here (unknown id → 200
// header-only, divergence D10): kept exactly, logged in the ledger.
func (s *Server) csvReport(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	id, ok := pathID(r)
	if !ok {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgEventNotFound)
		return
	}
	user, _, _ := adminFromContext(r)
	loc := s.locationOrUTC()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="event-`+strconv.FormatInt(id, 10)+`-attendance.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	writer := csv.NewWriter(w)
	writer.UseCRLF = true
	if err := writer.Write(csvReportHeader); err != nil {
		s.logger.Error("write csv header", "error", err)
		return
	}
	err := s.store.ForEachReportRow(r.Context(), id, func(row repo.ReportRow) error {
		return writer.Write(reportCells(row, loc, "Jan 02, 2006 03:04:05 PM", "", ""))
	})
	if err != nil {
		s.logger.Error("stream csv report", "error", err)
		return
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		s.logger.Error("flush csv report", "error", err)
		return
	}
	// Python audits before returning the buffered body; streamed, the audit
	// follows a completed stream so a failed export never claims success.
	// audit_logs.event_id is a live FK (Python's unknown-event CSV could not
	// have committed its audit either), so the link is set only when the
	// event exists; the export itself is still audited.
	var eventID *int64
	if _, err := s.store.GetEventByID(r.Context(), id); err == nil {
		eventID = &id
	}
	if _, err := s.store.AppendAudit(r.Context(), repo.AuditLog{
		Timestamp: s.now(), AdminUserID: &user.ID, EventID: eventID,
		Action: "report_exported", Result: "success",
		MetadataJSON: metadataAny(map[string]string{"format": "csv"}),
	}); err != nil {
		s.logger.Error("audit csv export", "error", err)
	}
}

// reportFilenameBase is Python's filename stem for both exports.
func reportFilenameBase(id int64) string {
	return "event-" + strconv.FormatInt(id, 10) + "-attendance"
}
