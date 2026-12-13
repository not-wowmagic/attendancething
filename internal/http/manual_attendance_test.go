package http

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

func manualForm(studentID, eventID int64, status, reason string) url.Values {
	return url.Values{
		"student_id": {itoa(studentID)}, "event_id": {itoa(eventID)},
		"status": {status}, "reason": {reason},
	}
}

func TestManualAttendanceCreatesAndAuditsPreviousStatus(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	cookie := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-manual")
	rec := adminPost(s, "/admin/manual-attendance", cookie,
		manualForm(students["Gabriel"], ev.ID, "present", "verified at the door"))
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/students?q="+itoa(students["Gabriel"]) {
		t.Fatalf("manual = %d Location %q", rec.Code, rec.Header().Get("Location"))
	}
	row, err := store.GetAttendance(context.Background(), ev.ID, students["Gabriel"])
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "present" || row.Method != "manual" || row.ManualReason != "verified at the door" ||
		!row.TimeIn.Equal(authTestNow) {
		t.Fatalf("manual attendance = %+v", row)
	}
	rows := auditRows(t, store, "manual_attendance")
	if len(rows) != 1 || rows[0].Result != "success" {
		t.Fatalf("manual audit = %+v", rows)
	}
	if rows[0].MetadataJSON != `{"previous_status":null,"new_status":"present","reason":"verified at the door"}` {
		t.Fatalf("audit metadata = %s", rows[0].MetadataJSON)
	}
	if rows[0].StudentID == nil || *rows[0].StudentID != students["Gabriel"] ||
		rows[0].EventID == nil || *rows[0].EventID != ev.ID {
		t.Fatalf("audit ids = %+v", rows[0])
	}
}

