package http

import (
	"context"
	"fmt"
	stdhttp "net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// TestPR08RouteMatrixRealRouter re-tests the PR-08 routes on the REAL
// router (spec item 75): each route's Python minimum (exports are viewer,
// sessions/backup event_admin, users/audit super_admin; the new toggle,
// reset and account routes follow their parents), anonymous and
// authenticated-insufficient both 303 to /admin/login (D11 parity).
func TestPR08RouteMatrixRealRouter(t *testing.T) {
	s, store, _ := newBackupServer(t)
	ev := seedDashboardAttendance(t, store)
	// A used device session (Ana) for the override POST.
	seedUsedSession(t, store, ev.ID, anaStudentID(t, store), authTestNow, false)
	target := mustMakeUser(t, store, "matrix-target", auth.RoleViewer, true)

	// Every role gets a real-password account so the account-change POST
	// can succeed once per role (each rotates only its own password).
	cookies := map[string]*stdhttp.Cookie{}
	for _, r := range matrixRoles {
		_, cookie := passwordUserCookie(t, store, "pw"+r.username, r.role, "old-password-123", "pw-matrix-"+r.username)
		cookies[r.role] = cookie
	}

	type tc struct {
		name, method, path, minimum string
		form                        url.Values
		wantStatus                  int
		wantLocation                string
	}
	cases := []tc{
		{"csv", "GET", "/admin/events/1/report.csv", auth.RoleViewer, nil, 200, ""},
		{"pdf", "GET", "/admin/events/1/report.pdf", auth.RoleViewer, nil, 200, ""},
		{"sessions", "GET", "/admin/sessions", auth.RoleEventAdmin, nil, 200, ""},
		{"override", "POST", "/admin/sessions/1/override", auth.RoleEventAdmin,
			url.Values{"reason": {"verified shared device"}}, 303, "/admin/sessions"},
		{"users", "GET", "/admin/users", auth.RoleSuperAdmin, nil, 200, ""},
		{"create user", "POST", "/admin/users", auth.RoleSuperAdmin,
			url.Values{"username": {"matrix-new"}, "full_name": {"Matrix New"}, "role": {"viewer"}, "password": {"matrix-password-1"}}, 303, "/admin/users"},
		{"toggle", "POST", fmt.Sprintf("/admin/users/%d/toggle-active", target.ID), auth.RoleSuperAdmin,
			url.Values{}, 303, "/admin/users"},
		{"reset", "POST", fmt.Sprintf("/admin/users/%d/password-reset", target.ID), auth.RoleSuperAdmin,
			url.Values{"password": {"reset-password-99"}}, 303, "/admin/users"},
		{"audit", "GET", "/admin/audit", auth.RoleSuperAdmin, nil, 200, ""},
		{"backup", "POST", "/admin/backup", auth.RoleEventAdmin, url.Values{}, 303, "/admin"},
		{"account page", "GET", "/admin/account/password", auth.RoleViewer, nil, 200, ""},
		{"account change", "POST", "/admin/account/password", auth.RoleViewer,
			url.Values{"current_password": {"old-password-123"}, "new_password": {"new-password-456"}, "confirm_password": {"new-password-456"}},
			303, "/admin/account/password?changed=1"},
	}
	for _, c := range cases {
		for _, r := range matrixRoles {
			allowed := auth.RoleLevel(r.role) >= auth.RoleLevel(c.minimum)
			var rec *httptest.ResponseRecorder
			if c.method == "GET" {
				rec = adminGet(s, c.path, cookies[r.role])
			} else {
				form := url.Values{}
				for k, v := range c.form {
					form[k] = v
				}
				rec = adminPost(s, c.path, cookies[r.role], form)
			}
			if allowed {
				if rec.Code != c.wantStatus {
					t.Errorf("%s as %s = %d, want %d (body %.200q)", c.name, r.role, rec.Code, c.wantStatus, rec.Body.String())
					continue
				}
				if c.wantLocation != "" && rec.Header().Get("Location") != c.wantLocation {
					t.Errorf("%s as %s Location = %q, want %q", c.name, r.role, rec.Header().Get("Location"), c.wantLocation)
				}
				if c.name == "pdf" && !strings.HasPrefix(rec.Body.String(), "%PDF") {
					t.Error("pdf as allowed role did not return %PDF bytes")
				}
				if c.name == "csv" && !strings.Contains(rec.Body.String(), "Student Number") {
					t.Error("csv as allowed role missing header")
				}
			} else if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
				t.Errorf("%s as %s = %d Location %q, want 303 /admin/login", c.name, r.role, rec.Code, rec.Header().Get("Location"))
			}
		}
		// Anonymous always redirects.
		var rec *httptest.ResponseRecorder
		if c.method == "GET" {
			rec = adminGet(s, c.path, nil)
		} else {
			rec = adminPost(s, c.path, nil, url.Values{"csrf": {"x"}})
		}
		if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("anonymous %s = %d Location %q, want 303 /admin/login", c.name, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func anaStudentID(t *testing.T, store *repo.Store) int64 {
	t.Helper()
	st, err := store.GetStudentByNumber(context.Background(), "2026000002")
	if err != nil {
		t.Fatal(err)
	}
	return st.ID
}
