package http

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

// PR-14 item 123 readiness failure states: 503 with a generic detail, the
// underlying error never leaked into the body.
func decodeHealth(t *testing.T, rec *httptest.ResponseRecorder) healthResponse {
	t.Helper()
	var body healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode health: %v (body %q)", err, rec.Body.String())
	}
	return body
}

func TestHealthUnavailableWithoutStore(t *testing.T) {
	s, _ := testServer(t) // nil store
	body := decodeHealth(t, get(t, s, "/health"))
	rec := get(t, s, "/health")
	if rec.Code != 503 || body.Status != "error" || body.DB != "error" || body.SchemaVersion != 0 {
		t.Fatalf("nil-store health = %d %+v, want 503 error/error/0", rec.Code, body)
	}
	if body.Detail != "database unavailable" {
		t.Fatalf("detail = %q, want database unavailable", body.Detail)
	}
}

func TestHealthMigrationsPending(t *testing.T) {
	s, _, sqldb := newPublicServerDB(t)
	// Simulate a pre-migration DB: no schema_version table to read.
	if _, err := sqldb.Exec("DROP TABLE schema_version"); err != nil {
		t.Fatal(err)
	}
	rec := get(t, s, "/health")
	body := decodeHealth(t, rec)
	if rec.Code != 503 || body.Status != "error" || body.DB != "ok" || body.SchemaVersion != 0 ||
		body.Detail != "migrations pending" {
		t.Fatalf("pending health = %d %+v, want 503 db ok, schema 0, migrations pending", rec.Code, body)
	}
}

func TestHealthSchemaNewerThanBinary(t *testing.T) {
	s, _, sqldb := newPublicServerDB(t)
	if _, err := sqldb.Exec("INSERT INTO schema_version (version, name, applied_at) VALUES (99, 'future', '2026-01-01 00:00:00')"); err != nil {
		t.Fatal(err)
	}
	rec := get(t, s, "/health")
	body := decodeHealth(t, rec)
	if rec.Code != 503 || body.SchemaVersion != 99 || body.Detail != "database schema is newer than this binary" {
		t.Fatalf("newer-schema health = %d %+v, want 503 schema 99 newer detail", rec.Code, body)
	}
}
