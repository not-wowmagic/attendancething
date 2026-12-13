package http

import (
	"errors"
	stdhttp "net/http"
	"strings"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// Staff accounts (spec items 70-72): Python's super_admin-only users page
// and creation (app/main.py:480-503), server-side paged. Activation
// toggles and password resets live in users_toggle.go / passwords.go.

const (
	msgInvalidRole        = "Invalid role"            // app/main.py:493
	msgUsernameExists     = "Username already exists" // app/main.py:497
	msgUsernameNameNeeded = "Username and full name are required."
)

type userRow struct {
	ID          int64
	Username    string
	FullName    string
	Role        string
	RoleTitle   string
	Active      bool
	StatusText  string
	StatusClass string
	IsSelf      bool
	CanToggle   bool
	ToggleText  string
	CanReset    bool
}

type usersPageData struct {
	User   repo.AdminUser
	CSRF   string
	Active string
	Users  []userRow
	Pager  pager
}

// roleTitle mirrors Python's role|replace('_',' ')|title in users.html.
func roleTitle(role string) string {
	parts := strings.Split(role, "_")
	for i, p := range parts {
		parts[i] = titleCase(p)
	}
	return strings.Join(parts, " ")
}

// usersPage is GET /admin/users (super_admin, app/main.py:481-484): every
// account in username order, now paged instead of unbounded.
func (s *Server) usersPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, _, _ := adminFromContext(r)
	q := r.URL.Query()
	p := parsePagination(q)
	users, total, err := s.store.ListAdminUsersPage(r.Context(), p.PerPage, p.offset())
	if err != nil {
		s.logger.Error("list users", "error", err)
		s.internalError(w)
		return
	}
	if clamped := p.withTotal(total); clamped.offset() != p.offset() {
		if users, _, err = s.store.ListAdminUsersPage(r.Context(), clamped.PerPage, clamped.offset()); err != nil {
			s.logger.Error("list users", "error", err)
			s.internalError(w)
			return
		}
	}
	rows := make([]userRow, 0, len(users))
	for _, u := range users {
		row := userRow{
			ID: u.ID, Username: u.Username, FullName: u.FullName, Role: u.Role,
			RoleTitle: roleTitle(u.Role), Active: u.Active, IsSelf: u.ID == user.ID,
			CanToggle: u.ID != user.ID, ToggleText: "Deactivate", CanReset: u.ID != user.ID,
		}
		if u.Active {
			row.StatusText, row.StatusClass = "Active", "present"
		} else {
			row.StatusText, row.StatusClass = "Disabled", "late"
			row.ToggleText = "Activate"
		}
		rows = append(rows, row)
	}
	pg := newPager(p, total, "/admin/users", q)
	pg.Label = "staff accounts"
	s.renderAdmin(w, s.adminTemplate(adminUsersPage), usersPageData{
		User: user, CSRF: rawCSRF(r), Active: "users", Users: rows, Pager: pg,
	})
}

// createdUserMetadata preserves Python's audit key order
// ({"created_user_id":…, "role":…}, app/main.py:501).
type createdUserMetadata struct {
	CreatedUserID int64  `json:"created_user_id"`
	Role          string `json:"role"`
}

// createUser is POST /admin/users (app/main.py:487-503): validation order
// is Python's — role, then the ≥12-rune password policy, then uniqueness
// (enforced by the DB constraint, mapped to Python's 409 copy).
func (s *Server) createUser(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, session, _ := adminFromContext(r)
	if !s.checkAdminCSRF(w, r, session) {
		return
	}
	username := strings.TrimSpace(r.PostFormValue("username"))
	fullName := strings.TrimSpace(r.PostFormValue("full_name"))
	// Python's handler order (app/main.py:492-497): role, then password
	// policy, then uniqueness. The blank-name check (Go-only, replacing
	// Python's Form 422) sits after the policy so a bad role still answers
	// "Invalid role" first, exactly like Python (code-review Spec).
	role := r.PostFormValue("role")
	if !validRole(role) {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgInvalidRole)
		return
	}
	password := r.PostFormValue("password")
	if err := auth.ValidatePassword(password); err != nil {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", err.Error())
		return
	}
	if username == "" || fullName == "" {
		s.writeError(w, stdhttp.StatusBadRequest, "Bad request", msgUsernameNameNeeded)
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		s.logger.Error("hash new user password", "error", err)
		s.internalError(w)
		return
	}
	now := s.now()
	err = s.store.Tx(r.Context(), func(tx *repo.Store) error {
		id, err := tx.CreateAdminUser(r.Context(), repo.AdminUser{
			Username: username, PasswordHash: hash, FullName: fullName, Role: role, CreatedAt: now,
		})
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(r.Context(), repo.AuditLog{
			Timestamp: now, AdminUserID: &user.ID,
			Action: "admin_user_created", Result: "success",
			MetadataJSON: metadataAny(createdUserMetadata{CreatedUserID: id, Role: role}),
		})
		return err
	})
	if err != nil {
		if errors.Is(err, repo.ErrUniqueViolation) {
			s.writeError(w, stdhttp.StatusConflict, "Conflict", msgUsernameExists)
			return
		}
		s.logger.Error("create user", "error", err)
		s.internalError(w)
		return
	}
	stdhttp.Redirect(w, r, "/admin/users", stdhttp.StatusSeeOther)
}

func validRole(role string) bool {
	switch role {
	case auth.RoleViewer, auth.RoleStaff, auth.RoleEventAdmin, auth.RoleSuperAdmin:
		return true
	}
	return false
}
