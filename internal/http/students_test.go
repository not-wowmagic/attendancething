package http

import (
	"net/url"
	"strings"
	"testing"

	"attendancething/internal/auth"
)

const studentsStaffToken = "token-students-staff"

func TestStudentsPageSearchMatchesPythonFields(t *testing.T) {
	s, store := newAuthServer(t)
	mustCreateStudent(t, store, "2026000001", "Gabriel", "M", "Wong", "BSIT", "1-1")
	mustCreateStudent(t, store, "2026000002", "Ana", "", "Cruz", "BSIT", "1-1")
	mustCreateStudent(t, store, "2026000003", "Ben", "", "Torres", "BSCS", "1-2")
	cookie := seedAdminToken(t, store, "staff", auth.RoleStaff, studentsStaffToken)

	cases := []struct {
		query string
		want  string
		deny  string
	}{
		{"?q=wong", "Gabriel M Wong", "Ana Cruz"},
		{"?q=2026000003", "Ben Torres", "Ana Cruz"},
		{"?q=BSIT", "Ana Cruz", "Ben Torres"},
		{"?q=1-2", "Ben Torres", "Ana Cruz"},
	}
	for _, c := range cases {
		rec := adminGet(s, "/admin/students"+c.query, cookie)
		if rec.Code != 200 {
			t.Fatalf("%s = %d", c.query, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, c.want) {
			t.Errorf("%s missing %q", c.query, c.want)
		}
		if strings.Contains(body, c.deny) {
			t.Errorf("%s unexpectedly shows %q", c.query, c.deny)
		}
	}
	empty := adminGet(s, "/admin/students?q=zzzznomatch", cookie)
	if empty.Code != 200 || !strings.Contains(empty.Body.String(), "No matching students.") {
		t.Fatalf("no-match page = %d %.200q", empty.Code, empty.Body.String())
	}
}

func TestStudentsPagePaginationAndLinks(t *testing.T) {
	s, store := newAuthServer(t)
	mustCreateStudent(t, store, "2026000001", "First", "", "Alpha", "BSIT", "1-1")
	mustCreateStudent(t, store, "2026000002", "First", "", "Bravo", "BSIT", "1-1")
	mustCreateStudent(t, store, "2026000003", "First", "", "Charlie", "BSIT", "1-1")
	cookie := seedAdminToken(t, store, "staff", auth.RoleStaff, studentsStaffToken)

	page1 := adminGet(s, "/admin/students?per_page=2", cookie)
	body := page1.Body.String()
	if !strings.Contains(body, "Alpha") || !strings.Contains(body, "Bravo") || strings.Contains(body, "Charlie") {
		t.Fatalf("page 1 rows wrong: %.400q", body)
	}
	if !strings.Contains(body, "Page 1 of 2") || !strings.Contains(body, "3 students") {
		t.Errorf("page 1 pager missing counts: %.400q", body)
	}
	if !strings.Contains(body, `rel="next"`) || !strings.Contains(body, "per_page=2") {
		t.Errorf("page 1 missing next link carrying per_page: %.400q", body)
	}

	page2 := adminGet(s, "/admin/students?per_page=2&page=2", cookie)
	body = page2.Body.String()
	if !strings.Contains(body, "Charlie") || strings.Contains(body, "Alpha") {
		t.Fatalf("page 2 rows wrong: %.400q", body)
	}
	if !strings.Contains(body, "Page 2 of 2") || !strings.Contains(body, `rel="prev"`) {
		t.Errorf("page 2 pager wrong: %.400q", body)
	}
	// Page 1 is canonical in the previous link.
	if !strings.Contains(body, `href="/admin/students?per_page=2"`) {
		t.Errorf("page 2 prev link must drop ?page=: %.400q", body)
	}

	// A ?page= past the end clamps to the last page instead of an empty table.
	past := adminGet(s, "/admin/students?per_page=2&page=99", cookie)
	body = past.Body.String()
	if !strings.Contains(body, "Charlie") || !strings.Contains(body, "Page 2 of 2") {
		t.Fatalf("past-end page must clamp to the last page: %.400q", body)
	}
	if strings.Contains(body, "No matching students.") {
		t.Error("past-end page rendered the empty state")
	}
}

func TestStudentsPageSectionFilterUsesDistinctSections(t *testing.T) {
	s, store := newAuthServer(t)
	mustCreateStudent(t, store, "2026000001", "Ana", "", "Cruz", "BSIT", "1-1")
	mustCreateStudent(t, store, "2026000002", "Ben", "", "Torres", "BSCS", "1-2")
	cookie := seedAdminToken(t, store, "staff", auth.RoleStaff, studentsStaffToken)

	rec := adminGet(s, "/admin/students", cookie)
	body := rec.Body.String()
	for _, want := range []string{`name="section"`, `value="1-1"`, `value="1-2"`} {
		if !strings.Contains(body, want) {
			t.Errorf("students page missing section option %q", want)
		}
	}
	filtered := adminGet(s, "/admin/students?section=1-2", cookie)
	body = filtered.Body.String()
	if !strings.Contains(body, "Ben Torres") || strings.Contains(body, "Ana Cruz") {
		t.Fatalf("section filter did not narrow the list: %.400q", body)
	}
	if !strings.Contains(body, `<option value="1-2" selected>`) {
		t.Errorf("section filter selection not preserved: %.400q", body)
	}
	// A stale ?section= (not a current option) is appended as selected rather
	// than silently showing "All sections" while the list stays filtered.
	stale := adminGet(s, "/admin/students?section=stale-9", cookie).Body.String()
	if !strings.Contains(stale, `<option value="stale-9" selected>`) {
		t.Errorf("stale section not preserved as selected: %.400q", stale)
	}
	if !strings.Contains(stale, "No matching students.") {
		t.Error("stale section filter must still narrow the list")
	}
	padded := adminGet(s, "/admin/students?section=%201-1", cookie).Body.String()
	if strings.Contains(padded, `value=" 1-1"`) {
		t.Errorf("padded ?section= must be trimmed before it reaches the filter/options: %.400q", padded)
	}
	if !strings.Contains(padded, "Ana Cruz") {
		t.Error("trimmed section filter must still match the roster")
	}
}

func TestStudentsNavLinkByRole(t *testing.T) {
	s, store := newAuthServer(t)
	staff := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-nav-staff")
	viewer := seedAdminToken(t, store, "viewer", auth.RoleViewer, "token-nav-viewer")
	if rec := adminGet(s, "/admin", staff); !strings.Contains(rec.Body.String(), `href="/admin/students"`) {
		t.Error("staff nav missing the Students link")
	}
	if rec := adminGet(s, "/admin", viewer); strings.Contains(rec.Body.String(), `href="/admin/students"`) {
		t.Error("viewer nav must not show the Students link (Python parity)")
	}
}

// TestStudentsRouteMatrixRealRouter re-tests the PR-07 routes through the
// real router: role denials redirect to login, and staff/event-admin
// boundaries match the Python-derived minimums.
func TestStudentsRouteMatrixRealRouter(t *testing.T) {
	s, store := newAuthServer(t)
	mustCreateStudent(t, store, "2026000001", "Gabriel", "M", "Wong", "BSIT", "1-1")
	viewer := seedAdminToken(t, store, "viewer", auth.RoleViewer, "token-matrix-viewer")
	staff := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-matrix-staff")
	eventadmin := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-matrix-event")
	manual := url.Values{"student_id": {"1"}, "event_id": {"1"}, "status": {"present"}, "reason": {"long enough reason"}}

	for _, path := range []string{
		"/admin/students",
		"/admin/students/1/edit",
		"/admin/students/1/pin",
		"/admin/students/import/errors",
		"/admin/students/import/result",
	} {
		if rec := adminGet(s, path, viewer); rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("viewer GET %s = %d Location %q, want 303 login", path, rec.Code, rec.Header().Get("Location"))
		}
		if rec := adminGet(s, path, nil); rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("anonymous GET %s = %d, want 303 login", path, rec.Code)
		}
	}
	for _, path := range []string{"/admin/students/1/edit", "/admin/students/1/regenerate-pin", "/admin/students/import", "/admin/manual-attendance"} {
		if rec := adminPost(s, path, viewer, manual); rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("viewer POST %s = %d, want 303 login", path, rec.Code)
		}
	}
	if rec := adminGet(s, "/admin/students", staff); rec.Code != 200 {
		t.Errorf("staff list = %d, want 200", rec.Code)
	}
	if rec := adminGet(s, "/admin/students/1/edit", staff); rec.Code != 200 {
		t.Errorf("staff edit page = %d, want 200", rec.Code)
	}
	if rec := adminPost(s, "/admin/students/1/edit", staff, url.Values{}); rec.Code != 400 {
		t.Errorf("staff edit POST with bad data = %d, want 400 (role allowed)", rec.Code)
	}
	if rec := adminPost(s, "/admin/students/1/regenerate-pin", staff, url.Values{}); rec.Code != 303 ||
		rec.Header().Get("Location") != "/admin/login" {
		t.Errorf("staff regenerate = %d, want event_admin denial", rec.Code)
	}
	if rec := adminGet(s, "/admin/students/1/pin", staff); rec.Code != 303 {
		t.Errorf("staff pin page = %d, want event_admin denial", rec.Code)
	}
	if rec := adminGet(s, "/admin/students/1/pin", eventadmin); rec.Code != 200 {
		t.Errorf("event_admin pin page (nothing pending) = %d, want 200 consumed state", rec.Code)
	}
	if rec := adminGet(s, "/admin/students/import/errors", staff); rec.Code != 404 {
		t.Errorf("staff errors download without token = %d, want 404", rec.Code)
	}
	if rec := adminGet(s, "/admin/students/import/result", staff); rec.Code != 303 {
		t.Errorf("staff import result = %d, want event_admin denial", rec.Code)
	}
	if rec := adminPost(s, "/admin/manual-attendance", staff, url.Values{}); rec.Code != 400 {
		t.Errorf("staff manual with bad data = %d, want 400 (role allowed)", rec.Code)
	}
}
