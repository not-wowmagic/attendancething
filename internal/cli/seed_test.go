package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"fmt"
	"io"
	"log/slog"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/config"
	"attendancething/internal/db"
	apphttp "attendancething/internal/http"
	"attendancething/internal/repo"
	"attendancething/web"
)

// The 1,000-student seed costs ~1,000 argon2 hashes, so the suite
// seeds once into a temp dir (sync.Once) and shares the fixture;
// tests that mutate state work on VACUUM copies.
type seedFixture struct {
	root     string
	dbPath   string
	pinsPath string
	stdout   string
	stderr   string
}

var (
	seedFixtureOnce sync.Once
	seedFix         *seedFixture
	seedFixErr      error
)

func seededFixture(t *testing.T) *seedFixture {
	t.Helper()
	seedFixtureOnce.Do(func() {
		_ = os.Setenv("ATTENDANCE_TIMEZONE", "UTC")
		root, err := os.MkdirTemp("", "attendancething-seed-*")
		if err != nil {
			seedFixErr = err
			return
		}
		dbPath := filepath.Join(root, "data", "attendance.db")
		var stdout, stderr bytes.Buffer
		code := Run([]string{"seed", "--db", dbPath}, &stdout, &stderr)
		seedFix = &seedFixture{
			root:     root,
			dbPath:   dbPath,
			pinsPath: filepath.Join(root, "data", "demo_pins.csv"),
			stdout:   stdout.String(),
			stderr:   stderr.String(),
		}
		if code != 0 {
			seedFixErr = fmt.Errorf("seed run = %d stderr %q", code, stderr.String())
		}
	})
	if seedFixErr != nil {
		t.Fatal(seedFixErr)
	}
	return seedFix
}

func openFixtureStore(t *testing.T, dbPath string) (*sql.DB, *repo.Store) {
	t.Helper()
	sqldb, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqldb.Close() })
	return sqldb, repo.New(sqldb)
}

func readPINFile(t *testing.T, path string) (header []string, pins map[string]string, order []string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r := csv.NewReader(f)
	rows, err := r.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 {
		t.Fatal("PIN file is empty")
	}
	pins = map[string]string{}
	for _, row := range rows[1:] {
		if len(row) != 2 {
			t.Fatalf("PIN row = %v, want 2 columns", row)
		}
		pins[row[0]] = row[1]
		order = append(order, row[0])
	}
	return rows[0], pins, order
}

