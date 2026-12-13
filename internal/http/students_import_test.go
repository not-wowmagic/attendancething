package http

import (
	"bytes"
	"context"
	"mime/multipart"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

const importHeader = "student_number,first_name,last_name,program,year_level,section,pin\n"

// importCSV POSTs a multipart roster with the session's CSRF token.
func importCSV(t *testing.T, s *Server, cookie *stdhttp.Cookie, content string, fields map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("roster", "roster.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if cookie != nil {
		if _, ok := fields["csrf"]; !ok {
			_ = mw.WriteField("csrf", "csrf-for-"+cookie.Value)
		}
	}
	for key, value := range fields {
		_ = mw.WriteField(key, value)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(stdhttp.MethodPost, "/admin/students/import", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func importAndFollow(t *testing.T, s *Server, cookie *stdhttp.Cookie, content string, fields map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	rec := importCSV(t, s, cookie, content, fields)
	if rec.Code != 303 {
		return rec
	}
	location := rec.Header().Get("Location")
	if !strings.HasPrefix(location, "/admin/students/import/result?report=") {
		t.Fatalf("import redirect = %q, want the result page", location)
	}
	return adminGet(s, location, cookie)
}

func importAudit(t *testing.T, store *repo.Store) repo.AuditLog {
	t.Helper()
	rows := auditRows(t, store, "student_import")
	if len(rows) != 1 {
		t.Fatalf("student_import audit rows = %d, want 1", len(rows))
	}
	return rows[0]
}

func TestImportCreatesSkipsExistingAndAudits(t *testing.T) {
	s, store := newAuthServer(t)
	existingID := mustCreateStudent(t, store, "2026000001", "Gabriel", "M", "Wong", "BSIT", "1-1")
	before, err := store.GetStudentByID(context.Background(), existingID)
	if err != nil {
		t.Fatal(err)
	}
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-import")

	content := importHeader +
		"2026000001,Gabriel,Wong,BSIT,1,1-1,123\n" + // skipped before PIN validation (Python)
		"2026000020,New,One,BSIT,1,1-4,102938\n" +
		"2026000021,New,Two,BSCS,2,1-5,475610\n"
	rec := importAndFollow(t, s, cookie, content, nil)
	if rec.Code != 200 {
		t.Fatalf("import = %d, body %.300q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"Import result", `>Created</td><td data-label="Rows">2`, `>Skipped (already exist)</td><td data-label="Rows">1`} {
		if !strings.Contains(body, want) {
			t.Errorf("report missing %q", want)
		}
	}
	if strings.Contains(body, "<h2>Rejected rows</h2>") {
		t.Error("clean import must not render a rejected section")
	}
	created, err := store.GetStudentByNumber(context.Background(), "2026000020")
	if err != nil {
		t.Fatal(err)
	}
	if created.FirstName != "New" || created.Section != "1-4" || !auth.VerifyPassword(created.AttendancePINHash, "102938") {
		t.Fatalf("created student = %+v", created)
	}
	after, err := store.GetStudentByID(context.Background(), existingID)
	if err != nil {
		t.Fatal(err)
	}
	if after.FirstName != before.FirstName || after.AttendancePINHash != before.AttendancePINHash {
		t.Error("default skip must leave the existing student untouched")
	}
	got := importAudit(t, store)
	if got.MetadataJSON != `{"created":2,"rejected":0,"skipped":1,"updated":0}` {
		t.Fatalf("audit metadata = %s", got.MetadataJSON)
	}
}

func TestImportRejectsRowsButCommitsAcceptedOnes(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-import")
	content := importHeader +
		"2026000030,Good,Row,BSIT,1,1-1,123456\n" +
		"2026000031,Bad,Pin,BSIT,1,1-1,1234567\n" + // seven digits
		"2026000032,Bad,Short,BSIT,1,1-1,123\n" + // five digits
		"2026000033,,Blank,BSIT,1,1-1,123456\n" + // missing first name
		"2026000000,Ignored\n" // wrong field count
	rec := importAndFollow(t, s, cookie, content, nil)
	if rec.Code != 200 {
		t.Fatalf("import = %d, body %.300q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"Rejected rows", "PIN must be exactly 6 digits.", "First name is required.",
		"Row has the wrong number of fields.", "PIN values are never shown"} {
		if !strings.Contains(body, want) {
			t.Errorf("report missing %q", want)
		}
	}
	if strings.Contains(body, "1234567") {
		t.Error("report must never echo a rejected PIN value")
	}
	if _, err := store.GetStudentByNumber(context.Background(), "2026000030"); err != nil {
		t.Fatalf("accepted row must commit even when other rows are rejected: %v", err)
	}
	for _, number := range []string{"2026000031", "2026000032", "2026000033", "2026000000"} {
		if _, err := store.GetStudentByNumber(context.Background(), number); err == nil {
			t.Errorf("rejected row %s was persisted", number)
		}
	}
	got := importAudit(t, store)
	if got.MetadataJSON != `{"created":1,"rejected":4,"skipped":0,"updated":0}` {
		t.Fatalf("audit metadata = %s", got.MetadataJSON)
	}
}

func TestImportResultPageIsRefreshSafe(t *testing.T) {
	s, store := newAuthServer(t)
	id := mustCreateStudent(t, store, "2026000001", "Old", "M", "Name", "BSIT", "1-1")
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-import")
	content := importHeader + "2026000001,New,Person,BSCS,2,9-9,654321\n"
	raw := importCSV(t, s, cookie, content,
		map[string]string{"update_existing": "true", "update_pin": "true"})
	if raw.Code != 303 || !strings.HasPrefix(raw.Header().Get("Location"), "/admin/students/import/result?report=") {
		t.Fatalf("import = %d Location %q, want PRG to the result page", raw.Code, raw.Header().Get("Location"))
	}
	location := raw.Header().Get("Location")
	page := adminGet(s, location, cookie)
	if page.Code != 200 || !strings.Contains(page.Body.String(), `>Updated</td><td data-label="Rows">1`) {
		t.Fatalf("result page = %d %.300q", page.Code, page.Body.String())
	}
	if got := page.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("result Cache-Control = %q, want no-store", got)
	}
	// Refreshing the result page must not re-import (no second audit, no write).
	refresh := adminGet(s, location, cookie)
	if refresh.Code != 200 || !strings.Contains(refresh.Body.String(), `>Updated</td><td data-label="Rows">1`) {
		t.Fatalf("refresh = %d %.300q", refresh.Code, refresh.Body.String())
	}
	if rows := auditRows(t, store, "student_import"); len(rows) != 1 {
		t.Fatalf("student_import audits = %d after refresh, want 1", len(rows))
	}
	stored, err := store.GetStudentByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.FirstName != "New" || !auth.VerifyPassword(stored.AttendancePINHash, "654321") {
		t.Fatalf("import did not apply exactly once: %+v", stored)
	}
	if got := adminGet(s, location, seedAdminToken(t, store, "staff", auth.RoleStaff, "token-import-staff")); got.Code != 303 {
		t.Errorf("staff result page = %d, want role denial", got.Code)
	}
}

func TestImportHeaderAndBodyErrors(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-import")

	short := importCSV(t, s, cookie, "student_number,first_name\n1,A\n", nil)
	if short.Code != 400 || !strings.Contains(short.Body.String(),
		"CSV requires columns: first_name, last_name, pin, program, section, student_number, year_level") {
		t.Fatalf("short header = %d %.200q", short.Code, short.Body.String())
	}
	empty := importCSV(t, s, cookie, "", nil)
	if empty.Code != 400 || !strings.Contains(empty.Body.String(), msgImportHeader) {
		t.Fatalf("empty file = %d", empty.Code)
	}
	badUTF8 := importCSV(t, s, cookie, importHeader+"2026000030,Jos\xe9,Row,BSIT,1,1-1,123456\n", nil)
	if badUTF8.Code != 400 || !strings.Contains(badUTF8.Body.String(), msgImportEncoding) {
		t.Fatalf("bad utf8 = %d %.200q", badUTF8.Code, badUTF8.Body.String())
	}
	big := importCSV(t, s, cookie, string(bytes.Repeat([]byte("x"), maxImportCSVBytes+1024)), nil)
	if big.Code != 400 || !strings.Contains(big.Body.String(), msgImportTooLarge) {
		t.Fatalf("oversized = %d %.2000q", big.Code, big.Body.String())
	}
	badCSRF := importCSV(t, s, cookie, importHeader, map[string]string{"csrf": "bogus"})
	if badCSRF.Code != 403 {
		t.Fatalf("bad csrf = %d, want 403", badCSRF.Code)
	}
	staff := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-import-staff")
	denied := importCSV(t, s, staff, importHeader, nil)
	if denied.Code != 303 || denied.Header().Get("Location") != "/admin/login" {
		t.Fatalf("staff import = %d, want role denial", denied.Code)
	}
}

func TestImportOversizedChunkedBodyIsCapped(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-import")
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("roster", "roster.csv")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(bytes.Repeat([]byte("x"), maxImportCSVBytes+1024)); err != nil {
		t.Fatal(err)
	}
	_ = mw.WriteField("csrf", "csrf-for-"+cookie.Value)
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(stdhttp.MethodPost, "/admin/students/import", &body)
	req.ContentLength = -1 // chunked: the ContentLength guard cannot help
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(cookie)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgImportTooLarge) {
		t.Fatalf("chunked oversized = %d %.200q", rec.Code, rec.Body.String())
	}
}

func TestImportConflictMatrix(t *testing.T) {
	s, store := newAuthServer(t)
	ctx := context.Background()
	id := mustCreateStudent(t, store, "2026000001", "Old", "M", "Name", "BSIT", "1-1")
	existing, err := store.GetStudentByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	existing.Status = "inactive"
	if err := store.UpdateStudent(ctx, existing); err != nil {
		t.Fatal(err)
	}
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-import")

	// Default: skip, even though the CSV identity differs.
	skip := importAndFollow(t, s, cookie, importHeader+"2026000001,New,Person,BSCS,2,9-9,654321\n", nil)
	if skip.Code != 200 || !strings.Contains(skip.Body.String(), "Skipped (already exist)") {
		t.Fatalf("skip import = %d %.200q", skip.Code, skip.Body.String())
	}
	unchanged, _ := store.GetStudentByNumber(ctx, "2026000001")
	if unchanged.FirstName != "Old" || unchanged.Program != "BSIT" || !auth.VerifyPassword(unchanged.AttendancePINHash, "582193") {
		t.Fatalf("default skip changed the student: %+v", unchanged)
	}

	// Update names/program/year/section, never the PIN or status.
	update := importAndFollow(t, s, cookie, importHeader+"2026000001,New,Person,BSCS,2,9-9,654321\n",
		map[string]string{"update_existing": "true"})
	if update.Code != 200 {
		t.Fatalf("update import = %d %.200q", update.Code, update.Body.String())
	}
	updated, _ := store.GetStudentByNumber(ctx, "2026000001")
	if updated.FirstName != "New" || updated.LastName != "Person" || updated.Program != "BSCS" ||
		updated.YearLevel != "2" || updated.Section != "9-9" {
		t.Fatalf("update did not apply: %+v", updated)
	}
	if updated.Status != "inactive" {
		t.Errorf("import must not change status, got %q", updated.Status)
	}
	if !auth.VerifyPassword(updated.AttendancePINHash, "582193") || auth.VerifyPassword(updated.AttendancePINHash, "654321") {
		t.Error("update without update_pin must keep the stored PIN")
	}

	// A CSV without middle_name must not erase the existing middle name.
	withMiddleHeader := "student_number,first_name,middle_name,last_name,program,year_level,section,pin\n"
	withMiddle := importAndFollow(t, s, cookie, withMiddleHeader+"2026000001,New,Q,Person,BSCS,2,9-9,654321\n",
		map[string]string{"update_existing": "true"})
	if withMiddle.Code != 200 {
		t.Fatalf("middle update = %d", withMiddle.Code)
	}
	// The next CSV omits the middle_name column entirely.
	noMiddle := importAndFollow(t, s, cookie, importHeader+"2026000001,New,Person,BSCS,2,9-9,654321\n",
		map[string]string{"update_existing": "true"})
	if noMiddle.Code != 200 {
		t.Fatalf("no-middle update = %d", noMiddle.Code)
	}
	kept, _ := store.GetStudentByNumber(ctx, "2026000001")
	if kept.MiddleName != "Q" {
		t.Errorf("missing middle_name column erased the stored middle name: %q", kept.MiddleName)
	}

	// Explicit PIN replacement.
	withPIN := importAndFollow(t, s, cookie, importHeader+"2026000001,New,Person,BSCS,2,9-9,654321\n",
		map[string]string{"update_existing": "true", "update_pin": "true"})
	if withPIN.Code != 200 {
		t.Fatalf("update pin = %d %.200q", withPIN.Code, withPIN.Body.String())
	}
	rehashed, _ := store.GetStudentByNumber(ctx, "2026000001")
	if !auth.VerifyPassword(rehashed.AttendancePINHash, "654321") || auth.VerifyPassword(rehashed.AttendancePINHash, "582193") {
		t.Error("update_pin must replace the stored PIN hash")
	}

	// update_pin alone replaces only the PIN; the names stay untouched.
	pinOnly := importAndFollow(t, s, cookie, importHeader+"2026000001,Ignored,Names,BSIT,1,1-1,222222\n",
		map[string]string{"update_pin": "true"})
	if pinOnly.Code != 200 || !strings.Contains(pinOnly.Body.String(), `>Updated</td><td data-label="Rows">1`) {
		t.Fatalf("pin-only update = %d %.200q", pinOnly.Code, pinOnly.Body.String())
	}
	pinOnlyStored, _ := store.GetStudentByNumber(ctx, "2026000001")
	if pinOnlyStored.FirstName != "New" || pinOnlyStored.Section != "9-9" {
		t.Errorf("update_pin alone must not rewrite names: %+v", pinOnlyStored)
	}
	if !auth.VerifyPassword(pinOnlyStored.AttendancePINHash, "222222") {
		t.Error("update_pin alone must replace the PIN")
	}

	// update_pin with a malformed PIN rejects the row and changes nothing.
	badPIN := importAndFollow(t, s, cookie, importHeader+"2026000001,Bad,Person,BSCS,2,9-9,12345\n",
		map[string]string{"update_existing": "true", "update_pin": "true"})
	if badPIN.Code != 200 || !strings.Contains(badPIN.Body.String(), "PIN must be exactly 6 digits.") {
		t.Fatalf("bad update pin = %d %.200q", badPIN.Code, badPIN.Body.String())
	}
	still, _ := store.GetStudentByNumber(ctx, "2026000001")
	if still.FirstName != "New" || !auth.VerifyPassword(still.AttendancePINHash, "222222") {
		t.Error("a rejected update row must not change the student")
	}

	// update_existing with a blank required field rejects the row.
	blank := importAndFollow(t, s, cookie, importHeader+"2026000001,,Person,BSCS,2,9-9,654321\n",
		map[string]string{"update_existing": "true"})
	if blank.Code != 200 || !strings.Contains(blank.Body.String(), "First name is required.") {
		t.Fatalf("blank required = %d %.200q", blank.Code, blank.Body.String())
	}

	// Existing identity is student_number only: an inactive student with the
	// same number is the conflict row (name/identity is irrelevant).
	sameNumber := importAndFollow(t, s, cookie, importHeader+"2026000001,Other,Names,BSIT,1,1-1,111111\n",
		map[string]string{"update_existing": "true", "update_pin": "true"})
	if sameNumber.Code != 200 {
		t.Fatalf("same-number update = %d", sameNumber.Code)
	}
	final, _ := store.GetStudentByNumber(ctx, "2026000001")
	if latest, err := store.GetStudentByID(ctx, id); err != nil || final.ID != latest.ID || !auth.VerifyPassword(final.AttendancePINHash, "111111") {
		t.Fatalf("same-number row must update the existing row: %+v (err %v)", final, err)
	}
}

func TestImportDuplicateNumberWithinFile(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-import")
	rec := importAndFollow(t, s, cookie, importHeader+
		"2026000040,First,Row,BSIT,1,1-1,123456\n"+
		"2026000040,Second,Row,BSIT,1,1-1,654321\n", nil)
	if rec.Code != 200 {
		t.Fatalf("import = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Skipped (already exist)") {
		t.Fatalf("second duplicate row must be skipped: %.300q", rec.Body.String())
	}
	stored, err := store.GetStudentByNumber(context.Background(), "2026000040")
	if err != nil || stored.FirstName != "First" || !auth.VerifyPassword(stored.AttendancePINHash, "123456") {
		t.Fatalf("first occurrence must win: %+v (err %v)", stored, err)
	}
}

func TestStudentsPageShowsImportFormOnlyToEventAdmin(t *testing.T) {
	s, store := newAuthServer(t)
	staff := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-import-staff")
	event := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-import-event")
	if body := adminGet(s, "/admin/students", staff).Body.String(); strings.Contains(body, `action="/admin/students/import"`) {
		t.Error("staff must not see the import form (Python: event_admin minimum)")
	}
	body := adminGet(s, "/admin/students", event).Body.String()
	if !strings.Contains(body, `action="/admin/students/import"`) || !strings.Contains(body, `name="update_existing"`) ||
		!strings.Contains(body, `name="update_pin"`) {
		t.Error("event_admin import form missing conflict checkboxes")
	}
}
