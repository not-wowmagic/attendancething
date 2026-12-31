# Migrating from the Python version to the Go binary

The Go binary reads the Python app's SQLite database in place. There is no data export or
import step: stop the Python server, point the binary at the same `data/attendance.db`, and
let it migrate. Existing admins, students, events, participants, attendance, PIN/password
hashes, audit rows, sessions, and backups stay as they are.

> **Test the migration on a copy first.** Work on a copy of the database, verify it, and only
> then touch the live file. The steps below do exactly that. Keep the pre-upgrade copy until
> the event is over and the Go binary has run cleanly for a few days.

## What the migration changes

- Adds a `schema_version` table (the Python app has none), records version 1 for the existing
  baseline tables, then applies `0002`, ending at `schema_version` 2.
- Adds the audit index `ix_audit_logs_action_result_time` (migration `0002`).
- Does not drop, rename, or rewrite any Python table, column, row, or index. Your Python
  backups remain valid SQLite files that both implementations can open.

## Step 1 - Back up the live data

Stop the Python server first so its WAL is checkpointed, then copy the database:

```powershell
Copy-Item data\attendance.db data\attendance.pre-go.db -Force
```

```bash
cp data/attendance.db data/attendance.pre-go.db
```

Keep a copy outside the project directory as well. If you use the Python app's scheduled
backups, take one final one before stopping.

## Step 2 - Check the copy

```powershell
.\attendancething.exe migrate status --db data\attendance.pre-go.db
```

```bash
./attendancething migrate status --db data/attendance.pre-go.db
```

A Python-shaped database reports `schema_version=0 pending=2` because it has the baseline
tables but no version table yet. This command does not modify the file.

## Step 3 - Migrate the copy

```powershell
.\attendancething.exe migrate --db data\attendance.pre-go.db
```

```bash
./attendancething migrate --db data/attendance.pre-go.db
```

It prints `schema_version=2` and exits `0`. Confirm with `migrate status`:
`schema_version=2 pending=0`. Each migration is one transaction, so a failure is rolled back
for that migration; earlier versions may already be stamped (forward-only). Read stderr, fix
the cause, and rerun on the copy. Do not retry with the live file.

## Step 4 - Verify the copy

Start the binary against the copy on a spare port and check readiness:

```powershell
.\attendancething.exe serve --host 127.0.0.1 --port 8001 --db data\attendance.pre-go.db
Invoke-RestMethod http://127.0.0.1:8001/health
```

Expected on `200`:

```json
{"status":"ok","db":"ok","schema_version":2,"time":"2026-12-13T16:49:47+08:00","offline":true}
```

Then sign in at `http://127.0.0.1:8001/admin`, open the dashboard, event, students, and audit
pages, and download an event CSV/PDF. Compare the counts you saw in the Python app. Stop the
test server.

## Step 5 - Cut over

1. Stop the Python server and confirm the port is free.
2. Point the binary at the live database and start it:

   ```powershell
   .\attendancething.exe serve --host 0.0.0.0 --port 8000 --db data\attendance.db
   ```

   `serve` applies the same migrations before it starts listening, so a plain start is
   equivalent to step 3 for the live file. `migrate` remains available if you prefer an
   explicit step.
3. Verify `GET /health` is `200` with `"schema_version":2`, then run one real check-in and a
   backup on the live system.
4. Keep the Python tree and the tag `v0.1.0-python-final` until the event is finished.

## Rollback

If you must return to Python:

1. Stop the Go binary.
2. Restore the pre-upgrade copy over the live database (this discards any Go-era rows):

   ```powershell
   Copy-Item data\attendance.pre-go.db data\attendance.db -Force
   ```

   ```bash
   cp data/attendance.pre-go.db data/attendance.db
   ```

3. Check out the Python tree at the tag, activate its virtual environment (recreate it
   with `python -m venv .venv` if this machine never had one), and start the server the way
   that tag's README describes:

   ```powershell
   git checkout v0.1.0-python-final
   .\.venv\Scripts\Activate.ps1
   ```

   ```bash
   git checkout v0.1.0-python-final
   source .venv/bin/activate
   ```

4. Return to the Go branch with `git switch main` after the rollback.

A Go-migrated database is also readable by the Python code: the added `schema_version` table
and audit index are ignored by SQLAlchemy's models. Restoring the pre-upgrade copy is still
the clean rollback if you want to discard rows recorded under Go; otherwise the migrated file
opens in Python and simply contains those extra rows.

## Verified output (this migration guide)

Performed on 2026-12-13 with `attendancething 0.2.0-test` (Windows, go1.27.5) on a
Python-shaped fixture database, always on a copy, never the fixture itself:

```text
$ attendancething migrate status --db migrate-copy.db
schema_version=0 pending=2
$ attendancething migrate --db migrate-copy.db
schema_version=2
$ attendancething migrate status --db migrate-copy.db
schema_version=2 pending=0
```

Row counts before and after `serve` on a second copy of the same fixture (the binary migrated
it automatically at startup):

```text
before: {'admin_users': 4, 'students': 3, 'events': 1, 'event_participants': 2, 'attendance': 0, 'audit_logs': 1}
health: {"status":"ok","db":"ok","schema_version":2,"time":"2026-12-13T16:49:47+08:00","offline":true}
after:  {'admin_users': 4, 'students': 3, 'events': 1, 'event_participants': 2, 'attendance': 0, 'audit_logs': 1}
```

Rollback check - the Python models opened the Go-migrated copy and read its rows:

```text
python reads migrated DB: students 3 admins 4 events 1
schema_version: 2
```

## Side-by-side cutover

| Stage | Python (before) | Go (after) |
| --- | --- | --- |
| Server process | Python app in its `.venv`, one worker | `attendancething serve --host 0.0.0.0 --port 8000` |
| Database | `data/attendance.db` (SQLAlchemy schema) | Same file; migrations add `schema_version` and the audit index |
| Readiness | `/health` (static counts) | `/health` 200 with `"db":"ok"` and `"schema_version":2` |
| Logs | Python process output | structured `time=... level=... msg=...` lines on stderr |
| Backup | the Python backup script (scheduled) | `attendancething backup`, or **Create backup** in the dashboard |
| Reports | Events list CSV/PDF links | **Export CSV** / **Export PDF** on the event page and dashboard (same routes) |
| Rollback | `git checkout v0.1.0-python-final` + `.venv` | restore `data/attendance.pre-go.db` |

## Cutover checklist

- [ ] Final Python backup taken; copy stored outside the project directory.
- [ ] Migration tested on a copy; `migrate status` reports `pending=0` after apply.
- [ ] `/health` reports `200`, `db:"ok"`, `schema_version:2` on the test copy.
- [ ] Counts and a sample report match the Python app.
- [ ] Live Python server stopped; port 8000 free.
- [ ] Go binary started on the live database; one real check-in recorded.
- [ ] Fresh backup created under Go and verified.
- [ ] Rollback copy and the `v0.1.0-python-final` tag kept until after the event.
