package http

import (
	"net/url"
	"strconv"
)

// Pagination defaults from spec §4: every list is server-side paged, 50 per
// page by default, capped at 200. The helper is shared by every admin list
// (students here; audit/sessions/users reuse it when their PRs land).
const (
	defaultPerPage = 50
	maxPerPage     = 200
)

// pagination is the requested page state, before the total is known.
type pagination struct {
	Page    int
	PerPage int
}

// parsePagination reads ?page=&per_page=. A missing, non-numeric or
// non-positive page is page 1; per_page defaults to 50 and is capped at 200
// (a larger or invalid value is clamped, never a 400: a stale bookmark must
// still show data).
func parsePagination(q url.Values) pagination {
	p := pagination{Page: 1, PerPage: defaultPerPage}
	if page, err := strconv.Atoi(q.Get("page")); err == nil && page > 1 {
		p.Page = page
	}
	if raw, err := strconv.Atoi(q.Get("per_page")); err == nil {
		switch {
		case raw < 1:
			// keep the default
		case raw > maxPerPage:
			p.PerPage = maxPerPage
		default:
			p.PerPage = raw
		}
	}
	return p
}

// offset is the LIMIT/OFFSET start for the requested page.
func (p pagination) offset() int { return (p.Page - 1) * p.PerPage }

// withTotal clamps a page past the last one back to the last page, so an
// out-of-range ?page= shows the tail of the list instead of an empty table.
// An empty list always stays on page 1.
func (p pagination) withTotal(total int) pagination {
	pages := (total + p.PerPage - 1) / p.PerPage
	if pages < 1 {
		pages = 1
	}
	if p.Page > pages {
		p.Page = pages
	}
	return p
}

// pager is the template view of the clamped page state.
type pager struct {
	Page    int
	Pages   int
	PerPage int
	Total   int
	Label   string // e.g. "students"; the shared pager partial renders it
	PrevURL string
	NextURL string
}

func newPager(p pagination, total int, path string, q url.Values) pager {
	p = p.withTotal(total)
	v := pager{
		Page: p.Page, Pages: (total + p.PerPage - 1) / p.PerPage,
		PerPage: p.PerPage, Total: total,
	}
	if v.Pages < 1 {
		v.Pages = 1
	}
	if p.Page > 1 {
		v.PrevURL = pageURL(path, q, p.Page-1, p.PerPage)
	}
	if p.Page < v.Pages {
		v.NextURL = pageURL(path, q, p.Page+1, p.PerPage)
	}
	return v
}

// pageURL rebuilds a list URL for one page, preserving every other query
// parameter (the search term, filters) and carrying a non-default per_page.
// Page 1 omits ?page= so the canonical URL stays clean.
func pageURL(path string, q url.Values, page, perPage int) string {
	next := url.Values{}
	for key, values := range q {
		if key == "page" || key == "per_page" {
			continue
		}
		next[key] = values
	}
	if page > 1 {
		next.Set("page", strconv.Itoa(page))
	}
	if perPage != defaultPerPage {
		next.Set("per_page", strconv.Itoa(perPage))
	}
	if enc := next.Encode(); enc != "" {
		return path + "?" + enc
	}
	return path
}
