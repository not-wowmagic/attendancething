package http

import (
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
