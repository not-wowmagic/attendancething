# Event operations runbook

Exact button and page names in this runbook match the shipped admin UI. Work through the
setup checklist before the venue opens, keep the during-event section at the desk, and use
the after-event section the same day.

## Setup: before the event

### 1. Server and network

- Copy the binary and start `attendancething serve --host 0.0.0.0 --port 8000` (see
  [DEPLOYMENT.md](DEPLOYMENT.md)). Confirm `GET /health` returns `200` with
  `"status":"ok","db":"ok","schema_version":2`.
- Connect the router, gigabit switch, wired access points, server, and UPS. Block WAN.
- Confirm the server is `10.20.0.10`, `attendance.local` resolves to it, client isolation
  works, and phones cannot reach each other or the admin network.
- See [NETWORK.md](NETWORK.md) and [CAPTIVE_PORTAL.md](CAPTIVE_PORTAL.md).

### 2. Staff accounts

- Sign in at `http://10.20.0.10:8000/admin` (demo pair `admin` / `ChangeMeNow!2026`; change
  it immediately).
- Open **Staff** (super admin only) and create one account per person with the least role
  needed:
  - **Viewer** - dashboard and reports.
  - **Attendance Staff** - students list, student edits, manual attendance.
  - **Event Admin** - events, import, PIN regeneration, device overrides, backups.
  - **Super Admin** - staff accounts, audit log, prune preview.
- Use **Account** to change your own password (minimum 12 characters); other sessions are
  signed out.

### 3. Roster and PINs

- Open **Students** and import the roster CSV under **Import roster CSV**. Required columns:
  `student_number, first_name, last_name, program, year_level, section, pin`; optional
  `middle_name`. Existing numbers are skipped unless **Update existing students** is ticked;
  stored PINs are never replaced unless **Also replace PINs from this CSV** is ticked.
- The **Import result** page shows Created / Updated / Skipped / Rejected counts. Accepted
  rows commit together; rejected rows are not applied and can be downloaded as CSV (PINs are
  never shown in that report).
- Each student needs a six-digit PIN. To issue or reissue one, find the student under
  **Students**, choose **Regenerate PIN**, and hand over the PIN privately. The PIN page is
  displayed once and cannot be shown again - use **Copy PIN** before leaving it.
- Protect any printed or exported PIN list; do not email it or put it on the poster.

### 4. Event and event code

- Open **Events -> Create event** and fill **Event details**, **Schedule windows**, and
  **Checkout**:
  - **Attendance opens** must be first, then **Official start**, **Late after**, and
    **Attendance closes**. Check-ins up to and including **Late after** are Present; later
    check-ins are Late.
  - Checkout times are optional. Leave both blank to let students check out any time during
    the attendance window; a configured checkout window may run past attendance closing.
  - **Event code** must be at least six digits. It is hashed and cannot be recovered; tell
    students the current code at the venue. Rotate it with **Rotate code** on the event page
    if it leaks - the old code stops working immediately.
- Assign participants: tick **Assign every active student** at creation, use **Assign all
  active students** later, or use **Bulk assign students** with program/year/section
  criteria. **Preview** shows matched / already assigned / to be added before applying.
- Open the event page and confirm the schedule, expected count, and participants.

### 5. Poster and check-in test

- On the event page, the **Check-in QR & poster** panel shows the QR code. Choose
  **Printable poster**, check the A4 sheet, and use **Print poster**. The print stylesheet
  hides admin navigation and prints the schedule and plain URL; the event code is never
  printed.
- **Print it from the LAN address.** The QR payload is built from the address in your
  browser (`http://10.20.0.10:8000` or `http://attendance.local:8000`), so never generate
  or print the poster while the admin page is open at `http://localhost:8000` - that poster
  would send every phone to itself. Sign in from an admin laptop at the LAN address, or on
  the server at `http://10.20.0.10:8000/admin`.
- Put the poster where students queue, or hand out the QR image (**QR image (PNG)**).
- Test with at least one Android, one iPhone, and one Windows device: connect to
  `EVENT-ATTENDANCE`, open the poster or `http://10.20.0.10:8000/`, submit a real student,
  confirm the result page, then use **Check out** if the checkout window is open.
- Test wrong PIN, wrong event code, a duplicate student, a second student on the same
  device, late status, manual attendance, CSV/PDF export, backup, and restore on a spare
  copy.
