package repo_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"attendancething/internal/repo"
)

func seedEventID(t *testing.T, s *repo.Store) int64 {
	t.Helper()
	return mustEvent(t, s, repo.Event{
		Name: "Seed Event", Venue: "Hall", EventDate: testNow,
		AttendanceOpen: testNow, EventStart: testNow, LateAfter: testNow, AttendanceClose: testNow,
		CreatedAt: testNow, UpdatedAt: testNow,
	}).ID
}

func TestForEachReportRowOrderAndAbsent(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	eventID := seedEventID(t, s)
	ana := mustStudent(t, s, sampleStudent("2026000002", "Ana", "Cruz", "BSIT", "1-1"))
	gabriel := mustStudent(t, s, sampleStudent("2026000001", "Gabriel", "Wong", "BSTEM", "1-2"))
	for _, id := range []int64{ana, gabriel} {
		if err := s.AddParticipant(ctx, eventID, id); err != nil {
			t.Fatal(err)
		}
	}
	timeOut := testNow.Add(30 * time.Minute)
	if _, err := s.CreateAttendance(ctx, repo.Attendance{
		EventID: eventID, StudentID: ana, TimeIn: testNow, TimeOut: &timeOut, Status: "present", Method: "automatic",
		CreatedAt: testNow, UpdatedAt: testNow,
	}); err != nil {
		t.Fatal(err)
	}
	var rows []repo.ReportRow
	err := s.ForEachReportRow(ctx, eventID, func(r repo.ReportRow) error {
		rows = append(rows, r)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].StudentNumber != "2026000002" || rows[1].StudentNumber != "2026000001" {
		t.Fatalf("order = %+v, want Cruz then Wong (last_name order)", rows)
	}
	if rows[0].FullName != "Ana Cruz" || rows[0].Status != "present" || rows[0].TimeIn == nil {
		t.Fatalf("present row = %+v", rows[0])
	}
	if rows[0].TimeOut == nil || !rows[0].TimeOut.Equal(timeOut) {
		t.Fatalf("present row time_out = %v, want %v", rows[0].TimeOut, timeOut)
	}
	if rows[1].Status != "" || rows[1].TimeIn != nil || rows[1].TimeOut != nil {
		t.Fatalf("absent row = %+v, want empty status/time", rows[1])
	}
	// Unknown event streams zero rows (Python CSV parity).
	count := 0
	if err := s.ForEachReportRow(ctx, 9999, func(repo.ReportRow) error { count++; return nil }); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("unknown event rows = %d, want 0", count)
	}
	// A consumer error stops the stream and propagates.
	boom := errors.New("boom")
	if err := s.ForEachReportRow(ctx, eventID, func(repo.ReportRow) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("consumer error = %v, want boom", err)
	}
}

