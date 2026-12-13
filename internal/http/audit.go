package http

import (
	"strconv"
	"strings"
	"time"

	stdhttp "net/http"

	"attendancething/internal/repo"
)

// Audit log page (spec item 73): Python's page shows the newest 300 rows
// unfiltered (app/main.py:506-510, columns Time/Action/Result/Event/
// Student/Details). This keeps those columns and adds the spec's filters
// — action and result dropdowns sourced from the distinct values present,
// event/student ids, and inclusive date-from/date-to in the configured
// timezone (converted to UTC bounds) — over the shared server-side pager.
// Metadata JSON renders as escaped text (html/template), never markup.

type auditRow struct {
	TimeText    string
	Action      string
	Result      string
	EventText   string
	StudentText string
	Metadata    string
}

type auditPageData struct {
	User      repo.AdminUser
	CSRF      string
	Active    string
	Actions   []string
	Results   []string
	Action    string
	Result    string
	EventID   string
	StudentID string
	DateFrom  string
	DateTo    string
	Logs      []auditRow
	Pager     pager
}

// auditDateBound converts a YYYY-MM-DD date input in the configured zone
// to the UTC instant that starts it (from) or, with exclusive=true, the
// instant that starts the NEXT day (the inclusive date-to). Invalid or
// empty input yields (nil, false): the filter is ignored, matching the
// lenient list-parameter handling elsewhere.
func auditDateBound(raw string, loc *time.Location, exclusive bool) *time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	day, err := time.ParseInLocation("2006-01-02", raw, loc)
	if err != nil {
		return nil
	}
	if exclusive {
		day = day.AddDate(0, 0, 1)
	}
	t := day.UTC()
	return &t
}

// optionalID parses a positive id filter; anything else means "any".
func optionalID(raw string) *int64 {
	id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || id <= 0 {
		return nil
	}
	return &id
}

func idText(id *int64) string {
	if id == nil {
		return "-"
	}
	return strconv.FormatInt(*id, 10)
}

// auditPage is GET /admin/audit (super_admin, app/main.py:508).
func (s *Server) auditPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	user, _, _ := adminFromContext(r)
	q := r.URL.Query()
	loc := s.locationOrUTC()
	filter := repo.AuditFilter{
		Action:         strings.TrimSpace(q.Get("action")),
		Result:         strings.TrimSpace(q.Get("result")),
		EventID:        optionalID(q.Get("event_id")),
		StudentID:      optionalID(q.Get("student_id")),
		From:           auditDateBound(q.Get("date_from"), loc, false),
		UntilExclusive: auditDateBound(q.Get("date_to"), loc, true),
	}
	p := parsePagination(q)
	logs, total, err := s.store.SearchAuditPage(r.Context(), filter, p.PerPage, p.offset())
	if err != nil {
		s.logger.Error("search audit", "error", err)
		s.internalError(w)
		return
	}
	if clamped := p.withTotal(total); clamped.offset() != p.offset() {
		if logs, _, err = s.store.SearchAuditPage(r.Context(), filter, clamped.PerPage, clamped.offset()); err != nil {
			s.logger.Error("search audit", "error", err)
			s.internalError(w)
			return
		}
	}
	actions, err := s.store.DistinctAuditActions(r.Context())
	if err != nil {
		s.logger.Error("distinct audit actions", "error", err)
		s.internalError(w)
		return
	}
	results, err := s.store.DistinctAuditResults(r.Context())
	if err != nil {
		s.logger.Error("distinct audit results", "error", err)
		s.internalError(w)
		return
	}
	rows := make([]auditRow, 0, len(logs))
	for _, a := range logs {
		rows = append(rows, auditRow{
			TimeText: localTimeText(a.Timestamp, loc), Action: a.Action, Result: a.Result,
			EventText: idText(a.EventID), StudentText: idText(a.StudentID), Metadata: a.MetadataJSON,
		})
	}
	pg := newPager(p, total, "/admin/audit", q)
	pg.Label = "audit records"
	s.renderAdmin(w, s.adminTemplate(adminAuditPage), auditPageData{
		User: user, CSRF: rawCSRF(r), Active: "audit",
		Actions: withSection(actions, filter.Action), Results: withSection(results, filter.Result),
		Action: filter.Action, Result: filter.Result,
		EventID: strings.TrimSpace(q.Get("event_id")), StudentID: strings.TrimSpace(q.Get("student_id")),
		DateFrom: strings.TrimSpace(q.Get("date_from")), DateTo: strings.TrimSpace(q.Get("date_to")),
		Logs: rows, Pager: pg,
	})
}
