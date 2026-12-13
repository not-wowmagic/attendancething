// Students admin surface: list/search with server-side pagination (spec
// items 58/65). Import, PIN regeneration, edit and manual attendance live in
// their own files and add their forms to admin_students.html.
package http

import (
	stdhttp "net/http"
	"strconv"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// studentRow is one pre-formatted table row (templates never format).
type studentRow struct {
	ID          int64
	Number      string
	FullName    string
	Program     string
	YearSection string
	Status      string
	StatusTitle string
}

type studentsPageData struct {
	User      repo.AdminUser
	CSRF      string
	Active    string
	Q         string
	Section   string
	Sections  []string
	Students  []studentRow
	Pager     pager
	CanManage bool
}

// studentsPage is GET /admin/students (app/main.py:309-317): search over
// number/name/program/section with the same substring filters Python used,
// now server-side paged instead of Python's hard LIMIT 100.
func (s *Server) studentsPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, _, _ := adminFromContext(r)
	q := r.URL.Query()
	filter := repo.StudentQuery{Term: q.Get("q"), Section: q.Get("section")}
	p := parsePagination(q)
	students, total, err := s.store.SearchStudentsPage(r.Context(), filter, p.PerPage, p.offset())
	if err != nil {
		s.logger.Error("list students", "error", err)
		s.internalError(w)
		return
	}
	// A ?page= past the end is clamped to the last page; refetch only then.
	if clamped := p.withTotal(total); clamped.offset() != p.offset() {
		if students, _, err = s.store.SearchStudentsPage(r.Context(), filter, clamped.PerPage, clamped.offset()); err != nil {
			s.logger.Error("list students", "error", err)
			s.internalError(w)
			return
		}
	}
	sections, err := s.store.SectionOptions(r.Context(), 0)
	if err != nil {
		s.logger.Error("student section options", "error", err)
		s.internalError(w)
		return
	}
	rows := make([]studentRow, 0, len(students))
	for _, st := range students {
		rows = append(rows, studentRow{
			ID: st.ID, Number: st.StudentNumber, FullName: st.FullName(),
			Program: st.Program, YearSection: st.YearLevel + " / " + st.Section,
			Status: st.Status, StatusTitle: titleCase(st.Status),
		})
	}
	s.renderAdmin(w, s.adminTemplate(adminStudentsPage), studentsPageData{
		User: user, CSRF: rawCSRF(r), Active: "students",
		Q: filter.Term, Section: filter.Section, Sections: sections,
		Students:  rows,
		Pager:     newPager(p, total, "/admin/students", q),
		CanManage: user.Role == auth.RoleEventAdmin || user.Role == auth.RoleSuperAdmin,
	})
}

// pathID parses a positive integer {id} path segment.
func pathID(r *stdhttp.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}
