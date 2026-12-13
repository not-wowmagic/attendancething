package http

import (
	"database/sql"
	"errors"
	stdhttp "net/http"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// Password change/reset (spec item 72; Python has neither route, so the
// paths, field names, copies and audit actions are §9-defined):
//   - self-service GET|POST /admin/account/password (any authenticated
//     role): current password verified, new ≥12 runes + confirmation;
//     success invalidates the user's OTHER login sessions and keeps the
//     current one (303 PRG to the same page with a notice).
//   - admin reset POST /admin/users/{id}/password-reset (super_admin):
//     the admin submits the new password directly; ALL of the target's
//     login sessions are invalidated (including the caller's own when a
//     super_admin resets themselves, forcing a fresh login).
// Audits: password_changed (self) / password_reset (admin), success only,
// metadata {"target_user_id":N}. Failures re-render (self) or answer the
// templated error with the policy copy (reset), never echoing passwords.

const (
	msgCurrentPasswordWrong = "Current password is incorrect."
	msgPasswordsMismatch    = "New passwords do not match."
	msgPasswordChanged      = "Password changed."
)

type accountPasswordData struct {
	User    repo.AdminUser
	CSRF    string
	Active  string
	Error   string
	Invalid map[string]bool // PR-12: fields the error concerns (aria-invalid)
	Message string
}

// accountPasswordPage is GET /admin/account/password (viewer minimum:
// every authenticated role).
func (s *Server) accountPasswordPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	user, _, _ := adminFromContext(r)
	s.renderAccountPassword(w, stdhttp.StatusOK, accountPasswordData{
		User: user, CSRF: rawCSRF(r), Active: "account", Invalid: map[string]bool{},
		Message: changedNotice(r),
	})
}

func changedNotice(r *stdhttp.Request) string {
	if r.URL.Query().Get("changed") == "1" {
		return msgPasswordChanged
	}
	return ""
}

func (s *Server) renderAccountPassword(w stdhttp.ResponseWriter, status int, data accountPasswordData) {
	s.renderAdminStatus(w, s.adminTemplate(adminAccountPasswordPage), data, status)
}

// accountPasswordPost is POST /admin/account/password.
func (s *Server) accountPasswordPost(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, session, _ := adminFromContext(r)
	if !s.checkAdminCSRF(w, r, session) {
		return
	}
	fail := func(msg string, invalid map[string]bool) {
		s.renderAccountPassword(w, stdhttp.StatusBadRequest, accountPasswordData{
			User: user, CSRF: rawCSRF(r), Active: "account", Error: msg, Invalid: invalid,
		})
	}
	if !auth.VerifyPassword(user.PasswordHash, r.PostFormValue("current_password")) {
		fail(msgCurrentPasswordWrong, map[string]bool{"current_password": true})
		return
	}
	newPassword := r.PostFormValue("new_password")
	if err := auth.ValidatePassword(newPassword); err != nil {
		fail(err.Error(), map[string]bool{"new_password": true, "confirm_password": true})
		return
	}
	if newPassword != r.PostFormValue("confirm_password") {
		fail(msgPasswordsMismatch, map[string]bool{"new_password": true, "confirm_password": true})
		return
	}
	hash, err := auth.HashPassword(newPassword)
	if err != nil {
		s.logger.Error("hash changed password", "error", err)
		s.internalError(w)
		return
	}
	now := s.now()
	err = s.store.Tx(r.Context(), func(tx *repo.Store) error {
		if err := tx.SetAdminUserPasswordHash(r.Context(), user.ID, hash); err != nil {
			return err
		}
		if _, err := tx.DeleteLoginSessionsForUser(r.Context(), user.ID, session.ID); err != nil {
			return err
		}
		_, err = tx.AppendAudit(r.Context(), repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, IPAddress: clientIP(r),
			Action: "password_changed", Result: "success",
			MetadataJSON: metadataAny(userToggleMetadata{TargetUserID: user.ID}),
		})
		return err
	})
	if err != nil {
		s.logger.Error("change password", "error", err)
		s.internalError(w)
		return
	}
	stdhttp.Redirect(w, r, "/admin/account/password?changed=1", stdhttp.StatusSeeOther)
}

// adminPasswordReset is POST /admin/users/{id}/password-reset
// (super_admin): the form field is `password` (the same name creation
// uses), validated by the shared ≥12-rune policy.
func (s *Server) adminPasswordReset(w stdhttp.ResponseWriter, r *stdhttp.Request) {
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
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgAdminUserNotFound)
		return
	}
	ctx := r.Context()
	if _, err := s.store.GetAdminUserByID(ctx, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			s.writeError(w, stdhttp.StatusNotFound, "Not found", msgAdminUserNotFound)
			return
		}
		s.logger.Error("load user for password reset", "error", err)
		s.internalError(w)
		return
	}
	password := r.PostFormValue("password")
	if err := auth.ValidatePassword(password); err != nil {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", err.Error())
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		s.logger.Error("hash reset password", "error", err)
		s.internalError(w)
		return
	}
	now := s.now()
	err = s.store.Tx(ctx, func(tx *repo.Store) error {
		if err := tx.SetAdminUserPasswordHash(ctx, id, hash); err != nil {
			return err
		}
		if _, err := tx.DeleteLoginSessionsForUser(ctx, id, 0); err != nil {
			return err
		}
		_, err = tx.AppendAudit(ctx, repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, IPAddress: clientIP(r),
			Action: "password_reset", Result: "success",
			MetadataJSON: metadataAny(userToggleMetadata{TargetUserID: id}),
		})
		return err
	})
	if err != nil {
		s.logger.Error("reset password", "error", err)
		s.internalError(w)
		return
	}
	stdhttp.Redirect(w, r, "/admin/users", stdhttp.StatusSeeOther)
}
