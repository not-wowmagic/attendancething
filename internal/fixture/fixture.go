// Package fixture builds the Python-created-shaped demo database the Go
// migration/storage tests and the dev harnesses run against. It is dev/test
// support only: no shipped code path imports it, so it never reaches the
// binary.
//
// The schema is a verbatim capture of a Python-created database's
// sqlite_master (python_schema.sql) and deliberately has no schema_version
// table, so opening it through the app exercises the "stamp v1, then apply
// later migrations" path on a database the Python app really created.
package fixture

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"strings"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/db"
)

//go:embed python_schema.sql
var pythonSchema string

// Demo constants shared with the docs and the harness. The admin pair is the
// documented demo credential and the event code is the seed-only demo code;
// the PINs and admin test passwords are synthetic fixtures.
const (
	AdminUsername = "admin"
	AdminPassword = "ChangeMeNow!2026"
	EventName     = "Seed Event"
	EventVenue    = "Gymnasium"
	EventCode     = "741926"
	UsedToken     = "seed-session-token"
	UsedCSRF      = "seed-csrf-token"
)

// Python-generated argon2id PHC strings (t=2, m=19456, p=1), captured from
// app/security.hash_password before the Python tree was deleted. Storing
// Python's own hashes is what makes the storage tests prove cross-runtime
// verification rather than a Go round trip.
const (
	adminPHC      = "$argon2id$v=19$m=19456,t=2,p=1$kQ9avFH0EmEJiq/g3RTw1Q$nfcYSTYlBXCszwpERWXmkKFcB9QGmdXp4drreFFbodw"
	viewerPHC     = "$argon2id$v=19$m=19456,t=2,p=1$fwFYPYVSfEFXvCkm7rilBA$zPTxcC84fL875cPWLkgQ3VRuFPwsmwZIHvul5UUyb6U"
	staffPHC      = "$argon2id$v=19$m=19456,t=2,p=1$Qj5Bbai5jDU/aG6O/2Bw+A$6XoRtaDYv+zsKqvdO43MYxltzNhXElB1WaRzGWCgSl8"
	eventAdminPHC = "$argon2id$v=19$m=19456,t=2,p=1$hv5CXspiD8PiEe3b9Kea8Q$2w1+lggkwDFl1f9mFEv3jfDcXBu00fxkfnliFpDu+Q4"
	gabrielPHC    = "$argon2id$v=19$m=19456,t=2,p=1$Y+yHrOlM5LJKdRsn1bDfyg$bxCIQBk8tLkBT/CLMoY+4vO1bsaMsANnB+Oi1N0lve8"
	anaPHC        = "$argon2id$v=19$m=19456,t=2,p=1$C6DS1oOkFQWn2efzZumetQ$dXxpCoXTZPfLbOjk4H1whVCYcCU5yPnkMfd7UyS9cko"
	benPHC        = "$argon2id$v=19$m=19456,t=2,p=1$4KqbHn8hR9vSpmaW74L1hA$Ph5o5VYkbP3usFFClE9FSdj+df2M5lQ4Mgw+9QO9Sts"
)

// Options selects the seeded shape.
type Options struct {
	// Now is the instant the relative event window is computed from
	// (default time.Now()).
	Now time.Time
	// Location is the zone the event's wall-clock date/window belong to
	// (default Asia/Manila, the app default).
	Location *time.Location
	// Window is open (default), late, upcoming, closed or none.
	Window string
	// UsedSession adds a used device session plus Ana's recorded
	// attendance (the dashboard/screenshot "one check-in" state).
	UsedSession bool
}

// Build creates path with the Python schema and the demo rows. The file is
// never the app's real database: callers pass a temp path.
func Build(path string, opt Options) error {
	now := opt.Now
	if now.IsZero() {
		now = time.Now()
	}
	loc := opt.Location
	if loc == nil {
		var err error
		if loc, err = time.LoadLocation("Asia/Manila"); err != nil {
			return err
		}
	}
	window := opt.Window
	if window == "" {
		window = "open"
	}
	sqldb, err := db.Open(path)
	if err != nil {
		return err
	}
	defer sqldb.Close()
	ctx := context.Background()
	if err := execSchema(ctx, sqldb); err != nil {
		return err
	}
	tx, err := sqldb.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := seedRows(ctx, tx, now.In(loc), loc, window, opt.UsedSession); err != nil {
		return err
	}
	return tx.Commit()
}

// execSchema runs the captured CREATE statements one by one: the driver does
// not guarantee multi-statement Exec, and the split is safe because the
// captured DDL contains no semicolons inside literals or triggers.
func execSchema(ctx context.Context, sqldb *sql.DB) error {
	for _, chunk := range strings.Split(pythonSchema, ";") {
		var b strings.Builder
		for _, line := range strings.Split(chunk, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "--") {
				continue
			}
			b.WriteString(line)
			b.WriteByte('\n')
		}
		stmt := strings.TrimSpace(b.String())
		if stmt == "" {
			continue
		}
		if _, err := sqldb.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("python schema: %w", err)
		}
	}
	return nil
}

