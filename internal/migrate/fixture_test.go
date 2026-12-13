package migrate_test

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"attendancething/internal/db"
	"attendancething/internal/fixture"
	"attendancething/internal/migrate"
)

// The Python-shaped fixture is generated in Go from a verbatim capture of a
// Python-created database's sqlite_master (internal/fixture/python_schema.sql,
// no schema_version table). PR-16 replaced the PR-03 Python generator
// (scripts/make_fixture_db.py + ATTENDANCE_FIXTURE_DB) and its skip path, so
// these tests always run: a fresh Python-shaped DB per test, never mutated.

var baselineTables = []string{
	"students", "admin_users", "events", "event_participants", "event_codes",
	"attendance_sessions", "failed_attempts", "attendance", "login_sessions",
	"audit_logs", "backups",
}

func pythonFixture(t *testing.T) (*sql.DB, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "python-shape.db")
	if err := fixture.Build(path, fixture.Options{}); err != nil {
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
	sqldb, _ := pythonFixture(t)
	before := map[string]string{}
	counts := map[string]int{}
	for _, tbl := range baselineTables {
		sum, n := tableChecksum(t, sqldb, tbl)
		before[tbl], counts[tbl] = sum, n
	}
	if counts["students"] == 0 || counts["admin_users"] == 0 {
		t.Fatalf("fixture unexpectedly empty: %v", counts)
	}
	if _, found, err := migrate.Version(testCtx, sqldb); err != nil || found {
		t.Fatalf("fixture should be a version-less Python shape: found=%v err=%v", found, err)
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
	pyDB, _ := pythonFixture(t)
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
