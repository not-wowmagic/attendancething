package http

import (
	"bytes"
	"context"
	"log/slog"
	stdhttp "net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
)

var pinValuePattern = regexp.MustCompile(`class="pin-value"[^>]*>(\d{6})<`)

func displayedPIN(t *testing.T, body string) string {
	t.Helper()
	m := pinValuePattern.FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no six-digit pin-value in page: %.400q", body)
	}
	return m[1]
}

func TestRegeneratePINOneTimeDisplayNoStoreAndNoLeaks(t *testing.T) {
	s, store := newAuthServer(t)
	id := mustCreateStudent(t, store, "2026000001", "Gabriel", "M", "Wong", "BSIT", "1-1")
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-pin")
	var logs bytes.Buffer
	s.logger = slog.New(slog.NewTextHandler(&logs, nil))
	ctx := context.Background()
	before, err := store.GetStudentByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}

	rec := adminPost(s, "/admin/students/1/regenerate-pin", cookie, url.Values{})
	if rec.Code != 303 || rec.Header().Get("Location") != "/admin/students/1/pin" {
		t.Fatalf("regenerate = %d Location %q, body %.300q", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	page := adminGet(s, "/admin/students/1/pin", cookie)
	if page.Code != 200 {
		t.Fatalf("pin page = %d", page.Code)
	}
	if got := page.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if got := page.Header().Get("Pragma"); got != "no-cache" {
		t.Errorf("Pragma = %q", got)
	}
	body := page.Body.String()
	for _, want := range []string{"New attendance PIN", "DISPLAYED ONCE", "Gabriel M Wong", "cannot be shown again"} {
		if !strings.Contains(body, want) {
			t.Errorf("pin page missing %q", want)
		}
	}
	pin := displayedPIN(t, body)

	after, err := store.GetStudentByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if after.AttendancePINHash == before.AttendancePINHash {
		t.Fatal("PIN hash did not change")
	}
	if !auth.VerifyPassword(after.AttendancePINHash, pin) || auth.VerifyPassword(after.AttendancePINHash, "582193") {
		t.Fatal("stored hash must verify the new PIN and reject the old one")
	}
	rows := auditRows(t, store, "student_pin_regenerated")
	if len(rows) != 1 || rows[0].Result != "success" || rows[0].MetadataJSON != "{}" ||
		rows[0].StudentID == nil || *rows[0].StudentID != id {
		t.Fatalf("regenerate audit = %+v", rows)
	}
	if strings.Contains(rows[0].MetadataJSON, pin) {
		t.Fatal("audit metadata contains the PIN")
	}
	if strings.Contains(logs.String(), pin) {
		t.Fatalf("request logs contain the PIN: %q", logs.String())
	}

	// Refresh: one-shot state is gone, no PIN on the page or in the logs.
	refresh := adminGet(s, "/admin/students/1/pin", cookie)
	if refresh.Code != 200 || !strings.Contains(refresh.Body.String(), "already displayed") {
		t.Fatalf("refresh = %d %.300q", refresh.Code, refresh.Body.String())
	}
	if strings.Contains(refresh.Body.String(), pin) || pinValuePattern.MatchString(refresh.Body.String()) {
		t.Fatal("refresh re-displayed the PIN")
	}
	if got := refresh.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("refresh Cache-Control = %q, want no-store", got)
	}
	if strings.Contains(logs.String(), pin) {
		t.Fatalf("refresh logs contain the PIN: %q", logs.String())
	}
}

