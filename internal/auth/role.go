package auth

// Role strings and ordering are Python's (app/security.py:60):
// viewer < attendance_staff < event_admin < super_admin.
const (
	RoleViewer     = "viewer"
	RoleStaff      = "attendance_staff"
	RoleEventAdmin = "event_admin"
	RoleSuperAdmin = "super_admin"
)

var roleLevel = map[string]int{
	RoleViewer:     0,
	RoleStaff:      1,
	RoleEventAdmin: 2,
	RoleSuperAdmin: 3,
}

// RoleLevel returns the ordering level of a role string, or -1 for an
// unknown role (Python ROLE_LEVEL.get(role, -1)).
func RoleLevel(role string) int {
	if lvl, ok := roleLevel[role]; ok {
		return lvl
	}
	return -1
}

// HasRole reports whether an active user with the given role string meets
// the minimum role (Python has_role, app/security.py:63-64). An unknown
// minimum fails closed here; Python would raise KeyError, but Go callers
// pass only the constants above.
func HasRole(role string, active bool, minimum string) bool {
	min, ok := roleLevel[minimum]
	if !ok {
		return false
	}
	return active && RoleLevel(role) >= min
}
