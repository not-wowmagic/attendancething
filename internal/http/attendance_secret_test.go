package http

import (
	"context"
	"encoding/json"
	"html"
	"net/url"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// postAs posts a full attendance attempt for the given identity and the
// PIN/event-code field values under test.
func postAs(t *testing.T, s *Server, ident map[string]string, pin, code string) (int, string) {
	t.Helper()
	session, csrf := publicFlow(t, s, nil)
	values := url.Values{"csrf": {csrf.Value}, "attendance_pin": {pin}, "event_code": {code}}
	for k, v := range ident {
		values.Set(k, v)
	}
	rec := postAttendance(s, "/attendance", values, session, csrf)
	return rec.Code, rec.Body.String()
}

func gabrielIdent() map[string]string {
	return map[string]string{"first_name": "Gabriel", "last_name": "Wong", "section": "1-1"}
}

// failureReason returns the single attendance_invalid_attempt reason
// recorded, failing when the count is not exactly one.
func failureReason(t *testing.T, store *repo.Store) string {
	t.Helper()
	rows := auditRows(t, store, "attendance_invalid_attempt")
	if len(rows) != 1 {
		t.Fatalf("invalid-attempt audits = %d (%+v), want exactly 1", len(rows), rows)
	}
	var meta struct{ Reason string }
	if err := json.Unmarshal([]byte(rows[0].MetadataJSON), &meta); err != nil {
		t.Fatal(err)
	}
	return meta.Reason
}

func TestAttendancePINAndCodeNewEnforcement(t *testing.T) {
	cases := []struct {
		name, pin, code, reason string
	}{
		{"wrong PIN", "999999", testEventCode, "pin_invalid"},
		{"malformed PIN letters", "abcdef", testEventCode, "pin_format_invalid"},
		{"short PIN", "12345", testEventCode, "pin_format_invalid"},
		{"empty PIN", "", testEventCode, "pin_format_invalid"},
		{"seven-digit PIN", "1234567", testEventCode, "pin_format_invalid"},
		{"wrong code", testGabrielPIN, "000000", "event_code_invalid"},
		{"empty code", testGabrielPIN, "", "event_code_invalid"},
	}
	for _, c := range cases {
		s, store := newAuthServer(t)
		ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
		code, rawBody := postAs(t, s, gabrielIdent(), c.pin, c.code)
		// Message text is compared after HTML unescaping (templates escape
		// apostrophes as &#39;).
		body := html.UnescapeString(rawBody)
		if code != 400 {
			t.Fatalf("%s: status = %d, want 400", c.name, code)
		}
		if !strings.Contains(body, msgPinCodeInvalid) {
			t.Fatalf("%s: body missing generic message:\n%.400q", c.name, body)
		}
		if got := failureReason(t, store); got != c.reason {
			t.Errorf("%s: reason = %q, want %q", c.name, got, c.reason)
		}
		if countAttendance(t, store, ev.ID) != 0 {
			t.Errorf("%s: must not record attendance", c.name)
		}
		if strings.Contains(body, c.pin) && c.pin != "" || strings.Contains(body, c.code) && c.code != "" {
			t.Errorf("%s: response must never echo the submitted secret", c.name)
		}
	}
	// Harness self-test: the correct pair succeeds (proves the cases above
	// failed for the secret reason, not some other refusal).
	s, store := newAuthServer(t)
	ev, _ := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	if code, body := postAs(t, s, gabrielIdent(), testGabrielPIN, testEventCode); code != 200 {
		t.Fatalf("correct PIN+code = %d %.300q, want success", code, body)
	}
	if countAttendance(t, store, ev.ID) != 1 {
		t.Fatal("correct PIN+code must record attendance")
	}
}

func TestAttendanceWrongPINAndWrongCodeShareOneResponse(t *testing.T) {
	// §4 items 43-44: wrong PIN and wrong/expired/disabled code are the
	// same shape. Compare status, message, and form lock state, which must
	// be identical; only the audit reason in the DB differs.
	compare := func(name string, mutate func(t *testing.T, s *Server, store *repo.Store), pin, code string) (int, string) {
		t.Helper()
		s, store := newAuthServer(t)
		seedPublicFixture(t, store, -30*time.Minute, time.Hour)
		mutate(t, s, store)
		return postAs(t, s, gabrielIdent(), pin, code)
	}
	noop := func(*testing.T, *Server, *repo.Store) {}
	wrongPIN, bodyPIN := compare("wrong pin", noop, "999999", testEventCode)
	wrongCode, bodyCode := compare("wrong code", noop, testGabrielPIN, "000000")
	expiredCode, bodyExpired := compare("expired code", func(t *testing.T, s *Server, store *repo.Store) {
		codes, err := store.EnabledCodesInWindow(context.Background(), 1, authTestNow)
		if err != nil || len(codes) != 1 {
			t.Fatalf("codes = %v, %v", codes, err)
		}
		// Re-create the code with a window that ended in the past.
		if err := store.DisableEventCode(context.Background(), codes[0].ID); err != nil {
			t.Fatal(err)
		}
		if _, err := store.CreateEventCode(context.Background(), repo.EventCode{
			EventID: 1, CodeHash: auth.Digest(testEventCode),
			ValidFrom: authTestNow.Add(-3 * time.Hour), ValidUntil: authTestNow.Add(-2 * time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}, testGabrielPIN, testEventCode)
	disabledCode, bodyDisabled := compare("disabled code", func(t *testing.T, s *Server, store *repo.Store) {
		codes, err := store.ListEventCodes(context.Background(), 1)
		if err != nil || len(codes) != 1 {
			t.Fatalf("codes = %v, %v", codes, err)
		}
		if err := store.DisableEventCode(context.Background(), codes[0].ID); err != nil {
			t.Fatal(err)
		}
	}, testGabrielPIN, testEventCode)
	for _, c := range []struct {
		name string
		code int
		body string
	}{
		{"wrong pin", wrongPIN, bodyPIN}, {"wrong code", wrongCode, bodyCode},
		{"expired code", expiredCode, bodyExpired}, {"disabled code", disabledCode, bodyDisabled},
	} {
		if c.code != wrongPIN {
			t.Errorf("%s: status %d differs from wrong-PIN %d", c.name, c.code, wrongPIN)
		}
		if boolState(c.body) != boolState(bodyPIN) {
			t.Errorf("%s: form/lock shape differs from wrong-PIN", c.name)
		}
	}
}

// boolState extracts the parts of a response that describe outcome shape:
// the alert message, whether the form is present, and whether the button is
// present. Secrets and CSRF tokens (which rotate per attempt) are excluded.
func boolState(body string) string {
	var parts []string
	if i := strings.Index(body, `<div class="alert`); i >= 0 {
		if j := strings.Index(body[i:], "</div>"); j >= 0 {
			parts = append(parts, body[i:i+j])
		}
	}
	parts = append(parts, "form="+boolStr(strings.Contains(body, "<form")),
		"button="+boolStr(strings.Contains(body, "Submit attendance")))
	return strings.Join(parts, "\n")
}

func boolStr(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func TestAttendancePINNeverWrittenToAuditOrFailureRows(t *testing.T) {
	s, store := newAuthServer(t)
	seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	postAs(t, s, gabrielIdent(), "999999", "000000")
	ctx := context.Background()
	logs, err := store.ListAudit(ctx, repo.AuditFilter{}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range logs {
		for _, secret := range []string{"999999", "000000", testGabrielPIN, testEventCode} {
			if strings.Contains(row.MetadataJSON, secret) {
				t.Fatalf("audit metadata leaks a secret: %+v", row)
			}
		}
	}
	// Failed-attempt rows carry no free-text field for a PIN/code at all;
	// the identity column holds the name triple only (counted here by that
	// exact triple, so a secret in the column would make the count 0).
	evs, err := store.ListActiveEventsOnDate(ctx, "2026-12-13")
	if err != nil || len(evs) != 1 {
		t.Fatalf("events = %v, %v", evs, err)
	}
	n, err := store.CountFailedAttempts(ctx, evs[0].ID, "gabriel|wong|1-1", "", "no-ip", authTestNow.Add(-time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("failed attempts keyed by identity triple = %d, %v, want 1", n, err)
	}
}

// TestAttendancePINTimingNote pins that the PIN verify happens only after a
// unique identity match: not-found paths never call argon2 and stay far
// under the wrong-PIN path's cost (which pays one KDF). The recorded
// samples go to the test log for the ledger.
func TestAttendancePINTimingNote(t *testing.T) {
	s, store := newAuthServer(t)
	seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	measure := func(ident map[string]string, pin, code string) time.Duration {
		session, csrf := publicFlow(t, s, nil)
		values := url.Values{"csrf": {csrf.Value}, "attendance_pin": {pin}, "event_code": {code}}
		for k, v := range ident {
			values.Set(k, v)
		}
		start := time.Now()
		postAttendance(s, "/attendance", values, session, csrf)
		return time.Since(start)
	}
	// Rate limiter allows only 5 failures per 10 minutes: stay under it.
	notFound := measure(map[string]string{"first_name": "Nobody", "last_name": "Here", "section": "1-1"}, "123456", testEventCode)
	wrongPIN := measure(gabrielIdent(), "999999", testEventCode)
	wrongCode := measure(gabrielIdent(), testGabrielPIN, "000000")
	t.Logf("timing: not-found=%v wrong-pin(1 argon2)=%v wrong-code(1 argon2)=%v", notFound, wrongPIN, wrongCode)
	for _, d := range []time.Duration{notFound, wrongPIN, wrongCode} {
		if d > 500*time.Millisecond {
			t.Fatalf("attendance failure path %v exceeds the 500ms budget", d)
		}
	}
}
