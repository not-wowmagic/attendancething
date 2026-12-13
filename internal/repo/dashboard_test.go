package repo_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net/url"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"attendancething/internal/db"
	"attendancething/internal/repo"
)

func mustEvent(t *testing.T, s *repo.Store, ev repo.Event) repo.Event {
	t.Helper()
	id, err := s.CreateEvent(context.Background(), ev)
	if err != nil {
		t.Fatal(err)
	}
	ev.ID = id
	return ev
}

func mustAttendance(t *testing.T, s *repo.Store, a repo.Attendance) {
	t.Helper()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = testNow
	}
	if a.UpdatedAt.IsZero() {
		a.UpdatedAt = testNow
	}
	if _, err := s.CreateAttendance(context.Background(), a); err != nil {
		t.Fatal(err)
	}
}

func TestDashboardDataSingleQueryAndValues(t *testing.T) {
	store, sqldb := newStore(t)
	ctx := context.Background()
	ana := mustStudent(t, store, sampleStudent("2026000001", "Ana", "Cruz", "BSIT", "1-1"))
	ben := mustStudent(t, store, sampleStudent("2026000002", "Ben", "Torres", "BSIT", "1-1"))
	cy := mustStudent(t, store, sampleStudent("2026000003", "Cy", "Reyes", "BSCS", "1-2"))
	ev := mustEvent(t, store, repo.Event{
		Name: "Seed Event", Venue: "Gym", EventDate: testNow,
		AttendanceOpen: testNow.Add(-time.Hour), EventStart: testNow.Add(-30 * time.Minute),
		LateAfter: testNow.Add(30 * time.Minute), AttendanceClose: testNow.Add(2 * time.Hour),
		CreatedAt: testNow, UpdatedAt: testNow,
	})
	for _, id := range []int64{ana, ben, cy} {
		if err := store.AddParticipant(ctx, ev.ID, id); err != nil {
			t.Fatal(err)
		}
	}
	mustAttendance(t, store, repo.Attendance{
		EventID: ev.ID, StudentID: ana, TimeIn: testNow.Add(-10 * time.Minute), Status: "present",
	})
	benOut := testNow.Add(20 * time.Minute)
	mustAttendance(t, store, repo.Attendance{
		EventID: ev.ID, StudentID: ben, TimeIn: testNow.Add(-5 * time.Minute), TimeOut: &benOut, Status: "late",
	})

	// A second handle counts driver queries: the dashboard aggregate must
	// issue exactly one statement regardless of rows returned.
	counting, queries := openCounting(t, sqldb)
	dash, err := repo.New(counting).DashboardData(ctx, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := queries.Load(); got != 1 {
		t.Fatalf("DashboardData issued %d queries, want exactly 1", got)
	}
	if dash.Expected != 3 || dash.Present != 1 || dash.Late != 1 {
		t.Fatalf("counts = expected %d present %d late %d, want 3/1/1", dash.Expected, dash.Present, dash.Late)
	}
	if dash.Checked() != 2 || dash.Remaining() != 1 {
		t.Fatalf("checked/remaining = %d/%d, want 2/1", dash.Checked(), dash.Remaining())
	}
	if dash.Rate() != 66.7 {
		t.Fatalf("rate = %v, want 66.7", dash.Rate())
	}
	if len(dash.Recent) != 2 || dash.Recent[0].Name != "Ben Torres" || dash.Recent[0].Status != "late" ||
		dash.Recent[0].Number != "2026000002" {
		t.Fatalf("recent = %+v, want Ben Torres/late first", dash.Recent)
	}
	if dash.Recent[0].TimeIn != testNow.Add(-5*time.Minute) {
		t.Fatalf("recent time = %v", dash.Recent[0].TimeIn)
	}
	if dash.Recent[0].TimeOut == nil || !dash.Recent[0].TimeOut.Equal(benOut) {
		t.Fatalf("recent time_out = %v, want %v", dash.Recent[0].TimeOut, benOut)
	}
	if dash.Recent[1].TimeOut != nil {
		t.Fatalf("unchecked-out recent time_out = %v, want nil", dash.Recent[1].TimeOut)
	}
	if len(dash.Groups) != 1 || dash.Groups[0] != (repo.DashboardGroup{Name: "BSIT", Count: 2}) {
		t.Fatalf("groups = %+v, want [BSIT 2]", dash.Groups)
	}
}

func TestDashboardRateMatchesPythonRoundHalfEven(t *testing.T) {
	cases := []struct {
		expected, checked int
		want              float64
	}{
		{16, 1, 6.2},  // Python round(6.25, 1) == 6.2 (half to even)
		{16, 5, 31.2}, // 31.25
		{16, 9, 56.2}, // 56.25
		{16, 13, 81.2},
		{2, 1, 50.0},
		{3, 2, 66.7},
		{16, 2, 12.5},
		{2000, 127, 6.3}, // Python round(6.35, 1) == 6.3 (binary below the tie)
		{2000, 3, 0.1},   // Python round(0.15, 1) == 0.1
		{0, 0, 0},
	}
	for _, c := range cases {
		d := repo.Dashboard{Expected: c.expected, Present: c.checked}
		if got := d.Rate(); got != c.want {
			t.Errorf("Rate(%d/%d) = %v, want %v", c.checked, c.expected, got, c.want)
		}
	}
	// Late counts as checked too.
	if got := (repo.Dashboard{Expected: 16, Present: 1, Late: 4}).Rate(); got != 31.2 {
		t.Errorf("Rate with late = %v, want 31.2", got)
	}
}

func TestDashboardDataZeroState(t *testing.T) {
	store, _ := newStore(t)
	ev := mustEvent(t, store, repo.Event{
		Name: "Empty", Venue: "Gym", EventDate: testNow,
		AttendanceOpen: testNow, EventStart: testNow, LateAfter: testNow, AttendanceClose: testNow,
	})
	dash, err := store.DashboardData(context.Background(), ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if dash.Expected != 0 || dash.Checked() != 0 || dash.Remaining() != 0 || dash.Rate() != 0 {
		t.Fatalf("zero dashboard = %+v", dash)
	}
	if len(dash.Recent) != 0 || len(dash.Groups) != 0 {
		t.Fatalf("zero dashboard rows = %+v / %+v", dash.Recent, dash.Groups)
	}
}

func TestDashboardRecentCapsAtTen(t *testing.T) {
	store, _ := newStore(t)
	ctx := context.Background()
	ev := mustEvent(t, store, repo.Event{
		Name: "Busy", Venue: "Gym", EventDate: testNow,
		AttendanceOpen: testNow, EventStart: testNow, LateAfter: testNow, AttendanceClose: testNow,
	})
	for i := 0; i < 12; i++ {
		id := mustStudent(t, store, sampleStudent(
			"20260001"+string(rune('0'+i/10))+string(rune('0'+i%10)),
			"Stu", "Dent", "BSIT", "1-1"))
		if err := store.AddParticipant(ctx, ev.ID, id); err != nil {
			t.Fatal(err)
		}
		mustAttendance(t, store, repo.Attendance{
			EventID: ev.ID, StudentID: id, TimeIn: testNow.Add(time.Duration(i) * time.Minute), Status: "present",
		})
	}
	dash, err := store.DashboardData(ctx, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if dash.Expected != 12 || dash.Present != 12 {
		t.Fatalf("counts = %+v", dash)
	}
	if len(dash.Recent) != 10 {
		t.Fatalf("recent rows = %d, want 10", len(dash.Recent))
	}
}

func TestListSwitchableEvents(t *testing.T) {
	store, _ := newStore(t)
	today := "2026-12-13"
	yesterday := testNow.AddDate(0, 0, -1)
	todayOpen := mustEvent(t, store, repo.Event{
		Name: "Today Active", Venue: "Gym", EventDate: testNow,
		AttendanceOpen: testNow, AttendanceClose: testNow.Add(time.Hour),
		CreatedAt: testNow, UpdatedAt: testNow,
	})
	todayClosed := mustEvent(t, store, repo.Event{
		Name: "Today Closed", Venue: "Gym", EventDate: testNow, Status: "closed",
		AttendanceOpen: testNow, AttendanceClose: testNow.Add(time.Hour),
		CreatedAt: testNow, UpdatedAt: testNow,
	})
	oldActive := mustEvent(t, store, repo.Event{
		Name: "Old Active", Venue: "Gym", EventDate: yesterday,
		AttendanceOpen: yesterday, AttendanceClose: yesterday.Add(time.Hour),
		CreatedAt: testNow, UpdatedAt: testNow,
	})
	oldClosed := mustEvent(t, store, repo.Event{
		Name: "Old Closed", Venue: "Gym", EventDate: yesterday, Status: "closed",
		AttendanceOpen: yesterday, AttendanceClose: yesterday.Add(time.Hour),
		CreatedAt: testNow, UpdatedAt: testNow,
	})
	got, err := store.ListSwitchableEvents(context.Background(), today)
	if err != nil {
		t.Fatal(err)
	}
	ids := map[int64]bool{}
	for _, ev := range got {
		ids[ev.ID] = true
	}
	for _, want := range []int64{todayOpen.ID, todayClosed.ID, oldActive.ID} {
		if !ids[want] {
			t.Errorf("switchable set missing event %d: %+v", want, got)
		}
	}
	if ids[oldClosed.ID] {
		t.Errorf("closed non-today event must not be switchable")
	}
	if len(got) != 3 {
		t.Fatalf("switchable events = %d, want 3", len(got))
	}
}

func TestStoreTxCommitAndRollback(t *testing.T) {
	store, _ := newStore(t)
	ctx := context.Background()
	ev := repo.Event{
		Name: "Tx", Venue: "Gym", EventDate: testNow,
		AttendanceOpen: testNow, AttendanceClose: testNow.Add(time.Hour),
		CreatedAt: testNow, UpdatedAt: testNow,
	}
	boom := errors.New("boom")
	err := store.Tx(ctx, func(tx *repo.Store) error {
		if _, err := tx.CreateEvent(ctx, ev); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Tx error = %v, want boom", err)
	}
	if events, err := store.ListEvents(ctx); err != nil || len(events) != 0 {
		t.Fatalf("rollback left events = %v (err %v)", events, err)
	}
	if err := store.Tx(ctx, func(tx *repo.Store) error {
		_, err := tx.CreateEvent(ctx, ev)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if events, err := store.ListEvents(ctx); err != nil || len(events) != 1 {
		t.Fatalf("commit events = %v (err %v), want 1", events, err)
	}
}

// countingConnector/Conn wrap the real driver so a test can count the
// statements a repository call issues without sqlmock or production hooks.
type countingConnector struct {
	drv   driver.Driver
	dsn   string
	count *atomic.Int64
}

func (c *countingConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.drv.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &countingConn{Conn: conn, count: c.count}, nil
}

func (c *countingConnector) Driver() driver.Driver { return c.drv }

type countingConn struct {
	driver.Conn
	count *atomic.Int64
}

func (c *countingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.count.Add(1)
	qc, ok := c.Conn.(driver.QueryerContext)
	if !ok {
		return nil, errors.New("driver connection does not implement QueryerContext")
	}
	return qc.QueryContext(ctx, query, args)
}

// openCounting opens a second handle on the same migrated DB through a
// counting connector, so queries made by a Store built over it are counted.
func openCounting(t *testing.T, sqldb *sql.DB) (*sql.DB, *atomic.Int64) {
	t.Helper()
	var dbPath string
	if err := sqldb.QueryRow("PRAGMA database_list").Scan(new(int), new(string), &dbPath); err != nil {
		t.Fatal(err)
	}
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(15000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(ON)")
	dsn := "file:" + filepath.ToSlash(dbPath) + "?" + q.Encode()
	base, err := sql.Open(db.DriverName, dsn)
	if err != nil {
		t.Fatal(err)
	}
	count := &atomic.Int64{}
	counting := sql.OpenDB(&countingConnector{drv: base.Driver(), dsn: dsn, count: count})
	t.Cleanup(func() {
		_ = counting.Close()
		_ = base.Close()
	})
	return counting, count
}

func TestExtendEnabledCodeWindowWidensOnly(t *testing.T) {
	store, _ := newStore(t)
	ctx := context.Background()
	ev := mustEvent(t, store, repo.Event{
		Name: "Window", Venue: "Gym", EventDate: testNow,
		AttendanceOpen: testNow.Add(-time.Hour), EventStart: testNow.Add(-time.Hour),
		LateAfter: testNow.Add(-time.Hour), AttendanceClose: testNow.Add(time.Hour),
		CreatedAt: testNow, UpdatedAt: testNow,
	})
	codeID, err := store.CreateEventCode(ctx, repo.EventCode{
		EventID: ev.ID, CodeHash: "digest",
		ValidFrom: testNow.Add(-time.Hour), ValidUntil: testNow.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	// A disabled code is never touched.
	disabledID, err := store.CreateEventCode(ctx, repo.EventCode{
		EventID: ev.ID, CodeHash: "disabled",
		ValidFrom: testNow.Add(-time.Hour), ValidUntil: testNow.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.DisableEventCode(ctx, disabledID); err != nil {
		t.Fatal(err)
	}
	widerOpen, widerClose := testNow.Add(-2*time.Hour), testNow.Add(3*time.Hour)
	n, err := store.ExtendEnabledCodeWindow(ctx, ev.ID, widerOpen, widerClose)
	if err != nil || n != 1 {
		t.Fatalf("extend rows = %d (err %v), want 1", n, err)
	}
	codes, err := store.ListEventCodes(ctx, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range codes {
		switch code.ID {
		case codeID:
			if !code.ValidFrom.Equal(widerOpen) || !code.ValidUntil.Equal(widerClose) {
				t.Fatalf("enabled code window = [%v, %v], want [%v, %v]", code.ValidFrom, code.ValidUntil, widerOpen, widerClose)
			}
		case disabledID:
			if !code.ValidFrom.Equal(testNow.Add(-time.Hour)) || !code.ValidUntil.Equal(testNow.Add(time.Hour)) {
				t.Fatalf("disabled code must not be widened: %+v", code)
			}
		}
	}
	// Shrinking never shortens.
	n, err = store.ExtendEnabledCodeWindow(ctx, ev.ID, testNow, testNow.Add(10*time.Minute))
	if err != nil || n != 0 {
		t.Fatalf("shrink rows = %d (err %v), want 0", n, err)
	}
	codes, err = store.ListEventCodes(ctx, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range codes {
		if code.ID == codeID && (!code.ValidFrom.Equal(widerOpen) || !code.ValidUntil.Equal(widerClose)) {
			t.Fatalf("shrink changed the window: %+v", code)
		}
	}
}
