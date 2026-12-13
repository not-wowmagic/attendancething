package repo_test

import (
	"context"
	"testing"
	"time"

	"attendancething/internal/repo"
)

// bulkFixture seeds: enrolled BSIT/1/1-1 active, two more BSIT/1/1-1
// (one active, one inactive), BSIT/2/1-2 active, BSCS/1/1-2 active, and an
// inactive-only BSN student. Event has the first student enrolled.
func bulkFixture(t *testing.T, s *repo.Store) (eventID int64, enrolled int64) {
	t.Helper()
	ctx := context.Background()
	day := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	eventID, err := s.CreateEvent(ctx, sampleEvent("Bulk", day))
	if err != nil {
		t.Fatal(err)
	}
	mk := func(number, program, year, section, status string) int64 {
		st := sampleStudent(number, "F"+number, "L"+number, program, section)
		st.YearLevel = year
		st.Status = status
		return mustStudent(t, s, st)
	}
	enrolled = mk("B0001", "BSIT", "1", "1-1", "active")
	mk("B0002", "BSIT", "1", "1-1", "active")
	mk("B0003", "BSIT", "1", "1-1", "inactive")
	mk("B0004", "BSIT", "2", "1-2", "active")
	mk("B0005", "BSCS", "1", "1-2", "active")
	mk("B0006", "BSN", "1", "1-1", "inactive")
	if err := s.AddParticipant(ctx, eventID, enrolled); err != nil {
		t.Fatal(err)
	}
	return eventID, enrolled
}

func TestBulkPreviewCountsAndBreakdown(t *testing.T) {
	s, _ := newStore(t)
	eventID, _ := bulkFixture(t, s)
	ctx := context.Background()

	pv, err := s.BulkPreviewCounts(ctx, eventID, repo.BulkCriteria{Program: "BSIT"})
	if err != nil {
		t.Fatal(err)
	}
	if pv.Matched != 3 || pv.AlreadyAssigned != 1 || pv.ToAdd != 2 {
		t.Fatalf("BSIT preview = %+v, want matched 3 already 1 to-add 2 (inactive excluded)", pv)
	}
	if len(pv.ByProgram) != 1 || pv.ByProgram[0] != (repo.BulkBreakdownRow{Value: "BSIT", Matched: 3, AlreadyAssigned: 1, ToAdd: 2}) {
		t.Fatalf("ByProgram = %+v", pv.ByProgram)
	}
	wantYear := []repo.BulkBreakdownRow{
		{Value: "1", Matched: 2, AlreadyAssigned: 1, ToAdd: 1},
		{Value: "2", Matched: 1, AlreadyAssigned: 0, ToAdd: 1},
	}
	if len(pv.ByYearLevel) != 2 || pv.ByYearLevel[0] != wantYear[0] || pv.ByYearLevel[1] != wantYear[1] {
		t.Fatalf("ByYearLevel = %+v", pv.ByYearLevel)
	}

	// AND combination: BSIT + year 1.
	pv, err = s.BulkPreviewCounts(ctx, eventID, repo.BulkCriteria{Program: "BSIT", YearLevel: "1"})
	if err != nil {
		t.Fatal(err)
	}
	if pv.Matched != 2 || pv.AlreadyAssigned != 1 || pv.ToAdd != 1 {
		t.Fatalf("AND preview = %+v, want 2/1/1", pv)
	}

	// Whole-roster overrides criteria entirely.
	pv, err = s.BulkPreviewCounts(ctx, eventID, repo.BulkCriteria{Program: "BSCS", WholeRoster: true})
	if err != nil {
		t.Fatal(err)
	}
	if pv.Matched != 4 || pv.AlreadyAssigned != 1 || pv.ToAdd != 3 {
		t.Fatalf("whole-roster preview = %+v, want 4/1/3", pv)
	}

	if (repo.BulkCriteria{}).Valid() {
		t.Fatal("empty criteria must be invalid")
	}
	if !(repo.BulkCriteria{Section: "1-1"}).Valid() || !(repo.BulkCriteria{WholeRoster: true}).Valid() {
		t.Fatal("one criterion or whole-roster must be valid")
	}
	// Preview mutated nothing.
	ids, err := s.ListParticipantIDs(ctx, eventID)
	if err != nil || len(ids) != 1 {
		t.Fatalf("participants after previews = %v err %v, want 1", ids, err)
	}
}

