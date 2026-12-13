package cli

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	stdhttp "net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"attendancething/internal/db"
	"attendancething/internal/repo"
)

// runSmoke implements `attendancething smoke [--base-url URL]
// [--output PATH] [--db PATH]` (scripts/smoke_test.py): end-to-end
// checks against a RUNNING server (Python spawns nothing, and neither
// does this), printing one PASS line per step and exiting 1 at the
// first failure. The check-form assertions of
// scripts/check_student_form.py are folded in INVERTED (item 117):
// the PIN and event-code inputs must EXIST, and the rendered section
// options must match the database's distinct active sections when
// --db is given.
func runSmoke(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("smoke")
	baseURL := fs.String("base-url", "http://127.0.0.1:8000", "server base URL")
	output := fs.String("output", "output/pdf/demo-attendance-report.pdf", "PDF output path")
	dbPath := fs.String("db", "", "optional database to cross-check form sections against")
	if code := parseFlags(fs, args, "smoke", stdout, stderr); code >= 0 {
		return code
	}
	if code := rejectArgs(fs, "smoke", stdout, stderr); code >= 0 {
		return code
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return failRuntime(stderr, err)
	}
	s := &smoker{
		client: &stdhttp.Client{Jar: jar, Timeout: 20 * time.Second},
		base:   strings.TrimRight(*baseURL, "/"),
		output: *output,
		dbPath: *dbPath,
		stdout: stdout,
		stderr: stderr,
	}
	return s.run(context.Background())
}

type smoker struct {
	client *stdhttp.Client
	base   string
	output string
	dbPath string
	stdout io.Writer
	stderr io.Writer
}

func (s *smoker) pass(step string) { fmt.Fprintf(s.stdout, "PASS %s\n", step) }

func (s *smoker) fail(step string, err error) int {
	fmt.Fprintf(s.stderr, "FAIL %s: %v\n", step, err)
	return exitFail
}

func (s *smoker) run(ctx context.Context) int {
	// 1. Health (Python: json status == "ok").
	healthBody, status, err := s.get(ctx, "/health")
	if err != nil {
		return s.fail("health", err)
	}
	if status != stdhttp.StatusOK {
		return s.fail("health", fmt.Errorf("GET /health status %d", status))
	}
	var health struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(healthBody, &health); err != nil {
		return s.fail("health", fmt.Errorf("GET /health: %w", err))
	}
	if health.Status != "ok" {
		return s.fail("health", fmt.Errorf("GET /health status field %q, want ok", health.Status))
	}
	s.pass("health")

	// 2. Public form + folded-inverted check-form assertions.
	formBody, status, err := s.get(ctx, "/")
	if err != nil {
		return s.fail("public-form", err)
	}
	if status != stdhttp.StatusOK {
		return s.fail("public-form", fmt.Errorf("GET / status %d", status))
	}
	if !strings.Contains(string(formBody), "Demo General Assembly") {
		return s.fail("public-form", fmt.Errorf("GET / does not show the demo event"))
	}
	var wantSections []string
	checkSections := false
	if s.dbPath != "" {
		wantSections, err = dbSections(ctx, s.dbPath)
		if err != nil {
			return s.fail("public-form", err)
		}
		checkSections = true
	}
	if err := checkPublicForm(string(formBody), wantSections, checkSections); err != nil {
		return s.fail("public-form", err)
	}
	s.pass("public-form")

	// 3. Demo login (Python posts admin / ChangeMeNow!2026).
	loginBody, status, err := s.postForm(ctx, "/admin/login", url.Values{
		"username": {demoAdminUsername},
		"password": {demoAdminPassword},
	})
	if err != nil {
		return s.fail("login", err)
	}
	if status != stdhttp.StatusOK || !strings.Contains(string(loginBody), "Attendance dashboard") {
		return s.fail("login", fmt.Errorf("POST /admin/login status %d without dashboard", status))
	}
	s.pass("login")

	// 4. Dashboard counts (Python asserts expected == 1000).
	dashBody, status, err := s.get(ctx, "/admin/dashboard.json")
	if err != nil {
		return s.fail("dashboard", err)
	}
	if status != stdhttp.StatusOK {
		return s.fail("dashboard", fmt.Errorf("GET /admin/dashboard.json status %d", status))
	}
	var dash struct {
		Expected int `json:"expected"`
	}
	if err := json.Unmarshal(dashBody, &dash); err != nil {
		return s.fail("dashboard", fmt.Errorf("GET /admin/dashboard.json: %w", err))
	}
	if dash.Expected != 1000 {
		return s.fail("dashboard", fmt.Errorf("dashboard expected=%d, want 1000", dash.Expected))
	}
	s.pass("dashboard")

	// 5. Admin pages (Python asserts each GET is 200).
	for _, path := range []string{"/admin/events", "/admin/students?q=2026000001", "/admin/sessions", "/admin/users", "/admin/audit"} {
		if _, status, err := s.get(ctx, path); err != nil {
			return s.fail("admin-pages", err)
		} else if status != stdhttp.StatusOK {
			return s.fail("admin-pages", fmt.Errorf("GET %s status %d", path, status))
		}
	}
	s.pass("admin-pages")

	// 6. Backup through the dashboard (Python posts the csrf cookie).
	csrf, err := s.adminCSRF()
	if err != nil {
		return s.fail("backup", err)
	}
	if _, status, err := s.postForm(ctx, "/admin/backup", url.Values{"csrf": {csrf}}); err != nil {
		return s.fail("backup", err)
	} else if status != stdhttp.StatusOK {
		return s.fail("backup", fmt.Errorf("POST /admin/backup status %d", status))
	}
	s.pass("backup")

	// 7. Demo event PDF (Python: /admin/events/1/report.pdf, %PDF magic).
	pdf, status, err := s.get(ctx, "/admin/events/1/report.pdf")
	if err != nil {
		return s.fail("pdf", err)
	}
	if status != stdhttp.StatusOK || !strings.HasPrefix(string(pdf), "%PDF") {
		return s.fail("pdf", fmt.Errorf("GET /admin/events/1/report.pdf status %d without %%PDF magic", status))
	}
	if dir := filepath.Dir(s.output); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return s.fail("pdf", err)
		}
	}
	if err := os.WriteFile(s.output, pdf, 0o644); err != nil {
		return s.fail("pdf", err)
	}
	s.pass("pdf")

	fmt.Fprintf(s.stdout, "dashboard_expected=%d pdf_bytes=%d output=%s\n", dash.Expected, len(pdf), s.output)
	return exitOK
}

