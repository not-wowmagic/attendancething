package http

import (
	"context"
	"fmt"
	stdhttp "net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
)

// TestPR10RouteMatrixRealRouter exercises every PR-10 route on the REAL
// router × all four roles + anonymous: bulk-assign, remove and backups are
// event_admin+; prune-preview is super_admin. Denials are 303 to login
// (D11); allowed POSTs land on their PRG targets.
func TestPR10RouteMatrixRealRouter(t *testing.T) {
	s, store, _ := newBackupServer(t)
	ev := seedNamedEvent(t, store, "Matrix Event", -30*time.Minute, time.Hour)
	seedBulkStudents(t, store, ev.ID)
	ctx := context.Background()
	enrolledStudent, err := store.GetStudentByNumber(ctx, "B1001")
	if err != nil {
		t.Fatal(err)
	}
	// One real backup for download/verify.
	evCookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "tok-matrix-ev")
	if rec := adminPost(s, "/admin/backup", evCookie, url.Values{}); rec.Code != 303 {
		t.Fatalf("setup backup = %d", rec.Code)
	}
	records, _ := store.ListBackupRecords(ctx, 0)
	backupID := records[0].ID

	cookies := map[string]*stdhttp.Cookie{}
	for _, r := range matrixRoles {
		cookies[r.role] = seedAdminToken(t, store, "mx-"+r.username, r.role, "tok-mx-"+r.role)
	}
	cookies[auth.RoleEventAdmin] = evCookie

	type tc struct {
		name, method, path, minimum string
		form                        url.Values
		wantStatus                  int
	}
	cases := []tc{
		{"bulk page", "GET", fmt.Sprintf("/admin/events/%d/bulk-assign", ev.ID), auth.RoleEventAdmin, nil, 200},
		{"bulk preview", "POST", fmt.Sprintf("/admin/events/%d/bulk-assign", ev.ID), auth.RoleEventAdmin,
			url.Values{"program": {"BSIT"}}, 200},
		{"bulk apply", "POST", fmt.Sprintf("/admin/events/%d/bulk-assign/apply", ev.ID), auth.RoleEventAdmin,
			url.Values{"program": {"BSIT"}}, 303},
		{"remove", "POST", fmt.Sprintf("/admin/events/%d/participants/%d/remove", ev.ID, enrolledStudent.ID), auth.RoleEventAdmin,
			url.Values{}, 303},
		{"backups list", "GET", "/admin/backups", auth.RoleEventAdmin, nil, 200},
		{"backup download", "GET", fmt.Sprintf("/admin/backups/%d/download", backupID), auth.RoleEventAdmin, nil, 200},
		{"backup verify", "POST", fmt.Sprintf("/admin/backups/%d/verify", backupID), auth.RoleEventAdmin,
			url.Values{}, 303},
		{"prune preview", "GET", "/admin/maintenance/prune-preview", auth.RoleSuperAdmin, nil, 200},
	}
	for _, c := range cases {
		for _, r := range matrixRoles {
			allowed := auth.RoleLevel(r.role) >= auth.RoleLevel(c.minimum)
			// The remove/apply cases mutate state: only the first allowed
			// role actually runs them meaningfully (later allowed roles hit
			// idempotent/no-op paths that still return the same status:
			// apply re-runs to added=0; remove of a missing participant for
			// the second allowed role would 404 — so re-enroll before it).
			if c.name == "remove" && r.role == auth.RoleSuperAdmin {
				if err := store.AddParticipant(ctx, ev.ID, enrolledStudent.ID); err != nil {
					// Already enrolled if the event_admin pass was denied
					// ordering differs; ignore unique errors.
					_ = err
				}
			}
			var code int
			var location string
			if c.method == "GET" {
				rec := adminGet(s, c.path, cookies[r.role])
				code, location = rec.Code, rec.Header().Get("Location")
			} else {
				form := url.Values{}
				for k, v := range c.form {
					form[k] = v
				}
				rec := adminPost(s, c.path, cookies[r.role], form)
				code, location = rec.Code, rec.Header().Get("Location")
			}
			if allowed {
				if code != c.wantStatus {
					t.Errorf("%s as %s = %d, want %d", c.name, r.role, code, c.wantStatus)
				}
				if c.name == "backup download" && code == 200 {
					if ct := adminGet(s, c.path, cookies[r.role]).Header().Get("Content-Type"); ct != "application/octet-stream" {
						t.Errorf("download as %s CT = %q", r.role, ct)
					}
				}
				if c.name == "backup verify" && !strings.Contains(location, "verify=ok") {
					t.Errorf("verify as %s Location = %q, want verify=ok flash", r.role, location)
				}
				if c.name == "bulk apply" && location != fmt.Sprintf("/admin/events/%d", ev.ID) {
					t.Errorf("bulk apply as %s Location = %q", r.role, location)
				}
			} else if code != 303 || location != "/admin/login" {
				t.Errorf("%s as %s = %d Location %q, want 303 /admin/login", c.name, r.role, code, location)
			}
		}
	}
	// Anonymous always redirects.
	for _, c := range cases {
		if c.method == "GET" {
			if r := adminGet(s, c.path, nil); r.Code != 303 {
				t.Errorf("anonymous %s = %d, want 303", c.name, r.Code)
			}
		} else {
			if r := adminPost(s, c.path, nil, url.Values{"csrf": {"x"}}); r.Code != 303 {
				t.Errorf("anonymous %s = %d, want 303", c.name, r.Code)
			}
		}
	}
}
