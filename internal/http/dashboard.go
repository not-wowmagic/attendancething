package http

import (
	"context"
	"encoding/json"
	"html/template"
	stdhttp "net/http"
	"strconv"
	"strings"
	"time"

	"attendancething/internal/db"
	"attendancething/internal/repo"
)

// Admin view models: the templates read plain, pre-formatted fields so the
// pages never format dates or rates themselves (server-side rendering is the
// only source of truth; the poll writes the same values as text).
type eventOption struct {
	ID       int64
	Name     string
	DateText string
}

type eventView struct {
	ID                int64
	Name              string
	Venue             string
	Description       string
	DateText          string
	Status            string
	StatusTitle       string
	OpenText          string
	StartText         string
	LateText          string
	CloseText         string
	CheckoutOpenText  string
	CheckoutCloseText string
	Expected          int
	Present           int
	Late              int
}

type recentView struct {
	Name        string
	Number      string
	TimeText    string
	TimeOutText string
	Status      string
	StatusTitle string
}

type dashboardPageData struct {
	User       repo.AdminUser
	CSRF       string
	Active     string
	Event      *eventView
	Events     []eventOption
	SelectedID int64
	Expected   int
	Present    int
	Late       int
	Remaining  int
	Rate       float64
	RateText   string
	ServerTime string
	Recent     []recentView
	Groups     []repo.DashboardGroup
}

// timeOfDayLayout is Python's %I:%M:%S %p (server time, recent check-ins and
// the public result page).
const timeOfDayLayout = "03:04:05 PM"

// optionalTimeText formats an optional instant at timeOfDayLayout, ""
// when unset (dashboard recent time_out, result-page Time Out).
func optionalTimeText(t *time.Time, loc *time.Location) string {
	if t == nil {
		return ""
	}
	return t.In(loc).Format(timeOfDayLayout)
}

// dashboardJSON mirrors Python's dashboard.json dict field for field and in
// the same key order: event, expected, present, late, remaining, rate,
// recent[{name,number,time,status}], groups[{name,count}], server_time.
// PR-09 adds one additive field per recent row — time_out ("" until
// checkout) — an intentional divergence from the Python shape, logged in
// the ledger (D36): existing polls ignore unknown keys.
type dashboardJSON struct {
	Event      *string      `json:"event"`
	Expected   int          `json:"expected"`
	Present    int          `json:"present"`
	Late       int          `json:"late"`
	Remaining  int          `json:"remaining"`
	Rate       any          `json:"rate"`
	Recent     []recentJSON `json:"recent"`
	Groups     []groupJSON  `json:"groups"`
	ServerTime string       `json:"server_time"`
}

type recentJSON struct {
	Name    string `json:"name"`
	Number  string `json:"number"`
	Time    string `json:"time"`
	TimeOut string `json:"time_out"`
	Status  string `json:"status"`
}

type groupJSON struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// pyFloat renders one decimal place like Python's json.dumps of round(x, 1)
// (50.0, 66.7, 100.0), which encoding/json would shorten to 50/66.7/100.
// Python emits the int 0 when expected is 0, so callers pass int(0) there.
type pyFloat float64

func (f pyFloat) MarshalJSON() ([]byte, error) {
	return []byte(strconv.FormatFloat(float64(f), 'f', 1, 64)), nil
}

// rawCSRF is the cookie value the admin forms submit (Python reads
// request.cookies.get("admin_csrf", "")). Only its digest is stored.
func rawCSRF(r *stdhttp.Request) string {
	if c, err := r.Cookie(csrfCookieName); err == nil {
		return c.Value
	}
	return ""
}

// selectDashboardEvent resolves the dashboard's event from the switcher set
// (spec §4 item 54): ?event_id=<id> selects only a member of that set; an
// unknown or out-of-set id falls back to the default (§9 default). The
// default is Python's current_event choice — today's active event with the
// latest attendance open — and nil when no such event exists.
func selectDashboardEvent(events []repo.Event, rawID, today string) *repo.Event {
	if pin := strings.TrimSpace(rawID); pin != "" {
		if id, err := strconv.ParseInt(pin, 10, 64); err == nil {
			for i := range events {
				if events[i].ID == id {
					return &events[i]
				}
			}
		}
	}
	var def *repo.Event
	for i := range events {
		ev := &events[i]
		if ev.Status != "active" || db.FormatDate(ev.EventDate) != today {
			continue
		}
		if def == nil || ev.AttendanceOpen.After(def.AttendanceOpen) ||
			(ev.AttendanceOpen.Equal(def.AttendanceOpen) && ev.ID > def.ID) {
			def = ev
		}
	}
	return def
}