func (s *smoker) get(ctx context.Context, path string) ([]byte, int, error) {
	req, err := stdhttp.NewRequestWithContext(ctx, stdhttp.MethodGet, s.base+path, nil)
	if err != nil {
		return nil, 0, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return body, resp.StatusCode, err
}

func (s *smoker) postForm(ctx context.Context, path string, form url.Values) ([]byte, int, error) {
	req, err := stdhttp.NewRequestWithContext(ctx, stdhttp.MethodPost, s.base+path, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return body, resp.StatusCode, err
}

// adminCSRF extracts the admin_csrf cookie the login set (Python
// reads client.cookies["admin_csrf"]).
func (s *smoker) adminCSRF() (string, error) {
	base, err := url.Parse(s.base)
	if err != nil {
		return "", err
	}
	for _, c := range s.client.Jar.Cookies(base) {
		if c.Name == "admin_csrf" {
			return c.Value, nil
		}
	}
	return "", fmt.Errorf("no admin_csrf cookie after login")
}

var optionValueRe = regexp.MustCompile(`<option value="([^"]*)"`)

// checkPublicForm is the inverted scripts/check_student_form.py:
// first/last/section fields exist, student_number does NOT, and —
// inverted from Python's legacy assertions — the attendance_pin and
// event_code inputs DO exist. When checkSections is set, the
// rendered non-empty option values must exactly equal wantSections
// (the DB's distinct active sections, in order).
func checkPublicForm(html string, wantSections []string, checkSections bool) error {
	for _, field := range []string{"first_name", "last_name", "section", "attendance_pin", "event_code"} {
		if !strings.Contains(html, fmt.Sprintf(`name="%s"`, field)) {
			return fmt.Errorf("public form missing name=%q field", field)
		}
	}
	if strings.Contains(html, `name="student_number"`) {
		return fmt.Errorf("public form must not expose a student_number field")
	}
	var options []string
	for _, m := range optionValueRe.FindAllStringSubmatch(html, -1) {
		if m[1] != "" {
			options = append(options, m[1])
		}
	}
	if len(options) == 0 {
		return fmt.Errorf("public form has no section options")
	}
	if checkSections {
		if len(options) != len(wantSections) {
			return fmt.Errorf("public form sections %v, want DB sections %v", options, wantSections)
		}
		for i := range options {
			if options[i] != wantSections[i] {
				return fmt.Errorf("public form sections %v, want DB sections %v", options, wantSections)
			}
		}
	}
	return nil
}

// dbSections reads the distinct active sections from the database
// file read-only (DistinctActiveSections is the public form's source).
func dbSections(ctx context.Context, dbPath string) ([]string, error) {
	ro, err := sql.Open(db.DriverName, "file:"+filepath.ToSlash(dbPath)+"?mode=ro")
	if err != nil {
		return nil, err
	}
	defer ro.Close()
	ro.SetMaxOpenConns(1)
	return repo.New(ro).DistinctActiveSections(ctx)
}
