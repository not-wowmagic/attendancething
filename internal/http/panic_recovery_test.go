package http

import (
	"bytes"
	"context"
	"log/slog"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"attendancething/internal/repo"
)

// TestPanicRecoveryAuditsAndLeaksNothing pins PR-14 item 122: a panicking
// handler returns the templated 500 (no stack/goroutine/panic-value leak),
// logs the panic server-side, and writes an internal_error audit row whose
// metadata is exactly method+path.
func TestPanicRecoveryAuditsAndLeaksNothing(t *testing.T) {
	s, store, _ := newPublicServerDB(t)
	var buf bytes.Buffer
	s.logger = slog.New(slog.NewTextHandler(&buf, nil))
	mux := stdhttp.NewServeMux()
	s.registerRoutes(mux)
	mux.HandleFunc("GET /panic-probe", func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		panic("boom-secret-value")
	})
	h := s.wrap(mux)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(stdhttp.MethodGet, "/panic-probe", nil))

	if rec.Code != stdhttp.StatusInternalServerError {
		t.Fatalf("panic status = %d, want 500", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<!doctype html>") || !strings.Contains(body, "500") {
		t.Fatalf("panic body = %.200q, want templated 500 page", body)
	}
	for _, leak := range []string{"boom-secret-value", "goroutine", "panic(", ".go:"} {
		if strings.Contains(body, leak) {
			t.Fatalf("panic body leaks %q: %.300q", leak, body)
		}
	}
	// Structured log: panic line server-side + request line with status 500.
	logs := buf.String()
	for _, want := range []string{"panic", "boom-secret-value", "method=GET", "path=/panic-probe", "status=500"} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs missing %q:\n%s", want, logs)
		}
	}
	// Audit row: internal_error/error, metadata exactly method+path.
	rows, err := store.ListAudit(context.Background(),
		repo.AuditFilter{Action: auditActionInternalError}, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("internal_error audit rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row.Result != "error" {
		t.Fatalf("audit result = %q, want error", row.Result)
	}
	if want := `{"method":"GET","path":"/panic-probe"}`; row.MetadataJSON != want {
		t.Fatalf("audit metadata = %q, want %q", row.MetadataJSON, want)
	}
	if strings.Contains(row.MetadataJSON, "boom") {
		t.Fatalf("audit metadata leaks panic value: %q", row.MetadataJSON)
	}
}

// TestPanicAfterPartialWriteStillAudits pins the documented edge: headers
// already sent, so no second render — but the panic is still logged/audited.
func TestPanicAfterPartialWriteStillAudits(t *testing.T) {
	s, store, _ := newPublicServerDB(t)
	mux := stdhttp.NewServeMux()
	s.registerRoutes(mux)
	mux.HandleFunc("GET /partial-probe", func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		_, _ = w.Write([]byte("partial"))
		panic("late-boom")
	})
	rec := httptest.NewRecorder()
	s.wrap(mux).ServeHTTP(rec, httptest.NewRequest(stdhttp.MethodGet, "/partial-probe", nil))
	if rec.Code != 200 || rec.Body.String() != "partial" {
		t.Fatalf("partial write = %d %q, want the already-sent 200 partial body", rec.Code, rec.Body.String())
	}
	rows, err := store.ListAudit(context.Background(),
		repo.AuditFilter{Action: auditActionInternalError}, 10, 0)
	if err != nil || len(rows) != 1 {
		t.Fatalf("audit rows = %d err=%v, want 1 internal_error row", len(rows), err)
	}
}
