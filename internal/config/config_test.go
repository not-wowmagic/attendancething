package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func envFrom(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func noopWarn(string) {}

func TestDefaults(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(envFrom(nil), noopWarn, Overrides{DatabasePath: filepath.Join(dir, "attendance.db")})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Host != "0.0.0.0" || cfg.Port != 8000 {
		t.Fatalf("addr = %s:%d, want 0.0.0.0:8000", cfg.Host, cfg.Port)
	}
	if cfg.Location == nil || cfg.Location.String() != "Asia/Manila" {
		t.Fatalf("tz loc = %v", cfg.Location)
	}
	if cfg.SecureCookies || cfg.SessionRetentionDays != 30 {
		t.Fatalf("secure=%v retention=%d, want false/30", cfg.SecureCookies, cfg.SessionRetentionDays)
	}
	if want := filepath.Join(dir, "attendance.db"); cfg.DatabasePath != want {
		t.Fatalf("db = %q, want %q", cfg.DatabasePath, want)
	}
}

func TestParseDatabaseURLForms(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", filepath.Join("data", "attendance.db")},
		{"sqlite:///data/attendance.db", filepath.Join("data", "attendance.db")},
		{"sqlite:////tmp/attendance.db", "/tmp/attendance.db"},
		{"sqlite:///C:/data/attendance.db", "C:/data/attendance.db"},
		{"data/attendance.db", "data/attendance.db"},
		{"/var/lib/attendance.db", "/var/lib/attendance.db"},
		{"sqlite:///data/attendance.db?mode=rwc", filepath.Join("data", "attendance.db")},
	}
	for _, c := range cases {
		got, err := parseDatabaseURL(c.in)
		if err != nil {
			t.Errorf("parse(%q): %v", c.in, err)
			continue
		}
		if want := filepath.FromSlash(c.want); got != want {
			t.Errorf("parse(%q) = %q, want %q", c.in, got, want)
		}
	}
	for _, in := range []string{"postgres://localhost/db", "sqlite://", "sqlite:///", "sqlite:foo.db", "sqlite:", `sqlite:C:\data\attendance.db`} {
		if _, err := parseDatabaseURL(in); err == nil {
			t.Errorf("parse(%q): want error", in)
		}
	}
}

