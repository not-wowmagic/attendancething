package cli

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/db"
	"attendancething/internal/repo"
)

// Demo seed constants (scripts/seed_demo.py parity; the demo password
// and event code are the documented demo pair and live only here).
const (
	demoAdminUsername = "admin"
	demoAdminPassword = "ChangeMeNow!2026"
	demoEventCode     = "741926"
	demoStudentTarget = 1000
	demoPreAttended   = 120
)

var demoPrograms = []string{"BSIT", "BSCS", "BSIS", "BSCpE"}

type seedSummary struct {
	StudentsTotal     int
	Generated         int
	DemoEventCreated  bool
	DemoEventID       int64
	PreAttended       int
	HistoricalCreated int
	AdminCreated      bool
}

type pinPair struct {
	Number string
	PIN    string
}

// runSeed implements `attendancething seed [--db PATH]`
// (scripts/seed_demo.py:22-83). The PIN file is demo_pins.csv beside the
// database (Python: ROOT/data/demo_pins.csv for the default path),
// appended with Python's csv dialect (CRLF); PIN values appear only
// in that file — never in stdout or logs.
func runSeed(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("seed")
	dbPath := fs.String("db", "", "database path (default from ATTENDANCE_DATABASE_URL or data/attendance.db)")
	if code := parseFlags(fs, args, "seed", stdout, stderr); code >= 0 {
		return code
	}
	if code := rejectArgs(fs, "seed", stdout, stderr); code >= 0 {
		return code
	}
	cfg, logger, code := loadConfig(stderr, *dbPath)
	if code >= 0 {
		return code
	}
	ctx := context.Background()
	sqldb, store, err := openMigrated(ctx, cfg.DatabasePath)
	if err != nil {
		return failRuntime(stderr, err)
	}
	defer sqldb.Close()

	summary, generated, err := seedData(ctx, store, time.Now(), cfg.Location)
	if err != nil {
		return failRuntime(stderr, err)
	}
	pinsPath := filepath.Join(filepath.Dir(cfg.DatabasePath), "demo_pins.csv")
	if len(generated) > 0 {
		if err := appendPINs(pinsPath, generated); err != nil {
			return failRuntime(stderr, err)
		}
	}
	logger.Info("seed complete",
		"students", summary.StudentsTotal,
		"generated", summary.Generated,
		"demo_event_created", summary.DemoEventCreated,
		"pre_attended", summary.PreAttended,
		"historical_events_created", summary.HistoricalCreated,
		"admin_created", summary.AdminCreated)
	fmt.Fprintf(stdout, "seed complete: students=%d generated=%d demo_event_created=%v pre_attended=%d historical_events_created=%d\n",
		summary.StudentsTotal, summary.Generated, summary.DemoEventCreated, summary.PreAttended, summary.HistoricalCreated)
	fmt.Fprintf(stdout, "Seed complete: %s / %s, event code %s\n", demoAdminUsername, demoAdminPassword, demoEventCode)
	fmt.Fprintf(stdout, "Demo student PINs: %s\n", pinsPath)
	return exitOK
}

