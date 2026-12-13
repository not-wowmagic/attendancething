# Local School Event Attendance

A router-independent, fully offline attendance system for school events, shipped as a
single Go binary. Students check in from their phones on the event Wi-Fi with their name,
section, six-digit attendance PIN, and the event code. The server runs on a laptop on the
same local network, stores everything in one SQLite file, and never needs internet access.

For a non-technical overview and staff instructions, open
[docs/USER_GUIDE.html](docs/USER_GUIDE.html) in any browser (it works offline).

## Build

Requires a Go toolchain only (1.27.5 or newer, per `go.mod`; Go 1.21+ toolchains download
the pinned version automatically). No C compiler or Python is needed. The first build
fetches Go modules (network access or an already-populated module cache); the resulting
binary needs no network at all. There is no Makefile - these two commands are the build.

Windows (PowerShell), cross-compiling both targets:

```powershell
$env:CGO_ENABLED = "0"
$env:GOOS = "windows"; $env:GOARCH = "amd64"
go build -trimpath -ldflags "-s -w -X main.version=0.2.0-dev" -o attendancething.exe .
$env:GOOS = "linux"
go build -trimpath -ldflags "-s -w -X main.version=0.2.0-dev" -o attendancething .
```

Linux/macOS:

```bash
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=0.2.0-dev" -o attendancething.exe .
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w -X main.version=0.2.0-dev" -o attendancething .
```

`main.commit` and `main.date` are optional extra `-X` stamps; `attendancething version`
prints whatever was stamped (`dev` when built without `-ldflags`).

## Run

The database and its parent directory are created and migrated on first start.

```powershell
.\attendancething.exe serve --host 0.0.0.0 --port 8000 --db data/attendance.db
```

```bash
./attendancething serve --host 0.0.0.0 --port 8000 --db data/attendance.db
```

Open `http://localhost:8000/admin` on the server and sign in; the student check-in page is
`/`. The default listen address is `0.0.0.0:8000` - the `0.0.0.0` bind is what lets phones
on the LAN reach it. Flags override the environment variables below.

For a demo dataset:

```powershell
.\attendancething.exe seed
.\attendancething.exe serve
```

`seed` prints the demo admin (`admin` / `ChangeMeNow!2026`) and the demo event code
(`741926`, seed only). Student PINs are written to `demo_pins.csv` beside the database
(created `0600` where the OS allows) and are never printed or logged. Change the demo
password, replace the PINs, and use a venue-only event code before real use.

## Commands

`<command> --help` prints the exact usage shown below; results go to stdout and structured
logs to stderr.

