package http

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/config"
	"attendancething/internal/db"
	"attendancething/internal/fixture"
	"attendancething/internal/migrate"
	"attendancething/internal/repo"
	"attendancething/web"
)

// Storage evidence (§4 items 43-44): Go MUST verify codes and PINs exactly
// as Python stored them, so a Python-created DB keeps working after
// migration. The fixture is internal/fixture: the captured Python DDL plus
// Python-generated argon2 PHC strings, built fresh per test (PR-16 replaced
// the PR-03 Python generator and its skip path).
//
// Python stores:
//   - event_codes.code_hash = hashlib.sha256(code).hexdigest() of the
//     TRIMMED code (app/main.py:242-255 → app/security.py:30-31);
//   - students.attendance_pin_hash = argon2id PHC via PasswordHasher
//     (t=2,m=19456,p=1) (app/main.py:340 → app/security.py:16-20).
const (
	fixtureGabrielPIN = "582193" // internal/fixture students row 1
	fixtureEventCode  = "741926" // internal/fixture demo event code
)

func openFixtureCopy(t *testing.T) (*sql.DB, *repo.Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture-copy.db")
	if err := fixture.Build(path, fixture.Options{}); err != nil {
		t.Fatal(err)
	}
	sqldb, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqldb.Close() })
	if err := migrate.Apply(context.Background(), sqldb); err != nil {
		t.Fatal(err)
	}
	return sqldb, repo.New(sqldb), path
}

func fixtureServer(t *testing.T, sqldb *sql.DB, store *repo.Store) *Server {
	t.Helper()
	tmpl, err := web.Templates()
	if err != nil {
		t.Fatal(err)
	}
	loginTmpl, err := web.LoginTemplates()
	if err != nil {
		t.Fatal(err)
	}
	attTmpl, err := web.AttendanceTemplates()
	if err != nil {
		t.Fatal(err)
	}
	resultTmpl, err := web.ResultTemplates()
	if err != nil {
		t.Fatal(err)
	}
	// internal/fixture stamps event_date in Asia/Manila (the app default),
	// so the server must use the same zone for "today".
	loc, err := time.LoadLocation("Asia/Manila")
	if err != nil {
		t.Fatal(err)
	}
	s := New(config.Config{Location: loc}, web.StaticFS(), tmpl, loginTmpl, attTmpl, resultTmpl,
		testAdminTemplates(t), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), store)
	s.now = time.Now // the fixture's window is relative to real "now"
	return s
}

func TestPythonStoredPINAndCodeVerifyAfterMigration(t *testing.T) {
	sqldb, store, _ := openFixtureCopy(t)
	ctx := context.Background()
	s := fixtureServer(t, sqldb, store)
	now := s.now()

	// 1. Python's event code storage matches what Go verifies.
	// The fixture's event_date is today in Asia/Manila (the app default);
	// pick the single active event instead of recomputing it.
	events, err := store.ListEvents(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 {
		t.Fatal("fixture has no event; internal/fixture builds one with window=open")
	}
	ev := events[0]
	if ev.Status != "active" {
		t.Fatalf("fixture event status = %q, want active", ev.Status)
	}
	codes, err := store.ListEventCodes(ctx, ev.ID)
	if err != nil || len(codes) == 0 {
		t.Fatalf("fixture codes = %v, %v", codes, err)
	}
	stored := codes[0].CodeHash
	if len(stored) != 64 || stored != auth.Digest(fixtureEventCode) {
		t.Fatalf("Python code_hash = %q, want sha256(%q)", stored, fixtureEventCode)
	}
	ok, err := s.verifyEventCode(ctx, &ev, now, fixtureEventCode)
	if err != nil || !ok {
		t.Fatalf("Go verify of Python-seeded code = %v, %v, want true", ok, err)
	}
	if ok, _ := s.verifyEventCode(ctx, &ev, now, "000000"); ok {
		t.Fatal("wrong code must not verify against a Python-seeded DB")
	}

	// 2. Python's student PIN hash verifies through internal/auth.
	students, err := store.ListActiveStudents(ctx)
	if err != nil || len(students) == 0 {
		t.Fatalf("students = %v, %v", students, err)
	}
	var gabriel repo.Student
	for _, st := range students {
		if st.FirstName == "Gabriel" && st.LastName == "Wong" {
			gabriel = st
		}
	}
	if gabriel.ID == 0 {
		t.Fatalf("fixture Gabriel missing from %+v", students)
	}
	if !auth.VerifyPassword(gabriel.AttendancePINHash, fixtureGabrielPIN) {
		t.Fatalf("Go could not verify Python-stored PIN hash %q", gabriel.AttendancePINHash)
	}
	if auth.VerifyPassword(gabriel.AttendancePINHash, "999999") {
		t.Fatal("wrong PIN verified against a Python-stored hash")
	}

	// 3. The whole public flow works end to end on the migrated Python DB.
	rec := getPublic(s, "/")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Seed Event") {
		t.Fatalf("GET / on fixture = %d %.300q", rec.Code, rec.Body.String())
	}
	session, csrf := publicCookies(t, rec)
	values := url.Values{
		"first_name": {"Gabriel"}, "last_name": {"Wong"}, "section": {"1-1"},
		"csrf": {csrf.Value}, "attendance_pin": {fixtureGabrielPIN},
		"event_code": {fixtureEventCode},
	}
	post := postForm(s, "/attendance", values, session, csrf)
	if post.Code != 200 || !strings.Contains(post.Body.String(), "Attendance recorded") {
		t.Fatalf("POST on fixture = %d %.300q", post.Code, post.Body.String())
	}
	if _, err := store.GetAttendance(ctx, ev.ID, gabriel.ID); err != nil {
		t.Fatalf("attendance not recorded on migrated Python DB: %v", err)
	}
}

// TestDisabledPythonCodeNoLongerVerifies: rotation invalidation is a data
// behavior (disabled row), proven at the handler against a migrated DB.
func TestDisabledPythonCodeNoLongerVerifies(t *testing.T) {
	sqldb, store, _ := openFixtureCopy(t)
	ctx := context.Background()
	s := fixtureServer(t, sqldb, store)
	now := s.now()
	events, err := store.ListEvents(ctx)
	if err != nil || len(events) == 0 {
		t.Fatalf("events = %v, %v", events, err)
	}
	ev := events[0]
	codes, err := store.ListEventCodes(ctx, ev.ID)
	if err != nil || len(codes) == 0 {
		t.Fatal(err)
	}
	if err := store.DisableEventCode(ctx, codes[0].ID); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.verifyEventCode(ctx, &ev, now, fixtureEventCode); ok || err != nil {
		t.Fatalf("disabled Python code still verifies: ok=%v err=%v", ok, err)
	}
}
