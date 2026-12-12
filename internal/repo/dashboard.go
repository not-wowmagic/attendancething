package repo

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"attendancething/internal/db"
)

// DashboardRecent is one "recent check-ins" row (Python dashboard_data's
// recent list, joined to the student).
type DashboardRecent struct {
	Name   string
	Number string
	TimeIn time.Time
	Status string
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

// Rate mirrors Python's round(checked * 100 / expected, 1), or 0 with no
// roster. Python's round() is half-to-even, so a 1-of-16 roster is 6.2 (not
// 6.3); RoundToEven on the scaled quotient keeps that tie behavior without a
// second rounding step.
func (d Dashboard) Rate() float64 {
	if d.Expected == 0 {
		return 0
	}
	return math.RoundToEven(float64(d.Checked())*1000/float64(d.Expected)) / 10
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
SELECT 'stat', '', '', '', '', '', '', CAST(expected AS TEXT), CAST(present AS TEXT), CAST(late AS TEXT) FROM stat
UNION ALL
SELECT 'recent', first_name, middle_name, last_name, student_number, status, time_in, '', '', ''
FROM (
  SELECT s.first_name, s.middle_name, s.last_name, s.student_number, a.status, a.time_in
  FROM attendance a JOIN students s ON s.id = a.student_id
  WHERE a.event_id = ?
  ORDER BY a.time_in DESC, a.id DESC
  LIMIT 10
)
UNION ALL
SELECT 'group', program, '', '', '', '', '', CAST(n AS TEXT), '', ''
FROM (
  SELECT s.program, COUNT(*) AS n
  FROM attendance a JOIN students s ON s.id = a.student_id
  WHERE a.event_id = ?
  GROUP BY s.program
  ORDER BY s.program
)`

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
		var kind, c1, c2, c3, c4, c5, c6, c7, c8, c9 string
		if err := rows.Scan(&kind, &c1, &c2, &c3, &c4, &c5, &c6, &c7, &c8, &c9); err != nil {
			return Dashboard{}, opErr("dashboard data", err)
		}
		switch kind {
		case "stat":
			if out.Expected, err = atoi(c7); err != nil {
				return Dashboard{}, opErr("dashboard expected", err)
			}
			if out.Present, err = atoi(c8); err != nil {
				return Dashboard{}, opErr("dashboard present", err)
			}
			if out.Late, err = atoi(c9); err != nil {
				return Dashboard{}, opErr("dashboard late", err)
			}
		case "recent":
			t, err := db.ParseTime(c6)
			if err != nil {
				return Dashboard{}, opErr("dashboard recent", err)
			}
			out.Recent = append(out.Recent, DashboardRecent{
				Name:   FullName(c1, c2, c3),
				Number: c4,
				Status: c5,
				TimeIn: t,
			})
		case "group":
			n, err := atoi(c7)
			if err != nil {
				return Dashboard{}, opErr("dashboard group", err)
			}
			out.Groups = append(out.Groups, DashboardGroup{Name: c1, Count: n})
		default:
			return Dashboard{}, fmt.Errorf("dashboard data: unknown row kind %q", kind)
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
