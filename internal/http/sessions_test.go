package http

import (
	"context"
	"encoding/json"
	stdhttp "net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

const sessionsAdminToken = "token-sessions-admin"

func seedUsedSessionID(t *testing.T, store *repo.Store, evID int64) int64 {
	t.Helper()
	sess, err := store.GetSessionByTokenHash(context.Background(), evID, auth.Digest("seed-session-token"))
	if err != nil {
		t.Fatal(err)
	}
	return sess.ID
}

func TestSessionsPageListsUsedAndEmptyState(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, sessionsAdminToken)
	// Empty first.
	rec := adminGet(s, "/admin/sessions", cookie)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "No used device sessions.") {
		t.Fatalf("empty page = %d %.300q", rec.Code, rec.Body.String())
	}
	seedUsedSession(t, store, ev.ID, students["Ana"], authTestNow, true)
	rec = adminGet(s, "/admin/sessions", cookie)
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("page = %d", rec.Code)
	}
	for _, want := range []string{"Ana Cruz", "2026000002", "Seed Event", "Allow one more", `action="/admin/sessions/`} {
		if !strings.Contains(body, want) {
			t.Errorf("sessions page missing %q", want)
		}
	}
}

func TestSessionOverrideValidationAuditAndGuards(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	seedUsedSession(t, store, ev.ID, students["Ana"], authTestNow, true)
	id := seedUsedSessionID(t, store, ev.ID)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, sessionsAdminToken)
	path := "/admin/sessions/" + strconv.FormatInt(id, 10) + "/override"

	// Reason boundaries: 7 trimmed runes rejected, 8 accepted.
	rec := adminPost(s, path, cookie, url.Values{"reason": {"1234567"}})
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgOverrideReason) {
		t.Fatalf("7-rune reason = %d %.200q, want 400 reason copy", rec.Code, rec.Body.String())
	}
	rec = adminPost(s, path, cookie, url.Values{"reason": {"  1234567  "}})
	if rec.Code != 400 {
		t.Fatalf("padded 7-rune reason = %d, want 400", rec.Code)
	}
	// Multibyte: 8 runes of é pass (Python len() counts code points).
	rec = adminPost(s, path, cookie, url.Values{"reason": {"éééééééé"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/sessions" {
		t.Fatalf("8-rune reason = %d Location %q, want 303 sessions", rec.Code, rec.Header().Get("Location"))
	}
	sess, err := store.GetSessionByID(context.Background(), id)
	if err != nil || !sess.OverrideAllowed {
		t.Fatalf("session after override = %+v err=%v", sess, err)
	}
	rows := auditActions(t, store, "device_session_override")
	if len(rows) != 1 || rows[0].Result != "success" {
		t.Fatalf("override audits = %+v", rows)
	}
	if rows[0].EventID == nil || *rows[0].EventID != ev.ID || rows[0].StudentID == nil || *rows[0].StudentID != students["Ana"] ||
		rows[0].SessionID == nil || *rows[0].SessionID != id {
		t.Fatalf("audit linkage = %+v", rows[0])
	}
	var meta map[string]string
	if err := json.Unmarshal([]byte(rows[0].MetadataJSON), &meta); err != nil {
		t.Fatal(err)
	}
	if meta["reason"] != "éééééééé" {
		t.Fatalf("audit reason = %q", meta["reason"])
	}

	// Unknown id and unused session both 404 with Python's copy.
	rec = adminPost(s, "/admin/sessions/9999/override", cookie, url.Values{"reason": {"verified shared device"}})
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), msgUsedSessionMissing) {
		t.Fatalf("unknown override = %d %.200q, want 404 copy", rec.Code, rec.Body.String())
	}
	unusedID, err := store.CreateSession(context.Background(), repo.AttendanceSession{
		EventID: ev.ID, SessionTokenHash: auth.Digest("unused-tok"), CSRFTokenHash: auth.Digest("unused-csrf"),
		FirstSeen: authTestNow, Used: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	rec = adminPost(s, "/admin/sessions/"+strconv.FormatInt(unusedID, 10)+"/override", cookie, url.Values{"reason": {"verified shared device"}})
	if rec.Code != 404 {
		t.Fatalf("unused override = %d, want 404", rec.Code)
	}

	// Staff are denied by the role gate (303 to login, flag untouched).
	staffCookie := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-sessions-staff")
	rec = adminPost(s, path, staffCookie, url.Values{"reason": {"verified shared device"}})
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
		t.Fatalf("staff override = %d Location %q, want 303 login", rec.Code, rec.Header().Get("Location"))
	}
	if rows := auditActions(t, store, "device_session_override"); len(rows) != 1 {
		t.Fatalf("denied override audited: %d rows, want 1", len(rows))
	}
}

func TestSessionOverrideEndToEndPublicSecondSubmission(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	publicCookie := seedUsedSession(t, store, ev.ID, students["Ana"], authTestNow, true)
	id := seedUsedSessionID(t, store, ev.ID)
	adminCookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, sessionsAdminToken)
	rec := adminPost(s, "/admin/sessions/"+strconv.FormatInt(id, 10)+"/override", adminCookie, url.Values{"reason": {"verified shared device"}})
	if rec.Code != 303 {
		t.Fatalf("override = %d %.200q", rec.Code, rec.Body.String())
	}
	// Exactly one more public submission succeeds (Gabriel), then the
	// device is locked again for the next attempt (Ben).
	pubCSRF := &stdhttp.Cookie{Name: publicCSRFCookieName, Value: "seed-csrf-token"}
	rec = postForm(s, "/attendance", validGabriel("seed-csrf-token"), publicCookie, pubCSRF)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Attendance recorded") {
		t.Fatalf("second submission = %d %.300q, want recorded", rec.Code, rec.Body.String())
	}
	sess, err := store.GetSessionByID(context.Background(), id)
	if err != nil || !sess.Used || sess.OverrideAllowed {
		t.Fatalf("session after second submission = %+v err=%v, want used + override consumed", sess, err)
	}
	values := url.Values{
		"first_name": {"Ben"}, "last_name": {"Torres"}, "section": {"1-2"},
		"csrf": {"seed-csrf-token"}, "attendance_pin": {testBenPIN}, "event_code": {testEventCode},
	}
	rec = postForm(s, "/attendance", values, publicCookie, pubCSRF)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), msgDeviceSubmitted) {
		t.Fatalf("third attempt = %d %.300q, want device locked", rec.Code, rec.Body.String())
	}
}