| Command | Usage | What it does |
| --- | --- | --- |
| `serve` | `attendancething serve [--host H] [--port P] [--db PATH]` | Run the HTTP server; logs to stderr, exit 0 on clean shutdown |
| `seed` | `attendancething seed [--db PATH]` | Create the demo dataset (admin, 1,000 students, today's event, 9 closed events); idempotent |
| `backup` | `attendancething backup [--db PATH]` | Online SQLite backup to `backups/YYYY-MM-DD/HHMMSS.db`; prints the path |
| `restore` | `attendancething restore <file> --confirm [--db PATH]` | Replace the database with a verified backup inside the backups directory; server must be stopped |
| `prune` | `attendancething prune [--db PATH] [--dry-run]` | Delete old failed attempts and expired logins, scrub old session IPs; `--dry-run` only reports |
| `loadcheck` | `attendancething loadcheck [--url URL] [--requests N] [--workers N]` | Time repeated GETs and print `requests=N p50=Xms p95=Yms max=Zms` |
| `smoke` | `attendancething smoke [--base-url URL] [--output PATH] [--db PATH]` | End-to-end checks against a running server; prints one `PASS` line per step |
| `migrate` | `attendancething migrate [apply\|status] [--db PATH]` | Apply embedded migrations (bare `migrate` = `apply`) or print `schema_version`/`pending` |
| `version` | `attendancething version` | Print the build version |

Exit codes on every command: `0` success, `1` runtime failure, `2` usage error (including a
missing `restore --confirm`). `--help`/`help` print to stdout and exit `0`.

`loadcheck` is intended for `/health`; `smoke` expects the seeded demo data (it logs in as
the demo admin and downloads the demo event's PDF).

## Configuration

Flags win over environment variables. Settings are environment-only otherwise. The binary
reads the process environment; it does **not** parse a `.env` file - `.env.example` is a
reference template to copy values from into your shell, service unit, or scheduled task.

| Variable | Default | Meaning |
| --- | --- | --- |
| `ATTENDANCE_DATABASE_URL` | `sqlite:///data/attendance.db` | SQLite URL (`sqlite:///path`) or a bare path. `--db` overrides it. |
| `ATTENDANCE_TIMEZONE` | `Asia/Manila` | IANA zone used to display and schedule event times; timestamps are stored in UTC. An unknown zone fails startup. |
| `ATTENDANCE_SECURE_COOKIES` | `false` | `true`/`1` or `false`/`0`. Sets the `Secure` flag on cookies; enable only when serving local HTTPS. Any other value is a startup error. |
| `ATTENDANCE_SESSION_RETENTION_DAYS` | `30` | Retention window for `prune`: failed attempts and session IPs strictly older than this are deleted/scrubbed; expired admin logins are removed. |
| `ATTENDANCE_SECRET_KEY` | unset | **Ignored.** Kept only so an old `.env` still starts; a one-time warning is logged. Session and CSRF tokens are random and hashed at rest, so there is no signing key. |

The listen address is a flag, not an environment variable (`--host`, `--port`). There is no
telemetry, analytics, CDN, or external asset: every page, script, and stylesheet is embedded
in the binary.

Data layout (default paths, relative to the working directory):

```text
attendancething.exe
data/attendance.db            # SQLite database (WAL, foreign keys, 15s busy timeout)
data/demo_pins.csv            # seed only; plaintext demo PINs
backups/YYYY-MM-DD/HHMMSS.db  # backup command and dashboard backups
backups/pre-restore/          # safety copy written by restore
```

The backups directory is a sibling of the database's directory
(`data/attendance.db` -> `backups/`).

## Upgrading from the Python version

The Go binary reads the Python application's SQLite schema as-is. Stop the Python server,
keep a copy of `data/attendance.db`, and start the Go binary against the same data directory
(or run `attendancething migrate --db data/attendance.db` first). Existing rows are
preserved and `schema_version` becomes `2`; `GET /health` reports readiness. The Python
application was removed in this release (v0.2.0); the tag `v0.1.0-python-final` keeps the
rollback. The full checklist, verified commands, and rollback steps are in
[MIGRATION_PYTHON_TO_GO.md](docs/MIGRATION_PYTHON_TO_GO.md).

## Operations

- **Roster.** Import CSV from **Students**. Required columns:
  `student_number,first_name,last_name,program,year_level,section,pin`; optional
  `middle_name`. Import is one transaction: accepted rows commit together, rejected rows are
  reported (and downloadable) and never applied.
- **Events.** Create with name, venue, date, attendance/start/late/close windows, optional
  checkout window, and an event code of at least six digits (stored hashed, never
  recoverable). Assign every active student or a program/year/section group (**Bulk assign
  students**). **Rotate code** invalidates the old code; **Close event** stops check-ins.
  Print the QR poster from the LAN address (the code copies the address you opened), not from
  `localhost`.
- **Check-in.** Students open `/` (or scan the event's QR poster), enter first name, last
  name, section, attendance PIN, and the event code. A device stays locked to one check-in
  per event; staff can grant one extra submission from **Device overrides**.
- **Checkout.** With no checkout times the window falls back to the attendance window; a
  configured window may run past closing. The confirmation page shows **Check out** only
  while the checkout window is open.
- **Manual attendance.** On **Students**, record Present/Late/Excused/Incomplete with a
  reason (minimum 5 characters). Reasons and overrides are audited.
- **Reports.** Each event page and the dashboard have **Export CSV** and **Export PDF**
  buttons (viewer role and up); the same files are served at
  `/admin/events/<id>/report.csv` and `/admin/events/<id>/report.pdf`, with PINs and code
  hashes never included.
- **Backups.** Use **Create backup** on the dashboard or `attendancething backup` from
  Task Scheduler/cron. **Backups** lists, downloads, and verifies copies. Restore from the
  command line with the server stopped:
  `attendancething restore backups/YYYY-MM-DD/HHMMSS.db --confirm`.
- **Maintenance.** `attendancething prune` applies session/IP retention (use `--dry-run`
  first; **Backups -> Prune preview** shows the same counts). `/health` reports database
  readiness and the schema version; `attendancething smoke` exercises a running server.

## Check gate

CI runs the same gate locally:

```powershell
.\tools\check.ps1   # Windows: gofmt, vet, go test -cover, govulncheck, both OS builds
```

```bash
./tools/check.sh    # Linux/macOS equivalent
```

Dev-only harnesses (screenshots, accessibility, the Go fixture writer) live in `tools/`; see
[tools/README.md](tools/README.md). They need Go and Playwright for Python, never a Python
runtime for the app itself.

## Security and limits

See [SECURITY.md](SECURITY.md) for the full model: argon2id password and PIN hashes, random
session tokens hashed at rest, HttpOnly/SameSite=Strict cookies, session-bound CSRF tokens,
login and check-in rate limits, and the role matrix. All timestamps are stored in UTC.

This system deters proxy attendance; it cannot prove physical identity absolutely without
staff ID checks, school QR, RFID, NFC, or biometrics. Device/session signals are
defense-in-depth signals, not a claim that IP, cookies, User-Agent, MAC address, or any
fingerprint uniquely identifies a person.

Deployment, network, captive-portal, and event procedures are in
[DEPLOYMENT.md](docs/DEPLOYMENT.md), [NETWORK.md](docs/NETWORK.md),
[CAPTIVE_PORTAL.md](docs/CAPTIVE_PORTAL.md), and
[EVENT_RUNBOOK.md](docs/EVENT_RUNBOOK.md).

## License

MIT. See [LICENSE](LICENSE). Direct dependencies embedded in the binary:
`modernc.org/sqlite` (BSD-3-Clause; its `modernc.org/libc`, `memory`, `mathutil` and
`ncruces/go-strftime` transitives are BSD/MIT), `golang.org/x/crypto` and `x/sys`
(BSD-3-Clause), `github.com/jung-kurt/gofpdf/v2` (MIT), and `github.com/skip2/go-qrcode`
(MIT). `github.com/makiuchi-d/gozxing` (MIT) is test-only and is not linked into the binary.