func TestEnvValuesAndOverrides(t *testing.T) {
	dir := t.TempDir()
	dbURL := "sqlite:///" + strings.ReplaceAll(filepath.Join(dir, "env.db"), `\`, "/")
	env := map[string]string{
		"ATTENDANCE_DATABASE_URL":           dbURL,
		"ATTENDANCE_TIMEZONE":               "UTC",
		"ATTENDANCE_SECURE_COOKIES":         "TRUE",
		"ATTENDANCE_SESSION_RETENTION_DAYS": "7",
	}
	cfg, err := Load(envFrom(env), noopWarn, Overrides{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// Listen host/port have no env vars (Python parity: uvicorn flags), so
	// env-only loading keeps the 0.0.0.0:8000 defaults.
	if cfg.Addr() != "0.0.0.0:8000" || cfg.Location.String() != "UTC" || !cfg.SecureCookies || cfg.SessionRetentionDays != 7 {
		t.Fatalf("cfg = %+v loc %v", cfg, cfg.Location)
	}
	if cfg.DatabasePath != filepath.Join(dir, "env.db") {
		t.Fatalf("db = %q", cfg.DatabasePath)
	}
	// Flags override env.
	cfg, err = Load(envFrom(env), noopWarn, Overrides{Host: "0.0.0.0", Port: 8000, DatabasePath: filepath.Join(dir, "flag.db")})
	if err != nil {
		t.Fatalf("Load overrides: %v", err)
	}
	if cfg.Addr() != "0.0.0.0:8000" || cfg.DatabasePath != filepath.Join(dir, "flag.db") {
		t.Fatalf("override cfg = %+v", cfg)
	}
}

// TestDotEnvFileIsNotRead pins the documented configuration contract
// (D46): the binary reads the process environment only and never parses a
// .env file. operators migrating from the Python app, whose settings loader
// did read .env, must export the variables where the process starts. If a
// dotenv reader is ever added, this test and the docs must change together.
func TestDotEnvFileIsNotRead(t *testing.T) {
	dir := t.TempDir()
	dotenv := "ATTENDANCE_DATABASE_URL=sqlite:///" + filepath.ToSlash(filepath.Join(dir, "from-dotenv.db")) +
		"\nATTENDANCE_TIMEZONE=UTC\nATTENDANCE_SESSION_RETENTION_DAYS=3\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(dotenv), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	for _, k := range []string{"ATTENDANCE_DATABASE_URL", "ATTENDANCE_TIMEZONE", "ATTENDANCE_SESSION_RETENTION_DAYS"} {
		t.Setenv(k, "")
	}
	cfg, err := Load(os.Getenv, noopWarn, Overrides{})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := filepath.Join("data", "attendance.db"); cfg.DatabasePath != want {
		t.Errorf("database path = %q, want the default %q (.env must not be read)", cfg.DatabasePath, want)
	}
	if cfg.Location == nil || cfg.Location.String() != defaultTimezone || cfg.SessionRetentionDays != 30 {
		t.Errorf("cfg = %+v loc %v, want the defaults (.env must not be read)", cfg, cfg.Location)
	}
}

func TestOverridesSkippedBadEnvValues(t *testing.T) {
	dir := t.TempDir()
	env := map[string]string{
		"ATTENDANCE_DATABASE_URL": "postgres://x/db",
	}
	cfg, err := Load(envFrom(env), noopWarn, Overrides{Port: 9002, DatabasePath: filepath.Join(dir, "flag.db")})
	if err != nil {
		t.Fatalf("Load with overrides over bad env: %v", err)
	}
	if cfg.Port != 9002 || cfg.DatabasePath != filepath.Join(dir, "flag.db") {
		t.Fatalf("cfg = %+v", cfg)
	}
	// An out-of-range override port still fails.
	if _, err := Load(envFrom(nil), noopWarn, Overrides{Port: 70000, DatabasePath: filepath.Join(dir, "flag.db")}); err == nil {
		t.Fatal("Load with port 70000 override: want error")
	}
}

func TestLoadFailures(t *testing.T) {
	dir := t.TempDir()
	goodDB := filepath.Join(dir, "attendance.db")
	cases := []struct {
		name string
		env  map[string]string
		ov   Overrides
		want string
	}{
		{"bad tz", map[string]string{"ATTENDANCE_TIMEZONE": "Not/AZone"}, Overrides{DatabasePath: goodDB}, "ATTENDANCE_TIMEZONE"},
		{"bad bool", map[string]string{"ATTENDANCE_SECURE_COOKIES": "maybe"}, Overrides{DatabasePath: goodDB}, "ATTENDANCE_SECURE_COOKIES"},
		{"bad retention", map[string]string{"ATTENDANCE_SESSION_RETENTION_DAYS": "abc"}, Overrides{DatabasePath: goodDB}, "ATTENDANCE_SESSION_RETENTION_DAYS"},
		{"negative retention", map[string]string{"ATTENDANCE_SESSION_RETENTION_DAYS": "-1"}, Overrides{DatabasePath: goodDB}, "ATTENDANCE_SESSION_RETENTION_DAYS"},
		{"db path is dir", nil, Overrides{DatabasePath: dir}, "is a directory"},
		{"bad db url", map[string]string{"ATTENDANCE_DATABASE_URL": "postgres://x/db"}, Overrides{}, "ATTENDANCE_DATABASE_URL"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Load(envFrom(c.env), noopWarn, c.ov)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Load err = %v, want containing %q", err, c.want)
			}
		})
	}
	// DB dir whose path component is a regular file.
	file := filepath.Join(dir, "afile")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(envFrom(nil), noopWarn, Overrides{DatabasePath: filepath.Join(file, "x.db")}); err == nil {
		t.Fatal("Load with file as dir component: want error")
	}
}

func TestLoadMissingDBDirAllowed(t *testing.T) {
	// Missing parent directories are created at DB open (db.Open MkdirAll
	// during serve wiring), so Load must not reject them.
	dir := filepath.Join(t.TempDir(), "nope", "deep")
	cfg, err := Load(envFrom(nil), noopWarn, Overrides{DatabasePath: filepath.Join(dir, "x.db")})
	if err != nil {
		t.Fatalf("Load with missing db dir: %v", err)
	}
	if cfg.DatabasePath != filepath.Join(dir, "x.db") {
		t.Fatalf("db = %q", cfg.DatabasePath)
	}
}

func TestUnwritableDBDirProbeFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("read-only directories do not block file creation on Windows")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	// Root (and some Windows setups) bypass directory permissions; if the
	// probe would succeed anyway there is nothing to assert.
	if f, err := os.CreateTemp(dir, ".probe-*"); err == nil {
		name := f.Name()
		_ = f.Close()
		_ = os.Remove(name)
		t.Skip("directory permissions do not block file creation here (root?)")
	}
	_, err := Load(envFrom(nil), noopWarn, Overrides{DatabasePath: filepath.Join(dir, "x.db")})
	if err == nil || !strings.Contains(err.Error(), "not writable") {
		t.Fatalf("Load err = %v, want not writable", err)
	}
}

func TestSecretKeyWarnsOncePerLoad(t *testing.T) {
	dir := t.TempDir()
	var msgs []string
	warn := func(m string) { msgs = append(msgs, m) }
	env := map[string]string{"ATTENDANCE_SECRET_KEY": "whatever"}
	if _, err := Load(envFrom(env), warn, Overrides{DatabasePath: filepath.Join(dir, "a.db")}); err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || !strings.Contains(msgs[0], "ATTENDANCE_SECRET_KEY") || !strings.Contains(msgs[0], "ignored") {
		t.Fatalf("msgs = %v", msgs)
	}
	msgs = nil
	if _, err := Load(envFrom(nil), warn, Overrides{DatabasePath: filepath.Join(dir, "a.db")}); err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 0 {
		t.Fatalf("msgs without secret = %v", msgs)
	}
}