func TestBulkApplyIdempotentCounts(t *testing.T) {
	s, _ := newStore(t)
	eventID, _ := bulkFixture(t, s)
	ctx := context.Background()
	c := repo.BulkCriteria{Program: "BSIT"}

	pv, err := s.BulkPreviewCounts(ctx, eventID, c)
	if err != nil {
		t.Fatal(err)
	}
	var added, skipped int64
	err = s.Tx(ctx, func(tx *repo.Store) error {
		a, sk, err := tx.ApplyBulkAssign(ctx, eventID, c)
		added, skipped = a, sk
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if added != int64(pv.ToAdd) || skipped != int64(pv.AlreadyAssigned) {
		t.Fatalf("apply added=%d skipped=%d, preview to-add=%d already=%d (must agree)",
			added, skipped, pv.ToAdd, pv.AlreadyAssigned)
	}
	// Re-run adds none extra (idempotent).
	added2, skipped2, err := s.ApplyBulkAssign(ctx, eventID, c)
	if err != nil {
		t.Fatal(err)
	}
	if added2 != 0 || skipped2 != 3 {
		t.Fatalf("re-run added=%d skipped=%d, want 0/3", added2, skipped2)
	}
	ids, err := s.ListParticipantIDs(ctx, eventID)
	if err != nil || len(ids) != 3 {
		t.Fatalf("participants = %v, want 3 (inactive B0003/B0006 excluded)", ids)
	}
}

func TestDistinctBulkOptionsActiveOnly(t *testing.T) {
	s, _ := newStore(t)
	bulkFixture(t, s)
	programs, years, sections, err := s.DistinctBulkOptions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// BSN is inactive-only → absent; blanks excluded.
	if len(programs) != 2 || programs[0] != "BSCS" || programs[1] != "BSIT" {
		t.Fatalf("programs = %v", programs)
	}
	if len(years) != 2 || years[0] != "1" || years[1] != "2" {
		t.Fatalf("years = %v", years)
	}
	if len(sections) != 2 || sections[0] != "1-1" || sections[1] != "1-2" {
		t.Fatalf("sections = %v", sections)
	}
}

func TestListEventParticipantsPageCheckedInFlag(t *testing.T) {
	s, _ := newStore(t)
	eventID, _ := bulkFixture(t, s)
	ctx := context.Background()
	// Enroll everyone active, record([attendance] for the first student.
	if _, _, err := s.ApplyBulkAssign(ctx, eventID, repo.BulkCriteria{WholeRoster: true}); err != nil {
		t.Fatal(err)
	}
	ids, _ := s.ListParticipantIDs(ctx, eventID)
	if _, err := s.CreateAttendance(ctx, repo.Attendance{
		EventID: eventID, StudentID: ids[0], TimeIn: testNow, Status: "present",
		CreatedAt: testNow, UpdatedAt: testNow,
	}); err != nil {
		t.Fatal(err)
	}
	page, total, err := s.ListEventParticipantsPage(ctx, eventID, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 4 || len(page) != 2 {
		t.Fatalf("page len=%d total=%d, want 2/4", len(page), total)
	}
	checked := 0
	for _, r := range page {
		if r.CheckedIn {
			checked++
		}
	}
	page2, _, err := s.ListEventParticipantsPage(ctx, eventID, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range page2 {
		if r.CheckedIn {
			checked++
		}
	}
	if checked != 1 {
		t.Fatalf("checked-in flags across pages = %d, want 1", checked)
	}
}

func TestBackupRecordGetAndPage(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	adminID, err := s.CreateAdminUser(ctx, repo.AdminUser{
		Username: "bk-admin", PasswordHash: "h", FullName: "B", Role: "super_admin",
		Active: true, CreatedAt: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for i, name := range []string{"backups/2026-01-01/000000.db", "backups/2026-01-02/000000.db", "backups/2026-01-03/000000.db"} {
		id, err := s.CreateBackupRecord(ctx, repo.BackupRecord{
			Filename: name, CreatedAt: testNow.Add(time.Duration(i) * time.Hour),
			CreatedBy: &adminID, Reason: "manual",
		})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	got, err := s.GetBackupRecord(ctx, ids[1])
	if err != nil || got.Filename != "backups/2026-01-02/000000.db" || got.Reason != "manual" {
		t.Fatalf("GetBackupRecord = %+v err %v", got, err)
	}
	if _, err := s.GetBackupRecord(ctx, 9999); err == nil {
		t.Fatal("missing backup record must error (sql.ErrNoRows)")
	}
	page, total, err := s.ListBackupRecordsPage(ctx, 2, 0)
	if err != nil || total != 3 || len(page) != 2 || page[0].ID != ids[2] {
		t.Fatalf("page1 = %v total %d err %v, want newest first", page, total, err)
	}
	page, total, err = s.ListBackupRecordsPage(ctx, 2, 2)
	if err != nil || total != 3 || len(page) != 1 || page[0].ID != ids[0] {
		t.Fatalf("page2 = %v total %d err %v", page, total, err)
	}
	// Defaults: limit<=0 → 50, offset<0 → 0.
	page, _, err = s.ListBackupRecordsPage(ctx, 0, -5)
	if err != nil || len(page) != 3 {
		t.Fatalf("default page = %v err %v", page, err)
	}
}

func TestPrunePreviewCountsClosedDBError(t *testing.T) {
	s, sqldb := newStore(t)
	_ = sqldb.Close()
	if _, err := s.PrunePreviewCounts(context.Background(), testNow, 30); err == nil {
		t.Fatal("closed DB must error, not return zero counts")
	}
	if _, _, _, err := s.DistinctBulkOptions(context.Background()); err == nil {
		t.Fatal("closed DB options must error")
	}
}

func TestPrunePreviewCountsBoundaries(t *testing.T) {
	s, sqldb := newStore(t)
	_ = sqldb
	ctx := context.Background()
	day := time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)
	eventID, err := s.CreateEvent(ctx, sampleEvent("Prune", day))
	if err != nil {
		t.Fatal(err)
	}
	adminID, err := s.CreateAdminUser(ctx, repo.AdminUser{
		Username: "prune-admin", PasswordHash: "h", FullName: "P", Role: "super_admin",
		Active: true, CreatedAt: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	now := testNow // 2026-12-13 08:00 UTC; retention 30d → cutoff 2026-11-13 08:00
	cutoff := now.AddDate(0, 0, -30)
	// Failed attempts: cutoff-1s counts, exactly cutoff does not (strict <).
	for _, at := range []time.Time{cutoff.Add(-time.Second), cutoff, now} {
		if err := s.RecordFailedAttempt(ctx, repo.FailedAttempt{
			EventID: eventID, StudentNumber: "X", SessionHash: "h", IPAddress: "1.2.3.4", AttemptedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// Device sessions (Python rowcount semantics): old with IP counts; old
	// but already blank ALSO counts (Python's UPDATE touches it); exactly
	// cutoff does not.
	mkSess := func(firstSeen time.Time, ip, ua string) {
		if _, err := s.CreateSession(ctx, repo.AttendanceSession{
			EventID: eventID, SessionTokenHash: "tok-" + ip + firstSeen.Format("150405"),
			CSRFTokenHash: "c", IPAddress: ip, UserAgentHash: ua, FirstSeen: firstSeen,
		}); err != nil {
			t.Fatal(err)
		}
	}
	mkSess(cutoff.Add(-time.Second), "1.2.3.4", "ua")
	mkSess(cutoff.Add(-time.Hour), "", "")
	mkSess(cutoff, "1.2.3.4", "ua")
	// Login sessions: expires < now counts; == now and future do not.
	for _, exp := range []time.Time{now.Add(-time.Second), now, now.Add(time.Hour)} {
		if _, err := s.CreateLoginSession(ctx, repo.LoginSession{
			TokenHash: "lh" + exp.Format("150405"), CSRFTokenHash: "c",
			AdminUserID: adminID, ExpiresAt: exp, CreatedAt: cutoff,
		}); err != nil {
			t.Fatal(err)
		}
	}
	pv, err := s.PrunePreviewCounts(ctx, now, 30)
	if err != nil {
		t.Fatal(err)
	}
	if !pv.Cutoff.Equal(cutoff) {
		t.Fatalf("cutoff = %v, want %v", pv.Cutoff, cutoff)
	}
	if pv.FailedAttempts != 1 || pv.SessionsToScrub != 2 || pv.ExpiredLoginSessions != 1 {
		t.Fatalf("prune preview = %+v, want 1/2/1 (strict-< boundaries; Python counts already-blank old sessions too)", pv)
	}
	// Nothing old → zeros.
	pv, err = s.PrunePreviewCounts(ctx, cutoff, 30)
	if err != nil {
		t.Fatal(err)
	}
	// At cutoff instant with 30d retention: cutoff' = cutoff-30d; the seeded
	// rows are all >= cutoff-... failed attempt at cutoff-1s is after cutoff'.
	if pv.FailedAttempts != 0 || pv.SessionsToScrub != 0 || pv.ExpiredLoginSessions != 0 {
		t.Fatalf("early-now preview = %+v, want zeros", pv)
	}
}
