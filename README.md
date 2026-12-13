# Local School Event Attendance

A router-independent, fully offline FastAPI attendance system for school events. Students check in with their first name, last name, and section. The system uses roster matching, duplicate protection, rate limits, local-network presence, and an event-long device/session lock.

For a non-technical overview, feature list, staff instructions, and FAQs, open [the easy user guide](docs/USER_GUIDE.html) in any browser.

## Quick start

Requires Python 3.11 or newer.

```powershell
python -m venv .venv
.venv\Scripts\Activate.ps1
pip install -r requirements.txt
Copy-Item .env.example .env
python -m scripts.seed_demo
uvicorn app.main:app --host 0.0.0.0 --port 8000
```

On Linux, activate with `source .venv/bin/activate`. Open `http://localhost:8000/admin` and sign in with the seed credentials printed by the seed command. Change the demo password before real use. The student portal is `/` and asks only for the student’s first name, last name, and section.

## Go server (in progress)

The application is being rewritten in Go. The Python instructions above remain
the full application until the Go rewrite is complete. The Go build currently
serves readiness checks (`GET /health` reports DB ping + schema version),
captive-portal probe redirects, the
public check-in flow, admin sign-in, the authenticated dashboard (with the
event switcher and 5-second poll) and event create/edit/close/rotate/assign
pages; the remaining phases add students, reports, sessions, users, audit,
QR/checkout and the redesign. There is no Makefile - the exact `go build`
commands below are the build.

Prerequisites: a Go toolchain only (1.27.5 or newer; Go 1.21+ toolchains
download the version in `go.mod` automatically). No Python, C compiler, or
network access is needed to build or run the Go binary.

Build for Windows (PowerShell):

```powershell
$env:CGO_ENABLED = "0"; $env:GOOS = "windows"; $env:GOARCH = "amd64"
go build -trimpath -ldflags "-s -w -X main.version=0.2.0-dev" -o attendancething.exe .
.\attendancething.exe version
```

Build for Linux:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=0.2.0-dev" -o attendancething .
./attendancething version
```

Run (the data directory and database are created and migrated on first start):

```powershell
.\attendancething.exe serve --host 0.0.0.0 --port 8000 --db data/attendance.db
```

`serve --host/--port/--db` flags set the listen address (default
`0.0.0.0:8000`) and override `ATTENDANCE_DATABASE_URL` (a `sqlite:///path`
URL or a bare path; default `data/attendance.db`).

### Go CLI commands

The binary replaces every Python script (results on stdout, logs on
stderr; `--db PATH` overrides the database path on every database
command; `<command> --help` documents each command's flags):

| Command | What it does |
| --- | --- |
| `serve [--host H] [--port P] [--db PATH]` | Run the HTTP server |
| `seed [--db PATH]` | Demo data like `scripts/seed_demo.py`: admin `admin` / `ChangeMeNow!2026`, up to 1,000 demo students, today's demo event (code `741926`, seed only) with 120 pre-attended, 9 historical closed events. Plaintext PINs go only to `demo_pins.csv` beside the database (created `0600` where the OS allows; gitignored, never printed). Re-running is idempotent. |
| `backup [--db PATH]` | Online backup to `backups/YYYY-MM-DD/HHMMSS.db` beside the database plus a `scheduled` backups row (like `scripts/backup.py`); prints the path. |
| `restore <file> --confirm [--db PATH]` | Replace the database with a backup **inside** the backups dir after an integrity check, keeping a safety copy in `backups/pre-restore/`. Stop the server first. Without `--confirm` nothing changes. |
| `prune [--db PATH] [--dry-run]` | Retention cleanup like `scripts/prune_sessions.py` (`ATTENDANCE_SESSION_RETENTION_DAYS`, default 30); `--dry-run` only reports the counts. |
| `loadcheck [--url URL] [--requests N] [--workers N]` | Time repeated GETs and print `requests=N p50=Xms p95=Yms max=Zms` (like `scripts/load_check.py`). |
| `smoke [--base-url URL] [--output PATH] [--db PATH]` | End-to-end checks against a **running** server (like `scripts/smoke_test.py`): health, public form, demo login, dashboard, admin pages, backup, demo PDF. |
| `migrate [apply\|status] [--db PATH]` | Apply embedded migrations (bare `migrate` = `apply`) or print `schema_version`/`pending` without applying. |
| `version` | Print the build version |

Exit codes on every command: `0` success, `1` runtime failure,
`2` usage error (including missing `restore --confirm`). No command
prints usage to stdout except `--help`/`help` topics (exit `0`).

The remaining settings are environment-only:
`ATTENDANCE_TIMEZONE` (default `Asia/Manila`), `ATTENDANCE_SECURE_COOKIES`
(`true`/`false`/`1`/`0`, default false — unlike the Python app, any other
value is an error), and `ATTENDANCE_SESSION_RETENTION_DAYS` (default 30).
`ATTENDANCE_SECRET_KEY` is accepted but ignored (tokens are random and hashed
at rest) and logs a one-time warning.

Check the Go code with the same gate CI runs:

```powershell
.\scripts\check.ps1   # Windows
./scripts/check.sh    # Linux/macOS: gofmt, vet, tests, govulncheck, both builds
```

## Operations

- Import roster CSV from **Students**. Required columns: `student_number,first_name,last_name,program,year_level,section,pin`; optional `middle_name`.
- Create an event and check **Assign every active student**, or assign all later.
- Export CSV/PDF from **Events**. PINs are never included.
- Create an online-safe SQLite backup from the dashboard or run `attendancething backup` from Task Scheduler/cron (Python equivalent: `python -m scripts.backup`).
- With the server stopped, restore a verified repository backup using `attendancething restore backups/YYYY-MM-DD/HHMMSS.db --confirm` (Python equivalent: `python -m scripts.restore_backup ...`).
- Apply session/IP retention with `attendancething prune` (add `--dry-run` to preview the counts).
- Verify a running server with `attendancething smoke` and stress it lightly with `attendancething loadcheck --requests 1000 --workers 50`.
- Run tests with `pytest`.

## Security and limits

Set a random 32+ character `ATTENDANCE_SECRET_KEY`, use a trusted admin network, block WAN access, and enable `ATTENDANCE_SECURE_COOKIES=true` only when serving local HTTPS. All timestamps are stored as UTC and rendered in `Asia/Manila` by default. SQLite uses WAL, foreign keys, a 15-second busy timeout, short transactions, and database uniqueness on `(event_id, student_id)`.

This system deters proxy attendance; it cannot prove physical identity absolutely without staff ID checks, school QR, RFID, NFC, or biometrics. Device/session signals are intentionally defense-in-depth signals, not a claim that IP, cookies, User-Agent, MAC address, or any fingerprint uniquely identifies a person.

Deployment and event procedures are in [NETWORK.md](docs/NETWORK.md), [CAPTIVE_PORTAL.md](docs/CAPTIVE_PORTAL.md), [EVENT_RUNBOOK.md](docs/EVENT_RUNBOOK.md), and [DEPLOYMENT.md](docs/DEPLOYMENT.md).
