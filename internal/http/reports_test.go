package http

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

func parseCSV(t *testing.T, body string) [][]string {
	t.Helper()
	rows, err := csv.NewReader(strings.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func auditActions(t *testing.T, store *repo.Store, action string) []repo.AuditLog {
	t.Helper()
	rows, err := store.ListAudit(context.Background(), repo.AuditFilter{Action: action}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestCSVReportContentAuditAndHeaders(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedDashboardAttendance(t, store)
	cookie := seedAdminToken(t, store, "viewer", auth.RoleViewer, "token-reports-viewer")
	rec := adminGet(s, "/admin/events/"+itoa(ev.ID)+"/report.csv", cookie)
	if rec.Code != 200 {
		t.Fatalf("csv = %d body %.300q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/csv") {
		t.Errorf("Content-Type = %q", got)
	}
	if got, want := rec.Header().Get("Content-Disposition"), `attachment; filename="event-`+itoa(ev.ID)+`-attendance.csv"`; got != want {
		t.Errorf("Content-Disposition = %q, want %q", got, want)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "\r\n") {
		t.Error("CSV must use CRLF terminators (Python csv parity)")
	}
	rows := parseCSV(t, body)
	wantHeader := []string{"Student Number", "Name", "Program", "Year Level", "Section", "Time In", "Time Out", "Status", "Method"}
	if len(rows) < 3 {
		t.Fatalf("rows = %v", rows)
	}
	if strings.Join(rows[0], "|") != strings.Join(wantHeader, "|") {
		t.Fatalf("header = %v", rows[0])
	}
	byNumber := map[string][]string{}
	for _, r := range rows[1:] {
		byNumber[r[0]] = r
	}
	ana := byNumber["2026000002"]
	if ana[1] != "Ana Cruz" || ana[5] != "Dec 13, 2026 08:00:00 AM" || ana[6] != "Dec 13, 2026 08:30:00 AM" ||
		ana[7] != "Present" || ana[8] != "Automatic" {
		t.Fatalf("ana = %v", ana)
	}
	gabriel := byNumber["2026000001"]
	if gabriel[1] != "Gabriel M Wong" || gabriel[5] != "" || gabriel[6] != "" || gabriel[7] != "Absent" || gabriel[8] != "" {
		t.Fatalf("gabriel = %v", gabriel)
	}
	for _, secret := range []string{"582193", "$argon2id$"} {
		if strings.Contains(body, secret) {
			t.Errorf("CSV leaked %q", secret)
		}
	}
	exports := auditActions(t, store, "report_exported")
	if len(exports) != 1 {
		t.Fatalf("exports = %d, want 1", len(exports))
	}
	var meta map[string]string
	if err := json.Unmarshal([]byte(exports[0].MetadataJSON), &meta); err != nil {
		t.Fatal(err)
	}
	if meta["format"] != "csv" || exports[0].EventID == nil || *exports[0].EventID != ev.ID {
		t.Fatalf("audit = %+v meta=%v", exports[0], meta)
	}
}

func TestCSVReportUnknownEventHeaderOnly200(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "viewer", auth.RoleViewer, "token-reports-viewer2")
	rec := adminGet(s, "/admin/events/9999/report.csv", cookie)
	if rec.Code != 200 {
		t.Fatalf("csv unknown = %d, want Python-parity 200", rec.Code)
	}
	rows := parseCSV(t, rec.Body.String())
	if len(rows) != 1 || rows[0][0] != "Student Number" {
		t.Fatalf("rows = %v, want header only", rows)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="event-9999-attendance.csv"` {
		t.Errorf("disposition = %q", got)
	}
	if exports := auditActions(t, store, "report_exported"); len(exports) != 1 {
		t.Errorf("unknown-event export audited %d times, want 1 (Python parity)", len(exports))
	}
}

func TestCSVReportQuotingRoundTrip(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedDashboardAttendance(t, store)
	tricky := mustCreateStudent(t, store, "2026000003", "Kai", "", `O"Brien, Jr`, "BSIT", "1-1")
	if err := store.AddParticipant(context.Background(), ev.ID, tricky); err != nil {
		t.Fatal(err)
	}
	cookie := seedAdminToken(t, store, "viewer", auth.RoleViewer, "token-reports-viewer3")
	rec := adminGet(s, "/admin/events/"+itoa(ev.ID)+"/report.csv", cookie)
	if rec.Code != 200 {
		t.Fatalf("csv = %d", rec.Code)
	}
	rows := parseCSV(t, rec.Body.String())
	found := false
	for _, r := range rows[1:] {
		if len(r) == 9 && r[0] == "2026000003" {
			found = true
			if r[1] != `Kai O"Brien, Jr` {
				t.Fatalf("name cell = %q, want RFC4180 round-trip", r[1])
			}
		}
	}
	if !found {
		t.Fatalf("tricky row missing in %v", rows)
	}
}

func TestCSVReportAnonymousRedirects(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedDashboardAttendance(t, store)
	rec := adminGet(s, "/admin/events/"+itoa(ev.ID)+"/report.csv", nil)
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
		t.Fatalf("anonymous csv = %d Location %q, want 303 login", rec.Code, rec.Header().Get("Location"))
	}
	if exports := auditActions(t, store, "report_exported"); len(exports) != 0 {
		t.Fatalf("anonymous export audited %d times", len(exports))
	}
}

// TestReportsTimeOutParityCSVVsPDF compares both HTTP exports of the
// same event end to end (code-review Spec): the CSV row's Time Out cell
// and the PDF's drawn Time Out value are the same instant in each
// format's layout, under the same Time Out header.
func TestReportsTimeOutParityCSVVsPDF(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedDashboardAttendance(t, store) // Ana out at 08:30 UTC
	cookie := seedAdminToken(t, store, "viewer", auth.RoleViewer, "token-parity-viewer")

	csvRec := adminGet(s, "/admin/events/"+itoa(ev.ID)+"/report.csv", cookie)
	if csvRec.Code != 200 {
		t.Fatalf("csv = %d", csvRec.Code)
	}
	rows := parseCSV(t, csvRec.Body.String())
	if rows[0][6] != "Time Out" {
		t.Fatalf("csv header[6] = %q, want Time Out", rows[0][6])
	}
	var anaCSV []string
	for _, r := range rows[1:] {
		if r[0] == "2026000002" {
			anaCSV = r
		}
	}
	if anaCSV == nil || anaCSV[6] != "Dec 13, 2026 08:30:00 AM" {
		t.Fatalf("csv Ana row = %v", anaCSV)
	}

	pdfRec := adminGet(s, "/admin/events/"+itoa(ev.ID)+"/report.pdf", cookie)
	if pdfRec.Code != 200 {
		t.Fatalf("pdf = %d", pdfRec.Code)
	}
	text := pdfText(t, pdfRec.Body.Bytes())
	if !strings.Contains(text, "Time Out") {
		t.Error("pdf missing Time Out header")
	}
	// Same instant (08:30 in the configured zone) in the PDF layout.
	if !strings.Contains(text, "08:30 AM") {
		t.Errorf("pdf missing Ana's 08:30 AM time-out (CSV/PDF parity): %.300q", text)
	}
}

// TestReportsTimeOutColumnParity pins PR-09 item 83: CSV and PDF carry the
// same Time Out column in the same position (after Time In), and the PDF
// width table stays in step with its header.
func TestReportsTimeOutColumnParity(t *testing.T) {
	if len(csvReportHeader) != 9 || csvReportHeader[5] != "Time In" || csvReportHeader[6] != "Time Out" {
		t.Fatalf("csv header = %v", csvReportHeader)
	}
	if len(pdfReportHeader) != len(csvReportHeader) || pdfReportHeader[6] != "Time Out" {
		t.Fatalf("pdf header = %v, want same shape as CSV", pdfReportHeader)
	}
	if len(pdfReportWidths) != len(pdfReportHeader) {
		t.Fatalf("pdf widths = %v for header %v", pdfReportWidths, pdfReportHeader)
	}
}
