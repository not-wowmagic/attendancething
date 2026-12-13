// Manual attendance from the student row (spec item 64), Python parity:
// app/main.py:362-379. status in {present, late, excused, incomplete},
// reason trimmed to at least five characters, an existing row is updated in
// place (time_in kept) and the audit records the previous status.
package http

import (
	"database/sql"
	"errors"
	stdhttp "net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"attendancething/internal/repo"
)

const (
	msgManualInvalid = "A valid status and meaningful reason are required" // app/main.py:368
	msgManualIDs     = "Student and event are required."
)

// manualStatuses is Python's accepted set (app/main.py:367).
var manualStatuses = map[string]bool{
	"present": true, "late": true, "excused": true, "incomplete": true,
}

// manualAuditMeta keeps Python's key order for previous_status/new_status/
// reason (app/main.py:376-377); a map would sort alphabetically.
type manualAuditMeta struct {
	PreviousStatus *string `json:"previous_status"`
	NewStatus      string  `json:"new_status"`
	Reason         string  `json:"reason"`
}

// manualAttendance is POST /admin/manual-attendance (attendance_staff).
func (s *Server) manualAttendance(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, session, _ := adminFromContext(r)
	if !s.checkAdminCSRF(w, r, session) {
		return
	}
	studentID, err := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("student_id")), 10, 64)
	if err != nil || studentID <= 0 {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgManualIDs)
		return
	}
	eventID, err := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("event_id")), 10, 64)
	if err != nil || eventID <= 0 {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgManualIDs)
		return
	}
	status := strings.TrimSpace(r.PostFormValue("status"))
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	if !manualStatuses[status] || utf8.RuneCountInString(reason) < 5 {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgManualInvalid)
		return
	}
	now := s.now()
	var previous *string
	err = s.store.Tx(r.Context(), func(tx *repo.Store) error {
		existing, err := tx.GetAttendance(r.Context(), eventID, studentID)
		switch {
		case err == nil:
			old := existing.Status
			previous = &old
			if err := tx.UpdateAttendanceManual(r.Context(), existing.ID, status, reason); err != nil {
				return err
			}
		case errors.Is(err, sql.ErrNoRows):
			if _, err := tx.CreateAttendance(r.Context(), repo.Attendance{
				EventID: eventID, StudentID: studentID, TimeIn: now,
				Status: status, Method: "manual", ManualReason: reason,
				CreatedAt: now, UpdatedAt: now,
			}); err != nil {
				return err
			}
		default:
			return err
		}
		_, err = tx.AppendAudit(r.Context(), repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, EventID: &eventID, StudentID: &studentID,
			IPAddress: clientIP(r), Action: "manual_attendance", Result: "success",
			MetadataJSON: metadataAny(manualAuditMeta{
				PreviousStatus: previous, NewStatus: status, Reason: reason,
			}),
		})
		return err
	})
	if err != nil {
		s.logger.Error("manual attendance", "error", err)
		s.internalError(w)
		return
	}
	stdhttp.Redirect(w, r, "/admin/students?q="+strconv.FormatInt(studentID, 10), stdhttp.StatusSeeOther)
}
