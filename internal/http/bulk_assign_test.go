package http

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// seedBulkStudents: two BSIT/1-1 active (first enrolled), one BSIT/2-1-2
// active, one BSCS active, one BSIT inactive. Event from seedNamedEvent.
func seedBulkStudents(t *testing.T, store *repo.Store, eventID int64) {
	t.Helper()
	ctx := context.Background()
	mk := func(number, program, year, section, status string) int64 {
		id := mustCreateBulkStudent(t, store, repo.Student{
			StudentNumber: number, FirstName: "F" + number, LastName: "L" + number,
			Program: program, YearLevel: year, Section: section,
			AttendancePINHash: "h", Status: status,
			CreatedAt: authTestNow, UpdatedAt: authTestNow,
		})
		return id
	}
	enrolled := mk("B1001", "BSIT", "1", "1-1", "active")
	mk("B1002", "BSIT", "1", "1-1", "active")
	mk("B1003", "BSIT", "2", "1-2", "active")
	mk("B1004", "BSCS", "1", "1-2", "active")
	mk("B1005", "BSIT", "1", "1-1", "inactive")
	if err := store.AddParticipant(ctx, eventID, enrolled); err != nil {
		t.Fatal(err)
	}
}

func mustCreateBulkStudent(t *testing.T, store *repo.Store, st repo.Student) int64 {
	t.Helper()
	id, err := store.CreateStudent(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestBulkAssignPagePreviewNoMutationAndApplyCounts(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedNamedEvent(t, store, "Bulk Event", -30*time.Minute, time.Hour)
	seedBulkStudents(t, store, ev.ID)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	base := fmt.Sprintf("/admin/events/%d/bulk-assign", ev.ID)

	rec := adminGet(s, base, cookie)
	if rec.Code != 200 {
		t.Fatalf("GET bulk = %d %.200q", rec.Code, rec.Body.String())
	}
	for _, want := range []string{`name="program"`, `value="BSIT"`, `value="BSCS"`, `name="year_level"`, `name="section"`, `name="whole_roster"`, "Bulk assign students"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("bulk page missing %q", want)
		}
	}
	if strings.Contains(rec.Body.String(), `value="BSN"`) {
		t.Error("inactive-only value leaked into options")
	}

	// Preview: BSIT → matched 3 (inactive excluded), already 1, to add 2. No mutation.
	rec = adminPost(s, base, cookie, url.Values{"program": {"BSIT"}})
	if rec.Code != 200 {
		t.Fatalf("preview = %d %.300q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"Matched active students", "Already assigned", "To be added", "By program", "Assign 2 students"} {
		if !strings.Contains(body, want) {
			t.Errorf("preview missing %q", want)
		}
	}
	if ids, _ := store.ListParticipantIDs(context.Background(), ev.ID); len(ids) != 1 {
		t.Fatalf("preview mutated participants: %v", ids)
	}
	if rows := auditActions(t, store, "event_participants_bulk_assigned"); len(rows) != 0 {
		t.Fatalf("preview audited: %+v", rows)
	}

	// Empty criteria → 400 with the safe-default copy, still no mutation.
	rec = adminPost(s, base, cookie, url.Values{})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgBulkCriteriaRequired) {
		t.Fatalf("empty preview = %d %.200q, want 400 criteria copy", rec.Code, rec.Body.String())
	}

	// Apply: added 2, skipped 1; audit bytes exact; redirect to detail.
	rec = adminPost(s, base+"/apply", cookie, url.Values{"program": {"BSIT"}})
	if rec.Code != 303 || rec.Header().Get("Location") != fmt.Sprintf("/admin/events/%d", ev.ID) {
		t.Fatalf("apply = %d Location %q %.200q", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if ids, _ := store.ListParticipantIDs(context.Background(), ev.ID); len(ids) != 3 {
		t.Fatalf("participants after apply = %v, want 3", ids)
	}
	rows := auditActions(t, store, "event_participants_bulk_assigned")
	if len(rows) != 1 {
		t.Fatalf("bulk audits = %+v", rows)
	}
	wantMeta := `{"criteria":{"program":"BSIT"},"added":2,"skipped":1}`
	if rows[0].MetadataJSON != wantMeta {
		t.Fatalf("audit metadata = %s, want %s", rows[0].MetadataJSON, wantMeta)
	}
	if rows[0].EventID == nil || *rows[0].EventID != ev.ID {
		t.Fatalf("audit event link wrong: %+v", rows[0])
	}

	// Re-run idempotent: adds none, audits again with added 0 / skipped 3.
	rec = adminPost(s, base+"/apply", cookie, url.Values{"program": {"BSIT"}})
	if rec.Code != 303 {
		t.Fatalf("re-apply = %d", rec.Code)
	}
	rows = auditActions(t, store, "event_participants_bulk_assigned")
	if len(rows) != 2 || rows[0].MetadataJSON != `{"criteria":{"program":"BSIT"},"added":0,"skipped":3}` {
		t.Fatalf("re-apply audits = %+v", rows)
	}
	if ids, _ := store.ListParticipantIDs(context.Background(), ev.ID); len(ids) != 3 {
		t.Fatalf("participants after re-apply = %v, want 3", ids)
	}
}

func TestBulkAssignWholeRosterAndRoleDenial(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedNamedEvent(t, store, "Bulk Event", -30*time.Minute, time.Hour)
	seedBulkStudents(t, store, ev.ID)
	// Viewer/staff denied on all three bulk routes (303 login, D11).
	for _, role := range []string{auth.RoleViewer, auth.RoleStaff} {
		c := seedAdminToken(t, store, "u-"+role, role, "tok-bulk-"+role)
		base := fmt.Sprintf("/admin/events/%d/bulk-assign", ev.ID)
		for _, tc := range []struct {
			method, path string
		}{{"GET", base}, {"POST", base}, {"POST", base + "/apply"}} {
			code, location := func() (int, string) {
				if tc.method == "GET" {
					r := adminGet(s, tc.path, c)
					return r.Code, r.Header().Get("Location")
				}
				r := adminPost(s, tc.path, c, url.Values{"whole_roster": {"true"}})
				return r.Code, r.Header().Get("Location")
			}()
			if code != 303 || location != "/admin/login" {
				t.Errorf("%s %s as %s = %d Location %q, want 303 login", tc.method, tc.path, role, code, location)
			}
		}
	}
	// Super admin whole-roster apply: 4 active matched, 1 already → added 3.
	c := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, "tok-bulk-super")
	rec := adminPost(s, fmt.Sprintf("/admin/events/%d/bulk-assign/apply", ev.ID), c,
		url.Values{"whole_roster": {"true"}, "program": {"BSCS"}})
	if rec.Code != 303 {
		t.Fatalf("whole-roster apply = %d %.200q", rec.Code, rec.Body.String())
	}
	rows := auditActions(t, store, "event_participants_bulk_assigned")
	if len(rows) != 1 || rows[0].MetadataJSON != `{"criteria":{"program":"BSCS","whole_roster":true},"added":3,"skipped":1}` {
		t.Fatalf("whole-roster audit = %+v (criteria recorded as submitted, whole_roster overrides matching)", rows)
	}
	// Unknown event → templated 404 on preview and apply.
	for _, path := range []string{"/admin/events/9999/bulk-assign", "/admin/events/9999/bulk-assign/apply"} {
		rec := adminPost(s, path, c, url.Values{"whole_roster": {"true"}})
		if rec.Code != 404 {
			t.Errorf("POST %s = %d, want 404", path, rec.Code)
		}
	}
	if rec := adminGet(s, "/admin/events/9999/bulk-assign", c); rec.Code != 404 {
		t.Errorf("GET unknown bulk = %d, want 404", rec.Code)
	}
	// Bad CSRF → 403.
	rec = adminPost(s, fmt.Sprintf("/admin/events/%d/bulk-assign/apply", ev.ID), c,
		url.Values{"whole_roster": {"true"}, "csrf": {"bogus"}})
	if rec.Code != 403 {
		t.Errorf("bad csrf apply = %d, want 403", rec.Code)
	}
}
