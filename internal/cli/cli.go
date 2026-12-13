// Package cli implements the attendancething subcommands that replace
// the Python scripts (seed, backup, restore, prune, loadcheck, smoke,
// migrate). Results go to stdout, structured logs (slog text:
// time level msg key=val) to stderr. Exit codes: 0 success, 1 runtime
// failure, 2 usage error. The serve and version commands stay in
// package main.
package cli

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"

	"attendancething/internal/config"
	"attendancething/internal/db"
	"attendancething/internal/migrate"
	"attendancething/internal/repo"
)

// Exit codes shared by every subcommand.
const (
	exitOK    = 0
	exitFail  = 1
	exitUsage = 2
)

// Commands is every subcommand name, in help order.
var Commands = []string{"serve", "seed", "backup", "restore", "prune", "loadcheck", "smoke", "migrate", "version"}

// UsageText is the top-level help printed by `help` (stdout, exit 0)
// and for no/unknown commands (stderr, exit 2).
func UsageText() string {
	return `usage: attendancething <command> [flags]

commands:
  serve      run the HTTP server (see serve --host/--port/--db)
  seed       create demo data (Python: scripts/seed_demo.py)
  backup     write a backups/YYYY-MM-DD/HHMMSS.db copy (scripts/backup.py)
  restore    restore a backup inside the backups dir (scripts/restore_backup.py)
  prune      scrub/delete per ATTENDANCE_SESSION_RETENTION_DAYS (scripts/prune_sessions.py)
  loadcheck  time repeated GETs, print p50/p95/max (scripts/load_check.py)
  smoke      end-to-end PASS checks against a running server (scripts/smoke_test.py)
  migrate    apply migrations or print schema status (apply|status)
  version    print version and exit

exit codes: 0 success, 1 runtime failure, 2 usage error
Run attendancething <command> --help for flags.
`
}

var helpTexts = map[string]string{
	"serve": `usage: attendancething serve [--host H] [--port P] [--db PATH]

Run the HTTP server. Flags override ATTENDANCE_DATABASE_URL; the
database is created and migrated on first start. Logs go to stderr.

  --host string   listen host (default 0.0.0.0)
  --port int      listen port (default 8000)
  --db string     database path (default from ATTENDANCE_DATABASE_URL or data/attendance.db)

exit codes: 0 clean shutdown, 1 runtime failure, 2 usage error
`,
	"seed": `usage: attendancething seed [--db PATH]

Create the demo dataset with Python scripts/seed_demo.py parity:
demo admin, up to 1,000 demo students, today's "Demo General
Assembly" event (code 741926, seed only) with 120 pre-attended
students, and 9 closed historical demo events. Plaintext PINs are
appended to demo_pins.csv beside the database (0600 where the OS
allows); they are never printed or logged. Re-running is idempotent.

  --db string   database path (default from ATTENDANCE_DATABASE_URL or data/attendance.db)

exit codes: 0 success, 1 runtime failure, 2 usage error
`,
	"backup": `usage: attendancething backup [--db PATH]

Write an online SQLite backup to backups/YYYY-MM-DD/HHMMSS.db beside
the configured database (VACUUM INTO, same-second collisions get -2/-3
suffixes) and record a backups row with reason "scheduled" (Python
scripts/backup.py parity). Prints the backup path.

  --db string   database path (default from ATTENDANCE_DATABASE_URL or data/attendance.db)

exit codes: 0 success, 1 runtime failure, 2 usage error
`,
	"restore": `usage: attendancething restore <file> --confirm [--db PATH]

Replace the configured database with a backup file. The server must
be stopped. The file must already pass PRAGMA integrity_check and
live inside the backups dir derived from --db; the current database
is first copied to backups/pre-restore/. Without --confirm this
refuses and changes nothing.

  --confirm     required safety acknowledgement
  --db string   database path (default from ATTENDANCE_DATABASE_URL or data/attendance.db)

exit codes: 0 success, 1 runtime/refusal (corrupt, outside, missing), 2 usage error (incl. missing --confirm)
`,
	"prune": `usage: attendancething prune [--db PATH] [--dry-run]

Apply ATTENDANCE_SESSION_RETENTION_DAYS (default 30) exactly like
scripts/prune_sessions.py: delete old failed_attempts, scrub
ip_address/user_agent_hash on old attendance_sessions, delete
expired login_sessions. Prints the Python counts line. --dry-run
prints the counts without changing anything.

  --db string   database path (default from ATTENDANCE_DATABASE_URL or data/attendance.db)
  --dry-run     report counts only

exit codes: 0 success, 1 runtime failure, 2 usage error
`,
	"loadcheck": `usage: attendancething loadcheck [--url URL] [--requests N] [--workers N]

GET the URL N times across workers goroutines (5s timeout each, HTTP
200 required) and print requests=N p50=Xms p95=Yms max=Zms with
scripts/load_check.py percentile indexes. Intended for /health
against a running server.

  --url string      target URL (default http://127.0.0.1:8000/health)
  --requests int    total requests (default 1000)
  --workers int     concurrent workers (default 50)

exit codes: 0 success, 1 runtime failure (a request failed), 2 usage error
`,
	"smoke": `usage: attendancething smoke [--base-url URL] [--output PATH] [--db PATH]

End-to-end checks against a RUNNING server (this command does not
start one), mirroring scripts/smoke_test.py: health, public form
(PIN/code fields exist; section options match the database when
--db is given), demo login, dashboard counts, admin pages, backup,
and the demo event PDF magic bytes written to --output. Prints one
PASS line per step.

  --base-url string   server base URL (default http://127.0.0.1:8000)
  --output string     PDF output path (default output/pdf/demo-attendance-report.pdf)
  --db string         database for the section cross-check (default from ATTENDANCE_DATABASE_URL or data/attendance.db)

exit codes: 0 all steps pass, 1 a step failed, 2 usage error
`,
	"migrate": `usage: attendancething migrate [apply|status] [--db PATH]

apply (the default with no subcommand) migrates the database to the
embedded schema version and prints schema_version=N. status prints
schema_version=N pending=N without applying; a missing database
reports version 0 and is not created.

  --db string   database path (default from ATTENDANCE_DATABASE_URL or data/attendance.db)

exit codes: 0 success, 1 runtime failure, 2 usage error
`,
	"version": `usage: attendancething version

Print the build version and exit.

exit codes: 0 success, 2 usage error (unexpected arguments)
`,
}

