package fixture_test

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/db"
	"attendancething/internal/fixture"
)

var fixtureNow = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)

func build(t *testing.T, opt fixture.Options) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "seed.db")
	if opt.Now.IsZero() {
		opt.Now = fixtureNow
	}
	if err := fixture.Build(path, opt); err != nil {
		t.Fatal(err)
	}
	sqldb, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqldb.Close() })
	return sqldb
}

func count(t *testing.T, sqldb *sql.DB, query string) int {
	t.Helper()
	var n int
	if err := sqldb.QueryRow(query).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestBuildProducesVersionlessPythonShape is the contract the migration tests
// rely on: the captured Python DDL (11 tables, no schema_version) plus demo
// rows, so opening it exercises the "stamp v1" path.
func TestBuildProducesVersionlessPythonShape(t *testing.T) {
	sqldb := build(t, fixture.Options{})
	if got := count(t, sqldb, "SELECT COUNT(*) FROM sqlite_master WHERE type='table'"); got != 11 {
		t.Errorf("tables = %d, want the 11 Python tables", got)
	}
	if got := count(t, sqldb, "SELECT COUNT(*) FROM sqlite_master WHERE name='schema_version'"); got != 0 {
		t.Error("fixture must not carry a schema_version table")
	}
	for table, want := range map[string]int{
		"admin_users": 4, "students": 3, "events": 1, "event_participants": 2,
		"event_codes": 1, "attendance": 0, "audit_logs": 1, "backups": 1,
	} {
		if got := count(t, sqldb, "SELECT COUNT(*) FROM "+table); got != want {
			t.Errorf("%s rows = %d, want %d", table, got, want)
		}
	}
}

func TestBuildWindowsAndNoEvent(t *testing.T) {
	want := map[string]struct {
		open, start, late, closeAgo time.Duration
	}{
		"open":     {-30 * time.Minute, -10 * time.Minute, 10 * time.Minute, time.Hour},
		"late":     {-2 * time.Hour, -time.Hour, -5 * time.Minute, time.Hour},
		"upcoming": {30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour},
		"closed":   {-3 * time.Hour, -2 * time.Hour, -time.Hour, -time.Minute},
	}
	for window, offsets := range want {
		sqldb := build(t, fixture.Options{Window: window})
		var open, start, late, closeAt string
		if err := sqldb.QueryRow("SELECT attendance_open, event_start, late_after, attendance_close FROM events").
			Scan(&open, &start, &late, &closeAt); err != nil {
			t.Fatalf("%s: %v", window, err)
		}
		for label, cell := range map[string]struct {
			text string
			off  time.Duration
		}{"open": {open, offsets.open}, "start": {start, offsets.start}, "late": {late, offsets.late}, "close": {closeAt, offsets.closeAgo}} {
			got, err := db.ParseTime(cell.text)
			if err != nil {
				t.Fatalf("%s %s: %v", window, label, err)
			}
			if wantAt := fixtureNow.Add(cell.off); !got.Equal(wantAt) {
				t.Errorf("%s %s = %s, want %s", window, label, got, wantAt)
			}
		}
	}

	sqldb := build(t, fixture.Options{Window: "none"})
	if got := count(t, sqldb, "SELECT COUNT(*) FROM events"); got != 0 {
		t.Errorf("window=none events = %d, want 0", got)
	}
}

// TestBuildUsedSessionState pins the dashboard/screenshot state: one used
// device session holding the harness cookies and Ana's recorded attendance.
func TestBuildUsedSessionState(t *testing.T) {
	sqldb := build(t, fixture.Options{UsedSession: true})
	if got := count(t, sqldb, "SELECT COUNT(*) FROM attendance WHERE status='present'"); got != 1 {
		t.Errorf("attendance rows = %d, want Ana's one", got)
	}
	var tokenHash, csrfHash string
	var used bool
	if err := sqldb.QueryRow("SELECT session_token_hash, csrf_token_hash, used FROM attendance_sessions").
		Scan(&tokenHash, &csrfHash, &used); err != nil {
		t.Fatal(err)
	}
	if !used || tokenHash != auth.Digest(fixture.UsedToken) || csrfHash != auth.Digest(fixture.UsedCSRF) {
		t.Errorf("used session = used:%v token:%q csrf:%q", used, tokenHash, csrfHash)
	}
}

// TestStoredPythonHashesVerify proves the embedded PHC strings are Python's
// argon2id output, not a Go round trip.
func TestStoredPythonHashesVerify(t *testing.T) {
	sqldb := build(t, fixture.Options{})
	var pinHash string
	if err := sqldb.QueryRow("SELECT attendance_pin_hash FROM students WHERE student_number = '2026000001'").Scan(&pinHash); err != nil {
		t.Fatal(err)
	}
	if !auth.VerifyPassword(pinHash, "582193") {
		t.Fatal("embedded Python PIN hash does not verify")
	}
	if auth.VerifyPassword(pinHash, "000000") {
		t.Fatal("wrong PIN verified against the embedded Python hash")
	}
	var adminHash string
	if err := sqldb.QueryRow("SELECT password_hash FROM admin_users WHERE username = 'admin'").Scan(&adminHash); err != nil {
		t.Fatal(err)
	}
	if !auth.VerifyPassword(adminHash, fixture.AdminPassword) {
		t.Fatal("embedded Python admin hash does not verify")
	}
}
