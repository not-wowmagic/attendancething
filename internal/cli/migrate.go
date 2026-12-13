package cli

import (
	"context"
	"fmt"
	"io"
	"os"

	"attendancething/internal/db"
	"attendancething/internal/migrate"
)

// runMigrate implements `attendancething migrate [apply|status] [--db PATH]`.
// No subcommand means apply (the migrations are idempotent, so apply is
// the safe bare form). status never applies and never creates a missing
// database file.
func runMigrate(args []string, stdout, stderr io.Writer) int {
	// Accept both `migrate status --db X` and `migrate --db X status`:
	// stdlib flag parsing stops at the first positional, so a leading
	// subcommand is lifted out before flags are parsed.
	mode := ""
	flagArgs := args
	if len(args) > 0 && (args[0] == "apply" || args[0] == "status") {
		mode, flagArgs = args[0], args[1:]
	}
	fs := newFlagSet("migrate")
	dbPath := fs.String("db", "", "database path (default from ATTENDANCE_DATABASE_URL or data/attendance.db)")
	if code := parseFlags(fs, flagArgs, "migrate", stdout, stderr); code >= 0 {
		return code
	}
	subcommandGiven := mode != ""
	if !subcommandGiven {
		mode = "apply"
		if fs.NArg() > 0 {
			mode = fs.Arg(0)
		}
	}
	if mode != "apply" && mode != "status" {
		fmt.Fprintf(stderr, "migrate: unknown subcommand %q (want apply or status)\n", mode)
		fmt.Fprint(stderr, HelpText("migrate"))
		return exitUsage
	}
	// Any positional beyond the subcommand itself is a usage error.
	extra := fs.Args()
	if !subcommandGiven && len(extra) > 0 {
		extra = extra[1:]
	}
	if len(extra) > 0 {
		fmt.Fprintf(stderr, "migrate: unexpected arguments: %v\n", extra)
		fmt.Fprint(stderr, HelpText("migrate"))
		return exitUsage
	}
	cfg, _, code := loadConfig(stderr, *dbPath)
	if code >= 0 {
		return code
	}
	ctx := context.Background()
	if mode == "status" {
		return migrateStatus(ctx, cfg.DatabasePath, stdout, stderr)
	}
	sqldb, _, err := openMigrated(ctx, cfg.DatabasePath)
	if err != nil {
		return failRuntime(stderr, err)
	}
	defer sqldb.Close()
	version, _, err := migrate.Version(ctx, sqldb)
	if err != nil {
		return failRuntime(stderr, err)
	}
	fmt.Fprintf(stdout, "schema_version=%d\n", version)
	return exitOK
}

func migrateStatus(ctx context.Context, dbPath string, stdout, stderr io.Writer) int {
	migs, err := migrate.DefaultMigrations()
	if err != nil {
		return failRuntime(stderr, err)
	}
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			fmt.Fprintf(stdout, "schema_version=0 pending=%d database=missing\n", len(migs))
			return exitOK
		}
		return failRuntime(stderr, err)
	}
	sqldb, err := db.Open(dbPath)
	if err != nil {
		return failRuntime(stderr, err)
	}
	defer sqldb.Close()
	version, found, err := migrate.Version(ctx, sqldb)
	if err != nil {
		return failRuntime(stderr, err)
	}
	pending, err := migrate.Pending(ctx, sqldb, migs)
	if err != nil {
		return failRuntime(stderr, err)
	}
	if !found {
		version = 0
	}
	fmt.Fprintf(stdout, "schema_version=%d pending=%d\n", version, len(pending))
	return exitOK
}
