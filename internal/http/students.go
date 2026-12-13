// Students admin surface: list/search with server-side pagination (spec
// items 58/65). Import, PIN regeneration, edit and manual attendance live in
// their own files and add their forms to admin_students.html.
package http

import (
	"database/sql"
	"errors"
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
	event, err := s.currentEvent(r)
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
	if filter.Section != "" {
		found := false
		for _, section := range sections {
			if section == filter.Section {
				found = true
				break
			}
		}
		if !found {
			sections = append(sections, filter.Section)
		}
	}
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
	s.renderAdmin(w, s.adminTemplate(adminStudentsPage), studentsPageData{
		User: user, CSRF: rawCSRF(r), Active: "students",
		Q: filter.Term, Section: filter.Section, Sections: sections,
		Students:  rows,
		Pager:     newPager(p, total, "/admin/students", q),
		CanManage: canManage,
		Columns:   columns,
		Event:     eventOpt,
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

// currentEvent resolves the page's event the same way the public form does
// (PR-05 resolver, no pin): in-window first, else the earliest upcoming.
func (s *Server) currentEvent(r *stdhttp.Request) (*repo.Event, error) {
	now := s.now()
	events, err := s.store.ListActiveEventsOnDate(r.Context(), todayText(now, s.locationOrUTC()))
	if err != nil {
		return nil, err
	}
	return resolveCurrentEvent(events, "", now), nil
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