func TestSeedFreshCountsPINFileAndNoPINLeak(t *testing.T) {
	fx := seededFixture(t)
	ctx := context.Background()

	// Stdout summary + Python parity lines.
	for _, want := range []string{
		"seed complete: students=1000 generated=1000 demo_event_created=true pre_attended=120 historical_events_created=9",
		"Seed complete: admin / ChangeMeNow!2026, event code 741926",
		"Demo student PINs: " + fx.pinsPath,
	} {
		if !strings.Contains(fx.stdout, want) {
			t.Errorf("seed stdout missing %q:\n%s", want, fx.stdout)
		}
	}

	_, store := openFixtureStore(t, fx.dbPath)
	if n, err := store.CountStudents(ctx); err != nil || n != 1000 {
		t.Fatalf("students = %d err %v, want 1000", n, err)
	}
	admin, err := store.GetAdminUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if admin.Role != "super_admin" || admin.FullName != "Demo Super Admin" || !admin.Active {
		t.Fatalf("admin = %+v", admin)
	}
	if !auth.VerifyPassword(admin.PasswordHash, "ChangeMeNow!2026") {
		t.Fatal("demo admin password does not verify")
	}

	events, err := store.ListEvents(ctx)
	if err != nil || len(events) != 10 {
		t.Fatalf("events = %d err %v, want 10 (1 demo + 9 historical)", len(events), err)
	}
	var demo *repo.Event
	historical := 0
	for i := range events {
		switch {
		case events[i].Name == "Demo General Assembly":
			demo = &events[i]
		case strings.HasPrefix(events[i].Name, "Demo Event "):
			historical++
			if events[i].Status != "closed" || events[i].Venue != "Campus Hall" {
				t.Errorf("historical %q = %+v", events[i].Name, events[i])
			}
			// Python quirk: close keeps the :45 minute (09:45).
			if got := events[i].AttendanceClose.Format("15:04:05"); got != "09:45:00" {
				t.Errorf("%s close = %s, want 09:45:00 (Python replace(hour=9) quirk)", events[i].Name, got)
			}
		}
	}
	if demo == nil || historical != 9 {
		t.Fatalf("demo found=%v historical=%d", demo != nil, historical)
	}
	if demo.Venue != "University Gymnasium" || demo.Status != "active" {
		t.Fatalf("demo event = %+v", demo)
	}
	if got := demo.AttendanceOpen.Format("15:04:05"); got != "07:45:00" {
		t.Errorf("demo open = %s, want 07:45:00", got)
	}
	if got := demo.AttendanceClose.Format("15:04:05"); got != "23:59:00" {
		t.Errorf("demo close = %s, want 23:59:00", got)
	}
	codes, err := store.ListEventCodes(ctx, demo.ID)
	if err != nil || len(codes) != 1 {
		t.Fatalf("demo codes = %d err %v, want 1", len(codes), err)
	}
	if codes[0].CodeHash != auth.Digest("741926") || !codes[0].Enabled {
		t.Fatalf("demo code row = %+v (want digest of 741926, enabled)", codes[0])
	}
	participants, err := store.ListParticipantIDs(ctx, demo.ID)
	if err != nil || len(participants) != 1000 {
		t.Fatalf("participants = %d err %v, want 1000", len(participants), err)
	}
	if n, err := store.CountAttendanceByStatus(ctx, demo.ID, "present"); err != nil || n != 120 {
		t.Fatalf("pre-attended = %d err %v, want 120", n, err)
	}

	// Student generation shape (Python formulas).
	for number, want := range map[string]repo.Student{
		"2026000001": {FirstName: "Student1", LastName: "Demo0001", Program: "BSIT", YearLevel: "1", Section: "1-1"},
		"2026000015": {FirstName: "Student15", LastName: "Demo0015", Program: "BSIS", YearLevel: "3", Section: "1-15"},
		"2026000016": {FirstName: "Student16", LastName: "Demo0016", Program: "BSCpE", YearLevel: "4", Section: "1-1"},
	} {
		st, err := store.GetStudentByNumber(ctx, number)
		if err != nil {
			t.Fatalf("%s: %v", number, err)
		}
		if st.FirstName != want.FirstName || st.LastName != want.LastName || st.Program != want.Program || st.YearLevel != want.YearLevel || st.Section != want.Section {
			t.Errorf("%s = %+v, want %+v", number, st, want)
		}
	}

	// PIN file: header + exactly 1,000 six-digit PINs, and no PIN value
	// appears in stdout or the structured logs on stderr.
	header, pins, order := readPINFile(t, fx.pinsPath)
	if len(header) != 2 || header[0] != "student_number" || header[1] != "pin" {
		t.Fatalf("PIN header = %v", header)
	}
	if len(pins) != 1000 || len(order) != 1000 {
		t.Fatalf("PIN rows = %d unique %d, want 1000", len(order), len(pins))
	}
	sixDigits := regexp.MustCompile(`^[0-9]{6}$`)
	for number, pin := range pins {
		if !sixDigits.MatchString(pin) {
			t.Fatalf("PIN for %s is not six digits", number)
		}
		if strings.Contains(fx.stdout, pin) || strings.Contains(fx.stderr, pin) {
			t.Fatalf("PIN for %s leaked into stdout/stderr", number)
		}
	}
	raw, err := os.ReadFile(fx.pinsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "student_number,pin\r\n") {
		t.Fatalf("PIN file must use Python csv CRLF dialect, prefix %.40q", string(raw))
	}
}

