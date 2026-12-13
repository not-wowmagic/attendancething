package http

import (
	"context"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

const auditAdminToken = "token-audit-admin"

func appendAuditAt(t *testing.T, store *repo.Store, at time.Time, action, result, meta string, eventID, studentID *int64) {
	t.Helper()
	if _, err := store.AppendAudit(context.Background(), repo.AuditLog{
		Timestamp: at, Action: action, Result: result, MetadataJSON: meta,
		EventID: eventID, StudentID: studentID,
	}); err != nil {
		t.Fatal(err)
	}
}

// seedAuditPageRows creates event+student and four audit rows with
// distinctive metadata markers (alpha/bravo/charlie/delta) on Dec 13-14.
func seedAuditPageRows(t *testing.T, store *repo.Store) (int64, int64) {
	t.Helper()
	ctx := context.Background()
	evID, err := store.CreateEvent(ctx, repo.Event{
		Name: "Seed Event", Venue: "Hall", EventDate: authTestNow,
		AttendanceOpen: authTestNow, EventStart: authTestNow, LateAfter: authTestNow, AttendanceClose: authTestNow,
		CreatedAt: authTestNow, UpdatedAt: authTestNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	studentID := mustCreateStudent(t, store, "2026000002", "Ana", "", "Cruz", "BSIT", "1-1")
	dec13 := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	appendAuditAt(t, store, dec13.Add(time.Hour), "admin_login", "success", `{"marker":"alpha"}`, nil, nil)
	appendAuditAt(t, store, dec13.Add(9*time.Hour), "admin_login", "rejected",
		`{"marker":"bravo","xss":"<script>alert(1)</script>"}`, &evID, nil)
	appendAuditAt(t, store, time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC), "report_exported", "success", `{"marker":"delta"}`, &evID, nil)
	appendAuditAt(t, store, time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC), "report_exported", "success", `{"marker":"charlie","format":"csv"}`, &evID, &studentID)
	return evID, studentID
}

func TestAuditPageFiltersEscapingAndPaging(t *testing.T) {
	s, store := newAuthServer(t)
	evID, studentID := seedAuditPageRows(t, store)
	cookie := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, auditAdminToken)
	get := func(path string) string {
		t.Helper()
		rec := adminGet(s, path, cookie)
		if rec.Code != 200 {
			t.Fatalf("GET %s = %d body %.300q", path, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	// Markers are unique words; html/template escapes the JSON quotes, so
	// match the bare marker rather than the quoted JSON fragment.
	has := func(body, marker string) bool { return strings.Contains(body, marker) }

	body := get("/admin/audit")
	for _, m := range []string{"alpha", "bravo", "charlie", "delta"} {
		if !has(body, m) {
			t.Errorf("unfiltered page missing %s", m)
		}
	}
	// XSS payload in metadata renders escaped, never as markup.
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("XSS payload not escaped in audit page")
	}
	if strings.Contains(body, "<script>alert") {
		t.Error("raw XSS payload present in audit page")
	}
	if !strings.Contains(body, "4 audit records") {
		t.Error("pager total missing")
	}
	// Each filter alone.
	if b := get("/admin/audit?action=admin_login"); !has(b, "alpha") || !has(b, "bravo") || has(b, "charlie") || has(b, "delta") {
		t.Error("action filter wrong")
	}
	if b := get("/admin/audit?result=rejected"); !has(b, "bravo") || has(b, "alpha") {
		t.Error("result filter wrong")
	}
	if b := get("/admin/audit?event_id=" + itoa(evID)); !has(b, "bravo") || has(b, "alpha") || !has(b, "charlie") {
		t.Error("event filter wrong")
	}
	if b := get("/admin/audit?student_id=" + itoa(studentID)); !has(b, "charlie") || has(b, "bravo") {
		t.Error("student filter wrong")
	}
	// Inclusive date bounds at day granularity (server zone is UTC here).
	if b := get("/admin/audit?date_from=2026-12-14"); !has(b, "charlie") || !has(b, "delta") || has(b, "alpha") {
		t.Error("date_from filter wrong (midnight row must be included)")
	}
	if b := get("/admin/audit?date_to=2026-12-13"); !has(b, "alpha") || !has(b, "bravo") || has(b, "charlie") || has(b, "delta") {
		t.Error("date_to filter wrong (same-day rows included, next day excluded)")
	}
	if b := get("/admin/audit?date_from=2026-12-13&date_to=2026-12-13"); !has(b, "bravo") || has(b, "delta") {
		t.Error("date range filter wrong")
	}
	// Combined filters.
	if b := get("/admin/audit?action=report_exported&result=success&event_id=" + itoa(evID) + "&student_id=" + itoa(studentID)); !has(b, "charlie") || has(b, "delta") || has(b, "alpha") {
		t.Error("combined filters wrong")
	}
	// No matches: empty state, and the stale action stays selectable.
	b := get("/admin/audit?action=nope_action")
	if !strings.Contains(b, "No audit records.") || !strings.Contains(b, `value="nope_action" selected`) {
		t.Error("empty state / stale action option wrong")
	}
	// Invalid parameters are ignored (unfiltered), never errors.
	if b := get("/admin/audit?event_id=abc&date_from=garbage&date_to=2026-13-40"); !has(b, "alpha") {
		t.Error("invalid params should be ignored")
	}
	// Pagination: newest first (charlie Dec14 01:00, then delta 00:00).
	p1 := get("/admin/audit?per_page=1")
	if !has(p1, "charlie") || has(p1, "delta") || !strings.Contains(p1, "Page 1 of 4") {
		t.Error("page 1 wrong")
	}
	p2 := get("/admin/audit?per_page=1&page=2")
	if !has(p2, "delta") || has(p2, "charlie") {
		t.Error("page 2 wrong")
	}
	// Out-of-range page clamps to the last page (alpha).
	p99 := get("/admin/audit?per_page=1&page=99")
	if !has(p99, "alpha") || !strings.Contains(p99, "Page 4 of 4") {
		t.Error("page clamp wrong")
	}
}

func TestAuditPageTimezoneRollover(t *testing.T) {
	s, store := newAuthServer(t)
	// 2026-12-13T16:30Z is 2026-12-14 00:30 in Asia/Manila.
	s.cfg.Location = mustLoc(t, "Asia/Manila")
	seedAuditPageRows(t, store)
	appendAuditAt(t, store, time.Date(2026, 12, 13, 16, 30, 0, 0, time.UTC),
		"admin_login", "success", `{"marker":"rollover"}`, nil, nil)
	cookie := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, auditAdminToken+"-tz")
	has := func(body, marker string) bool { return strings.Contains(body, marker) }

	// date_to=Dec 13 (Manila) excludes the rollover row; date_from=Dec 14 includes it.
	rec := adminGet(s, "/admin/audit?date_to=2026-12-13", cookie)
	if has(rec.Body.String(), "rollover") {
		t.Error("rollover row leaked into Manila Dec 13")
	}
	rec = adminGet(s, "/admin/audit?date_from=2026-12-14", cookie)
	body := rec.Body.String()
	if !has(body, "rollover") {
		t.Error("rollover row missing from Manila Dec 14")
	}
	if !strings.Contains(body, "Dec 14, 2026 12:30:00 AM") {
		t.Errorf("rollover row rendered wrong zone time: %.600q", body)
	}
}

func TestAuditPageDeniedBelowSuperAdmin(t *testing.T) {
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-audit-event")
	rec := adminGet(s, "/admin/audit", cookie)
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
		t.Fatalf("event_admin audit = %d Location %q, want 303 login", rec.Code, rec.Header().Get("Location"))
	}
}
