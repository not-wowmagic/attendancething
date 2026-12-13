package repo

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"attendancething/internal/db"
	"attendancething/internal/migrate"
)

// TestExplainQueryPlansTopFiveQueries pins the PR-14 item 119 evidence: the
// EXPLAIN QUERY PLAN shape of the five hot queries on a migrated database.
// Full plan text and timings are recorded in docs/rewrite-ledger.md. The
// dashboard case EXPLAINs the production dashboardQuery const directly; the
// other four replicate the repo methods' SQL as of PR-14 (sol-loop R1 S1:
// they are planner-evidence snapshots, not drift-proof bindings - if a repo
// method's SQL changes shape, update the matching case deliberately here).
func TestExplainQueryPlansTopFiveQueries(t *testing.T) {
	ctx := context.Background()
	sqldb, err := db.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqldb.Close() })
	if err := migrate.Apply(ctx, sqldb); err != nil {
		t.Fatal(err)
	}
	store := New(sqldb)
	now := time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)
	evID, err := store.CreateEvent(ctx, Event{
		Name: "Plan Event", Venue: "Gym", EventDate: now,
		AttendanceOpen: now, EventStart: now, LateAfter: now, AttendanceClose: now.Add(time.Hour),
		Status: "active", CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	stID, err := store.CreateStudent(ctx, Student{
		StudentNumber: "2026000001", FirstName: "Ana", LastName: "Cruz",
		Program: "BSIT", YearLevel: "1", Section: "1-1",
		AttendancePINHash: "hash", Status: "active", CreatedAt: now, UpdatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddParticipant(ctx, evID, stID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendAudit(ctx, AuditLog{
		Timestamp: now, Action: "attendance_submitted", Result: "success",
	}); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		query   string
		args    []any
		want    []string
		wantNot []string
	}{
		{
			name:  "dashboard aggregate",
			query: dashboardQuery,
			args:  []any{evID, evID, evID, evID, evID},
			want: []string{
				"SEARCH event_participants USING COVERING INDEX ix_event_participants_event_id",
				"SEARCH a USING INDEX ix_attendance_event_time",
			},
			wantNot: []string{"SCAN attendance", "SCAN students"},
		},
		{
			name:  "current-event resolution",
			query: "SELECT " + eventCols + " FROM events WHERE status = 'active' AND event_date = ? ORDER BY attendance_open, id",
			args:  []any{"2026-12-13"},
			want:  []string{"SEARCH events USING INDEX ix_events_status"},
		},
		{
			name: "students search page",
			query: "SELECT " + studentCols + " FROM students WHERE " +
				"(student_number LIKE ? OR first_name LIKE ? OR last_name LIKE ? OR program LIKE ? OR section LIKE ?) " +
				"ORDER BY last_name, first_name, id LIMIT ? OFFSET ?",
			args: []any{"%cru%", "%cru%", "%cru%", "%cru%", "%cru%", 50, 0},
			want: []string{"SCAN students"},
		},
		{
			name:    "audit filtered list",
			query:   "SELECT " + auditCols + " FROM audit_logs WHERE action = ? AND result = ? ORDER BY timestamp DESC, id DESC LIMIT ? OFFSET ?",
			args:    []any{"attendance_submitted", "success", 50, 0},
			want:    []string{"SEARCH audit_logs USING INDEX ix_audit_logs_action_result_time (action=? AND result=?)"},
			wantNot: []string{"TEMP B-TREE"},
		},
		{
			name:  "attendance unique lookup",
			query: "SELECT " + attendanceCols + " FROM attendance WHERE event_id = ? AND student_id = ?",
			args:  []any{evID, stID},
			want:  []string{"SEARCH attendance USING INDEX sqlite_autoindex_attendance_1 (event_id=? AND student_id=?)"},
		},
	}
	for _, tc := range cases {
		plan := explainPlan(t, sqldb, tc.query, tc.args...)
		t.Logf("%s plan:\n%s", tc.name, plan)
		for _, want := range tc.want {
			if !strings.Contains(plan, want) {
				t.Errorf("%s plan missing %q:\n%s", tc.name, want, plan)
			}
		}
		for _, unwanted := range tc.wantNot {
			if strings.Contains(plan, unwanted) {
				t.Errorf("%s plan unexpectedly contains %q:\n%s", tc.name, unwanted, plan)
			}
		}
	}
}

func explainPlan(t *testing.T, sqldb *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := sqldb.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN %q: %v", query, err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan plan row: %v", err)
		}
		lines = append(lines, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}
	return strings.Join(lines, "\n")
}