- Create a pre-event backup from **Create backup** on the dashboard, or run
  `attendancething backup`. Charge the server and admin laptops.

## During the event

### Check-in flow (student)

1. Join `EVENT-ATTENDANCE`; the captive portal opens the check-in page (or open
   `http://10.20.0.10:8000/`).
2. Enter **First name**, **Last name**, **Section**, **Attendance PIN**, and **Event code**,
   then tap **Submit attendance**.
3. The confirmation page shows **Attendance recorded**, the name, section, **Time In**, and
   **Status**. It stays on the device as the confirmation and the device remains locked to
   that event.
4. If the page shows **No attendance event is scheduled today**, check the event date and
   window; if it shows a locked/not-open message, the window has not opened or has closed.

### Supervision

- Keep one operator watching the dashboard: **Expected**, **Present**, **Late**,
  **Not checked in**, **Attendance rate**, **Recent check-ins**, and **Attendance by
  program**. The dashboard polls every 5 seconds; **Switch event** changes the selected
  event.
- Watch AP client count, DHCP pool use, and the server log. Keep the current event code
  inside the controlled venue only.

### Manual attendance

Use it only after staff verifies the student (no phone, dead battery, accessibility, or a
verified technical failure):

1. Open **Students**, find the student, and use the **Manual attendance** row.
2. Pick **Present**, **Late**, **Excused**, or **Incomplete**, type a specific **Reason**
   (minimum 5 characters), and choose **Save**.

### Device overrides

The device lock allows one check-in per device per event. For a shared device, replacement
phone, or verified failure:

1. Open **Device overrides**; used device sessions are listed with student, event, submitted
   time, and IP.
2. Enter a specific verified **Override** reason (minimum 8 characters) and choose
   **Allow one more**. The row then shows **Allowed once**.

Do not weaken or time-expire the lock any other way, and never reuse a device for multiple
students without an override.

### Checkout

Students check themselves out on the device they checked in with:

1. The confirmation page shows **Check out** while the checkout window is open.
2. Tapping it shows **Checked out at <time>**. Tapping twice is harmless and just shows the
   recorded time.
3. Before the window opens the page says when it opens; after it closes the page says
   **Checkout has closed**. No admin screen can set a Time Out (manual attendance sets a
   status, not a checkout time), so record the time outside the app if it is required.

To change the window, edit the event (**Edit event -> Checkout**). Clearing both times
restores the attendance-window fallback.

### Backups during long windows

Create backups from the dashboard (**Create backup**) or on a schedule with
`attendancething backup`. Do not copy the live database file directly; the command uses
SQLite's online backup. Check the **Backups** page for size, created time, reason, and
**Integrity**; **Verify** re-checks a copy.

### Network failure

Preserve the server and database, repair DHCP/AP connectivity, and use paper fallback until
service returns. Do not restart the server repeatedly during a check-in burst.

## After the event

### Close

- On the event page use **Close event** (event admin). Check-ins stop immediately; the
  confirmation is recorded in the audit log. Waiting for **Attendance closes** has the same
  effect on the schedule.
- Review the dashboard totals and the participants list.

### Reports

Each event's exports are served directly by the app (viewer role and up). On the event page
or the dashboard, use **Export CSV** / **Export PDF**; the same files are also available at:

```text
http://10.20.0.10:8000/admin/events/<event-id>/report.csv
http://10.20.0.10:8000/admin/events/<event-id>/report.pdf
```

The `<event-id>` is the number in the event page URL (`/admin/events/1` -> `1`).
Both files include student number, name, program, year, section, Time In, Time Out, status,
and method; PINs and code hashes are never exported. Unknown event IDs return a header-only
CSV and a 404 PDF page.

### Final backup and retention

- Create a final backup, then copy the backup and exports to an encrypted USB drive; eject it
  safely and store it under school policy.
- Keep session/IP/audit data only for the configured operational period. While the server
  is still running, review **Backups -> Prune preview** (super admin) for the counts. Then
  stop the server and run `attendancething prune` (or `prune --dry-run` first). Prune deletes
  old failed attempts, scrubs session IPs/user agents, and deletes expired admin logins; it
  never prunes backups.
- Review **Audit** for manual changes, overrides, failed logins, and exports.
- Export router/AP diagnostics before shutting down the isolated network.
