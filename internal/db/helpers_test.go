package db_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"attendancething/internal/db"
)

func TestTimeRoundTrip(t *testing.T) {
	ts := time.Date(2026, 12, 13, 8, 30, 5, 0, time.UTC)
	if got := db.FormatTime(ts); got != "2026-12-13 08:30:05" {
		t.Fatalf("FormatTime = %q", got)
	}
	back, err := db.ParseTime("2026-12-13 08:30:05")
	if err != nil || !back.Equal(ts) {
		t.Fatalf("ParseTime = %v, %v", back, err)
	}
	if _, err := db.ParseTime("2026-12-13 08:30:05.123456"); err != nil {
		t.Fatalf("fractional ParseTime: %v", err)
	}
	if got := db.FormatDate(ts); got != "2026-12-13" {
		t.Fatalf("FormatDate = %q", got)
	}
	d, err := db.ParseDate("2026-12-13")
	if err != nil || d.Format(db.DateLayout) != "2026-12-13" {
		t.Fatalf("ParseDate = %v, %v", d, err)
	}
}

func TestWithRetryBusyThenOK(t *testing.T) {
	var sleeps []time.Duration
	cfg := db.RetryConfig{
		MaxAttempts: 5,
		BaseBackoff: time.Millisecond,
		MaxBackoff:  4 * time.Millisecond,
		Sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		},
	}
	calls := 0
	err := db.WithRetry(context.Background(), cfg, func() error {
		calls++
		if calls < 3 {
			return errors.New("database is locked (5)")
		}
		return nil
	})
	if err != nil || calls != 3 {
		t.Fatalf("err=%v calls=%d, want nil/3", err, calls)
	}
	if len(sleeps) != 2 || sleeps[0] != time.Millisecond || sleeps[1] != 2*time.Millisecond {
		t.Fatalf("sleeps = %v, want [1ms 2ms]", sleeps)
	}
}

func TestWithRetryNonBusyNotRetriedAndBound(t *testing.T) {
	cfg := db.RetryConfig{MaxAttempts: 3, Sleep: func(context.Context, time.Duration) error { return nil }}
	calls := 0
	err := db.WithRetry(context.Background(), cfg, func() error {
		calls++
		return errors.New("UNIQUE constraint failed")
	})
	if err == nil || calls != 1 {
		t.Fatalf("non-busy: err=%v calls=%d, want err/1", err, calls)
	}
	calls = 0
	err = db.WithRetry(context.Background(), cfg, func() error {
		calls++
		return errors.New("database is locked")
	})
	if err == nil || calls != 3 {
		t.Fatalf("busy exhausted: err=%v calls=%d, want err/3", err, calls)
	}
}

func TestWithTxCommitAndRollback(t *testing.T) {
	sqldb, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sqldb.Close()
	if _, err := sqldb.Exec("CREATE TABLE t (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := db.WithTx(ctx, sqldb, func(tx *sql.Tx) error {
		_, e := tx.Exec("INSERT INTO t VALUES (1)")
		return e
	}); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	if err := db.WithTx(ctx, sqldb, func(tx *sql.Tx) error {
		if _, e := tx.Exec("INSERT INTO t VALUES (2)"); e != nil {
			return e
		}
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("want boom, got %v", err)
	}
	var n int
	if err := sqldb.QueryRow("SELECT COUNT(*) FROM t").Scan(&n); err != nil || n != 1 {
		t.Fatalf("count=%d err=%v, want 1 (rollback worked)", n, err)
	}
}
