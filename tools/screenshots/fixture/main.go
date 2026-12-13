// Command fixture writes the deterministic demo database the screenshot and
// accessibility harnesses start against. The rows come from internal/fixture
// (the same builder the Go migration/storage tests use), so the harness and
// the tests cannot drift.
//
//	go run ./tools/screenshots/fixture -out tmp/seed.db -window open -used-session
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"attendancething/internal/fixture"

	_ "time/tzdata" // same zoneinfo guarantee as the app on Windows
)

func main() {
	out := flag.String("out", "", "database path to create (required)")
	window := flag.String("window", "open", "event window: open, late, upcoming, closed, none")
	usedSession := flag.Bool("used-session", false, "seed a used device session with Ana's recorded attendance")
	tz := flag.String("timezone", "Asia/Manila", "IANA zone for the event's wall-clock times")
	flag.Parse()
	if *out == "" {
		fmt.Fprintln(os.Stderr, "fixture: -out is required")
		os.Exit(2)
	}
	loc, err := time.LoadLocation(*tz)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fixture:", err)
		os.Exit(1)
	}
	if err := fixture.Build(*out, fixture.Options{Location: loc, Window: *window, UsedSession: *usedSession}); err != nil {
		fmt.Fprintln(os.Stderr, "fixture:", err)
		os.Exit(1)
	}
}
