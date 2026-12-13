package http

import (
	"io"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// opaqueReader hides the concrete reader type so httptest.NewRequest cannot
// infer ContentLength (the chunked-upload shape).
type opaqueReader struct{ io.Reader }

func postBody(s *Server, path string, body io.Reader) *httptest.ResponseRecorder {
	req := httptest.NewRequest(stdhttp.MethodPost, path, body)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestBodyLimitCapsAreDocumented(t *testing.T) {
	if MaxFormBodyBytes != 64<<10 {
		t.Fatalf("MaxFormBodyBytes = %d, want 64 KiB", MaxFormBodyBytes)
	}
	if MaxImportBodyBytes != 2<<20 {
		t.Fatalf("MaxImportBodyBytes = %d, want 2 MiB", MaxImportBodyBytes)
	}
}

func TestOversizedFormBodyRejected413(t *testing.T) {
	s, _ := testServer(t)
	oversized := strings.Repeat("a", MaxFormBodyBytes+1)
	for name, body := range map[string]io.Reader{
		"known-length": strings.NewReader(oversized),
		"chunked":      opaqueReader{strings.NewReader(oversized)},
	} {
		rec := postBody(s, "/admin/login", body)
		if rec.Code != stdhttp.StatusRequestEntityTooLarge {
			t.Errorf("%s oversized form = %d, want 413 (body %.120q)", name, rec.Code, rec.Body.String())
			continue
		}
		if !strings.Contains(rec.Body.String(), "413") {
			t.Errorf("%s 413 body = %.200q, want templated page", name, rec.Body.String())
		}
	}
}

func TestImportRouteUsesLargerCap(t *testing.T) {
	// Nil-store server: the import handler answers its templated 500 before
	// touching the body, so any non-413 status proves the 2 MiB import cap
	// (not the 64 KiB form cap) governed this route.
	s, _ := testServer(t)
	between := strings.Repeat("a", MaxFormBodyBytes+1000)
	if rec := postBody(s, "/admin/students/import", strings.NewReader(between)); rec.Code == stdhttp.StatusRequestEntityTooLarge {
		t.Fatalf("import body over form cap but under import cap = 413, want handler reached (not 413)")
	}
	over := strings.Repeat("a", MaxImportBodyBytes+1)
	rec := postBody(s, "/admin/students/import", opaqueReader{strings.NewReader(over)})
	// Import keeps its PR-07 domain copy: 400 + msgImportTooLarge, not 413.
	if rec.Code != stdhttp.StatusBadRequest || !strings.Contains(rec.Body.String(), msgImportTooLarge) {
		t.Fatalf("chunked import body over 2 MiB = %d %q, want 400 import copy", rec.Code, rec.Body.String())
	}
}

func TestSmallFormBodyStillReachesHandler(t *testing.T) {
	s, _ := testServer(t)
	// Nil store => the login handler's templated 500, proving a normal-size
	// POST passes the limiter untouched.
	rec := postBody(s, "/admin/login", strings.NewReader("username=x&password=y"))
	if rec.Code != stdhttp.StatusInternalServerError {
		t.Fatalf("small form POST = %d, want handler 500 (nil store), body %.160q", rec.Code, rec.Body.String())
	}
}
