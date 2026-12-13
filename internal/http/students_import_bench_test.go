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

// TestImport1000RowsArgon2Cost measures the spec item 61 budget: hashing and
// inserting 1,000 brand-new students through the real import handler inside
// one transaction. The gate stays fast because the run is opt-in; the
// measured numbers are recorded in docs/rewrite-ledger.md.
//
//	ATTENDANCE_IMPORT_BENCH=1 go test ./internal/http -run TestImport1000RowsArgon2Cost -v -timeout 300s
func TestImport1000RowsArgon2Cost(t *testing.T) {
	if os.Getenv("ATTENDANCE_IMPORT_BENCH") != "1" {
		t.Skip("set ATTENDANCE_IMPORT_BENCH=1 to run the 1,000-row argon2 import measurement")
	}
	s, store := newAuthServer(t)
	cookie := seedAdminToken(t, store, "eventadmin", auth.RoleEventAdmin, "token-bench")
	var csv strings.Builder
	csv.WriteString(importHeader)
	for i := 0; i < 1000; i++ {
		fmt.Fprintf(&csv, "202700%04d,First%d,Last%d,BSIT,1,1-%d,%06d\n", i, i, i, i%20+1, i%1000000)
	}
	start := time.Now()
	rec := importCSV(t, s, cookie, csv.String(), nil)
	elapsed := time.Since(start)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Created</td><td>1000") {
		t.Fatalf("import = %d, body %.300q", rec.Code, rec.Body.String())
	}
	_, total, err := store.SearchStudentsPage(context.Background(), repo.StudentQuery{}, 50, 0)
	if err != nil || total != 1000 {
		t.Fatalf("stored students = %d (err %v), want 1000", total, err)
	}
	t.Logf("1,000-row import (argon2 hash + insert, one tx): %s; budget <60s", elapsed.Round(time.Millisecond))
	if elapsed > 60*time.Second {
		t.Logf("OVER BUDGET on this machine: log honestly in the ledger, do not treat as a hard stop (spec item 61)")
	}
}
