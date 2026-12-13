package http

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
)

func TestStudentEditPageRendersValuesAndSections(t *testing.T) {
	s, store := newAuthServer(t)
	id := mustCreateStudent(t, store, "2026000001", "Gabriel", "M", "Wong", "BSIT", "1-1")
	_ = seedNamedEvent(t, store, "Seed Event", -30*time.Minute, time.Hour)
	cookie := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-edit")
	rec := adminGet(s, "/admin/students/"+itoa(id)+"/edit", cookie)
	if rec.Code != 200 {
		t.Fatalf("edit page = %d %.300q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Edit student", `action="/admin/students/` + itoa(id) + `/edit"`,
		`value="Gabriel"`, `value="M"`, `value="Wong"`, `value="BSIT"`,
		`name="status"`, `value="active" selected`, "Deactivating a student blocks new check-ins",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("edit page missing %q", want)
		}
	}
	// Section is a dropdown from the shared source, current value selected.
	if !strings.Contains(body, `<select name="section" required>`) || !strings.Contains(body, `<option value="1-1" selected>`) {
		t.Errorf("section dropdown not rendered from the shared source: %.400q", body)
	}
}

func TestStudentEditSectionFallbackToFreeText(t *testing.T) {
	s, store := newAuthServer(t)
	id := mustCreateStudent(t, store, "2026000009", "Blank", "", "Section", "BSIT", "")
	cookie := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-edit")
	body := adminGet(s, "/admin/students/"+itoa(id)+"/edit", cookie).Body.String()
	if strings.Contains(body, `<select name="section"`) {
		t.Error("empty roster must render the free-text section input")
	}
	if !strings.Contains(body, `<input name="section"`) {
		t.Errorf("free-text section fallback missing: %.400q", body)
	}
}

func TestStudentEditPageIncludesEventParticipantSections(t *testing.T) {
	s, store := newAuthServer(t)
	id := mustCreateStudent(t, store, "2026000001", "Gabriel", "M", "Wong", "BSIT", "1-1")
	inactiveID := mustCreateStudent(t, store, "2026000009", "Ina", "", "Ctive", "BSIT", "9-9")
	inactive, err := store.GetStudentByID(context.Background(), inactiveID)
	if err != nil {
		t.Fatal(err)
	}
	inactive.Status = "inactive"
	if err := store.UpdateStudent(context.Background(), inactive); err != nil {
		t.Fatal(err)
	}
	ev := seedNamedEvent(t, store, "Seed Event", -30*time.Minute, time.Hour)
	if err := store.AddParticipant(context.Background(), ev.ID, inactiveID); err != nil {
		t.Fatal(err)
	}
	cookie := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-edit")
	body := adminGet(s, "/admin/students/"+itoa(id)+"/edit", cookie).Body.String()
	if !strings.Contains(body, `<option value="9-9"`) {
		t.Errorf("current event participant section missing from the form: %.400q", body)
	}
}

func TestStudentEditPostUpdatesFieldsAndAudits(t *testing.T) {
	s, store := newAuthServer(t)
	id := mustCreateStudent(t, store, "2026000001", "Gabriel", "M", "Wong", "BSIT", "1-1")
	cookie := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-edit")
	form := url.Values{
		"first_name": {"Gabriela"}, "middle_name": {""}, "last_name": {"Wong"},
		"program": {"BSCS"}, "year_level": {"2"}, "section": {"2-2"}, "status": {"inactive"},
	}
	rec := adminPost(s, "/admin/students/"+itoa(id)+"/edit", cookie, form)
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/students?q=2026000001" {
		t.Fatalf("edit = %d Location %q", rec.Code, rec.Header().Get("Location"))
	}
	stored, err := store.GetStudentByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if stored.FirstName != "Gabriela" || stored.MiddleName != "" || stored.Program != "BSCS" ||
		stored.YearLevel != "2" || stored.Section != "2-2" || stored.Status != "inactive" {
		t.Fatalf("edited student = %+v", stored)
	}
	if stored.StudentNumber != "2026000001" {
		t.Errorf("student number changed to %q", stored.StudentNumber)
	}
	rows := auditRows(t, store, "student_updated")
	if len(rows) != 1 || rows[0].Result != "success" || rows[0].StudentID == nil || *rows[0].StudentID != id {
		t.Fatalf("edit audit = %+v", rows)
	}
	if rows[0].MetadataJSON != `{"new_status":"inactive","previous_status":"active"}` {
		t.Fatalf("edit audit metadata = %s", rows[0].MetadataJSON)
	}
}