// HelpText returns the --help text for a command, or "" if unknown.
func HelpText(command string) string { return helpTexts[command] }

// Run dispatches the CLI subcommands owned by this package (serve and
// version stay in package main, which intercepts their help words).
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, UsageText())
		return exitUsage
	}
	// Per-command help: `attendancething <cmd> --help` (or -h, help)
	// prints to stdout and exits 0, for every command.
	if len(args) >= 2 && isHelpArg(args[1]) {
		if text := HelpText(args[0]); text != "" {
			fmt.Fprint(stdout, text)
			return exitOK
		}
	}
	switch args[0] {
	case "help", "-h", "--help":
		if len(args) == 1 {
			fmt.Fprint(stdout, UsageText())
			return exitOK
		}
		if text := HelpText(args[1]); text != "" && len(args) == 2 {
			fmt.Fprint(stdout, text)
			return exitOK
		}
		fmt.Fprintf(stderr, "unknown help topic %q\n", args[1])
		fmt.Fprint(stderr, UsageText())
		return exitUsage
	case "migrate":
		return runMigrate(args[1:], stdout, stderr)
	case "seed":
		return runSeed(args[1:], stdout, stderr)
	case "backup":
		return runBackup(args[1:], stdout, stderr)
	case "restore":
		return runRestore(args[1:], stdout, stderr)
	case "prune":
		return runPrune(args[1:], stdout, stderr)
	case "loadcheck":
		return runLoadcheck(args[1:], stdout, stderr)
	case "smoke":
		return runSmoke(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n", args[0])
		fmt.Fprint(stderr, UsageText())
		return exitUsage
	}
}

func isHelpArg(s string) bool { return s == "-h" || s == "--help" || s == "-help" || s == "help" }

// newFlagSet builds a discard-output flag set: parseFlags renders the
// command help itself (stdout for -h, stderr for usage errors).
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	return fs
}

// parseFlags parses args; it returns -1 to continue, or the exit code
// the caller should return (0 for -h, 2 for a usage error).
func parseFlags(fs *flag.FlagSet, args []string, command string, stdout, stderr io.Writer) int {
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stdout, HelpText(command))
		return exitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", command, err)
		fmt.Fprint(stderr, HelpText(command))
		return exitUsage
	}
	return -1
}

// onlyHelpOrUsage rejects leftover positional args for flag-only
// commands. A lone "help" prints help to stdout (handled by Run for
// args[0] position; this covers parse leftovers defensively).
// Returns -1 to continue or an exit code.
func rejectArgs(fs *flag.FlagSet, command string, stdout, stderr io.Writer) int {
	if fs.NArg() == 0 {
		return -1
	}
	fmt.Fprintf(stderr, "%s: unexpected arguments: %v\n", command, fs.Args())
	fmt.Fprint(stderr, HelpText(command))
	return exitUsage
}

// loadConfig resolves config with an optional --db override, logging
// the ignored-secret warning to the stderr logger.
func loadConfig(stderr io.Writer, dbPath string) (config.Config, *slog.Logger, int) {
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	cfg, err := config.Load(os.Getenv, func(msg string) { logger.Warn(msg) },
		config.Overrides{DatabasePath: dbPath})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return config.Config{}, logger, exitFail
	}
	return cfg, logger, -1
}

// openMigrated opens the database and applies embedded migrations
// (the Python scripts' init_db()).
func openMigrated(ctx context.Context, dbPath string) (*sql.DB, *repo.Store, error) {
	sqldb, err := db.Open(dbPath)
	if err != nil {
		return nil, nil, err
	}
	if err := migrate.Apply(ctx, sqldb); err != nil {
		_ = sqldb.Close()
		return nil, nil, err
	}
	return sqldb, repo.New(sqldb), nil
}

func failRuntime(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "error: %v\n", err)
	return exitFail
}
