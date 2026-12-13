package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestVersionDefault(t *testing.T) {
	if version != "dev" {
		t.Fatalf("version = %q, want dev", version)
	}
	if got := versionInfo(); got != "dev" {
		t.Fatalf("versionInfo() = %q, want dev", got)
	}
}

func TestVersionInfoWithLdflagsValues(t *testing.T) {
	oldVersion, oldCommit, oldDate := version, commit, date
	t.Cleanup(func() { version, commit, date = oldVersion, oldCommit, oldDate })
	version, commit, date = "1.2.3", "abc1234", "2026-12-13"
	if got, want := versionInfo(), "1.2.3-abc1234 2026-12-13"; got != want {
		t.Fatalf("versionInfo() = %q, want %q", got, want)
	}
}

func TestRunVersionCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"version"}, &stdout, &stderr); code != 0 {
		t.Fatalf("run(version) = %d, stderr %q", code, stderr.String())
	}
	if got := stdout.String(); !strings.HasPrefix(got, "attendancething ") || !strings.Contains(got, versionInfo()) {
		t.Fatalf("stdout = %q", got)
	}
}

func TestRunUnknownCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"bogus"}, &stdout, &stderr); code != 2 {
		t.Fatalf("run(bogus) = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "usage") {
		t.Fatalf("stderr = %q, want usage", stderr.String())
	}
}

func TestRunNoArgsAndHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(nil, &stdout, &stderr); code != 2 {
		t.Fatalf("run() = %d, want 2", code)
	}
	if stdout.Len() != 0 || !strings.Contains(stderr.String(), "usage: attendancething") {
		t.Fatalf("no-args stdout %q stderr must carry usage", stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("run(help) = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "seed") || !strings.Contains(stdout.String(), "exit codes:") {
		t.Fatalf("help stdout = %q", stdout.String())
	}
}

func TestRunServeHelpAndVersionExtraArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"serve", "-h"}, &stdout, &stderr); code != 0 {
		t.Fatalf("serve -h = %d, want 0; stderr %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "--host") || stderr.Len() != 0 {
		t.Fatalf("serve -h stdout %q stderr %q", stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"serve", "help"}, &stdout, &stderr); code != 0 {
		t.Fatalf("serve help = %d, want 0; stderr %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "--host") || stderr.Len() != 0 {
		t.Fatalf("serve help stdout %q stderr %q", stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"version", "extra"}, &stdout, &stderr); code != 2 {
		t.Fatalf("version extra = %d, want 2", code)
	}
}