// seedData runs the Python seed's database work in one transaction and
// returns the plaintext PINs generated (kept only until appendPINs
// writes them). now/loc are injected for tests; production passes
// time.Now and the configured zone.
func seedData(ctx context.Context, store *repo.Store, now time.Time, loc *time.Location) (seedSummary, []pinPair, error) {
	if loc == nil {
		loc = time.UTC
	}
	local := now.In(loc)
	// Python: today at 07:45 local (seconds/microseconds zeroed).
	today := time.Date(local.Year(), local.Month(), local.Day(), 7, 45, 0, 0, loc)
	var summary seedSummary
	var generated []pinPair
	err := store.Tx(ctx, func(tx *repo.Store) error {
		admin, err := tx.GetAdminUserByUsername(ctx, demoAdminUsername)
		if errors.Is(err, sql.ErrNoRows) {
			hash, err := auth.HashPassword(demoAdminPassword)
			if err != nil {
				return err
			}
			id, err := tx.CreateAdminUser(ctx, repo.AdminUser{
				Username: demoAdminUsername, FullName: "Demo Super Admin",
				Role: "super_admin", PasswordHash: hash, Active: true,
				CreatedAt: now, // timeArg renders UTC naive text
			})
			if err != nil {
				return err
			}
			admin = repo.AdminUser{ID: id}
			summary.AdminCreated = true
		} else if err != nil {
			return err
		}

		existing, err := tx.CountStudents(ctx)
		if err != nil {
			return err
		}
		if existing < demoStudentTarget {
			for i := existing + 1; i <= demoStudentTarget; i++ {
				pin, err := randomPIN()
				if err != nil {
					return err
				}
				hash, err := auth.HashPassword(pin)
				if err != nil {
					return err
				}
				number := fmt.Sprintf("2026%06d", i)
				if _, err := tx.CreateStudent(ctx, repo.Student{
					StudentNumber:     number,
					FirstName:         fmt.Sprintf("Student%d", i),
					MiddleName:        "",
					LastName:          fmt.Sprintf("Demo%04d", i),
					Program:           demoPrograms[(i-1)%len(demoPrograms)],
					YearLevel:         strconv.Itoa((i-1)%4 + 1),
					Section:           fmt.Sprintf("1-%d", (i-1)%15+1),
					AttendancePINHash: hash,
					Status:            "active",
					CreatedAt:         now,
					UpdatedAt:         now,
				}); err != nil {
					return err
				}
				generated = append(generated, pinPair{Number: number, PIN: pin})
			}
		}
		summary.Generated = len(generated)
		summary.StudentsTotal = existing + len(generated)

		dateText := db.FormatDate(today)
		demoID, found, err := tx.FindEventIDByNameDate(ctx, "Demo General Assembly", dateText)
		if err != nil {
			return err
		}
		if !found {
			start := time.Date(today.Year(), today.Month(), today.Day(), 8, 0, 0, 0, loc)
			late := time.Date(today.Year(), today.Month(), today.Day(), 8, 15, 0, 0, loc)
			closeT := time.Date(today.Year(), today.Month(), today.Day(), 23, 59, 0, 0, loc)
			adminID := admin.ID
			eventID, err := tx.CreateEvent(ctx, repo.Event{
				Name:            "Demo General Assembly",
				Description:     "Offline attendance demonstration",
				Venue:           "University Gymnasium",
				EventDate:       today,
				AttendanceOpen:  today,
				EventStart:      start,
				LateAfter:       late,
				AttendanceClose: closeT,
				Status:          "active",
				CreatedBy:       &adminID,
				CreatedAt:       now,
				UpdatedAt:       now,
			})
			if err != nil {
				return err
			}
			if _, err := tx.CreateEventCode(ctx, repo.EventCode{
				EventID: eventID, CodeHash: auth.Digest(demoEventCode),
				ValidFrom: today, ValidUntil: closeT,
			}); err != nil {
				return err
			}
			ids, err := tx.AllStudentIDs(ctx)
			if err != nil {
				return err
			}
			for _, id := range ids {
				if err := tx.AddParticipant(ctx, eventID, id); err != nil {
					return err
				}
			}
			pre := demoPreAttended
			if len(ids) < pre {
				pre = len(ids)
			}
			for _, id := range ids[:pre] {
				if _, err := tx.CreateAttendance(ctx, repo.Attendance{
					EventID: eventID, StudentID: id, TimeIn: start,
					Status: "present", Method: "automatic",
					CreatedAt: now, UpdatedAt: now,
				}); err != nil {
					return err
				}
			}
			summary.DemoEventCreated = true
			summary.DemoEventID = eventID
			summary.PreAttended = pre
		} else {
			summary.DemoEventID = demoID
		}

		for offset := 1; offset <= 9; offset++ {
			day := today.AddDate(0, 0, -offset*7)
			name := fmt.Sprintf("Demo Event %d", offset+1)
			if _, found, err := tx.FindEventIDByName(ctx, name); err != nil {
				return err
			} else if found {
				continue
			}
			adminID := admin.ID
			// Python quirk preserved: day.replace(hour=9) keeps the
			// 07:45 minute, so historical close is 09:45, not 09:00.
			if _, err := tx.CreateEvent(ctx, repo.Event{
				Name:            name,
				Description:     "Historical demo event",
				Venue:           "Campus Hall",
				EventDate:       day,
				AttendanceOpen:  day,
				EventStart:      time.Date(day.Year(), day.Month(), day.Day(), 8, 0, 0, 0, loc),
				LateAfter:       time.Date(day.Year(), day.Month(), day.Day(), 8, 15, 0, 0, loc),
				AttendanceClose: time.Date(day.Year(), day.Month(), day.Day(), 9, 45, 0, 0, loc),
				Status:          "closed",
				CreatedBy:       &adminID,
				CreatedAt:       now,
				UpdatedAt:       now,
			}); err != nil {
				return err
			}
			summary.HistoricalCreated++
		}
		return nil
	})
	if err != nil {
		return seedSummary{}, nil, err
	}
	return summary, generated, nil
}

func randomPIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("mint demo PIN: %w", err)
	}
	return fmt.Sprintf("%06d", n), nil
}

// appendPINs appends generated PINs to the demo PIN file with Python's
// csv dialect (CRLF), writing the header only when the file is newly
// created. The file is created 0600; an existing file is chmodded to
// 0600 on a best-effort basis (Windows has no per-user file modes, so
// the chmod may be a no-op there — the file is gitignored either way).
func appendPINs(path string, pairs []pinPair) error {
	if len(pairs) == 0 {
		return nil
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create PIN file directory: %w", err)
		}
	}
	_, statErr := os.Stat(path)
	writeHeader := os.IsNotExist(statErr)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open PIN file: %w", err)
	}
	_ = f.Chmod(0o600) // best-effort (see doc comment)
	w := csv.NewWriter(f)
	w.UseCRLF = true // Python csv.writer default lineterminator
	if writeHeader {
		if err := w.Write([]string{"student_number", "pin"}); err != nil {
			_ = f.Close()
			return fmt.Errorf("write PIN file: %w", err)
		}
	}
	for _, p := range pairs {
		if err := w.Write([]string{p.Number, p.PIN}); err != nil {
			_ = f.Close()
			return fmt.Errorf("write PIN file: %w", err)
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		_ = f.Close()
		return fmt.Errorf("write PIN file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close PIN file: %w", err)
	}
	return nil
}
