package auth

import "testing"

func TestRoleLevelOrdering(t *testing.T) {
	levels := []string{RoleViewer, RoleStaff, RoleEventAdmin, RoleSuperAdmin}
	for i, role := range levels {
		if got := RoleLevel(role); got != i {
			t.Errorf("RoleLevel(%q) = %d, want %d", role, got, i)
		}
	}
	// Exact Python role strings (app/security.py:60).
	if RoleStaff != "attendance_staff" {
		t.Fatalf("staff role string = %q, want attendance_staff", RoleStaff)
	}
	for _, unknown := range []string{"", "staff", "admin", "superadmin"} {
		if got := RoleLevel(unknown); got != -1 {
			t.Errorf("RoleLevel(%q) = %d, want -1", unknown, got)
		}
	}
}

func TestHasRole(t *testing.T) {
	cases := []struct {
		role, minimum string
		active        bool
		want          bool
	}{
		{"viewer", "viewer", true, true},
		{"viewer", "attendance_staff", true, false},
		{"attendance_staff", "viewer", true, true},
		{"attendance_staff", "attendance_staff", true, true},
		{"event_admin", "attendance_staff", true, true},
		{"super_admin", "event_admin", true, true},
		{"super_admin", "super_admin", true, true},
		{"event_admin", "super_admin", true, false},
		{"super_admin", "super_admin", false, false}, // inactive never passes
		{"nosuchrole", "viewer", true, false},
		{"super_admin", "nosuchminimum", true, false}, // fail closed
	}
	for _, c := range cases {
		if got := HasRole(c.role, c.active, c.minimum); got != c.want {
			t.Errorf("HasRole(%q, %v, %q) = %v, want %v", c.role, c.active, c.minimum, got, c.want)
		}
	}
}