// resolveDashboard loads the switcher set and the selected event, resolving
// "today" once so a midnight boundary cannot mix two days.
func (s *Server) resolveDashboard(ctx context.Context, rawID string) (*repo.Event, []repo.Event, error) {
	today := todayText(s.now(), s.locationOrUTC())
	events, err := s.store.ListSwitchableEvents(ctx, today)
	if err != nil {
		return nil, nil, err
	}
	return selectDashboardEvent(events, rawID, today), events, nil
}

// dashboardData builds the page view (and, for JSON, the same values).
func (s *Server) dashboardData(r *stdhttp.Request) (dashboardPageData, error) {
	user, _, _ := adminFromContext(r)
	event, events, err := s.resolveDashboard(r.Context(), r.URL.Query().Get("event_id"))
	if err != nil {
		return dashboardPageData{}, err
	}
	loc := s.locationOrUTC()
	now := s.now()
	data := dashboardPageData{
		User: user, CSRF: rawCSRF(r), Active: "dashboard",
		Events: eventOptions(events), ServerTime: now.In(loc).Format(timeOfDayLayout),
		RateText: "0",
	}
	if event != nil {
		dash, err := s.store.DashboardData(r.Context(), event.ID)
		if err != nil {
			return dashboardPageData{}, err
		}
		view := eventViewOf(*event, loc)
		data.Event = &view
		data.SelectedID = event.ID
		data.Expected, data.Present, data.Late = dash.Expected, dash.Present, dash.Late
		data.Remaining = dash.Remaining()
		data.Rate = dash.Rate()
		if dash.Expected == 0 {
			data.RateText = "0" // Python's dashboard_data returns the int 0
		} else {
			data.RateText = formatOneDecimal(data.Rate)
		}
		for _, rec := range dash.Recent {
			timeOutText := optionalTimeText(rec.TimeOut, loc)
			data.Recent = append(data.Recent, recentView{
				Name: rec.Name, Number: rec.Number,
				TimeText:    rec.TimeIn.In(loc).Format(timeOfDayLayout),
				TimeOutText: timeOutText,
				Status:      rec.Status, StatusTitle: titleCase(rec.Status),
			})
		}
		data.Groups = dash.Groups
	}
	return data, nil
}

// formatOneDecimal renders a rate the way Python's json/HTML does for a
// non-empty roster (50.0, 66.7); the zero-roster case is the int 0 and is
// handled by the caller.
func formatOneDecimal(v float64) string {
	return strconv.FormatFloat(v, 'f', 1, 64)
}

