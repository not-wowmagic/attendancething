package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Naive UTC text formats written at rest (Python DATETIME/DATE columns store
// "YYYY-MM-DD HH:MM:SS" / "YYYY-MM-DD" text). ParseTime additionally accepts
// fractional seconds and RFC3339 (see its comment).
const (
	TimeLayout = "2006-01-02 15:04:05"
	DateLayout = "2006-01-02"
)

// FormatTime renders t as naive UTC text at SECOND precision: sub-second
// components are truncated, not rounded. This is the write contract for all
// Go-written timestamps (Python may read/write fractional text; ParseTime
// accepts both, and whole-second text ordering matches chronological order).
func FormatTime(t time.Time) string { return t.UTC().Format(TimeLayout) }

// ParseTime parses naive UTC text. Also accepts fractional seconds and
// RFC3339: modernc returns DATETIME-declared columns formatted RFC3339 when
// scanned as text, while Python stores naive text.
func ParseTime(s string) (time.Time, error) {
	if t, err := time.ParseInLocation(TimeLayout, s, time.UTC); err == nil {
		return t, nil
	}
	if t, err := time.ParseInLocation(TimeLayout+".999999", s, time.UTC); err == nil {
		return t, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// FormatDate renders t's date portion as text.
func FormatDate(t time.Time) string { return t.Format(DateLayout) }

// ParseDate parses YYYY-MM-DD text.
func ParseDate(s string) (time.Time, error) {
	return time.ParseInLocation(DateLayout, s, time.UTC)
}

// WithTx runs fn in a transaction: commit on nil error, rollback otherwise.
func WithTx(ctx context.Context, sqldb *sql.DB, fn func(tx *sql.Tx) error) error {
	tx, err := sqldb.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

// RetryConfig bounds busy-retry behavior. Zero fields take defaults.
type RetryConfig struct {
	MaxAttempts int                                              // total attempts including the first (default 5)
	BaseBackoff time.Duration                                    // first retry wait (default 20ms)
	MaxBackoff  time.Duration                                    // cap (default 500ms), doubling from Base
	Sleep       func(ctx context.Context, d time.Duration) error // injectable; default real sleep
}

func (c RetryConfig) withDefaults() RetryConfig {
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 5
	}
	if c.BaseBackoff <= 0 {
		c.BaseBackoff = 20 * time.Millisecond
	}
	if c.MaxBackoff <= 0 {
		c.MaxBackoff = 500 * time.Millisecond
	}
	if c.Sleep == nil {
		c.Sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
	return c
}

// IsBusy reports whether err is a SQLite busy/locked error worth retrying.
// modernc surfaces SQLITE_BUSY/SQLITE_LOCKED as text containing "busy" or
// "locked"; nothing else is retried.
func IsBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "database is busy") ||
		strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "sqlite_locked")
}

// WithRetry calls fn until it succeeds, fails non-busy, or exhausts the
// attempt bound. Backoff doubles from BaseBackoff capped at MaxBackoff.
func WithRetry(ctx context.Context, cfg RetryConfig, fn func() error) error {
	cfg = cfg.withDefaults()
	backoff := cfg.BaseBackoff
	var err error
	for attempt := 1; attempt <= cfg.MaxAttempts; attempt++ {
		err = fn()
		if err == nil || !IsBusy(err) {
			return err
		}
		if attempt == cfg.MaxAttempts {
			break
		}
		if serr := cfg.Sleep(ctx, backoff); serr != nil {
			return serr
		}
		backoff *= 2
		if backoff > cfg.MaxBackoff {
			backoff = cfg.MaxBackoff
		}
	}
	return fmt.Errorf("gave up after %d attempts: %w", cfg.MaxAttempts, err)
}
