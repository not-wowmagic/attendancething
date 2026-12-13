package http

import (
	"database/sql"
	"encoding/csv"
	"errors"
	stdhttp "net/http"
	"strconv"
	"time"

	"attendancething/internal/repo"
)

// Event attendance reports (spec items 67-68, Time Out from PR-09 item
// 83). Both formats stream from repo.ForEachReportRow — no full-report
// buffer — and audit every export as Python's report_exported
// (app/main.py:398,439). Columns are Python's exact set and order plus
// "Time Out" after "Time In" (mirroring that header's style, §9): in CSV
// it is empty until checkout; in PDF the empty marker is "-". No PIN,
// hash or code value is ever written to a report.
var (
	csvReportHeader = []string{"Student Number", "Name", "Program", "Year Level", "Section", "Time In", "Time Out", "Status", "Method"}
	pdfReportHeader = []string{"Student Number", "Name", "Program", "Year", "Section", "Time In", "Time Out", "Status", "Method"}
)

// reportFormat bundles one export format's cell conventions: the time
// layout plus the empty time/method markers (CSV "" vs PDF "-",
// app/main.py:395-397 vs 420-422; full local_time vs "%I:%M %p").
type reportFormat struct {
	timeLayout  string
	emptyTime   string
	emptyMethod string
}

var (
	csvReportFormat = reportFormat{timeLayout: "Jan 02, 2006 03:04:05 PM"}
	pdfReportFormat = reportFormat{timeLayout: "03:04 PM", emptyTime: "-", emptyMethod: "-"}
)

// reportCells is the shared row projection for both formats.
func reportCells(row repo.ReportRow, loc *time.Location, format reportFormat) []string {
	timeIn := format.emptyTime
	if row.TimeIn != nil {
		timeIn = row.TimeIn.In(loc).Format(format.timeLayout)
	}
	timeOut := format.emptyTime
	if row.TimeOut != nil {
		timeOut = row.TimeOut.In(loc).Format(format.timeLayout)
	}
	status := "Absent"
	if row.Status != "" {
		status = titleCase(row.Status)
	}
	method := format.emptyMethod
	if row.Method != "" {
		method = titleCase(row.Method)
	}
	return []string{row.StudentNumber, row.FullName, row.Program, row.YearLevel, row.Section, timeIn, timeOut, status, method}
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
	// Decide the audit link BEFORE streaming: audit_logs.event_id is a
	// live FK, so an unknown event audits with a nil link (Python's
	// unknown-event audit could not commit its FK either), while a real
	// DB fault is a 500 before any byte is sent — never silently treated
	// as "unknown event" (code-review Standards).
	var eventID *int64
	if _, err := s.store.GetEventByID(r.Context(), id); err == nil {
		eventID = &id
	} else if !errors.Is(err, sql.ErrNoRows) {
		s.logger.Error("csv report event lookup", "error", err)
		s.internalError(w)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+reportFilenameBase(id)+`.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	writer := csv.NewWriter(w)
	writer.UseCRLF = true
	if err := writer.Write(csvReportHeader); err != nil {
		s.logger.Error("write csv header", "error", err)
		return
	}
	err := s.store.ForEachReportRow(r.Context(), id, func(row repo.ReportRow) error {
		return writer.Write(reportCells(row, loc, csvReportFormat))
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
	// Python audits before returning the buffered body; streamed, the
	// audit follows a completed stream so a failed export never claims
	// success (§9 streaming trade-off). The event link was decided
	// before streaming (eventID above).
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
