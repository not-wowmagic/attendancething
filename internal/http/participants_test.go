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

func mustAttendance(t *testing.T, store *repo.Store, eventID, studentID int64) {
	t.Helper()
	if _, err := store.CreateAttendance(context.Background(), repo.Attendance{
		EventID: eventID, StudentID: studentID, TimeIn: authTestNow,
		Status: "present", CreatedAt: authTestNow, UpdatedAt: authTestNow,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestEventDetailParticipantsListAndRemove(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedNamedEvent(t, store, "Parts Event", -30*time.Minute, time.Hour)
	seedBulkStudents(t, store, ev.ID) // B1001 enrolled (BSIT)
	ctx := context.Background()
	// Enroll a second student who has checked in.
	second, err := store.GetStudentByNumber(ctx, "B1003")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddParticipant(ctx, ev.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	mustAttendance(t, store, ev.ID, second.ID)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)

	rec := adminGet(s, fmt.Sprintf("/admin/events/%d?per_page=1", ev.ID), cookie)
	if rec.Code != 200 {
		t.Fatalf("detail = %d %.200q", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	// Page 1 of 2 (name order: FB1001 before FB1003), pager present, remove
	// form for the not-checked-in student.
	if !strings.Contains(body, "Participants") || !strings.Contains(body, "Page 1 of 2") || !strings.Contains(body, "2 participants") {
		t.Fatalf("detail missing participants/pager: %.500q", body)
	}
	if !strings.Contains(body, ">Remove</button>") {
		t.Fatal("detail missing Remove button for unchecked-in participant")
	}
	// Page 2 shows the checked-in student WITHOUT a remove form.
	rec = adminGet(s, fmt.Sprintf("/admin/events/%d?per_page=1&page=2", ev.ID), cookie)
	body = rec.Body.String()
	if !strings.Contains(body, "Checked in") {
		t.Fatalf("page 2 missing Checked in marker: %.500q", body)
	}
	if strings.Contains(body, fmt.Sprintf("/participants/%d/remove", second.ID)) {
		t.Fatal("checked-in student still has a remove form")
	}

	// Remove the unchecked-in participant: 303, enrollment gone, audit exact.
	first, err := store.GetStudentByNumber(ctx, "B1001")
	if err != nil {
		t.Fatal(err)
	}
	rec = adminPost(s, fmt.Sprintf("/admin/events/%d/participants/%d/remove", ev.ID, first.ID), cookie, url.Values{})
	if rec.Code != 303 || rec.Header().Get("Location") != fmt.Sprintf("/admin/events/%d", ev.ID) {
		t.Fatalf("remove = %d Location %q %.200q", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if ok, _ := store.IsParticipant(ctx, ev.ID, first.ID); ok {
		t.Fatal("participant still enrolled after remove")
	}
	rows := auditActions(t, store, "event_participant_removed")
	if len(rows) != 1 || rows[0].MetadataJSON != fmt.Sprintf(`{"student_id":%d}`, first.ID) {
		t.Fatalf("remove audits = %+v", rows)
	}
	if rows[0].StudentID == nil || *rows[0].StudentID != first.ID {
		t.Fatalf("remove audit student link wrong: %+v", rows[0])
	}
}

func TestRemoveCheckedInRejectedAndDenials(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedNamedEvent(t, store, "Parts Event", -30*time.Minute, time.Hour)
	seedBulkStudents(t, store, ev.ID)
	ctx := context.Background()
	st, err := store.GetStudentByNumber(ctx, "B1001")
	if err != nil {
		t.Fatal(err)
	}
	mustAttendance(t, store, ev.ID, st.ID)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	path := fmt.Sprintf("/admin/events/%d/participants/%d/remove", ev.ID, st.ID)

	// Checked-in: 400 clear copy, enrollment intact, no audit.
	rec := adminPost(s, path, cookie, url.Values{})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgParticipantCheckedIn) {
		t.Fatalf("remove checked-in = %d %.200q, want 400 with copy", rec.Code, rec.Body.String())
	}
	if ok, _ := store.IsParticipant(ctx, ev.ID, st.ID); !ok {
		t.Fatal("checked-in participant was removed")
	}
	if rows := auditActions(t, store, "event_participant_removed"); len(rows) != 0 {
		t.Fatalf("rejected remove audited: %+v", rows)
	}

	// Non-participant → 404.
	other, err := store.GetStudentByNumber(ctx, "B1002")
	if err != nil {
		t.Fatal(err)
	}
	rec = adminPost(s, fmt.Sprintf("/admin/events/%d/participants/%d/remove", ev.ID, other.ID), cookie, url.Values{})
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), msgParticipantNotFound) {
		t.Fatalf("remove non-participant = %d %.200q, want 404", rec.Code, rec.Body.String())
	}
	// Unknown event → 404 (event copy).
	rec = adminPost(s, fmt.Sprintf("/admin/events/9999/participants/%d/remove", st.ID), cookie, url.Values{})
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), msgEventNotFound) {
		t.Fatalf("remove unknown event = %d %.200q, want 404 event copy", rec.Code, rec.Body.String())
	}
	// Role denial: viewer/staff 303 to login, enrollment intact.
	for _, role := range []string{auth.RoleViewer, auth.RoleStaff} {
		c := seedAdminToken(t, store, "rm-"+role, role, "tok-rm-"+role)
		rec := adminPost(s, path, c, url.Values{})
		if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("%s remove = %d Location %q, want 303 login", role, rec.Code, rec.Header().Get("Location"))
		}
	}
	if ok, _ := store.IsParticipant(ctx, ev.ID, st.ID); !ok {
		t.Fatal("denied remove deleted the enrollment")
	}
}
