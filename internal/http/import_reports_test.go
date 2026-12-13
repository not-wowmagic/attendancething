package http

import (
	"context"
	"encoding/csv"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

var reportLinkPattern = regexp.MustCompile(`href="(/admin/students/import/errors\?report=[^"]+)"`)

func importReportPath(t *testing.T, body string) string {
	t.Helper()
	m := reportLinkPattern.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("import report page has no download link: %.500q", body)
	}
	return strings.ReplaceAll(m[1], "&amp;", "&")
}

func TestImportErrorReportDownload(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-report")
	content := importHeader +
		"2026010001,=cmd,Formula,BSIT,1,1-1,12\n" + // bad PIN, formula-leading first name
		"2026010002,+1,Plus,BSIT,1,1-1,12345\n" +
		"2026010003,-2,Minus,BSIT,1,1-1,12345\n" +
		"2026010004,@cmd,At,BSIT,1,1-1,12345\n" +
		"2026010005,Keep,Secret,BSIT,1,1-1,987654\n" + // valid PIN, but missing? no: required OK, so add blank program instead
		"2026010006,Missing,Program,,1,1-1,987654\n" // rejected, PIN must be redacted
	rec := importCSV(t, s, cookie, content, nil)
	if rec.Code != 200 {
		t.Fatalf("import = %d %.300q", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "987654") {
		t.Fatal("import report page must never echo a PIN value")
	}
	path := importReportPath(t, rec.Body.String())

	download := adminGet(s, path, cookie)
	if download.Code != 200 {
		t.Fatalf("download = %d %.300q", download.Code, download.Body.String())
	}
	if got := download.Header().Get("Content-Disposition"); got != `attachment; filename="student-import-errors.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if got := download.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/csv") {
		t.Errorf("Content-Type = %q", got)
	}
	if got := download.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	raw := download.Body.String()
	if strings.Contains(raw, "987654") {
		t.Fatal("download must never echo a PIN value")
	}
	reader := csv.NewReader(strings.NewReader(raw))
	reader.FieldsPerRecord = -1
	records, err := reader.ReadAll()
	if err != nil {
		t.Fatalf("download is not valid CSV: %v\n%.400q", err, raw)
	}
	if len(records) != 6 {
		t.Fatalf("download rows = %d, want header + 5", len(records))
	}
	wantHeader := append(append([]string(nil), strings.Split(strings.TrimSpace(importHeader), ",")...), "error")
	if strings.Join(records[0], "|") != strings.Join(wantHeader, "|") {
		t.Fatalf("header = %v, want %v", records[0], wantHeader)
	}
	// Formula-leading cells are stored as text, not formulas.
	formulas := map[string]bool{"=cmd": true, "+1": true, "-2": true, "@cmd": true}
	seen := map[string]bool{}
	for _, record := range records[1:] {
		cell := record[1]
		if strings.HasPrefix(cell, "'") && formulas[strings.TrimPrefix(cell, "'")] {
			seen[strings.TrimPrefix(cell, "'")] = true
		}
		if record[0] == "2026010006" && record[6] != "" {
			t.Errorf("rejected row leaked its PIN cell: %v", record)
		}
	}
	if len(seen) != 4 {
		t.Errorf("formula rows seen = %v, want all four neutralized", seen)
	}

	audit := auditRows(t, store, "report_exported")
	if len(audit) != 1 || audit[0].Result != "success" ||
		audit[0].MetadataJSON != `{"format":"csv","report":"student_import_errors","rows":5}` {
		t.Fatalf("export audit = %+v", audit)
	}
}

func TestImportErrorReportUnknownForeignExpired(t *testing.T) {
	s, store := newAuthServer(t)
	eventadmin := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-report")
	staff := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-report-staff")
	viewer := seedAdminToken(t, store, "viewer", auth.RoleViewer, "token-report-viewer")

	rec := importCSV(t, s, eventadmin, importHeader+"2026020001,Bad,Pin,BSIT,1,1-1,12\n", nil)
	path := importReportPath(t, rec.Body.String())
	if got := adminGet(s, path, viewer); got.Code != 303 {
		t.Errorf("viewer download = %d, want role denial", got.Code)
	}
	if got := adminGet(s, path, staff); got.Code != 404 {
		t.Errorf("other-admin download = %d, want 404 (owner-bound)", got.Code)
	}
	if got := adminGet(s, "/admin/students/import/errors?report=unknown", eventadmin); got.Code != 404 {
		t.Errorf("unknown token = %d, want 404", got.Code)
	}
	expired, err := s.importReports.put(importReportData{
		OwnerID: 1, CreatedAt: authTestNow.Add(-importReportTTL - time.Minute),
		Header: []string{"pin"}, Rows: []importErrorRow{{Reason: "x"}},
	}, authTestNow.Add(-importReportTTL-time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if got := adminGet(s, "/admin/students/import/errors?report="+url.QueryEscape(expired), eventadmin); got.Code != 404 {
		t.Errorf("expired token = %d, want 404", got.Code)
	}
}

func TestImportErrorCSVCellSanitizer(t *testing.T) {
	cases := map[string]string{
		"":         "",
		"plain":    "plain",
		"=SUM(A1)": "'=SUM(A1)",
		"+1":       "'+1",
		"-1":       "'-1",
		"@cmd":     "'@cmd",
		"\tx":      "'\tx",
		"\rx":      "'\rx",
	}
	for in, want := range cases {
		if got := csvCell(in); got != want {
			t.Errorf("csvCell(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestImportReportStoreOwnerAndTTL(t *testing.T) {
	st := newImportReportStore()
	now := authTestNow
	token, err := st.put(importReportData{OwnerID: 7, CreatedAt: now}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.get(token, 7, now); !ok {
		t.Fatal("owner must read its report")
	}
	if _, ok := st.get(token, 8, now); ok {
		t.Fatal("another admin must not read the report")
	}
	if _, ok := st.get(token, 7, now.Add(importReportTTL+time.Second)); ok {
		t.Fatal("expired report must not be readable")
	}
	// A new put prunes expired entries.
	if _, err := st.put(importReportData{OwnerID: 7, CreatedAt: now}, now.Add(importReportTTL+2*time.Second)); err != nil {
		t.Fatal(err)
	}
	st.mu.Lock()
	n := len(st.reports)
	st.mu.Unlock()
	if n != 1 {
		t.Fatalf("report store size = %d after prune, want 1", n)
	}
}

func TestImportErrorsCSVRedactsPINAndKeepsOriginalColumns(t *testing.T) {
	report := importReportData{
		Header: []string{"student_number", "first_name", "pin", "program"},
		Rows: []importErrorRow{{
			Line: 2, Raw: []string{"2026000001", "Ana", "582193", "BSIT"}, Reason: "PIN must be exactly 6 digits.",
		}},
	}
	body, err := importErrorsCSV(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(body, "582193") {
		t.Fatal("redaction failed: PIN value present")
	}
	if !strings.Contains(body, "2026000001,Ana,,BSIT,PIN must be exactly 6 digits.") {
		t.Fatalf("unexpected CSV: %q", body)
	}
}

func TestImportReportIsNotCommittedByAnotherAdmin(t *testing.T) {
	s, store := newAuthServer(t)
	owner := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-report-owner")
	rec := importCSV(t, s, owner, importHeader+"2026030001,Bad,Pin,BSIT,1,1-1,12\n", nil)
	path := importReportPath(t, rec.Body.String())
	if got := adminGet(s, path, owner); got.Code != 200 {
		t.Fatalf("owner download = %d", got.Code)
	}
	// The export audit row belongs to the downloading admin.
	rows, err := store.ListAudit(context.Background(), repo.AuditFilter{Action: "report_exported"}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].AdminUserID == nil {
		t.Fatalf("export audit = %+v", rows)
	}
}