func TestListUsedSessionsPageJoinsAndTotals(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	eventID := seedEventID(t, s)
	studentID := mustStudent(t, s, sampleStudent("2026000002", "Ana", "Cruz", "BSIT", "1-1"))
	at := testNow.Add(time.Hour)
	if _, err := s.CreateSession(ctx, repo.AttendanceSession{
		EventID: eventID, SessionTokenHash: "tok-used", CSRFTokenHash: "csrf-used",
		StudentID: &studentID, FirstSeen: testNow, SubmittedAt: &at, Used: true,
	}); err != nil {
		t.Fatal(err)
	}
	// Unused session and a used session without a student are excluded
	// (Python's inner joins).
	if _, err := s.CreateSession(ctx, repo.AttendanceSession{
		EventID: eventID, SessionTokenHash: "tok-unused", CSRFTokenHash: "csrf-unused",
		FirstSeen: testNow, Used: false,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateSession(ctx, repo.AttendanceSession{
		EventID: eventID, SessionTokenHash: "tok-orphan", CSRFTokenHash: "csrf-orphan",
		FirstSeen: testNow, SubmittedAt: &at, Used: true,
	}); err != nil {
		t.Fatal(err)
	}
	rows, total, err := s.ListUsedSessionsPage(ctx, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(rows) != 1 {
		t.Fatalf("total=%d rows=%d, want 1/1", total, len(rows))
	}
	r := rows[0]
	if r.StudentName != "Ana Cruz" || r.StudentNumber != "2026000002" || r.EventName != "Seed Event" {
		t.Fatalf("joined row = %+v", r)
	}
	if !r.Session.Used || r.Session.SubmittedAt == nil {
		t.Fatalf("session = %+v", r.Session)
	}
	// Page 2 is empty but the total stays.
	rows2, total2, err := s.ListUsedSessionsPage(ctx, 50, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows2) != 0 || total2 != 1 {
		t.Fatalf("page2 rows=%d total=%d", len(rows2), total2)
	}
}

func TestAuditPageFiltersBoundsAndDistinct(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	eventID := seedEventID(t, s)
	studentID := mustStudent(t, s, sampleStudent("2026000002", "Ana", "Cruz", "BSIT", "1-1"))
	day1 := time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)
	seed := []repo.AuditLog{
		{Timestamp: day1, Action: "admin_login", Result: "success", MetadataJSON: "{}"},
		{Timestamp: day2, Action: "admin_login", Result: "rejected", EventID: &eventID, MetadataJSON: "{}"},
		{Timestamp: day2.Add(time.Hour), Action: "report_exported", Result: "success", EventID: &eventID, StudentID: &studentID, MetadataJSON: "{}"},
	}
	for _, a := range seed {
		if _, err := s.AppendAudit(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	rows, total, err := s.SearchAuditPage(ctx, repo.AuditFilter{}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(rows) != 3 || rows[0].Action != "report_exported" {
		t.Fatalf("all: total=%d rows=%+v", total, rows)
	}
	// From inclusive, until exclusive: [day2, day2+1h) keeps only the middle row.
	rows, total, err = s.SearchAuditPage(ctx, repo.AuditFilter{From: &day2, UntilExclusive: &[]time.Time{day2.Add(time.Hour)}[0]}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(rows) != 1 || rows[0].Result != "rejected" {
		t.Fatalf("bounds: total=%d rows=%+v", total, rows)
	}
	rows, total, err = s.SearchAuditPage(ctx, repo.AuditFilter{Action: "admin_login", EventID: &eventID}, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || rows[0].Result != "rejected" {
		t.Fatalf("combined: total=%d rows=%+v", total, rows)
	}
	_, total, err = s.SearchAuditPage(ctx, repo.AuditFilter{StudentID: &studentID}, 50, 0)
	if err != nil || total != 1 {
		t.Fatalf("student filter: total=%d err=%v", total, err)
	}
	actions, err := s.DistinctAuditActions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(actions) != 2 || actions[0] != "admin_login" || actions[1] != "report_exported" {
		t.Fatalf("actions=%v", actions)
	}
	results, err := s.DistinctAuditResults(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 || results[0] != "rejected" || results[1] != "success" {
		t.Fatalf("results=%v", results)
	}
}

func TestAdminUsersPageSuperCountAndSessionDeletion(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	mk := func(username, role string) int64 {
		id, err := s.CreateAdminUser(ctx, repo.AdminUser{
			Username: username, PasswordHash: "h", FullName: username, Role: role, CreatedAt: testNow,
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	boss := mk("boss", "super_admin")
	mk("admin", "super_admin")
	mk("viewer1", "viewer")
	users, total, err := s.ListAdminUsersPage(ctx, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(users) != 2 || users[0].Username != "admin" {
		t.Fatalf("page: total=%d users=%+v", total, users)
	}
	n, err := s.CountActiveSuperAdmins(ctx)
	if err != nil || n != 2 {
		t.Fatalf("supers=%d err=%v, want 2", n, err)
	}
	// Deactivate one super through the update path; count drops.
	u, err := s.GetAdminUserByID(ctx, boss)
	if err != nil {
		t.Fatal(err)
	}
	u.Active = false
	if err := s.UpdateAdminUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	if n, _ = s.CountActiveSuperAdmins(ctx); n != 1 {
		t.Fatalf("supers after deactivate=%d, want 1", n)
	}
	// Session deletion: keep one, remove the rest of that user's.
	keep, err := s.CreateLoginSession(ctx, repo.LoginSession{
		TokenHash: "t1", CSRFTokenHash: "c1", AdminUserID: boss, ExpiresAt: testNow.Add(time.Hour), CreatedAt: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateLoginSession(ctx, repo.LoginSession{
		TokenHash: "t2", CSRFTokenHash: "c2", AdminUserID: boss, ExpiresAt: testNow.Add(time.Hour), CreatedAt: testNow,
	}); err != nil {
		t.Fatal(err)
	}
	deleted, err := s.DeleteLoginSessionsForUser(ctx, boss, keep)
	if err != nil || deleted != 1 {
		t.Fatalf("deleted=%d err=%v, want 1", deleted, err)
	}
	if _, err := s.GetLoginSessionByTokenHash(ctx, "t1", testNow); err != nil {
		t.Fatalf("kept session gone: %v", err)
	}
	if _, err := s.GetLoginSessionByTokenHash(ctx, "t2", testNow); err == nil {
		t.Fatal("deleted session still resolves")
	}
	deleted, err = s.DeleteLoginSessionsForUser(ctx, boss, 0)
	if err != nil || deleted != 1 {
		t.Fatalf("delete-all deleted=%d err=%v, want 1", deleted, err)
	}
}
