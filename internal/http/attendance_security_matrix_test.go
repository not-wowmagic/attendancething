package http

import (
	"context"
	"database/sql"
	"fmt"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// matrixEnv is one matrix case's server plus the knobs a case may change.
type matrixEnv struct {
	t       *testing.T
	server  *Server
	store   *repo.Store
	sqldb   *sql.DB
	evID    int64
	session *stdhttp.Cookie
	csrf    string
	pin     string
	code    string
	path    string // POST target; defaults to /attendance
}

func (e *matrixEnv) ctx() context.Context { return context.Background() }

// post submits a Gabriel check-in using the env's current knob values.
func (e *matrixEnv) post() *httptest.ResponseRecorder {
	values := validGabriel(e.csrf)
	values.Set("attendance_pin", e.pin)
	values.Set("event_code", e.code)
	path := e.path
	if path == "" {
		path = "/attendance"
	}
	return postAttendance(e.server, path, values, e.session)
}

type matrixWant struct {
	code  int
	text  string
	write int // attendance rows expected after the attempt
}

// TestSecurityRegressionMatrix is the §6 checklist for the public check-in
// surface, in one place so a regression in any layer shows up as a single
// failing subtest. Deep behavior of each layer is pinned by the dedicated
// tests named in the comments; this matrix asserts the externally visible
// outcome (status, never 500, no unintended attendance row).
func TestSecurityRegressionMatrix(t *testing.T) {
	cases := []struct {
		name  string
		apply func(e *matrixEnv)
		want  matrixWant
	}{
		{
			// attendance_secret_test.go: TestAttendancePINAndCodeNewEnforcement
			name:  "wrong PIN",
			apply: func(e *matrixEnv) { e.pin = "999999" },
			want:  matrixWant{400, msgPinCodeInvalid, 0},
		},
		{
			// attendance_secret_test.go: TestAttendanceWrongPINAndWrongCodeShareOneResponse
			name:  "wrong event code",
			apply: func(e *matrixEnv) { e.code = "000000" },
			want:  matrixWant{400, msgPinCodeInvalid, 0},
		},
		{
			name: "expired window stays pinned and closed",
			apply: func(e *matrixEnv) {
				// Two hours later the seeded window and its code are both
				// past; the pin keeps the event selected instead of
				// resolving none, and the window check fires first.
				e.server.now = func() time.Time { return authTestNow.Add(2 * time.Hour) }
				e.path = fmt.Sprintf("/attendance?e=%d", e.evID)
			},
			want: matrixWant{400, msgClosed, 0},
		},
		{
			name: "rotated (disabled) event code",
			apply: func(e *matrixEnv) {
				codes, err := e.store.ListEventCodes(e.ctx(), e.evID)
				if err != nil || len(codes) == 0 {
					e.t.Fatalf("codes = %v, %v", codes, err)
				}
				if err := e.store.DisableEventCode(e.ctx(), codes[0].ID); err != nil {
					e.t.Fatal(err)
				}
			},
			want: matrixWant{400, msgPinCodeInvalid, 0},
		},
		{
			// attendance_post_test.go: TestAttendanceBadCSRFAndNoEvent
			name:  "bad CSRF",
			apply: func(e *matrixEnv) { e.csrf = "bogus-token" },
			want:  matrixWant{400, msgFormExpired, 0},
		},
		{
			// attendance_race_test.go: TestAttendanceDuplicateRaceUniqueViolation
			name: "duplicate race",
			apply: func(e *matrixEnv) {
				if _, err := e.sqldb.Exec(`CREATE TRIGGER matrix_duplicate BEFORE INSERT ON attendance
					BEGIN SELECT RAISE(ABORT, 'UNIQUE constraint failed: attendance.event_id, attendance.student_id'); END;`); err != nil {
					e.t.Fatal(err)
				}
			},
			want: matrixWant{400, msgDuplicate, 0},
		},
		{
			// attendance_race_test.go: TestAttendanceOverrideAllowsExactlyOneMoreAttempt
			name: "device lock after use",
			apply: func(e *matrixEnv) {
				session, csrf := publicFlow(e.t, e.server, nil)
				values := validGabriel(csrf.Value)
				if rec := postAttendance(e.server, "/attendance", values, session, csrf); rec.Code != 200 {
					e.t.Fatalf("setup submit = %d %.200q", rec.Code, rec.Body.String())
				}
				// The env's session is a second device that is already used.
				e.session, e.csrf = session, csrf.Value
			},
			want: matrixWant{400, msgDeviceSubmitted, 1},
		},
		{
			// attendance_post_test.go: TestAttendanceRateLimitedAfterFiveFailures
			name: "rate limited 429",
			apply: func(e *matrixEnv) {
				for i := 0; i < 5; i++ {
					session, csrf := publicFlow(e.t, e.server, nil)
					values := validGabriel(csrf.Value)
					values.Set("first_name", "Nobody")
					values.Set("last_name", "Here")
					if rec := postAttendance(e.server, "/attendance", values, session, csrf); rec.Code != 400 {
						e.t.Fatalf("setup failure %d = %d", i+1, rec.Code)
					}
				}
			},
			want: matrixWant{429, msgRateLimited, 0},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, store, sqldb := newPublicServerDB(t)
			ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
			session, csrf := publicFlow(t, s, nil)
			e := &matrixEnv{t: t, server: s, store: store, sqldb: sqldb, evID: ev.ID,
				session: session, csrf: csrf.Value, pin: testGabrielPIN, code: testEventCode}
			c.apply(e)
			rec := e.post()
			if rec.Code != c.want.code {
				t.Fatalf("status = %d, want %d; body %.300q", rec.Code, c.want.code, rec.Body.String())
			}
			if rec.Code >= 500 {
				t.Fatal("security refusal must never 500")
			}
			if !strings.Contains(htmlUnescape(rec.Body.String()), c.want.text) {
				t.Fatalf("body missing %q:\n%.400q", c.want.text, rec.Body.String())
			}
			if got := countAttendance(t, store, ev.ID); got != c.want.write {
				t.Fatalf("attendance rows = %d, want %d", got, c.want.write)
			}
		})
	}

	// Expired public session: GET mints a fresh hashed pair instead of
	// reusing the stale cookie, never renders a usable form from it, and a
	// POST with a made-up CSRF is refused (attendance_test.go:
	// TestPublicSessionExpiryBoundary pins the cookie-lifetime boundary).
	t.Run("expired public session", func(t *testing.T) {
		s, store := newAuthServer(t)
		ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
		stale := seedUsedSession(t, store, ev.ID, students["Ana"], authTestNow.Add(-25*time.Hour), false)
		rec := getPublic(s, "/", stale)
		session, _ := publicCookies(t, rec)
		if session.Value == stale.Value {
			t.Fatal("expired session cookie must not be reused")
		}
		// The fresh session is unused, so the form renders — but the stale
		// CSRF that came with the old device cannot submit against it.
		fresh, err := store.GetSessionByTokenHash(context.Background(), ev.ID, auth.Digest(session.Value))
		if err != nil {
			t.Fatal(err)
		}
		if fresh.Used {
			t.Fatal("fresh session minted for an expired cookie must be unused")
		}
		post := postAttendance(s, "/attendance", validGabriel("made-up-csrf"), stale)
		if post.Code != 400 || !strings.Contains(post.Body.String(), msgFormExpired) {
			t.Fatalf("stale-session POST = %d %.200q, want form-expired refusal", post.Code, post.Body.String())
		}
	})
}
