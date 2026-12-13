package cli

import (
	"fmt"
	stdhttp "net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPercentilesMatchPythonIndexes(t *testing.T) {
	cases := []struct {
		name                      string
		in                        []float64
		wantP50, wantP95, wantMax float64
	}{
		// n=100: p50 idx 50 -> 51; p95 idx int(95)-1=94 -> 95.
		{"hundred", seq(100, true), 51, 95, 100},
		// n=20: p50 idx 10 -> 11; p95 idx int(19)-1=18 -> 19.
		{"twenty", seq(20, false), 11, 19, 20},
		// n=2: p50 idx 1 -> 2; p95 idx int(1.9)-1=0 -> 1.
		{"two", []float64{2, 1}, 2, 1, 2},
		// n=1: every index is the sole element (Python -1 wraps).
		{"one", []float64{7}, 7, 7, 7},
	}
	for _, c := range cases {
		orig := append([]float64(nil), c.in...)
		p50, p95, maxv := percentiles(c.in)
		if p50 != c.wantP50 || p95 != c.wantP95 || maxv != c.wantMax {
			t.Errorf("%s: percentiles(%v) = p50=%v p95=%v max=%v, want %v/%v/%v",
				c.name, orig, p50, p95, maxv, c.wantP50, c.wantP95, c.wantMax)
		}
		for i := range orig {
			if orig[i] != c.in[i] {
				t.Fatalf("%s: percentiles mutated its input", c.name)
			}
		}
	}
}

func seq(n int, reverse bool) []float64 {
	out := make([]float64, 0, n)
	for i := 1; i <= n; i++ {
		v := float64(i)
		if reverse {
			v = float64(n + 1 - i)
		}
		out = append(out, v)
	}
	return out
}

var loadcheckLineRe = regexp.MustCompile(`^requests=(\d+) p50=\d+\.\dms p95=\d+\.\dms max=\d+\.\dms$`)

func TestLoadcheckAgainstTestServer(t *testing.T) {
	var hits atomic.Int64
	ts := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		hits.Add(1)
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer ts.Close()

	code, stdout, stderr := runCLI("loadcheck", "--url", ts.URL+"/health", "--requests", "37", "--workers", "5")
	if code != 0 {
		t.Fatalf("loadcheck = %d stderr %q", code, stderr)
	}
	m := loadcheckLineRe.FindStringSubmatch(strings.TrimSpace(stdout))
	if m == nil || m[1] != "37" {
		t.Fatalf("stdout = %q, want Python-shape requests=37 line", stdout)
	}
	if got := hits.Load(); got != 37 {
		t.Fatalf("server hits = %d, want 37", got)
	}
}

func TestLoadcheckFailureAndUsage(t *testing.T) {
	ts := httptest.NewServer(stdhttp.HandlerFunc(func(w stdhttp.ResponseWriter, r *stdhttp.Request) {
		w.WriteHeader(stdhttp.StatusInternalServerError)
	}))
	defer ts.Close()
	code, stdout, stderr := runCLI("loadcheck", "--url", ts.URL+"/health", "--requests", "3", "--workers", "2")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "status 500") {
		t.Fatalf("failing loadcheck = %d stdout %q stderr %q, want 1 + status in stderr", code, stdout, stderr)
	}
	for name, args := range map[string][]string{
		"zero-requests": {"loadcheck", "--requests", "0"},
		"zero-workers":  {"loadcheck", "--workers", "0"},
		"negative":      {"loadcheck", "--requests", "-5"},
		"bogus-flag":    {"loadcheck", "--bogus"},
		"extra-arg":     {"loadcheck", "extra"},
	} {
		if code, _, _ := runCLI(args...); code != 2 {
			t.Errorf("%s = %d, want 2", name, code)
		}
	}
}
