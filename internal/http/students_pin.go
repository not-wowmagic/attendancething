// PIN regeneration (spec item 62): a new six-digit argon2 hashed PIN with a
// one-time display page. The plaintext lives only in an in-memory one-shot
// entry keyed by the admin session, never in the URL, logs, audit or a
// second render.
package http

import (
	"crypto/rand"
	"fmt"
	"math/big"
	stdhttp "net/http"
	"strconv"
	"sync"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// pinDisplayTTL bounds how long a generated PIN waits for its redirect GET.
const pinDisplayTTL = 10 * time.Minute

const msgAdminStudentNotFound = "Student not found" // app/main.py:354

// pinDisplay is one admin session's pending one-time PIN.
type pinDisplay struct {
	StudentID int64
	PIN       string
	ExpiresAt time.Time
}

// pinDisplayStore holds pending displays by admin session id. One slot per
// session: regenerating twice shows only the newest PIN.
type pinDisplayStore struct {
	mu        sync.Mutex
	bySession map[int64]pinDisplay
}

func newPINDisplayStore() *pinDisplayStore {
	return &pinDisplayStore{bySession: map[int64]pinDisplay{}}
}

func (st *pinDisplayStore) put(sessionID, studentID int64, pin string, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for key, display := range st.bySession {
		if now.After(display.ExpiresAt) {
			delete(st.bySession, key)
		}
	}
	st.bySession[sessionID] = pinDisplay{StudentID: studentID, PIN: pin, ExpiresAt: now.Add(pinDisplayTTL)}
}

// take consumes the session's display for studentID and returns the PIN once.
func (st *pinDisplayStore) take(sessionID, studentID int64, now time.Time) (string, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	display, ok := st.bySession[sessionID]
	if !ok || display.StudentID != studentID || now.After(display.ExpiresAt) {
		return "", false
	}
	delete(st.bySession, sessionID)
	return display.PIN, true
}

// newAttendancePIN mirrors Python's secrets.randbelow(1_000_000) six-digit
// PIN (app/main.py:355).
func newAttendancePIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("generate attendance pin: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

type studentPINPageData struct {
	User          repo.AdminUser
	CSRF          string
	Active        string
	StudentName   string
	StudentNumber string
	PIN           string
}

// studentRegeneratePIN is POST /admin/students/{id}/regenerate-pin
// (app/main.py:348-359): hash a fresh PIN, audit, then redirect to the
// one-time display page (PRG, so a refresh cannot re-regenerate the PIN by
// resubmitting the form).
func (s *Server) studentRegeneratePIN(w stdhttp.ResponseWriter, r *stdhttp.Request) {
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
	if _, err := s.store.GetStudentByID(r.Context(), id); err != nil {
		s.studentError(w, "regenerate student pin", err)
		return
	}
	pin, err := newAttendancePIN()
	if err != nil {
		s.logger.Error("generate student pin", "error", err)
		s.internalError(w)
		return
	}
	hash, err := auth.HashPassword(pin)
	if err != nil {
		s.logger.Error("hash student pin", "error", err)
		s.internalError(w)
		return
	}
	now := s.now()
	err = s.store.Tx(r.Context(), func(tx *repo.Store) error {
		if err := tx.SetStudentPINHash(r.Context(), id, hash); err != nil {
			return err
		}
		_, err := tx.AppendAudit(r.Context(), repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, StudentID: &id, IPAddress: clientIP(r),
			Action: "student_pin_regenerated", Result: "success", MetadataJSON: "{}",
		})
		return err
	})
	if err != nil {
		s.studentError(w, "regenerate student pin", err)
		return
	}
	s.pinDisplays.put(session.ID, id, pin, now)
	stdhttp.Redirect(w, r, "/admin/students/"+strconv.FormatInt(id, 10)+"/pin", stdhttp.StatusSeeOther)
}

// studentPINPage is GET /admin/students/{id}/pin (new route, spec item 62):
// the PIN renders exactly once; a refresh consumes nothing and says so.
func (s *Server) studentPINPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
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
		s.studentError(w, "student pin page", err)
		return
	}
	user, session, _ := adminFromContext(r)
	pin, _ := s.pinDisplays.take(session.ID, id, s.now())
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	s.renderAdmin(w, s.adminTemplate(adminStudentPINPage), studentPINPageData{
		User: user, CSRF: rawCSRF(r), Active: "students",
		StudentName: student.FullName(), StudentNumber: student.StudentNumber,
		PIN: pin,
	})
}
