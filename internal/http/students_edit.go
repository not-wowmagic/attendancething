// Student edit and status (spec item 63): names/program/year/section plus
// activate/deactivate. Python had no edit route, so the audit action name is
// §9-defined (`student_updated`) and a deactivated student simply disappears
// from the identity scan the public form uses (status = 'active').
package http

import (
	stdhttp "net/http"
	"net/url"
	"strconv"
	"strings"

	"attendancething/internal/repo"
)

const (
	msgStudentRequired = "First name, last name, program, year level and section are required."
	msgStudentStatus   = "Status must be active or inactive."
)

type studentFormData struct {
	User       repo.AdminUser
	CSRF       string
	Active     string
	ID         int64
	Number     string
	FirstName  string
	MiddleName string
	LastName   string
	Program    string
	YearLevel  string
	Section    string
	Status     string
	Sections   []string
}

// studentEditOptions builds the section choices: active students plus the
// current event's participants (spec §4/65), always including the student's
// current section so an inactive/odd section is not silently rewritten.
func (s *Server) studentEditOptions(r *stdhttp.Request, current string) ([]string, error) {
	event, err := s.currentEvent(r)
	if err != nil {
		return nil, err
	}
	var eventID int64
	if event != nil {
		eventID = event.ID
	}
	sections, err := s.store.SectionOptions(r.Context(), eventID)
	if err != nil {
		return nil, err
	}
	if current != "" {
		found := false
		for _, section := range sections {
			if section == current {
				found = true
				break
			}
		}
		if !found {
			sections = append(sections, current)
		}
	}
	return sections, nil
}

func studentFormDataOf(user repo.AdminUser, csrf string, st repo.Student, sections []string) studentFormData {
	return studentFormData{
		User: user, CSRF: csrf, Active: "students",
		ID: st.ID, Number: st.StudentNumber,
		FirstName: st.FirstName, MiddleName: st.MiddleName, LastName: st.LastName,
		Program: st.Program, YearLevel: st.YearLevel, Section: st.Section, Status: st.Status,
		Sections: sections,
	}
}

// studentEditPage is GET /admin/students/{id}/edit (new route, item 63).
func (s *Server) studentEditPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	id, ok := pathID(r)
	if !ok {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgAdminStudentNotFound)
		return
	}
	student, err := s.store.GetStudentByID(r.Context(), id)
	if err != nil {
		s.studentError(w, "student edit page", err)
		return
	}
	sections, err := s.studentEditOptions(r, student.Section)
	if err != nil {
		s.logger.Error("student section options", "error", err)
		s.internalError(w)
		return
	}
	user, _, _ := adminFromContext(r)
	s.renderAdmin(w, s.adminTemplate(adminStudentFormPage),
		studentFormDataOf(user, rawCSRF(r), student, sections))
}

// studentEditPost is POST /admin/students/{id}/edit: required fields,
// active|inactive, one UpdateStudent write and a student_updated audit with
// the previous/new status.
func (s *Server) studentEditPost(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, session, _ := adminFromContext(r)
	if !s.checkAdminCSRF(w, r, session) {
		return
	}
	id, ok := pathID(r)
	if !ok {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgAdminStudentNotFound)
		return
	}
	student, err := s.store.GetStudentByID(r.Context(), id)
	if err != nil {
		s.studentError(w, "edit student", err)
		return
	}
	previousStatus := student.Status
	student.FirstName = strings.TrimSpace(r.PostFormValue("first_name"))
	student.MiddleName = strings.TrimSpace(r.PostFormValue("middle_name"))
	student.LastName = strings.TrimSpace(r.PostFormValue("last_name"))
	student.Program = strings.TrimSpace(r.PostFormValue("program"))
	student.YearLevel = strings.TrimSpace(r.PostFormValue("year_level"))
	student.Section = strings.TrimSpace(r.PostFormValue("section"))
	student.Status = strings.TrimSpace(r.PostFormValue("status"))
	if student.FirstName == "" || student.LastName == "" || student.Program == "" ||
		student.YearLevel == "" || student.Section == "" {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgStudentRequired)
		return
	}
	if student.Status != "active" && student.Status != "inactive" {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgStudentStatus)
		return
	}
	now := s.now()
	err = s.store.Tx(r.Context(), func(tx *repo.Store) error {
		if err := tx.UpdateStudent(r.Context(), student); err != nil {
			return err
		}
		_, err := tx.AppendAudit(r.Context(), repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, StudentID: &student.ID, IPAddress: clientIP(r),
			Action: "student_updated", Result: "success",
			MetadataJSON: metadataAny(map[string]string{
				"previous_status": previousStatus, "new_status": student.Status,
			}),
		})
		return err
	})
	if err != nil {
		s.studentError(w, "edit student", err)
		return
	}
	stdhttp.Redirect(w, r, "/admin/students?"+url.Values{"q": {student.StudentNumber}}.Encode(), stdhttp.StatusSeeOther)
}

// studentEditURL is the list page's edit link.
func studentEditURL(id int64) string {
	return "/admin/students/" + strconv.FormatInt(id, 10) + "/edit"
}
