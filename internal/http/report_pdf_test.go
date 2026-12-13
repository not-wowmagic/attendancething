package http

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// pdfText inflates every FlateDecode stream in a gofpdf document so tests
// can assert on the drawn text (headers, accents, footers) without a PDF
// extractor dependency.
func pdfText(t *testing.T, body []byte) string {
	t.Helper()
	// Streams are located by their declared /Length: searching for the
	// "endstream" marker would split early on compressed bytes that happen
	// to contain it.
	var out strings.Builder
	rest := body
	lengthRe := regexp.MustCompile(`/Length (\d+)`)
	for {
		i := bytes.Index(rest, []byte("stream\n"))
		if i < 0 {
			break
		}
		dataStart := i + len("stream\n")
		dict := rest[max(0, i-300):i]
		m := lengthRe.FindSubmatch(dict)
		rest = rest[dataStart:]
		if m == nil {
			continue
		}
		var n int
		if _, err := fmt.Sscan(string(m[len(m)-1]), &n); err != nil || n > len(rest) {
			continue
		}
		chunk := rest[:n]
		rest = rest[n:]
		zr, err := zlib.NewReader(bytes.NewReader(chunk))
		if err != nil {
			continue // non-text streams (fonts/images) are skipped
		}
		plain, err := io.ReadAll(zr)
		_ = zr.Close()
		if err == nil {
			out.Write(plain)
		}
	}
	return out.String()
}

