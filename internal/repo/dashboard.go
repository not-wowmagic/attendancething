package repo

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"time"

	"attendancething/internal/db"
)

// DashboardRecent is one "recent check-ins" row (Python dashboard_data's
// recent list, joined to the student). TimeOut is nil until checkout
// (PR-09); the HTTP layer surfaces it additively in dashboard.json.
type DashboardRecent struct {
	Name    string
	Number  string
	TimeIn  time.Time
	TimeOut *time.Time
	Status  string
}

// DashboardGroup is one "attendance by program" row.
type DashboardGroup struct {
	Name  string
	Count int
}

// Dashboard is everything Python's dashboard_data returns for one event.
type Dashboard struct {
	Expected int
	Present  int
	Late     int
	Recent   []DashboardRecent
	Groups   []DashboardGroup
}

// Checked is present + late (Python `checked`).
func (d Dashboard) Checked() int { return d.Present + d.Late }

// Remaining mirrors max(expected - checked, 0).
func (d Dashboard) Remaining() int {
	if n := d.Expected - d.Checked(); n > 0 {
		return n
	}
	return 0
}

// Rate mirrors Python's round(checked * 100 / expected, 1). The expression
// is evaluated in float64 exactly like Python's int*int/ int true division,
// then formatted to one decimal: Go's FormatFloat rounds the exact binary
// value with decimal ties-to-even, which matches CPython's round() for these
// values (e.g. 6.25 -> 6.2, 6.35 -> 6.3, 127/2000 -> 6.3).
func (d Dashboard) Rate() float64 {
	if d.Expected == 0 {
		return 0
	}
	v := float64(d.Checked()) * 100 / float64(d.Expected)
	r, err := strconv.ParseFloat(strconv.FormatFloat(v, 'f', 1, 64), 64)
	if err != nil {
		return v
	}
	return r
}

// dashboardQuery returns every dashboard number in ONE statement: the three
// counts, the ten most recent check-ins and the per-program groups as typed
// rows of one UNION ALL result. Python ran five separate queries per poll
// (ledger D4); the http layer adds only the switchable-event lookup and the
// two auth lookups.
const dashboardQuery = `
WITH stat AS (
  SELECT
    (SELECT COUNT(*) FROM event_participants WHERE event_id = ?) AS expected,
    (SELECT COUNT(*) FROM attendance WHERE event_id = ? AND status = 'present') AS present,
    (SELECT COUNT(*) FROM attendance WHERE event_id = ? AND status = 'late') AS late
)
SELECT 'stat', '', '', '', '', '', '', '', CAST(expected AS TEXT), CAST(present AS TEXT), CAST(late AS TEXT) FROM stat
UNION ALL
SELECT 'recent', first_name, middle_name, last_name, student_number, status, time_in, COALESCE(time_out, ''), '', '', ''
FROM (
  SELECT s.first_name, s.middle_name, s.last_name, s.student_number, a.status, a.time_in, a.time_out
  FROM attendance a JOIN students s ON s.id = a.student_id
  WHERE a.event_id = ?
  ORDER BY a.time_in DESC, a.id DESC
  LIMIT 10
)
UNION ALL
SELECT 'group', program, '', '', '', '', '', '', CAST(n AS TEXT), '', ''
FROM (
  SELECT s.program, COUNT(*) AS n
  FROM attendance a JOIN students s ON s.id = a.student_id
  WHERE a.event_id = ?
  GROUP BY s.program
  ORDER BY s.program
)`

// Columns of the dashboard aggregate's union rows.
const (
	dashKind    = iota // 'stat' | 'recent' | 'group'
	dashS1             // recent: first name; group: program
	dashS2             // recent: middle name
	dashS3             // recent: last name
	dashS4             // recent: student number
	dashS5             // recent: status
	dashTime           // recent: time_in
	dashTimeOut        // recent: time_out ('' when not checked out)
	dashN1             // stat: expected; group: count
	dashN2             // stat: present
	dashN3             // stat: late
	dashCols
)

