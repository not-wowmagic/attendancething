package http

import (
	"database/sql"
	"errors"
	stdhttp "net/http"
	"strconv"

	"attendancething/internal/repo"
)

// Remove-from-event (PR-10): POST /admin/events/{id}/participants/{student_id}/remove
// (event_admin+). A student with an attendance row for the event cannot be
// removed — the attendance record is the event's evidence — so the request
// is rejected (400) with nothing deleted and no audit. Successful removal
// deletes the enrollment and audits in one transaction.

const (
	msgParticipantCheckedIn = "This student has already checked in and cannot be removed from the event."
	msgParticipantNotFound  = "Participant not found"
)

var errStudentCheckedIn = errors.New("student has checked in")

type participantRow struct {
	StudentID   int64
	FullName    string
	Number      string
	Program     string
	YearSection string
	StatusTitle string
	CheckedIn   bool
}

// eventParticipantRemove is the remove handler described above.
func (s *Server) eventParticipantRemove(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	user, id, ok := s.beginEventAction(w, r)
	if !ok {
		return
	}
	studentID, err := strconv.ParseInt(r.PathValue("student_id"), 10, 64)
	if err != nil || studentID <= 0 {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgParticipantNotFound)
		return
	}
	now := s.now()
	err = s.store.Tx(r.Context(), func(tx *repo.Store) error {
		if _, err := tx.GetEventByID(r.Context(), id); err != nil {
			return err
		}
		isPart, err := tx.IsParticipant(r.Context(), id, studentID)
		if err != nil {
			return err
		}
		if !isPart {
			return repo.ErrNotFound
		}
		// Attendance row exists → reject wholesale (no partial, no audit).
		if _, err := tx.GetAttendance(r.Context(), id, studentID); err == nil {
			return errStudentCheckedIn
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := tx.RemoveParticipant(r.Context(), id, studentID); err != nil {
			return err
		}
		_, err = tx.AppendAudit(r.Context(), repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, EventID: &id, StudentID: &studentID,
			IPAddress: clientIP(r),
			Action:    "event_participant_removed", Result: "success",
			MetadataJSON: metadataAny(map[string]int64{"student_id": studentID}),
		})
		return err
	})
	switch {
	case errors.Is(err, errStudentCheckedIn):
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgParticipantCheckedIn)
	case errors.Is(err, repo.ErrNotFound):
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgParticipantNotFound)
	case err != nil:
		s.eventError(w, "remove participant", err)
	default:
		stdhttp.Redirect(w, r, "/admin/events/"+strconv.FormatInt(id, 10), stdhttp.StatusSeeOther)
	}
}
