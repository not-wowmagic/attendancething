# Security Policy

## Supported versions

Security fixes are applied to the latest code on the default branch.

## Reporting a vulnerability

Please use the repository's **Security** tab and choose **Report a vulnerability** to send a private report. Do not disclose suspected vulnerabilities in a public issue.

Include the affected area, reproduction steps, potential impact, and any suggested mitigation. You should receive an acknowledgement within seven days.

If private vulnerability reporting is unavailable, contact the repository owner through the contact method listed on their GitHub profile.

## Security model

The application is a single offline binary serving a trusted local event network. It stores
everything in one SQLite database and sends no data off the machine.

### Passwords and PINs (argon2id)

- Admin passwords and student attendance PINs are hashed with argon2id and stored as PHC
  strings: `$argon2id$v=19$m=19456,t=2,p=1$<salt>$<hash>` - 19 MiB memory, 2 iterations,
  1 lane, a 16-byte random salt, and a 32-byte key. This matches the Python app's hasher.
- Verification parses the parameters from each stored string, so old hashes keep verifying.
  Absurd stored parameters fail closed (memory is capped at 256 MiB, time at 20, parallelism
  at 16) and malformed hashes never authenticate.
- Login verifies against a fixed dummy argon2id hash for unknown or inactive usernames, so the
  response time does not reveal whether an account exists.
- The admin password minimum is 12 characters (Unicode code points).
- Student PINs are exactly six digits. An event code is at least six digits and is stored as a
  SHA-256 digest. Neither is recoverable from the database; a PIN is displayed in plaintext
  only once, on the regeneration page, and is included in no export or report.

### Sessions and CSRF

- Session and CSRF tokens are 32 bytes from `crypto/rand`, encoded as 43 URL-safe characters.
  They are **random, not signed**: no signing key exists, and `ATTENDANCE_SECRET_KEY` is
  accepted only so an old `.env` starts (it is ignored and logs a warning).
- Only SHA-256 digests are stored at rest (`login_sessions.token_hash`,
  `attendance_sessions.session_token_hash`); a leaked database does not reveal usable tokens.
- Admin sessions last 12 hours; public attendance/device sessions 24 hours. Logout and
  password changes delete the affected login sessions.
- CSRF protection is session-bound, not a plain double-submit cookie: each session stores a
  CSRF digest, the token is rendered into every form, and the POST **body** value is compared
  to that digest in constant time. Query-string tokens are ignored. The token pair is freshly
  minted on login, so a pre-login token becomes stale.
- Cookies (`admin_session`, `admin_csrf`, `attendance_session`, `attendance_csrf`) use
  `Path=/`, `HttpOnly`, `SameSite=Strict`, and the session-matching `Max-Age`. `Secure` is set
  only when `ATTENDANCE_SECURE_COOKIES=true`; enable it only on HTTPS, because a Secure cookie
  is not delivered over plain HTTP.
- Responses set `Content-Security-Policy: default-src 'self'; frame-ancestors 'none';
  base-uri 'self'; form-action 'self'`, `X-Frame-Options: DENY`,
  `X-Content-Type-Options: nosniff`, and `Referrer-Policy: no-referrer`.

### Rate limits

- **Check-in:** 5 failed attempts within the trailing 10 minutes for an event block further
  attempts with HTTP `429` ("Too many incorrect attempts. Wait 10 minutes and try again.").
  Failed attempts are counted per event when they match the submitted student identity
  (name+section), the device-session hash, or the client IP. A wrong PIN and a wrong/expired
  event code share one generic message so neither is distinguishable.
- **Admin login:** 5 failures per username+IP within 10 minutes are denied. The limiter is
  in-memory (a restart clears the window) and reserves attempts before the argon2 verify, so
  a concurrent burst cannot exceed the budget. Successful login resets the key; internal
  server faults do not consume a user's budget.
- POST bodies are capped at 64 KiB (2 MiB for the roster import), and the HTTP server sets
  read-header, read, write, idle, and header-size limits.

### Roles

| Role | Can do |
| --- | --- |
| `viewer` | Dashboard, dashboard JSON, CSV/PDF reports, own account |
| `attendance_staff` | Viewer plus student list/edit and manual attendance |
| `event_admin` | Staff plus events, QR/poster, roster import, PIN regeneration, device overrides, backups |
| `super_admin` | Event admin plus staff accounts, audit log, prune preview |

Every admin route requires a valid session and the minimum role. Anonymous **and**
under-privileged requests are redirected (`303`) to `/admin/login` - Python parity (D11),
not a bare `403` - so a lower role cannot distinguish "no access" from "signed out". Every
state-changing form requires the session CSRF token; a missing or wrong token gets `403`.

### Device lock and audit

- A public device session is created on the first check-in page view and locked to one
  attendance per event. A staff override grants exactly one more submission and requires a
  reason of at least 8 characters. Manual attendance requires a reason of at least 5
  characters. Both are audited.
- Logins, failed logins, rate-limit trips, check-ins, checkouts, overrides, manual attendance,
  report exports, and backups are written to the audit log. Recovered panics log a structured
  error and an `internal_error` audit row without stack traces, panic values, query strings,
  or secrets in the response. Restores run from the CLI with the server stopped and are
  outside the web audit log; the pre-restore safety copy is their durable record.
- `/health` exposes only readiness, database status, schema version, time, and an `offline`
  flag (plus a generic `detail` on failure).

### Offline and privacy

- No telemetry, analytics, crash reporting, CDN, remote font, or external asset. Templates,
  stylesheets, scripts, icons, QR images, and PDFs are generated or served locally; the
  Content-Security-Policy allows only `'self'`.
- The binary needs no internet to build or run.
- Attendance data, hashes, audit metadata, and session IPs stay in the local database. Session
  IPs and user agents are scrubbed by `attendancething prune` after
  `ATTENDANCE_SESSION_RETENTION_DAYS` (default 30).

### Backups

Backups are full copies of the database, including password/PIN hashes, audit rows, and
session IPs. Treat every backup as sensitive: protect filesystem permissions, move copies to
encrypted media, and keep them only as long as policy allows. Backups are downloadable only
by `event_admin` and above, each download is audited, and `restore` refuses files outside the
configured backups directory, requires PRAGMA integrity to pass, requires `--confirm`, and
keeps a pre-restore safety copy.

### Limits

The system deters proxy attendance; it cannot prove physical identity without staff ID
checks, school QR, RFID, NFC, or biometrics. IP addresses, cookies, User-Agent strings, and
device sessions are defense-in-depth signals, not unique identification. Run the server on a
trusted network, block WAN access, and keep the machine's clock synchronized.
