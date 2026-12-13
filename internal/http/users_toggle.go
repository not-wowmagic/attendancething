package http

import (
	"database/sql"
	"errors"
	stdhttp "net/http"

	"attendancething/internal/db"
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

// Toggle refusals, mapped to templated responses after the transaction.
var (
	errToggleSelf        = errors.New("cannot deactivate self")
	errToggleLastSuper   = errors.New("cannot deactivate the last active super admin")
	errToggleUserMissing = errors.New("admin user not found")
)

// toggleUserActive is POST /admin/users/{id}/toggle-active (super_admin):
// flips the target's active flag. The load, both deactivation guards
// (last-super first, then self — so a sole super_admin deactivating
// themselves gets the stronger message) and the flip run INSIDE one
// transaction with an active-only UPDATE, so concurrent toggles/resets
// cannot pass the guards on stale snapshots or revert a password hash
// (sol-loop R1 S3). Deactivation also deletes the target's login
// sessions — reactivation never resurrects them.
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
	now := s.now()
	// Retry the WHOLE transaction on SQLITE_BUSY_SNAPSHOT with backoff
	// (db.WithRetry: 5 attempts): in a true-overlap race the loser's
	// deferred write upgrade fails busy (rolled back, invariant safe);
	// a backoff-free immediate retry just collides again (CI round 1:
	// both Go jobs 500'd), while a spaced retry re-evaluates the guards
	// into their proper 400. Sentinel refusals are not busy, so they
	// still return on the first attempt (sol-loop R2 S4).
	err := db.WithRetry(ctx, db.RetryConfig{}, func() error {
		return s.store.Tx(ctx, func(tx *repo.Store) error {
			target, err := tx.GetAdminUserByID(ctx, id)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return errToggleUserMissing
				}
				return err
			}
			action := "admin_user_activated"
			if target.Active {
				action = "admin_user_deactivated"
				if target.Role == "super_admin" {
					count, err := tx.CountActiveSuperAdmins(ctx)
					if err != nil {
						return err
					}
					if count <= 1 {
						return errToggleLastSuper
					}
				}
				if target.ID == user.ID {
					return errToggleSelf
				}
			}
			if err := tx.SetAdminUserActive(ctx, id, !target.Active); err != nil {
				return err
			}
			if target.Active {
				if _, err := tx.DeleteLoginSessionsForUser(ctx, id, 0); err != nil {
					return err
				}
			}
			_, err = tx.AppendAudit(ctx, repo.AuditLog{
				Timestamp: now, AdminUserID: &user.ID, IPAddress: clientIP(r),
				Action: action, Result: "success",
				MetadataJSON: metadataAny(userToggleMetadata{TargetUserID: id}),
			})
			return err
		})
	})
	switch {
	case errors.Is(err, errToggleUserMissing), errors.Is(err, repo.ErrNotFound):
		s.writeError(w, stdhttp.StatusNotFound, "Not found", msgAdminUserNotFound)
		return
	case errors.Is(err, errToggleLastSuper):
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgDeactivateLastSuper)
		return
	case errors.Is(err, errToggleSelf):
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgDeactivateSelf)
		return
	case err != nil:
		s.logger.Error("toggle user active", "error", err)
		s.internalError(w)
		return
	}
	stdhttp.Redirect(w, r, "/admin/users", stdhttp.StatusSeeOther)
}
