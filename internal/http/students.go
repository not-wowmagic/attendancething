// Students admin surface: list/search with server-side pagination (spec
// items 58/65). Import, PIN regeneration, edit and manual attendance live in
// their own files and add their forms to admin_students.html.
package http

import (
	"database/sql"
	"errors"
	stdhttp "net/http"
	"strings"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// msgAdminStudentNotFound is Python's admin student 404 copy
// (app/main.py:354), shared by edit and PIN routes.
const msgAdminStudentNotFound = "Student not found"

// studentRow is one pre-formatted table row (templates never format).
type studentRow struct {
	ID          int64
	Number      string
	FullName    string
	Program     string
	YearSection string
	Status      string
	StatusTitle string
	EditURL     string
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
	Columns   int
	Event     *eventOption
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
	filter := repo.StudentQuery{Term: q.Get("q"), Section: strings.TrimSpace(q.Get("section"))}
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
	event, err := s.adminCurrentEvent(r)
	if err != nil {
		s.logger.Error("current event", "error", err)
		s.internalError(w)
		return
	}
	var eventID int64
	eventOpt := (*eventOption)(nil)
	if event != nil {
		eventID = event.ID
		eventOpt = &eventOption{ID: event.ID, Name: event.Name}
	}
	sections, err := s.store.SectionOptions(r.Context(), eventID)
	if err != nil {
		s.logger.Error("student section options", "error", err)
		s.internalError(w)
		return
	}
	// A ?section= that is not a current option (stale bookmark) must still
	// show as selected instead of silently falling back to "All sections".
	sections = withSection(sections, filter.Section)
	rows := make([]studentRow, 0, len(students))
	for _, st := range students {
		rows = append(rows, studentRow{
			ID: st.ID, Number: st.StudentNumber, FullName: st.FullName(),
			Program: st.Program, YearSection: st.YearLevel + " / " + st.Section,
			Status: st.Status, StatusTitle: titleCase(st.Status),
			EditURL: studentEditURL(st.ID),
		})
	}
	canManage := user.Role == auth.RoleEventAdmin || user.Role == auth.RoleSuperAdmin
	columns := 5
	if canManage {
		columns++
	}
	if eventOpt != nil {
		columns++
	}
	pg := newPager(p, total, "/admin/students", q)
	pg.Label = "students"
	s.renderAdmin(w, s.adminTemplate(adminStudentsPage), studentsPageData{
		User: user, CSRF: rawCSRF(r), Active: "students",
		Q: filter.Term, Section: filter.Section, Sections: sections,
		Students:  rows,
		Pager:     pg,
		CanManage: canManage,
		Columns:   columns,
		Event:     eventOpt,
	})
}

// withSection keeps a value selectable even when it is not among the current
// options (a stale list filter, or an inactive student who is not a
// participant). Empty values mean "All sections" and add nothing.
func withSection(options []string, section string) []string {
	if section == "" {
		return options
	}
	for _, option := range options {
		if option == section {
			return options
		}
	}
	return append(options, section)
}

// adminCurrentEvent is Python's current_event (app/main.py:63-65): today's
// active event with the latest attendance_open, regardless of whether its
// window has closed. The roster needs it after close (manual attendance is a
// staff action at any hour) and for participant sections; the public form
// keeps PR-05's in-window/upcoming resolver (D17).
func (s *Server) adminCurrentEvent(r *stdhttp.Request) (*repo.Event, error) {
	now := s.now()
	today := todayText(now, s.locationOrUTC())
	events, err := s.store.ListActiveEventsOnDate(r.Context(), today)
	if err != nil {
		return nil, err
	}
	return selectDashboardEvent(events, "", today), nil
}

// studentError renders Python's "Student not found" 404 for a missing row and
// a templated 500 for anything else.
func (s *Server) studentError(w stdhttp.ResponseWriter, op string, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgAdminStudentNotFound)
		return
	}
	s.logger.Error(op, "error", err)
	s.internalError(w)
}