func TestStudentDeactivateBlocksPublicCheckIn(t *testing.T) {
	s, store := newAuthServer(t)
	_, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	cookie := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-edit")
	path := "/admin/students/" + itoa(students["Gabriel"]) + "/edit"

	deactivate := url.Values{
		"first_name": {"Gabriel"}, "middle_name": {"M"}, "last_name": {"Wong"},
		"program": {"BSIT"}, "year_level": {"1"}, "section": {"1-1"}, "status": {"inactive"},
	}
	if rec := adminPost(s, path, cookie, deactivate); rec.Code != 303 {
		t.Fatalf("deactivate = %d", rec.Code)
	}
	session, csrf := publicFlow(t, s, nil)
	denied := postForm(s, "/attendance", validGabriel(csrf.Value), session, csrf)
	if denied.Code != 400 || !strings.Contains(htmlUnescape(denied.Body.String()), msgStudentNotFound) {
		t.Fatalf("inactive POST = %d %.300q, want not-found 400", denied.Code, denied.Body.String())
	}
	if got := auditRows(t, store, "attendance_submitted"); len(got) != 0 {
		t.Fatalf("inactive student must not be recorded: %+v", got)
	}

	reactivate := url.Values{
		"first_name": {"Gabriel"}, "middle_name": {"M"}, "last_name": {"Wong"},
		"program": {"BSIT"}, "year_level": {"1"}, "section": {"1-1"}, "status": {"active"},
	}
	if rec := adminPost(s, path, cookie, reactivate); rec.Code != 303 {
		t.Fatalf("reactivate = %d", rec.Code)
	}
	ok := postForm(s, "/attendance", validGabriel(csrf.Value), session, csrf)
	if ok.Code != 200 || !strings.Contains(ok.Body.String(), "Attendance recorded") {
		t.Fatalf("reactivated POST = %d %.300q", ok.Code, ok.Body.String())
	}
}

func TestStudentEditValidationAndRoles(t *testing.T) {
	s, store := newAuthServer(t)
	id := mustCreateStudent(t, store, "2026000001", "Gabriel", "M", "Wong", "BSIT", "1-1")
	staff := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-edit-staff")
	viewer := seedAdminToken(t, store, "viewer", auth.RoleViewer, "token-edit-viewer")
	path := "/admin/students/" + itoa(id) + "/edit"
	valid := func() url.Values {
		return url.Values{
			"first_name": {"Gabriel"}, "middle_name": {"M"}, "last_name": {"Wong"},
			"program": {"BSIT"}, "year_level": {"1"}, "section": {"1-1"}, "status": {"active"},
		}
	}

	if rec := adminGet(s, path, viewer); rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
		t.Errorf("viewer edit page = %d, want role denial", rec.Code)
	}
	form := valid()
	form.Set("first_name", "  ")
	if rec := adminPost(s, path, staff, form); rec.Code != 400 || !strings.Contains(rec.Body.String(), msgStudentRequired) {
		t.Errorf("blank name = %d %.200q, want 400", rec.Code, rec.Body.String())
	}
	form = valid()
	form.Set("status", "retired")
	if rec := adminPost(s, path, staff, form); rec.Code != 400 || !strings.Contains(rec.Body.String(), msgStudentStatus) {
		t.Errorf("bad status = %d, want 400", rec.Code)
	}
	form = valid()
	form.Set("csrf", "bogus")
	if rec := adminPost(s, path, staff, form); rec.Code != 403 {
		t.Errorf("bad csrf = %d, want 403", rec.Code)
	}
	missing := valid()
	if rec := adminPost(s, "/admin/students/9999/edit", staff, missing); rec.Code != 404 {
		t.Errorf("missing student = %d, want 404", rec.Code)
	}
	if rec := adminGet(s, "/admin/students/9999/edit", staff); rec.Code != 404 {
		t.Errorf("missing edit page = %d, want 404", rec.Code)
	}

	// List page shows the edit link for staff.
	if body := adminGet(s, "/admin/students", staff).Body.String(); !strings.Contains(body, path) {
		t.Error("students list missing the edit link")
	}
}
