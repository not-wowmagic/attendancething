package http

import (
	"net/url"
	"testing"
)

func TestParsePaginationBounds(t *testing.T) {
	cases := []struct {
		name    string
		q       url.Values
		page    int
		perPage int
	}{
		{"defaults", url.Values{}, 1, 50},
		{"explicit", url.Values{"page": {"3"}, "per_page": {"100"}}, 3, 100},
		{"page zero", url.Values{"page": {"0"}}, 1, 50},
		{"page negative", url.Values{"page": {"-2"}}, 1, 50},
		{"page text", url.Values{"page": {"abc"}}, 1, 50},
		{"per_page zero", url.Values{"per_page": {"0"}}, 1, 50},
		{"per_page text", url.Values{"per_page": {"ten"}}, 1, 50},
		{"per_page cap", url.Values{"per_page": {"500"}}, 1, 200},
		{"per_page one", url.Values{"per_page": {"1"}}, 1, 1},
	}
	for _, c := range cases {
		got := parsePagination(c.q)
		if got.Page != c.page || got.PerPage != c.perPage {
			t.Errorf("%s = page %d per_page %d, want %d/%d", c.name, got.Page, got.PerPage, c.page, c.perPage)
		}
	}
}

func TestPaginationClampAndOffsets(t *testing.T) {
	cases := []struct {
		name       string
		p          pagination
		total      int
		wantPage   int
		wantOffset int
	}{
		{"empty list stays page 1", pagination{Page: 4, PerPage: 50}, 0, 1, 0},
		{"exact page count", pagination{Page: 2, PerPage: 50}, 100, 2, 50},
		{"past end clamps to last", pagination{Page: 99, PerPage: 50}, 101, 3, 100},
		{"first page", pagination{Page: 1, PerPage: 50}, 10, 1, 0},
	}
	for _, c := range cases {
		got := c.p.withTotal(c.total)
		if got.Page != c.wantPage || got.offset() != c.wantOffset {
			t.Errorf("%s = page %d offset %d, want %d/%d", c.name, got.Page, got.offset(), c.wantPage, c.wantOffset)
		}
	}
}

func TestPagerLinksPreserveQuery(t *testing.T) {
	q := url.Values{"q": {"Ana & Ben"}, "per_page": {"100"}, "page": {"2"}}
	p := parsePagination(q).withTotal(300)
	v := newPager(p, 300, "/admin/students", q)
	if v.Page != 2 || v.Pages != 3 || v.Total != 300 {
		t.Fatalf("pager = %+v", v)
	}
	assertQuery := func(label, raw string, want map[string]string) {
		t.Helper()
		u, err := url.Parse(raw)
		if err != nil || u.Path != "/admin/students" {
			t.Fatalf("%s URL = %q, %v", label, raw, err)
		}
		for key, value := range want {
			if got := u.Query().Get(key); got != value {
				t.Errorf("%s %s = %q, want %q (URL %q)", label, key, got, value, raw)
			}
		}
	}
	assertQuery("prev", v.PrevURL, map[string]string{"q": "Ana & Ben", "per_page": "100"})
	// Page 1 is canonical: no page parameter.
	if got := v.PrevURL; got != "/admin/students?per_page=100&q=Ana+%26+Ben" {
		t.Errorf("prev URL = %q", got)
	}
	if got := v.PrevURL; len(got) > 0 && urlQueryHas(got, "page") {
		t.Errorf("prev URL must not carry ?page=: %q", got)
	}
	assertQuery("next", v.NextURL, map[string]string{"q": "Ana & Ben", "page": "3", "per_page": "100"})
}

// urlQueryHas reports whether raw carries the query key at all (Get cannot
// distinguish absent from empty).
func urlQueryHas(raw, key string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	_, ok := u.Query()[key]
	return ok
}

func TestPagerFirstPageOmitsPageParameter(t *testing.T) {
	q := url.Values{"q": {"wong"}}
	v := newPager(parsePagination(q), 10, "/admin/students", q)
	if v.PrevURL != "" || v.NextURL != "" {
		t.Fatalf("single-page pager = %+v", v)
	}
	if got := pageURL("/admin/students", q, 1, defaultPerPage); got != "/admin/students?q=wong" {
		t.Errorf("first page URL = %q", got)
	}
	if got := pageURL("/admin/students", url.Values{}, 1, defaultPerPage); got != "/admin/students" {
		t.Errorf("bare first page URL = %q", got)
	}
}
