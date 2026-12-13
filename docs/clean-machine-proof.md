# Clean-machine proof (PR-16 item 139)

The release binary alone, in a fresh directory outside the repository, with
`PATH` reduced to `C:\WINDOWS\System32;C:\WINDOWS` (no Python, no Node), and
only loopback HTTP: `seed -> serve -> check-in with PIN + event code ->
checkout -> CSV + PDF -> backup -> restore`.

- Date: 2026-12-13
- Binary: `attendancething.exe`, stripped release build (`-trimpath -ldflags
  "-s -w -X main.version=v0.2.0"`), 16,587,776 bytes, `attendancething v0.2.0`
  (the same source and flags `release.yml` uses; the release asset itself was
  not published yet, so this is the gate-built binary - logged as the tasking
  allows).
- Machine: AMD Ryzen 5 3550H / 14,966,218,752 B RAM / Windows 11 Home
  10.0.26100 / go1.27.5.
- Directory: `%TEMP%\pr16-clean-machine`, wiped first, containing nothing but
  the binary before the run.
- Network: every request in this transcript is `http://127.0.0.1:18830`.
  `grep -rn "https\?://" web/` finds no external URL in any template or static
  asset (only test fixtures and the poster's own address); the binary has no
  telemetry, CDN or external asset by design.

## Transcript (abridged to the observable results)

```text
clean directory: C:\Users\Gab\AppData\Local\Temp\pr16-clean-machine
contents: attendancething.exe
binary: attendancething.exe 16587776 bytes
PATH during the proof: C:\WINDOWS\System32;C:\WINDOWS
python on PATH: False node on PATH: False curl: True

[seed] 53593 ms
  seed complete: students=1000 generated=1000 demo_event_created=true pre_attended=120 historical_events_created=9
  Seed complete: admin / ChangeMeNow!2026, event code 741926
  Demo student PINs: data\demo_pins.csv
demo student 2026000900 PIN from data/demo_pins.csv: 386521 (6 digits: True)

[cold start to /health 200] 550 ms
  {"status":"ok","db":"ok","schema_version":2,"time":"2026-12-13T22:17:39+08:00","offline":true}

public form: unlocked=True csrf_len=43 sections=15
[check-in (PIN + event code)] 98 ms
  recorded=True time_in=10:17:39 PM
[checkout] 48 ms
  checked_out=True time_out=10:17:39 PM

[admin login] 77 ms
  login=303 http://127.0.0.1:18830/admin dashboard=True
[report.csv] 57 ms
[report.pdf] 90 ms
  csv: 200 text/csv; charset=utf-8 57998 lines=1001
  csv header: Student Number,Name,Program,Year Level,Section,Time In,Time Out,Status,Method
  csv row:    2026000001,Student1 Demo0001,BSIT,1,1-1,"Dec 13, 2026 08:00:00 AM",,Present,Automatic
  pdf: 200 application/pdf 118166 magic=%PDF-

[backup (server running)] 76 ms
  backups\2026-12-13\221740.db
[restore --confirm (server stopped)] 66 ms
  Current database preserved at backups\pre-restore\20261213-221740.db
  Restored C:\Users\Gab\AppData\Local\Temp\pr16-clean-machine\backups\2026-12-13\221740.db to data\attendance.db
  schema_version=2
[migrate status after restore] 40 ms
  schema_version=2 pending=0

[post-restore /health 200] 520 ms
  {"status":"ok","db":"ok","schema_version":2,"time":"2026-12-13T22:17:41+08:00","offline":true}
[smoke after restore] 200 ms
  PASS health
  PASS public-form
  PASS login
  PASS dashboard
  PASS admin-pages
  PASS backup
  PASS pdf
  dashboard_expected=1000 pdf_bytes=118166 output=output/pdf/demo-attendance-report.pdf

final contents: .\admjar.txt, .\attendancething.exe, .\jar.txt, .\login.html,
.\report.csv, .\report.pdf, .\backups\2026-12-13\221740.db,
.\backups\2026-12-13\221741.db, .\backups\pre-restore\20261213-221740.db,
.\data\attendance.db, .\data\attendance.db-shm, .\data\attendance.db-wal,
.\data\demo_pins.csv, .\output\pdf\demo-attendance-report.pdf
no database in the repo was touched; work dir = %TEMP%\pr16-clean-machine
```

## What each step proves

| Step | Observable |
| --- | --- |
| `seed` | 1,000 students (1,000 argon2 hashes in 53.6 s), demo admin, today's event with demo code, 120 pre-attended, 9 historical events, PIN file beside the DB |
| cold start | process start -> `/health` 200 in 550 ms on a fresh DB created by the same start |
| check-in | public form minted a session (43-char CSRF, 15 sections); PIN `386521` + code `741926` recorded attendance for student 900, time in shown |
| checkout | result page's Check out recorded a time out, "Checked out at ..." |
| admin login | 303 to `/admin`, dashboard rendered |
| CSV | 200 `text/csv`, 57,998 bytes, 1,001 lines (header + 1,000 roster rows) |
| PDF | 200 `application/pdf`, 118,166 bytes, `%PDF-` magic |
| backup | `backups/2026-12-13/221740.db` created while the server was running |
| restore | server stopped, safety copy written, DB restored, `schema_version=2 pending=0` |
| post-restore | `/health` 200 again (520 ms) and `smoke` 7/7 PASS with the seeded counts |