func TestRegeneratePINOldPINStopsPublicCheckIn(t *testing.T) {
	s, store := newAuthServer(t)
	_, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-pin")
	oldPIN := testGabrielPIN
	newPIN := oldPIN
	for attempts := 0; newPIN == oldPIN && attempts < 3; attempts++ {
		rec := adminPost(s, "/admin/students/"+itoa(students["Gabriel"])+"/regenerate-pin", cookie, url.Values{})
		if rec.Code != 303 {
			t.Fatalf("regenerate = %d", rec.Code)
		}
		newPIN = displayedPIN(t, adminGet(s, "/admin/students/"+itoa(students["Gabriel"])+"/pin", cookie).Body.String())
	}
	if newPIN == oldPIN {
		t.Fatal("could not obtain a different synthetic PIN")
	}

	session, csrf := publicFlow(t, s, nil)
	old := validGabriel(csrf.Value)
	old.Set("attendance_pin", oldPIN)
	denied := postForm(s, "/attendance", old, session, csrf)
	if denied.Code != 400 || !strings.Contains(htmlUnescape(denied.Body.String()), msgPinCodeInvalid) {
		t.Fatalf("old PIN = %d %.300q, want generic 400", denied.Code, denied.Body.String())
	}
	if got := auditRows(t, store, "attendance_submitted"); len(got) != 0 {
		t.Fatalf("old PIN must not record attendance: %+v", got)
	}

	fresh := validGabriel(csrf.Value)
	fresh.Set("attendance_pin", newPIN)
	ok := postForm(s, "/attendance", fresh, session, csrf)
	if ok.Code != 200 || !strings.Contains(ok.Body.String(), "Attendance recorded") {
		t.Fatalf("new PIN = %d %.300q", ok.Code, ok.Body.String())
	}
}

func TestRegeneratePINRoleCSRFAndMissingStudent(t *testing.T) {
	s, store := newAuthServer(t)
	mustCreateStudent(t, store, "2026000001", "Gabriel", "M", "Wong", "BSIT", "1-1")
	staff := seedAdminToken(t, store, "staff", auth.RoleStaff, "token-pin-staff")
	event := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-pin-event")

	if rec := adminPost(s, "/admin/students/1/regenerate-pin", staff, url.Values{}); rec.Code != 303 ||
		rec.Header().Get("Location") != "/admin/login" {
		t.Errorf("staff regenerate = %d, want role denial", rec.Code)
	}
	if rec := adminPost(s, "/admin/students/1/regenerate-pin", event, url.Values{"csrf": {"bogus"}}); rec.Code != 403 {
		t.Errorf("bad csrf = %d, want 403", rec.Code)
	}
	if rec := adminPost(s, "/admin/students/9999/regenerate-pin", event, url.Values{}); rec.Code != 404 ||
		!strings.Contains(rec.Body.String(), msgAdminStudentNotFound) {
		t.Errorf("missing student = %d %.200q, want 404 Student not found", rec.Code, rec.Body.String())
	}
	if rec := adminGet(s, "/admin/students/9999/pin", event); rec.Code != 404 {
		t.Errorf("missing pin page = %d, want 404", rec.Code)
	}
	if rec := adminGet(s, "/admin/students/abc/pin", event); rec.Code != 404 {
		t.Errorf("bad id pin page = %d, want 404", rec.Code)
	}
	if rec := adminGet(s, "/admin/students/1/pin", nil); rec.Code != stdhttp.StatusSeeOther {
		t.Errorf("anonymous pin page = %d, want redirect", rec.Code)
	}
}

func TestPINDisplayStoreOneShot(t *testing.T) {
	st := newPINDisplayStore()
	now := authTestNow
	st.put(11, 5, "123456", now)
	if pin, ok := st.take(11, 6, now); ok || pin != "" {
		t.Fatal("a different student must not consume or receive the display")
	}
	if pin, ok := st.take(11, 5, now); !ok || pin != "123456" {
		t.Fatal("owner take failed")
	}
	if _, ok := st.take(11, 5, now); ok {
		t.Fatal("second take must fail (one-shot)")
	}
	st.put(12, 5, "654321", now)
	if _, ok := st.take(12, 5, now.Add(pinDisplayTTL+time.Second)); ok {
		t.Fatal("expired display must not be readable")
	}
}

func TestPINStoreNeverServesAnotherSessionsStudent(t *testing.T) {
	s, store := newAuthServer(t)
	mustCreateStudent(t, store, "2026000001", "Gabriel", "M", "Wong", "BSIT", "1-1")
	one := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-pin-one")
	two := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, "token-pin-two")
	if rec := adminPost(s, "/admin/students/1/regenerate-pin", one, url.Values{}); rec.Code != 303 {
		t.Fatalf("regenerate = %d", rec.Code)
	}
	if body := adminGet(s, "/admin/students/1/pin", two).Body.String(); strings.Contains(body, "pin-value") {
		t.Fatal("another admin session must not see the one-time PIN")
	}
}