func TestSeedRerunIsIdempotent(t *testing.T) {
	fx := seededFixture(t)
	before, err := os.ReadFile(fx.pinsPath)
	if err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := runCLI("seed", "--db", fx.dbPath)
	if code != 0 {
		t.Fatalf("rerun = %d stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "students=1000 generated=0 demo_event_created=false pre_attended=0 historical_events_created=0") {
		t.Fatalf("rerun stdout = %q", stdout)
	}
	after, err := os.ReadFile(fx.pinsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("rerun must not append to the PIN file")
	}
	_, store := openFixtureStore(t, fx.dbPath)
	ctx := context.Background()
	if n, _ := store.CountStudents(ctx); n != 1000 {
		t.Fatalf("students after rerun = %d, want 1000", n)
	}
	events, _ := store.ListEvents(ctx)
	if len(events) != 10 {
		t.Fatalf("events after rerun = %d, want 10", len(events))
	}
}

// copySeededDB VACUUM-copies the shared fixture so mutation tests
// never touch it.
func copySeededDB(t *testing.T, fx *seedFixture) string {
	t.Helper()
	dest := filepath.Join(t.TempDir(), "data", "attendance.db")
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		t.Fatal(err)
	}
	src, err := db.Open(fx.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if err := repo.New(src).VacuumInto(context.Background(), dest); err != nil {
		t.Fatal(err)
	}
	return dest
}

// widenDemoWindow re-targets the demo event at the real clock so the
// in-process server (real time.Now) sees an open form regardless of
// when the suite runs; the seed window itself is pinned by the counts
// test above.
func widenDemoWindow(t *testing.T, dbPath string) {
	t.Helper()
	sqldb, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()
	now := time.Now().UTC().Truncate(time.Second)
	ctx := context.Background()
	if _, err := sqldb.ExecContext(ctx, `UPDATE events SET event_date=?, attendance_open=?, event_start=?, late_after=?, attendance_close=?
		WHERE name='Demo General Assembly'`,
		db.FormatDate(now), db.FormatTime(now.Add(-time.Hour)), db.FormatTime(now.Add(-30*time.Minute)),
		db.FormatTime(now.Add(30*time.Minute)), db.FormatTime(now.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	if _, err := sqldb.ExecContext(ctx, `UPDATE event_codes SET valid_from=?, valid_until=?, enabled=1
		WHERE event_id=(SELECT id FROM events WHERE name='Demo General Assembly')`,
		db.FormatTime(now.Add(-time.Hour)), db.FormatTime(now.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
}

func buildTestServer(t *testing.T, dbPath string) (*httptest.Server, *repo.Store) {
	t.Helper()
	sqldb, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqldb.Close() })
	store := repo.New(sqldb)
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
	adminTmpl, err := web.AdminTemplates()
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DatabasePath: dbPath, Location: time.UTC}
	srv := apphttp.New(cfg, web.StaticFS(), tmpl, loginTmpl, attTmpl, resultTmpl, adminTmpl,
		slog.New(slog.NewTextHandler(io.Discard, nil)), store)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, store
}

var csrfFieldRe = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

func TestSeededStudentPublicCheckinE2E(t *testing.T) {
	fx := seededFixture(t)
	dbPath := copySeededDB(t, fx)
	widenDemoWindow(t, dbPath)
	_, pins, _ := readPINFile(t, fx.pinsPath)
	// Student 121 is past the 120 pre-attended.
	pin, ok := pins["2026000121"]
	if !ok {
		t.Fatal("PIN file lacks student 2026000121")
	}
	ts, store := buildTestServer(t, dbPath)
	client := ts.Client()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client.Jar = jar // the public form is session/CSRF bound

	resp, err := client.Get(ts.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET / = %d", resp.StatusCode)
	}
	for _, field := range []string{`name="first_name"`, `name="last_name"`, `name="section"`, `name="attendance_pin"`, `name="event_code"`} {
		if !strings.Contains(string(body), field) {
			t.Fatalf("public form missing %s", field)
		}
	}
	m := csrfFieldRe.FindSubmatch(body)
	if m == nil {
		t.Fatal("public form has no csrf field")
	}
	form := url.Values{
		"first_name":     {"Student121"},
		"last_name":      {"Demo0121"},
		"section":        {"1-1"},
		"attendance_pin": {pin},
		"event_code":     {"741926"},
		"csrf":           {string(m[1])},
	}
	resp, err = client.PostForm(ts.URL+"/attendance", form)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "Attendance recorded") {
		segment := string(body)
		if i := strings.Index(segment, "alert"); i >= 0 && i+220 < len(segment) {
			segment = segment[i : i+220]
		}
		t.Fatalf("check-in = %d alert segment %q (student 2026000121 section 1-1)", resp.StatusCode, segment)
	}
	// Exactly one attendance row for the student, under the demo event.
	student, err := store.GetStudentByNumber(context.Background(), "2026000121")
	if err != nil {
		t.Fatal(err)
	}
	demoID, found, err := store.FindEventIDByNameDate(context.Background(), "Demo General Assembly", db.FormatDate(time.Now().UTC()))
	if err != nil || !found {
		t.Fatalf("demo event lookup found=%v err %v", found, err)
	}
	if _, err := store.GetAttendance(context.Background(), demoID, student.ID); err != nil {
		t.Fatalf("seeded student check-in row missing: %v", err)
	}
}
