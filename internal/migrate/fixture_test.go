package migrate_test

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"attendancething/internal/db"
	"attendancething/internal/migrate"
)

// Fixture mechanism (PR-03 §9 decision, reused by PR-14): runtime generation.
// scripts/make_fixture_db.py builds a synthetic Python-shaped DB via
// tests.seed_copy.build_seed_db; CI generates it and exports its path as
// ATTENDANCE_FIXTURE_DB. Locally, generate it the same way. When the env var
// is absent these tests skip with a clear message. The fixture file is NEVER
// mutated: tests copy it into t.TempDir() first.

var baselineTables = []string{
	"students", "admin_users", "events", "event_participants", "event_codes",
	"attendance_sessions", "failed_attempts", "attendance", "login_sessions",
	"audit_logs", "backups",
}

func fixturePath(t *testing.T) string {
	t.Helper()
	p := os.Getenv("ATTENDANCE_FIXTURE_DB")
	if p == "" {
		t.Skip("ATTENDANCE_FIXTURE_DB not set: generate with `python scripts/make_fixture_db.py <path>` (CI does this)")
	}
	if _, err := os.Stat(p); err != nil {
		t.Skipf("ATTENDANCE_FIXTURE_DB %q not readable: %v", p, err)
	}
	return p
}

func copyFixture(t *testing.T) (*sql.DB, string) {
	t.Helper()
	src := fixturePath(t)
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "fixture-copy.db")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	sqldb, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqldb.Close() })
	return sqldb, path
}

// tableChecksum: SHA-256 over all rows ordered by id, each value formatted
// with %v and joined deterministically. Stable across migration no-ops.
func tableChecksum(t *testing.T, sqldb *sql.DB, table string) (string, int) {
	t.Helper()
	rows, err := sqldb.Query(fmt.Sprintf("SELECT * FROM %q ORDER BY id", table))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	count := 0
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		for _, v := range vals {
			fmt.Fprintf(h, "%v\x00", v)
		}
		fmt.Fprint(h, "\n")
		count++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil)), count
}

func TestPythonFixtureInPlaceCompat(t *testing.T) {
	sqldb, _ := copyFixture(t)
	before := map[string]string{}
	counts := map[string]int{}
	for _, tbl := range baselineTables {
		sum, n := tableChecksum(t, sqldb, tbl)
		before[tbl], counts[tbl] = sum, n
	}
	if counts["students"] == 0 || counts["admin_users"] == 0 {
		t.Fatalf("fixture unexpectedly empty: %v", counts)
	}
	if err := migrate.Apply(testCtx, sqldb); err != nil {
		t.Fatal(err)
	}
	v, found, err := migrate.Version(testCtx, sqldb)
	if err != nil || !found || v != 2 {
		t.Fatalf("Version = %d found=%v err=%v, want 2,true,nil", v, found, err)
	}
	for _, tbl := range baselineTables {
		sum, n := tableChecksum(t, sqldb, tbl)
		if sum != before[tbl] || n != counts[tbl] {
			t.Errorf("%s changed across migration: count %d->%d checksum %s->%s", tbl, counts[tbl], n, before[tbl], sum)
		}
	}
	t.Logf("fixture row counts: %v", counts)
}

type schemaRow struct {
	typ, name, tbl, sql string
}

func readSchema(t *testing.T, sqldb *sql.DB) []schemaRow {
	t.Helper()
	rows, err := sqldb.Query("SELECT type, name, tbl_name, COALESCE(sql,'') FROM sqlite_master ORDER BY type, name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []schemaRow
	for rows.Next() {
		var r schemaRow
		if err := rows.Scan(&r.typ, &r.name, &r.tbl, &r.sql); err != nil {
			t.Fatal(err)
		}
		if r.name == "schema_version" {
			continue // Go-only meta table, not part of Python schema equality
		}
		if r.name == "ix_audit_logs_action_result_time" {
			continue // Go-only perf index (migration 0002, PR-14); Python DBs gain it via the runner too
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// normalizeSQL: collapse whitespace runs to single spaces, drop
// "IF NOT EXISTS ", trim trailing semicolon/space. Anything beyond this
// normalization differing between the two schemas is a failure.
func normalizeSQL(s string) string {
	s = strings.ReplaceAll(s, "IF NOT EXISTS ", "")
	s = strings.TrimSuffix(strings.TrimSpace(s), ";")
	return strings.Join(strings.Fields(s), " ")
}

func TestSchemaEquivalence(t *testing.T) {
	pyDB, _ := copyFixture(t)
	pySchema := readSchema(t, pyDB)
	pyNorm := map[string]string{}
	for _, r := range pySchema {
		pyNorm[r.typ+"/"+r.name+"@"+r.tbl] = normalizeSQL(r.sql)
	}

	goDB, _ := openTemp(t)
	if err := migrate.Apply(testCtx, goDB); err != nil {
		t.Fatal(err)
	}
	goSchema := readSchema(t, goDB)
	if len(goSchema) != len(pySchema) {
		t.Fatalf("schema object counts differ: go=%d python=%d", len(goSchema), len(pySchema))
	}
	for _, r := range goSchema {
		key := r.typ + "/" + r.name + "@" + r.tbl
		want, ok := pyNorm[key]
		if !ok {
			t.Errorf("extra object in Go schema: %s", key)
			continue
		}
		if got := normalizeSQL(r.sql); got != want {
			t.Errorf("schema mismatch for %s:\n go:     %s\n python: %s", key, got, want)
		}
	}
	keys := make([]string, 0, len(pyNorm))
	for k := range pyNorm {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	t.Logf("compared %d schema objects (normalized: whitespace collapse, IF NOT EXISTS strip, trailing ';' trim, sorted row comparison)", len(keys))
}
