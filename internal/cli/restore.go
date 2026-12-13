package cli

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"attendancething/internal/backup"
	"attendancething/internal/db"
	"attendancething/internal/migrate"
)

// runRestore implements `attendancething restore <file> --confirm [--db PATH]`
// (scripts/restore_backup.py). Argument order mirrors Python argparse:
// the flag may follow the file, so args are scanned manually (stdlib
// flag parsing would stop at the positional). Order of refusals is
// Python's: missing --confirm (usage, exit 2 here), then the
// inside-backups-dir check, then the integrity gate — all before
// anything is destroyed. A pre-restore safety copy lands in
// backups/pre-restore/ (Python), stale -wal/-shm/-journal sidecars
// are removed, and the replacement is staged through a temp file in
// the target directory then renamed over the target. The server must
// be stopped: nothing here can tell while it holds the database open.
func runRestore(args []string, stdout, stderr io.Writer) int {
	var positionals []string
	confirm := false
	dbOverride := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--confirm" || a == "-confirm":
			confirm = true
		case a == "--db" || a == "-db":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "restore: --db needs a path argument")
				fmt.Fprint(stderr, HelpText("restore"))
				return exitUsage
			}
			i++
			dbOverride = args[i]
		case strings.HasPrefix(a, "--db=") || strings.HasPrefix(a, "-db="):
			dbOverride = a[strings.IndexByte(a, '=')+1:]
			if dbOverride == "" {
				fmt.Fprintln(stderr, "restore: --db needs a path argument")
				fmt.Fprint(stderr, HelpText("restore"))
				return exitUsage
			}
		case isHelpArg(a):
			fmt.Fprint(stdout, HelpText("restore"))
			return exitOK
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(stderr, "restore: unknown flag %q\n", a)
			fmt.Fprint(stderr, HelpText("restore"))
			return exitUsage
		default:
			positionals = append(positionals, a)
		}
	}
	if len(positionals) != 1 {
		fmt.Fprintln(stderr, "restore: want exactly one backup file argument")
		fmt.Fprint(stderr, HelpText("restore"))
		return exitUsage
	}
	if !confirm {
		fmt.Fprintln(stderr, "Refusing restore without --confirm")
		fmt.Fprintf(stderr, "Stop the server first, then run: attendancething restore %s --confirm [--db PATH]\n", positionals[0])
		fmt.Fprint(stderr, HelpText("restore"))
		return exitUsage
	}
	cfg, logger, code := loadConfig(stderr, dbOverride)
	if code >= 0 {
		return code
	}
	root := backup.RootFor(cfg.DatabasePath)
	source, err := resolveInsideBackups(root, positionals[0])
	if err != nil {
		return failRuntime(stderr, err)
	}
	if backup.Verify(source) != "ok" {
		return failRuntime(stderr, fmt.Errorf("Backup failed SQLite integrity check"))
	}
	ctx := context.Background()
	migs, err := migrate.DefaultMigrations()
	if err != nil {
		return failRuntime(stderr, err)
	}
	maxVersion := migs[len(migs)-1].Version
	if version, found, err := schemaVersionOf(ctx, source); err != nil {
		return failRuntime(stderr, err)
	} else if found && version > maxVersion {
		return failRuntime(stderr, fmt.Errorf("backup schema version %d is newer than embedded migrations (%d)", version, maxVersion))
	}

	target := cfg.DatabasePath
	// Pre-restore safety copy of the current database (Python parity:
	// main file only; a stopped server has checkpointed its WAL).
	safety := ""
	if _, err := os.Stat(target); err == nil {
		safety = filepath.Join(root, "pre-restore", time.Now().In(cfg.Location).Format("20060102-150405")+".db")
		if err := os.MkdirAll(filepath.Dir(safety), 0o755); err != nil {
			return failRuntime(stderr, err)
		}
		if err := copyFile(target, safety); err != nil {
			return failRuntime(stderr, err)
		}
		fmt.Fprintf(stdout, "Current database preserved at %s\n", safety)
	} else if !os.IsNotExist(err) {
		return failRuntime(stderr, err)
	}

	if err := removeSidecars(target); err != nil {
		return failRuntime(stderr, err)
	}
	if dir := filepath.Dir(target); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return failRuntime(stderr, err)
		}
	}
	if err := replaceFile(source, target); err != nil {
		return failRuntime(stderr, err)
	}
	if backup.Verify(target) != "ok" {
		if safety != "" {
			fmt.Fprintf(stderr, "error: restored database failed integrity check; safety copy at %s\n", safety)
		} else {
			fmt.Fprintln(stderr, "error: restored database failed integrity check")
		}
		return exitFail
	}
	version, found, err := schemaVersionOf(ctx, target)
	if err != nil {
		return failRuntime(stderr, err)
	}
	if !found {
		version = 0
	}
	// The verification opens above recreated fresh -wal/-shm sidecars
	// (the restored file is WAL-mode); remove them so the target dir
	// is left exactly as the rename left it.
	if err := removeSidecars(target); err != nil {
		return failRuntime(stderr, err)
	}
	fmt.Fprintf(stdout, "Restored %s to %s\n", source, target)
	fmt.Fprintf(stdout, "schema_version=%d\n", version)
	logger.Info("restore complete", "source", source, "target", target, "safety", safety, "schema_version", version)
	return exitOK
}

// resolveInsideBackups resolves arg against the working directory and
// refuses anything that is not an existing regular file strictly
// inside the backups root (Python: backups_root in backup.parents).
// Symlinks are resolved on both sides when present so a link cannot
// smuggle the source outside the root.
func resolveInsideBackups(root, arg string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	absFile, err := filepath.Abs(arg)
	if err != nil {
		return "", err
	}
	if eval, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = eval
	}
	info, err := os.Stat(absFile)
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("Backup must be an existing file inside %s", absRoot)
	}
	if eval, err := filepath.EvalSymlinks(absFile); err == nil {
		absFile = eval
	}
	rel, err := filepath.Rel(absRoot, absFile)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("Backup must be an existing file inside %s", absRoot)
	}
	return absFile, nil
}

// schemaVersionOf reads the schema_version of a database file opened
// read-only (found=false for a Python-created baseline DB).
func schemaVersionOf(ctx context.Context, path string) (int, bool, error) {
	ro, err := sql.Open(db.DriverName, "file:"+filepath.ToSlash(path)+"?mode=ro")
	if err != nil {
		return 0, false, err
	}
	defer ro.Close()
	ro.SetMaxOpenConns(1)
	return migrate.Version(ctx, ro)
}

// removeSidecars deletes SQLite -wal/-shm/-journal files beside path.
func removeSidecars(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := os.Remove(path + suffix); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// replaceFile stages src beside dst then renames over it, so the
// target is never a half-copied file.
func replaceFile(src, dst string) error {
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".restore-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	in, err := os.Open(src)
	if err != nil {
		_ = tmp.Close()
		return err
	}
	_, copyErr := io.Copy(tmp, in)
	_ = in.Close()
	if copyErr != nil {
		_ = tmp.Close()
		return copyErr
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		// Windows rename-over-existing works for files, but stay
		// explicit: the safety copy already preserves the old DB.
		if rmErr := os.Remove(dst); rmErr != nil {
			return err
		}
		return os.Rename(tmpName, dst)
	}
	return nil
}
