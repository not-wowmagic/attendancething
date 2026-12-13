package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckPublicFormInvertedAssertions(t *testing.T) {
	good := `<form>
<input name="first_name"><input name="last_name">
<select name="section"><option value="" disabled>Select</option><option value="1-1">1-1</option><option value="1-2">1-2</option></select>
<input name="attendance_pin"><input name="event_code"></form>`
	if err := checkPublicForm(good, []string{"1-1", "1-2"}); err != nil {
		t.Fatalf("good form rejected: %v", err)
	}
	cases := map[string]string{
		"missing pin":        strings.Replace(good, `name="attendance_pin"`, `name="other"`, 1),
		"missing code":       strings.Replace(good, `name="event_code"`, `name="other"`, 1),
		"legacy number":      strings.Replace(good, `name="first_name"`, `name="student_number"`, 1),
		"legacy pin field":   strings.Replace(good, `<input name="attendance_pin">`, `<input name="attendance_pin"><input name="pin">`, 1),
		"section mismatch":   strings.Replace(good, `<option value="1-2">1-2</option>`, `<option value="9-9">9-9</option>`, 1),
		"no section options": strings.Replace(good, `<option value="1-1">1-1</option><option value="1-2">1-2</option>`, ``, 1),
	}
	for name, html := range cases {
		if err := checkPublicForm(html, []string{"1-1", "1-2"}); err == nil {
			t.Errorf("%s: checkPublicForm accepted a bad form", name)
		}
	}
}

func TestSmokePassesAgainstSeededServer(t *testing.T) {
	fx := seededFixture(t)
	dbPath := copySeededDB(t, fx)
	widenDemoWindow(t, dbPath)
	ts, _ := buildTestServer(t, dbPath)
	output := filepath.Join(t.TempDir(), "pdf", "demo-attendance-report.pdf")

	code, stdout, stderr := runCLI("smoke", "--base-url", ts.URL, "--output", output, "--db", dbPath)
	if code != 0 {
		t.Fatalf("smoke = %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	last := -1
	for _, step := range []string{"PASS health", "PASS public-form", "PASS login", "PASS dashboard", "PASS admin-pages", "PASS backup", "PASS pdf"} {
		i := strings.Index(stdout, step)
		if i < 0 {
			t.Fatalf("smoke stdout missing %q:\n%s", step, stdout)
		}
		if i < last {
			t.Fatalf("smoke steps out of order at %q:\n%s", step, stdout)
		}
		last = i
	}
	if !strings.Contains(stdout, "dashboard_expected=1000 pdf_bytes=") {
		t.Fatalf("smoke summary line missing:\n%s", stdout)
	}
	pdf, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(pdf), "%PDF") {
		t.Fatalf("output does not start with %%PDF magic (%d bytes)", len(pdf))
	}
}

// Bare smoke (the Python invocation shape, no --db) resolves the
// database from the default path relative to the working directory,
// so the section cross-check always runs.
func TestSmokeBareUsesDefaultDBPath(t *testing.T) {
	fx := seededFixture(t)
	dbPath := copySeededDB(t, fx)
	widenDemoWindow(t, dbPath)
	ts, _ := buildTestServer(t, dbPath)
	t.Chdir(filepath.Dir(filepath.Dir(dbPath)))
	code, stdout, stderr := runCLI("smoke", "--base-url", ts.URL, "--output", filepath.Join(t.TempDir(), "x.pdf"))
	if code != 0 {
		t.Fatalf("bare smoke = %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "PASS public-form") {
		t.Fatalf("bare smoke stdout missing PASS public-form:\n%s", stdout)
	}
}

func TestSmokeFailsWithoutDemoEvent(t *testing.T) {
	// A migrated-but-empty database: health passes, the public form
	// step must fail the run with exit 1.
	dbPath := filepath.Join(t.TempDir(), "data", "attendance.db")
	if code, _, stderr := runCLI("migrate", "--db", dbPath); code != 0 {
		t.Fatalf("setup migrate = %d stderr %q", code, stderr)
	}
	ts, _ := buildTestServer(t, dbPath)
	code, stdout, stderr := runCLI("smoke", "--base-url", ts.URL, "--output", filepath.Join(t.TempDir(), "x.pdf"), "--db", dbPath)
	if code != 1 {
		t.Fatalf("smoke on empty DB = %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "PASS health") || strings.Contains(stdout, "PASS public-form") {
		t.Fatalf("stdout = %q, want PASS health only", stdout)
	}
	if !strings.Contains(stderr, "FAIL public-form") {
		t.Fatalf("stderr = %q, want FAIL public-form", stderr)
	}
}

func TestSmokeUsageErrors(t *testing.T) {
	for name, args := range map[string][]string{
		"bogus": {"smoke", "--bogus"},
		"extra": {"smoke", "extra"},
	} {
		if code, _, _ := runCLI(args...); code != 2 {
			t.Errorf("%s = %d, want 2", name, code)
		}
	}
}