func pdfPageCount(t *testing.T, body []byte) int {
	t.Helper()
	m := regexp.MustCompile(`/Count\s+(\d+)`).FindSubmatch(body)
	if m == nil {
		t.Fatalf("no /Count in %d bytes", len(body))
	}
	var n int
	if _, err := fmt.Sscan(string(m[1]), &n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestPDFReportHandlerMagicAuditAnd404(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedDashboardAttendance(t, store)
	cookie := seedAdminToken(t, store, "viewer", auth.RoleViewer, "token-pdf-viewer")
	rec := adminGet(s, "/admin/events/"+itoa(ev.ID)+"/report.pdf", cookie)
	if rec.Code != 200 {
		t.Fatalf("pdf = %d body %.200q", rec.Code, rec.Body.String())
	}
	body := rec.Body.Bytes()
	if !bytes.HasPrefix(body, []byte("%PDF")) {
		t.Fatalf("no %%PDF magic: %.20q", body)
	}
	if len(body) <= 1000 {
		t.Fatalf("pdf suspiciously small: %d bytes", len(body))
	}
	if got := rec.Header().Get("Content-Type"); got != "application/pdf" {
		t.Errorf("Content-Type = %q", got)
	}
	if got, want := rec.Header().Get("Content-Disposition"), `attachment; filename="event-`+itoa(ev.ID)+`-attendance.pdf"`; got != want {
		t.Errorf("disposition = %q want %q", got, want)
	}
	text := pdfText(t, body)
	if !strings.Contains(text, "Student Number") || !strings.Contains(text, "Ana Cruz") {
		t.Errorf("pdf text missing header/name: %.400q", text)
	}
	if !strings.Contains(text, "Time Out") || !strings.Contains(text, "08:30 AM") {
		t.Errorf("pdf text missing Time Out column/value (CSV/PDF parity): %.400q", text)
	}
	if !strings.Contains(text, "Generated locally 2026-12-13 08:00 AM") {
		t.Errorf("footer timestamp missing: %.400q", text)
	}
	if !strings.Contains(text, "Page 1 /") {
		t.Errorf("footer Page N/M missing: %.400q", text)
	}
	exports := auditActions(t, store, "report_exported")
	if len(exports) != 1 {
		t.Fatalf("exports = %d", len(exports))
	}
	var meta map[string]string
	if err := json.Unmarshal([]byte(exports[0].MetadataJSON), &meta); err != nil {
		t.Fatal(err)
	}
	if meta["format"] != "pdf" {
		t.Fatalf("meta = %v", meta)
	}
	// Unknown event: Python-parity 404, no audit (D10 divergence twin).
	rec = adminGet(s, "/admin/events/9999/report.pdf", cookie)
	if rec.Code != 404 {
		t.Fatalf("pdf unknown = %d, want 404", rec.Code)
	}
	if exports := auditActions(t, store, "report_exported"); len(exports) != 1 {
		t.Fatalf("exports after 404 = %d, want still 1", len(exports))
	}
}

// TestPDFReportHandler1000RowsEndToEndPerf measures the FULL handler
// path (event lookup + row streaming + PDF build + audit + write) for
// 1,000 enrolled students against the <2s budget — the builder-only
// measurement below excludes DB and audit costs (code-review Spec).
func TestPDFReportHandler1000RowsEndToEndPerf(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedNamedEvent(t, store, "Perf Event", -30*time.Minute, time.Hour)
	ctx := context.Background()
	for i := 0; i < 1000; i++ {
		id, err := store.CreateStudent(ctx, repo.Student{
			StudentNumber: fmt.Sprintf("2030%06d", i), FirstName: "Perf", LastName: fmt.Sprintf("Student%04d", i),
			Program: "BSIT", YearLevel: "1", Section: "1-1", AttendancePINHash: "unused",
			CreatedAt: authTestNow, UpdatedAt: authTestNow,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.AddParticipant(ctx, ev.ID, id); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateAttendance(ctx, repo.Attendance{
			EventID: ev.ID, StudentID: id, TimeIn: authTestNow, Status: "present", Method: "automatic",
			CreatedAt: authTestNow, UpdatedAt: authTestNow,
		}); err != nil {
			t.Fatal(err)
		}
	}
	cookie := seedAdminToken(t, store, "viewer", auth.RoleViewer, "token-pdf-perf")
	start := time.Now()
	rec := adminGet(s, "/admin/events/"+itoa(ev.ID)+"/report.pdf", cookie)
	elapsed := time.Since(start)
	if rec.Code != 200 {
		t.Fatalf("handler pdf = %d %.200q", rec.Code, rec.Body.String())
	}
	t.Logf("handler 1000-row PDF end-to-end: %d bytes in %v", rec.Body.Len(), elapsed)
	if elapsed > 2*time.Second {
		t.Fatalf("handler 1000-row PDF took %v, budget <2s", elapsed)
	}
	if !bytes.HasPrefix(rec.Body.Bytes(), []byte("%PDF")) {
		t.Fatal("no magic")
	}
	if n := pdfPageCount(t, rec.Body.Bytes()); n < 2 {
		t.Fatalf("pages = %d, want >=2", n)
	}
	if exports := auditActions(t, store, "report_exported"); len(exports) != 1 {
		t.Fatalf("exports = %d, want 1", len(exports))
	}
}

func TestBuildReportPDFAccentsPagesAndPerf1000(t *testing.T) {
	ev := repo.Event{Name: "Seed Event", Venue: "Gymnasium", EventDate: authTestNow}
	rows := make([]repo.ReportRow, 0, 1000)
	in := authTestNow
	out := authTestNow.Add(30 * time.Minute)
	rows = append(rows, repo.ReportRow{
		StudentNumber: "2026000009", FullName: "José Ñuble", Program: "BSIT",
		YearLevel: "1", Section: "1-1", TimeIn: &in, TimeOut: &out, Status: "present", Method: "automatic",
	})
	for i := 1; i < 1000; i++ {
		rows = append(rows, repo.ReportRow{
			StudentNumber: fmt.Sprintf("2026%06d", i), FullName: fmt.Sprintf("Student %04d", i),
			Program: "BSIT", YearLevel: "1", Section: "1-1",
		})
	}
	start := time.Now()
	body, err := buildReportPDF(ev, rows, time.UTC, authTestNow)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("1000-row PDF: %d bytes in %v", len(body), elapsed)
	if elapsed > 2*time.Second {
		t.Fatalf("1000-row PDF took %v, budget <2s", elapsed)
	}
	if !bytes.HasPrefix(body, []byte("%PDF")) {
		t.Fatal("no magic")
	}
	pages := pdfPageCount(t, body)
	if pages < 2 {
		t.Fatalf("pages = %d, want >=2 for 1000 rows", pages)
	}
	text := pdfText(t, body)
	// Accented name survived as cp1252 bytes (é=0xE9, Ñ=0xD1).
	if !strings.Contains(text, "Jos\xe9 \xd1uble") {
		t.Errorf("cp1252 accented name missing: %.300q", text)
	}
	// The header row repeats on every page: one "Student Number" per page.
	headers := strings.Count(text, "Student Number")
	if headers != pages {
		t.Errorf("header occurrences = %d, pages = %d (header must repeat)", headers, pages)
	}
	if !strings.Contains(text, "Page 1 /") || !strings.Contains(text, fmt.Sprintf("Page %d /", pages)) {
		t.Errorf("Page N/M footers missing")
	}
	// Absent rows render PDF placeholders.
	if !strings.Contains(text, "Absent") {
		t.Error("absent status missing")
	}
	if !strings.Contains(text, "Time Out") || !strings.Contains(text, "08:30 AM") {
		t.Error("Time Out header/value missing from builder PDF")
	}
}