func TestManualAttendanceUpdatesExistingWithPreviousStatus(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	ctx := context.Background()
	earlier := authTestNow.Add(-45 * time.Minute)
	if _, err := store.CreateAttendance(ctx, repo.Attendance{
		EventID: ev.ID, StudentID: students["Ana"], TimeIn: earlier, Status: "present",
		Method: "automatic", CreatedAt: earlier, UpdatedAt: earlier,
	}); err != nil {
		t.Fatal(err)
	}
	cookie := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-manual")
	rec := adminPost(s, "/admin/manual-attendance", cookie,
		manualForm(students["Ana"], ev.ID, "excused", "medical certificate filed"))
	if rec.Code != 303 {
		t.Fatalf("manual update = %d", rec.Code)
	}
	row, err := store.GetAttendance(ctx, ev.ID, students["Ana"])
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "excused" || row.Method != "manual" || row.ManualReason != "medical certificate filed" {
		t.Fatalf("updated attendance = %+v", row)
	}
	if !row.TimeIn.Equal(earlier) {
		t.Errorf("time_in changed from %v to %v", earlier, row.TimeIn)
	}
	rows := auditRows(t, store, "manual_attendance")
	if len(rows) != 1 {
		t.Fatalf("audit rows = %d", len(rows))
	}
	var meta struct {
		Previous *string `json:"previous_status"`
		New      string  `json:"new_status"`
		Reason   string  `json:"reason"`
	}
	if err := json.Unmarshal([]byte(rows[0].MetadataJSON), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Previous == nil || *meta.Previous != "present" || meta.New != "excused" {
		t.Fatalf("previous-status audit = %s", rows[0].MetadataJSON)
	}
	// Duplicate manual submits update the same row, never insert a second.
	if rec := adminPost(s, "/admin/manual-attendance", cookie,
		manualForm(students["Ana"], ev.ID, "incomplete", "still missing paperwork")); rec.Code != 303 {
		t.Fatalf("second manual = %d", rec.Code)
	}
	if got, err := store.GetAttendance(ctx, ev.ID, students["Ana"]); err != nil || got.Status != "incomplete" {
		t.Fatalf("second update = %+v, %v", got, err)
	}
	rowsForEvent, err := store.ListRecentAttendance(ctx, ev.ID, 10)
	if err != nil || len(rowsForEvent) != 1 {
		t.Fatalf("attendance rows = %d (err %v), want 1", len(rowsForEvent), err)
	}
}

func TestManualAttendanceReasonBoundaryAndStatuses(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	cookie := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-manual")

	for _, tc := range []struct {
		name, status, reason string
		want                 int
	}{
		{"four-char reason", "present", "four", 400},
		{"whitespace-only padding", "present", "  ok  ", 400},
		{"bad status", "sleeping", "long enough reason", 400},
		{"five runes", "present", "ééééé", 303},
		{"late", "late", "arrived at 9:00", 303},
		{"excused", "excused", "family emergency", 303},
		{"incomplete", "incomplete", "left early", 303},
	} {
		rec := adminPost(s, "/admin/manual-attendance", cookie,
			manualForm(students["Ben"], ev.ID, tc.status, tc.reason))
		if rec.Code != tc.want {
			t.Errorf("%s = %d, want %d (%.200q)", tc.name, rec.Code, tc.want, rec.Body.String())
		}
		if tc.want == 400 && !strings.Contains(rec.Body.String(), msgManualInvalid) {
			t.Errorf("%s missing Python message", tc.name)
		}
		if tc.want == 303 {
			row, err := store.GetAttendance(context.Background(), ev.ID, students["Ben"])
			if err != nil || row.Status != tc.status || row.ManualReason != tc.reason {
				t.Errorf("%s stored = %+v, %v", tc.name, row, err)
			}
		}
	}
}

func TestStudentsPageManualFormAfterWindowCloses(t *testing.T) {
	s, store := newAuthServer(t)
	id := mustCreateStudent(t, store, "2026000001", "Gabriel", "M", "Wong", "BSIT", "1-1")
	inactiveID := mustCreateStudent(t, store, "2026000009", "Ina", "", "Ctive", "BSIT", "9-9")
	inactive, err := store.GetStudentByID(context.Background(), inactiveID)
	if err != nil {
		t.Fatal(err)
	}
	inactive.Status = "inactive"
	if err := store.UpdateStudent(context.Background(), inactive); err != nil {
		t.Fatal(err)
	}
	// Active today but closed: Python's current_event still returns it.
	ev := seedNamedEvent(t, store, "Closed Event", -3*time.Hour, -time.Minute)
	if err := store.AddParticipant(context.Background(), ev.ID, inactiveID); err != nil {
		t.Fatal(err)
	}
	cookie := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-manual-closed")
	body := adminGet(s, "/admin/students", cookie).Body.String()
	if !strings.Contains(body, `action="/admin/manual-attendance"`) {
		t.Error("manual attendance form must stay available after the window closes (Python current_event)")
	}
	if !strings.Contains(body, `<option value="9-9"`) {
		t.Error("participant section missing after close")
	}
	editBody := adminGet(s, "/admin/students/"+itoa(id)+"/edit", cookie).Body.String()
	if !strings.Contains(editBody, `<option value="9-9"`) {
		t.Error("edit form must keep participant sections after close")
	}
}

func TestManualAttendanceRolesCSRFAndIDs(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	viewer := seedAdminToken(t, store, "viewer", auth.RoleViewer, "token-manual-viewer")
	staff := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-manual-staff")

	form := manualForm(students["Gabriel"], ev.ID, "present", "long enough reason")
	if rec := adminPost(s, "/admin/manual-attendance", viewer, form); rec.Code != 303 {
		t.Errorf("viewer manual = %d, want role denial", rec.Code)
	}
	form = manualForm(students["Gabriel"], ev.ID, "present", "long enough reason")
	form.Set("csrf", "bogus")
	if rec := adminPost(s, "/admin/manual-attendance", staff, form); rec.Code != 403 {
		t.Errorf("bad csrf = %d, want 403", rec.Code)
	}
	for _, tc := range []struct {
		name string
		form url.Values
	}{
		{"missing student", url.Values{"event_id": {itoa(ev.ID)}, "status": {"present"}, "reason": {"long enough"}}},
		{"bad student", manualForm(-1, ev.ID, "present", "long enough reason")},
		{"missing event", url.Values{"student_id": {itoa(students["Gabriel"])}, "status": {"present"}, "reason": {"long enough"}}},
		{"bad event", manualForm(students["Gabriel"], -3, "present", "long enough reason")},
	} {
		if rec := adminPost(s, "/admin/manual-attendance", staff, tc.form); rec.Code != 400 {
			t.Errorf("%s = %d, want 400", tc.name, rec.Code)
		}
	}
}

func TestStudentsPageManualFormOnlyWithCurrentEvent(t *testing.T) {
	s, store := newAuthServer(t)
	mustCreateStudent(t, store, "2026000001", "Gabriel", "M", "Wong", "BSIT", "1-1")
	cookie := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-manual")
	if body := adminGet(s, "/admin/students", cookie).Body.String(); strings.Contains(body, `action="/admin/manual-attendance"`) {
		t.Error("no current event: manual attendance form must not render")
	}
	seedNamedEvent(t, store, "Seed Event", -30*time.Minute, time.Hour)
	body := adminGet(s, "/admin/students", cookie).Body.String()
	for _, want := range []string{
		`action="/admin/manual-attendance"`, `name="student_id"`, `name="event_id"`,
		`name="status"`, `name="reason"`, "Present", "Incomplete",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("manual form missing %q", want)
		}
	}
}
