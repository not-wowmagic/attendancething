package http

import (
	"database/sql"
	"errors"
	stdhttp "net/http"

	"attendancething/internal/repo"
)

// Activation toggle (spec item 71; new route POST
// /admin/users/{id}/toggle-active — Python has no toggle route, so the
// path, the admin_user_activated/deactivated audit actions and the two
// refusal copies are §9-defined).
const (
	msgAdminUserNotFound   = "Admin user not found"
	msgDeactivateSelf      = "You cannot deactivate your own account."
	msgDeactivateLastSuper = "Cannot deactivate the last active super admin."
)

type userToggleMetadata struct {
	TargetUserID int64 `json:"target_user_id"`
}

// toggleUserActive is POST /admin/users/{id}/toggle-active (super_admin):
// flips the target's active flag. Deactivation refuses self (checked
// second) and the last active super_admin (checked first, so a sole
// super_admin deactivating themselves gets the stronger message; with a
// peer super_admin the self message applies). Deactivation also deletes
// the target's login sessions — reactivation never resurrects them.
func (s *Server) toggleUserActive(w stdhttp.ResponseWriter, r *stdhttp.Request) {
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
	target, err := s.store.GetAdminUserByID(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		s.logger.Error("load user for toggle", "error", err)
		s.internalError(w)
		return
	}
	if err != nil {
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgAdminUserNotFound)
		return
	}
	now := s.now()
	if target.Active {
		if target.Role == "super_admin" {
			count, err := s.store.CountActiveSuperAdmins(ctx)
			if err != nil {
				s.logger.Error("count active super admins", "error", err)
				s.internalError(w)
				return
			}
			if count <= 1 {
				s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgDeactivateLastSuper)
				return
			}
		}
		if target.ID == user.ID {
			s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgDeactivateSelf)
			return
		}
	}
	action := "admin_user_activated"
	if target.Active {
		action = "admin_user_deactivated"
	}
	target.Active = !target.Active
	err = s.store.Tx(ctx, func(tx *repo.Store) error {
		if err := tx.UpdateAdminUser(ctx, target); err != nil {
			return err
		}
		if !target.Active {
			if _, err := tx.DeleteLoginSessionsForUser(ctx, target.ID, 0); err != nil {
				return err
			}
		}
		_, err := tx.AppendAudit(ctx, repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID, IPAddress: clientIP(r),
			Action: action, Result: "success",
			MetadataJSON: metadataAny(userToggleMetadata{TargetUserID: target.ID}),
		})
		return err
	})
	if err != nil {
		if errors.Is(err, repo.ErrNotFound) {
			s.writeError(w, stdhttp.StatusNotFound, "Not found", msgAdminUserNotFound)
			return
		}
		s.logger.Error("toggle user active", "error", err)
		s.internalError(w)
		return
	}
	stdhttp.Redirect(w, r, "/admin/users", stdhttp.StatusSeeOther)
}
