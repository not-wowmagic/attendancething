package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func runCLI(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := Run(args, &stdout, &stderr, "dev")
	return code, stdout.String(), stderr.String()
}

func TestTopLevelHelpAndExitCodes(t *testing.T) {
	code, stdout, stderr := runCLI("help")
	if code != 0 || stderr != "" {
		t.Fatalf("help = %d stderr %q", code, stderr)
	}
	for _, cmd := range Commands {
		if !strings.Contains(stdout, cmd) {
			t.Errorf("top-level help missing command %q", cmd)
		}
	}
	for _, want := range []string{"exit codes: 0", "1 runtime failure", "2 usage error"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("top-level help missing %q", want)
		}
	}

	// No args and unknown commands are usage errors on stderr.
	for _, args := range [][]string{{}, {"bogus"}} {
		var out, errb bytes.Buffer
		if c := Run(args, &out, &errb, "dev"); c != 2 {
			t.Errorf("Run(%v) = %d, want 2", args, c)
		}
		if !strings.Contains(errb.String(), "usage:") || out.Len() != 0 {
			t.Errorf("Run(%v) stdout %q stderr must carry usage", args, out.String())
		}
	}
}

func TestPerCommandHelp(t *testing.T) {
	wantFlags := map[string][]string{
		"serve":     {"--host", "--port", "--db"},
		"seed":      {"--db"},
		"backup":    {"--db"},
		"restore":   {"--confirm", "--db", "<file>"},
		"prune":     {"--db", "--dry-run"},
		"loadcheck": {"--url", "--requests", "--workers"},
		"smoke":     {"--base-url", "--output", "--db"},
		"migrate":   {"--db", "apply", "status"},
		"version":   {},
	}
	for _, cmd := range Commands {
		for _, helpArg := range []string{"-h", "--help"} {
			code, stdout, stderr := runCLI(cmd, helpArg)
			if code != 0 {
				t.Fatalf("%s %s = %d, want 0 (stderr %q)", cmd, helpArg, code, stderr)
			}
			if !strings.Contains(stdout, "usage: attendancething "+cmd) {
				t.Errorf("%s %s stdout missing usage line: %.120q", cmd, helpArg, stdout)
			}
			for _, flag := range wantFlags[cmd] {
				if !strings.Contains(stdout, flag) {
					t.Errorf("%s help missing %q", cmd, flag)
				}
			}
			if !strings.Contains(stdout, "exit codes:") {
				t.Errorf("%s help missing exit codes", cmd)
			}
		}
	}
	// `help serve` reaches the same text.
	code, stdout, _ := runCLI("help", "serve")
	if code != 0 || !strings.Contains(stdout, "--host") {
		t.Fatalf("help serve = %d %.200q", code, stdout)
	}
	// Unknown help topic is a usage error.
	if code, _, _ := runCLI("help", "bogus"); code != 2 {
		t.Fatalf("help bogus = %d, want 2", code)
	}
}

func TestMigrateStatusApplyAndUsage(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "data", "attendance.db")

	// Status on a missing database reports version 0 without creating it.
	code, stdout, stderr := runCLI("migrate", "status", "--db", dbPath)
	if code != 0 {
		t.Fatalf("status missing = %d stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "schema_version=0") || !strings.Contains(stdout, "pending=1") || !strings.Contains(stdout, "database=missing") {
		t.Fatalf("status missing stdout = %q", stdout)
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("status must not create the database file (stat err %v)", err)
	}

	// Bare migrate applies; status then shows version 1, nothing pending.
	code, stdout, stderr = runCLI("migrate", "--db", dbPath)
	if code != 0 || !strings.Contains(stdout, "schema_version=1") {
		t.Fatalf("apply = %d stdout %q stderr %q", code, stdout, stderr)
	}
	code, stdout, _ = runCLI("migrate", "status", "--db", dbPath)
	if code != 0 || !strings.Contains(stdout, "schema_version=1") || !strings.Contains(stdout, "pending=0") {
		t.Fatalf("status applied = %d stdout %q", code, stdout)
	}
	// Explicit apply is idempotent.
	if code, stdout, _ = runCLI("migrate", "apply", "--db", dbPath); code != 0 || !strings.Contains(stdout, "schema_version=1") {
		t.Fatalf("re-apply = %d stdout %q", code, stdout)
	}

	// Usage errors exit 2.
	for _, args := range [][]string{
		{"migrate", "bogus", "--db", dbPath},
		{"migrate", "--bogus"},
		{"migrate", "apply", "extra", "--db", dbPath},
	} {
		// Flag parsing stops at the first positional, so "apply extra
		// --db" leaves the flag as a leftover arg: still a usage error.
		if code, _, _ := runCLI(args...); code != 2 {
			t.Errorf("Run(%v) = %d, want 2", args, code)
		}
	}
}