// titleCase mirrors Python str.title() for the status words the dashboard
// renders ("present" -> "Present", "late" -> "Late").
func titleCase(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// eventDateISO renders the date-only event_date without a timezone
// conversion (a DATE-affinity value is midnight UTC; converting it west of
// UTC would show the previous day).
func eventDateISO(ev repo.Event) string {
	return ev.EventDate.Format("2006-01-02")
}

func eventOptions(events []repo.Event) []eventOption {
	out := make([]eventOption, 0, len(events))
	for _, ev := range events {
		out = append(out, eventOption{ID: ev.ID, Name: ev.Name, DateText: eventDateISO(ev)})
	}
	return out
}

// eventViewOf formats an event's schedule in the configured display zone.
func eventViewOf(ev repo.Event, loc *time.Location) eventView {
	v := eventView{
		ID: ev.ID, Name: ev.Name, Venue: ev.Venue, Description: ev.Description,
		DateText: eventDateISO(ev), Status: ev.Status, StatusTitle: titleCase(ev.Status),
		OpenText:  localTimeText(ev.AttendanceOpen, loc),
		StartText: localTimeText(ev.EventStart, loc),
		LateText:  localTimeText(ev.LateAfter, loc),
		CloseText: localTimeText(ev.AttendanceClose, loc),
	}
	if ev.CheckoutOpen != nil {
		v.CheckoutOpenText = localTimeText(*ev.CheckoutOpen, loc)
	}
	if ev.CheckoutClose != nil {
		v.CheckoutCloseText = localTimeText(*ev.CheckoutClose, loc)
	}

	return v
}

// localTimeText is Python's local_time() default format
// ("%b %d, %Y %I:%M:%S %p") in the configured zone.
func localTimeText(t time.Time, loc *time.Location) string {
	return t.In(loc).Format("Jan 02, 2006 03:04:05 PM")
}

// renderAdmin executes the "base" template of an admin page set.
func (s *Server) renderAdmin(w stdhttp.ResponseWriter, tmpl *template.Template, data any) {
	s.renderAdminStatus(w, tmpl, data, stdhttp.StatusOK)
}

// renderAdminStatus is renderAdmin with an explicit status (the account
// password form re-renders at 400 on validation failure).
func (s *Server) renderAdminStatus(w stdhttp.ResponseWriter, tmpl *template.Template, data any, status int) {
	if tmpl == nil {
		s.internalError(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := tmpl.ExecuteTemplate(w, "base", data); err != nil {
		s.logger.Error("render admin page", "error", err)
	}
}

// dashboardPage is GET /admin (app/main.py:205-209) plus the §4 event
// switcher.
func (s *Server) dashboardPage(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	data, err := s.dashboardData(r)
	if err != nil {
		s.logger.Error("dashboard", "error", err)
		s.internalError(w)
		return
	}
	s.renderAdmin(w, s.adminTemplate(adminDashboardPage), data)
}

// dashboardJSON is GET /admin/dashboard.json (app/main.py:212-223): the
// exact Python shape with Cache-Control: no-store (spec item 49).
func (s *Server) dashboardJSON(w stdhttp.ResponseWriter, r *stdhttp.Request) {
	if s.store == nil {
		s.internalError(w)
		return
	}
	data, err := s.dashboardData(r)
	if err != nil {
		s.logger.Error("dashboard json", "error", err)
		s.internalError(w)
		return
	}
	body := dashboardJSON{
		Expected: data.Expected, Present: data.Present, Late: data.Late,
		Remaining: data.Remaining, ServerTime: data.ServerTime,
		Recent: make([]recentJSON, 0, len(data.Recent)),
		Groups: make([]groupJSON, 0, len(data.Groups)),
	}
	if data.Event != nil {
		name := data.Event.Name
		body.Event = &name
	}
	if data.Expected == 0 {
		body.Rate = 0
	} else {
		body.Rate = pyFloat(data.Rate)
	}
	for _, rec := range data.Recent {
		body.Recent = append(body.Recent, recentJSON{
			Name: rec.Name, Number: rec.Number, Time: rec.TimeText,
			TimeOut: rec.TimeOutText, Status: rec.StatusTitle,
		})
	}
	for _, g := range data.Groups {
		body.Groups = append(body.Groups, groupJSON{Name: g.Name, Count: g.Count})
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(body); err != nil {
		s.logger.Error("encode dashboard json", "error", err)
	}
}

// adminPage names one parsed admin template set.
type adminPage int

const (
	adminDashboardPage adminPage = iota
	adminEventsPage
	adminEventDetailPage
	adminEventFormPage
	adminPosterPage
	adminStudentsPage
	adminStudentsImportPage
	adminStudentPINPage
	adminStudentFormPage
	adminSessionsPage
	adminUsersPage
	adminAccountPasswordPage
	adminAuditPage
	adminBulkAssignPage
	adminBackupsPage
	adminPrunePreviewPage
)

// adminTemplate picks one admin page set, or nil when templates were not
// loaded (renderAdmin then renders the templated 500 page).
func (s *Server) adminTemplate(page adminPage) *template.Template {
	if s.admin == nil {
		return nil
	}
	switch page {
	case adminEventsPage:
		return s.admin.Events
	case adminEventDetailPage:
		return s.admin.EventDetail
	case adminEventFormPage:
		return s.admin.EventForm
	case adminPosterPage:
		return s.admin.Poster
	case adminStudentsPage:
		return s.admin.Students
	case adminStudentsImportPage:
		return s.admin.StudentsImport
	case adminStudentPINPage:
		return s.admin.StudentPIN
	case adminStudentFormPage:
		return s.admin.StudentForm
	case adminSessionsPage:
		return s.admin.Sessions
	case adminUsersPage:
		return s.admin.Users
	case adminAccountPasswordPage:
		return s.admin.AccountPassword
	case adminAuditPage:
		return s.admin.Audit
	case adminBulkAssignPage:
		return s.admin.BulkAssign
	case adminBackupsPage:
		return s.admin.Backups
	case adminPrunePreviewPage:
		return s.admin.PrunePreview
	default:
		return s.admin.Dashboard
	}
}