func seedRows(ctx context.Context, tx *sql.Tx, now time.Time, loc *time.Location, window string, usedSession bool) error {
	exec := func(query string, args ...any) error {
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("fixture seed: %w", err)
		}
		return nil
	}
	ts := db.FormatTime(now)
	admins := []struct {
		username, fullName, role, phc string
	}{
		{"admin", "Demo Super Admin", auth.RoleSuperAdmin, adminPHC},
		{"viewer", "Test Viewer", auth.RoleViewer, viewerPHC},
		{"staff", "Test Staff", auth.RoleStaff, staffPHC},
		{"eventadmin", "Test Event Admin", auth.RoleEventAdmin, eventAdminPHC},
	}
	for i, a := range admins {
		if err := exec(`INSERT INTO admin_users (id, username, password_hash, full_name, role, active, created_at)
			VALUES (?, ?, ?, ?, ?, 1, ?)`, i+1, a.username, a.phc, a.fullName, a.role, ts); err != nil {
			return err
		}
	}
	students := []struct {
		number, first, middle, last, program, year, section, phc string
	}{
		{"2026000001", "Gabriel", "M", "Wong", "BSIT", "1", "1-1", gabrielPHC},
		{"2026000002", "Ana", "", "Cruz", "BSIT", "1", "1-1", anaPHC},
		{"2026000003", "Ben", "", "Torres", "BSCS", "2", "1-2", benPHC},
	}
	for i, s := range students {
		if err := exec(`INSERT INTO students (id, student_number, first_name, middle_name, last_name,
			program, year_level, section, attendance_pin_hash, status, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active', ?, ?)`,
			i+1, s.number, s.first, s.middle, s.last, s.program, s.year, s.section, s.phc, ts, ts); err != nil {
			return err
		}
	}
	if window == "none" {
		return nil
	}
	open, start, late, closeAt, err := windowTimes(window, now)
	if err != nil {
		return err
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	if err := exec(`INSERT INTO events (id, name, description, venue, event_date,
		attendance_open, event_start, late_after, attendance_close, checkout_open, checkout_close,
		status, created_by, created_at, updated_at)
		VALUES (1, ?, 'Offline attendance demonstration', ?, ?, ?, ?, ?, ?, NULL, NULL, 'active', 1, ?, ?)`,
		EventName, EventVenue, db.FormatDate(day), db.FormatTime(open), db.FormatTime(start),
		db.FormatTime(late), db.FormatTime(closeAt), ts, ts); err != nil {
		return err
	}
	if err := exec(`INSERT INTO event_codes (id, event_id, code_hash, valid_from, valid_until, enabled)
		VALUES (1, 1, ?, ?, ?, 1)`, auth.Digest(EventCode), db.FormatTime(open), db.FormatTime(closeAt)); err != nil {
		return err
	}
	for _, studentID := range []int{1, 2} {
		if err := exec(`INSERT INTO event_participants (id, event_id, student_id) VALUES (?, 1, ?)`,
			studentID, studentID); err != nil {
			return err
		}
	}
	if err := exec(`INSERT INTO audit_logs (id, timestamp, admin_user_id, student_id, event_id, session_id,
		ip_address, action, result, metadata_json) VALUES (1, ?, 1, NULL, NULL, NULL, '127.0.0.1',
		'admin_login', 'success', '{}')`, db.FormatTime(now.Add(-2*time.Minute))); err != nil {
		return err
	}
	if err := exec(`INSERT INTO backups (id, filename, created_at, created_by, reason)
		VALUES (1, 'backups/2026-01-01/000000.db', ?, 1, 'manual')`,
		db.FormatTime(now.Add(-24*time.Hour))); err != nil {
		return err
	}
	if !usedSession {
		return nil
	}
	submitted := now
	if err := exec(`INSERT INTO attendance_sessions (id, event_id, session_token_hash, csrf_token_hash,
		student_id, ip_address, user_agent_hash, first_seen, submitted_at, used, override_allowed)
		VALUES (1, 1, ?, ?, 2, '127.0.0.1', ?, ?, ?, 1, 0)`,
		auth.Digest(UsedToken), auth.Digest(UsedCSRF), auth.Digest("SeedAgent"),
		db.FormatTime(now.Add(-time.Minute)), db.FormatTime(submitted)); err != nil {
		return err
	}
	return exec(`INSERT INTO attendance (id, event_id, student_id, time_in, time_out, status, method,
		session_id, manual_reason, created_at, updated_at)
		VALUES (1, 1, 2, ?, ?, 'present', 'automatic', 1, '', ?, ?)`,
		db.FormatTime(now), db.FormatTime(now.Add(30*time.Minute)), ts, ts)
}

// windowTimes mirrors the Python seed fixture's four event windows.
func windowTimes(kind string, now time.Time) (open, start, late, closeAt time.Time, err error) {
	switch kind {
	case "open":
		return now.Add(-30 * time.Minute), now.Add(-10 * time.Minute), now.Add(10 * time.Minute), now.Add(time.Hour), nil
	case "late":
		return now.Add(-2 * time.Hour), now.Add(-time.Hour), now.Add(-5 * time.Minute), now.Add(time.Hour), nil
	case "upcoming":
		return now.Add(30 * time.Minute), now.Add(time.Hour), now.Add(2 * time.Hour), now.Add(3 * time.Hour), nil
	case "closed":
		return now.Add(-3 * time.Hour), now.Add(-2 * time.Hour), now.Add(-time.Hour), now.Add(-time.Minute), nil
	}
	return time.Time{}, time.Time{}, time.Time{}, time.Time{}, fmt.Errorf("unknown window %q", kind)
}
