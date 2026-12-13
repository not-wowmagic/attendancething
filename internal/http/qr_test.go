package http

import (
	"bytes"
	"image/png"
	"strings"
	"testing"

	"github.com/makiuchi-d/gozxing"
	zqrcode "github.com/makiuchi-d/gozxing/qrcode"

	"attendancething/internal/auth"
)

// decodeQRCodePayload decodes a generated QR PNG back to its text with a
// pure-Go ZXing port (test-only dependency, §9): the endpoint's proof is
// a real decode of the served bytes, not a re-encode comparison.
func decodeQRCodePayload(t *testing.T, pngBytes []byte) string {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("qr response is not a PNG: %v", err)
	}
	bmp, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		t.Fatal(err)
	}
	res, err := zqrcode.NewQRCodeReader().DecodeWithoutHints(bmp)
	if err != nil {
		t.Fatalf("decode qr png: %v", err)
	}
	return res.GetText()
}

func TestEventQRDecodesToCheckinURLOnly(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedDashboardAttendance(t, store)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	path := "/admin/events/" + itoa(ev.ID) + "/qr.png"
	rec := adminGet(s, path, cookie)
	if rec.Code != 200 {
		t.Fatalf("GET qr = %d body %.200q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Errorf("Content-Type = %q, want image/png", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if !bytes.HasPrefix(rec.Body.Bytes(), []byte{0x89, 'P', 'N', 'G'}) {
		t.Error("qr body missing PNG magic")
	}
	// httptest requests carry Host example.com; plain-HTTP config.
	want := "http://example.com/?e=" + itoa(ev.ID)
	if got := decodeQRCodePayload(t, rec.Body.Bytes()); got != want {
		t.Fatalf("decoded payload = %q, want exactly %q (public URL only, no code/PIN/secret)", got, want)
	}
	for _, secret := range []string{"741926", "582193", "?e=" + itoa(ev.ID) + "&"} {
		if strings.Contains(decodeQRCodePayload(t, rec.Body.Bytes()), secret) {
			t.Errorf("payload leaks %q", secret)
		}
	}
	// Deterministic: a second fetch returns identical bytes.
	rec2 := adminGet(s, path, cookie)
	if !bytes.Equal(rec.Body.Bytes(), rec2.Body.Bytes()) {
		t.Error("qr PNG must be deterministic for a fixed payload")
	}
	// Unknown event is a templated 404.
	if rec := adminGet(s, "/admin/events/9999/qr.png", cookie); rec.Code != 404 ||
		!strings.Contains(rec.Body.String(), msgEventNotFound) {
		t.Errorf("qr unknown event = %d %.160q, want 404", rec.Code, rec.Body.String())
	}
}

func TestEventQRSchemeFollowsSecureCookies(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedDashboardAttendance(t, store)
	s.cfg.SecureCookies = true
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, eventAdminToken)
	rec := adminGet(s, "/admin/events/"+itoa(ev.ID)+"/qr.png", cookie)
	if rec.Code != 200 {
		t.Fatalf("GET qr = %d", rec.Code)
	}
	want := "https://example.com/?e=" + itoa(ev.ID)
	if got := decodeQRCodePayload(t, rec.Body.Bytes()); got != want {
		t.Fatalf("secure payload = %q, want %q", got, want)
	}
}

func TestEventQRRolesAndAnonymous(t *testing.T) {
	s, store := newAuthServer(t)
	ev := seedDashboardAttendance(t, store)
	path := "/admin/events/" + itoa(ev.ID) + "/qr.png"
	for _, denied := range []struct{ username, role, token string }{
		{"viewer", auth.RoleViewer, "token-qr-viewer"},
		{"staff", auth.RoleStaff, "token-qr-staff"},
	} {
		cookie := seedAdminToken(t, store, denied.username, denied.role, denied.token)
		rec := adminGet(s, path, cookie)
		if rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
			t.Errorf("qr as %s = %d Location %q, want 303 login", denied.role, rec.Code, rec.Header().Get("Location"))
		}
	}
	super := seedAdminToken(t, store, "admin", auth.RoleSuperAdmin, "token-qr-super")
	if rec := adminGet(s, path, super); rec.Code != 200 {
		t.Errorf("qr as super_admin = %d, want 200", rec.Code)
	}
	if rec := adminGet(s, path, nil); rec.Code != 303 || rec.Header().Get("Location") != "/admin/login" {
		t.Errorf("qr anonymous = %d, want 303 login", rec.Code)
	}
}
