package http

import (
	"context"
	stdhttp "net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestDuplicateStormParallelSubmitsRecordExactlyOneRow pins PR-14 item 124:
// 50 devices submit the same student concurrently; the UNIQUE(event,
// student) constraint plus the duplicate mapping admit exactly one row —
// one 200 success, 49 friendly already-recorded 400s, never a 500.
func TestDuplicateStormParallelSubmitsRecordExactlyOneRow(t *testing.T) {
	s, store := newAuthServer(t)
	ev, students := seedPublicFixture(t, store, -30*time.Minute, time.Hour)

	const devices = 50
	type device struct{ session, csrf *stdhttp.Cookie }
	devs := make([]device, devices)
	for i := range devs {
		rec := getPublic(s, "/")
		if rec.Code != 200 {
			t.Fatalf("GET / device %d = %d", i, rec.Code)
		}
		session, csrf := publicCookies(t, rec)
		devs[i] = device{session, csrf}
	}

	handler := s.Handler()
	type result struct {
		code int
		body string
	}
	results := make(chan result, devices)
	var wg sync.WaitGroup
	for _, d := range devs {
		wg.Add(1)
		go func(d device) {
			defer wg.Done()
			form := url.Values{
				"csrf":           {d.csrf.Value},
				"first_name":     {"Gabriel"},
				"last_name":      {"Wong"},
				"section":        {"1-1"},
				"attendance_pin": {testGabrielPIN},
				"event_code":     {testEventCode},
			}
			req := httptest.NewRequest(stdhttp.MethodPost, "/attendance", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(d.session)
			req.AddCookie(d.csrf)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			results <- result{code: rec.Code, body: rec.Body.String()}
		}(d)
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Minute):
		t.Fatal("duplicate storm did not finish within 2 minutes")
	}
	close(results)

	success, duplicates := 0, 0
	for r := range results {
		switch {
		case r.code == 200:
			success++
		case r.code == 400 && strings.Contains(r.body, msgDuplicate):
			duplicates++
		default:
			t.Errorf("storm response = %d %.200q, want 200 once + 400 already-recorded otherwise", r.code, r.body)
		}
	}
	if success != 1 || duplicates != devices-1 {
		t.Fatalf("storm outcomes = %d success / %d duplicates, want 1 / %d", success, duplicates, devices-1)
	}

	ctx := context.Background()
	if _, err := store.GetAttendance(ctx, ev.ID, students["Gabriel"]); err != nil {
		t.Fatalf("winner attendance row missing: %v", err)
	}
	present, err := store.CountAttendanceByStatus(ctx, ev.ID, "present")
	if err != nil {
		t.Fatal(err)
	}
	late, err := store.CountAttendanceByStatus(ctx, ev.ID, "late")
	if err != nil {
		t.Fatal(err)
	}
	if present+late != 1 {
		t.Fatalf("attendance rows for event = %d, want exactly 1", present+late)
	}
	if rows := auditRows(t, store, "attendance_submitted"); len(rows) != 1 {
		t.Fatalf("attendance_submitted audit rows = %d, want 1", len(rows))
	}
}