// DashboardData reads one event's dashboard in a single aggregate query.
func (s *Store) DashboardData(ctx context.Context, eventID int64) (Dashboard, error) {
	rows, err := s.sqldb.QueryContext(ctx, dashboardQuery,
		eventID, eventID, eventID, eventID, eventID)
	if err != nil {
		return Dashboard{}, fmt.Errorf("dashboard data: %w", err)
	}
	defer rows.Close()
	var out Dashboard
	for rows.Next() {
		var cols [dashCols]string
		dest := make([]any, len(cols))
		for i := range cols {
			dest[i] = &cols[i]
		}
		if err := rows.Scan(dest...); err != nil {
			return Dashboard{}, opErr("dashboard data", err)
		}
		switch cols[dashKind] {
		case "stat":
			if out.Expected, err = atoi(cols[dashN1]); err != nil {
				return Dashboard{}, opErr("dashboard expected", err)
			}
			if out.Present, err = atoi(cols[dashN2]); err != nil {
				return Dashboard{}, opErr("dashboard present", err)
			}
			if out.Late, err = atoi(cols[dashN3]); err != nil {
				return Dashboard{}, opErr("dashboard late", err)
			}
		case "recent":
			t, err := db.ParseTime(cols[dashTime])
			if err != nil {
				return Dashboard{}, opErr("dashboard recent", err)
			}
			var timeOut *time.Time
			if cols[dashTimeOut] != "" {
				to, err := db.ParseTime(cols[dashTimeOut])
				if err != nil {
					return Dashboard{}, opErr("dashboard recent time_out", err)
				}
				timeOut = &to
			}
			out.Recent = append(out.Recent, DashboardRecent{
				Name:    FullName(cols[dashS1], cols[dashS2], cols[dashS3]),
				Number:  cols[dashS4],
				Status:  cols[dashS5],
				TimeIn:  t,
				TimeOut: timeOut,
			})
		case "group":
			n, err := atoi(cols[dashN1])
			if err != nil {
				return Dashboard{}, opErr("dashboard group", err)
			}
			out.Groups = append(out.Groups, DashboardGroup{Name: cols[dashS1], Count: n})
		default:
			return Dashboard{}, fmt.Errorf("dashboard data: unknown row kind %q", cols[dashKind])
		}
	}
	// A compound SELECT does not contract the order of its arms; sort the
	// two collections the dashboard relies on explicitly.
	sort.SliceStable(out.Recent, func(i, j int) bool {
		return out.Recent[i].TimeIn.After(out.Recent[j].TimeIn)
	})
	sort.SliceStable(out.Groups, func(i, j int) bool {
		return out.Groups[i].Name < out.Groups[j].Name
	})
	return out, rows.Err()
}

// FullName mirrors the Python Student.full_name property: non-empty parts
// joined by one space.
func FullName(first, middle, last string) string {
	out := ""
	for _, p := range []string{first, middle, last} {
		if p == "" {
			continue
		}
		if out != "" {
			out += " "
		}
		out += p
	}
	return out
}

func atoi(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("count %q: %w", s, err)
	}
	return n, nil
}

// ListSwitchableEvents is the dashboard switcher's set (spec §4 item 54):
// every event dated today plus every active event on any date. Closed
// non-today events stay out. Newest date first, matching GET /admin/events.
func (s *Store) ListSwitchableEvents(ctx context.Context, today string) ([]Event, error) {
	rows, err := s.sqldb.QueryContext(ctx, `SELECT `+eventCols+` FROM events
		WHERE event_date = ? OR status = 'active' ORDER BY event_date DESC, id DESC`, today)
	if err != nil {
		return nil, fmt.Errorf("list switchable events: %w", err)
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		ev, err := scanEvent(rows)
		if err != nil {
			return nil, opErr("list switchable events", err)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}
