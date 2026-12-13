package http

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"attendancething/internal/auth"
	"attendancething/internal/repo"
)

// Opt-in import-cost measurements (PR-07 item 61, extended PR-14 item 120):
// hashing and inserting brand-new students through the real import handler
// inside one transaction. The gate stays fast because both runs are opt-in;
// measured numbers are recorded in docs/rewrite-ledger.md.
//
//	ATTENDANCE_IMPORT_BENCH=1     go test ./internal/http -run TestImport1000RowsArgon2Cost -v -count=1 -timeout 300s
//	ATTENDANCE_IMPORT_BENCH=10000 go test ./internal/http -run TestImport10000RowsArgon2Cost -v -count=1 -timeout 1200s
func TestImport1000RowsArgon2Cost(t *testing.T) {
	if os.Getenv("ATTENDANCE_IMPORT_BENCH") != "1" {
		t.Skip("set ATTENDANCE_IMPORT_BENCH=1 to run the 1,000-row argon2 import measurement")
	}
	runImportCost(t, 1000)
}

func TestImport10000RowsArgon2Cost(t *testing.T) {
	if os.Getenv("ATTENDANCE_IMPORT_BENCH") != "10000" {
		t.Skip("set ATTENDANCE_IMPORT_BENCH=10000 to run the 10,000-row argon2 import measurement")
	}
	runImportCost(t, 10000)
}

func runImportCost(t *testing.T, rows int) {
	t.Helper()
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-bench")
	var csv strings.Builder
	csv.WriteString(importHeader)
	for i := 0; i < rows; i++ {
		fmt.Fprintf(&csv, "202700%04d,First%d,Last%d,BSIT,1,1-%d,%06d\n", i, i, i, i%20+1, i%1000000)
	}
	start := time.Now()
	rec := importAndFollow(t, s, cookie, csv.String(), nil)
	elapsed := time.Since(start)
	createdCell := fmt.Sprintf(`<td data-label="Rows">%d</td>`, rows)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), createdCell) {
		t.Fatalf("import %d rows = %d, body %.300q (want Created %d)", rows, rec.Code, rec.Body.String(), rows)
	}
	_, total, err := store.SearchStudentsPage(context.Background(), repo.StudentQuery{}, 50, 0)
	if err != nil || total != rows {
		t.Fatalf("stored students = %d (err %v), want %d", total, err, rows)
	}
	t.Logf("%d-row import (argon2 hash + insert, one tx): %s", rows, elapsed.Round(time.Millisecond))
}
