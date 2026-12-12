# Go rewrite ledger

Running log for the unattended Go rewrite. Updated in every phase PR.
Baseline numbers: [docs/baseline-metrics.md](baseline-metrics.md).

## Commit count toward ≥110 total

| PR | Phase | Commits in PR | Running total |
| --- | --- | --- | --- |
| PR-01 | Phase 0 — Freeze Python baseline | 0 so far (branch `phase-01-freeze-python-baseline`) | 0 |

## Invocation log

| When | Invocation | Result |
| --- | --- | --- |
| 2026-12-13 | Tag `v0.1.0-python-final` on pre-change `main` HEAD `416d69c2bc8ec555944e851a1933306f72c88458` (annotated tag, pushed with the PR-01 branch) | `git rev-parse "v0.1.0-python-final^{commit}"` → `416d69c…` |
| 2026-12-13 | Baseline test run (pre-change) | `.\.venv\Scripts\python.exe -m pytest -q` → `9 passed, 93 warnings in 2.58s` |
| 2026-12-13 | Baseline metrics measurement (LOC, deps, cold start, load_check p95, dashboard query count) | Recorded in `docs/baseline-metrics.md` with machine specs and exact commands |
| 2026-12-13 | OpenChamber heavy-job helper (`heavy.cjs wait` / `claim`) for venv + pip + pytest | Helper queued tickets #1–#3; ticket #1 was consumed by the `python -m venv` claim alone and stayed marked "running" after the command exited, blocking queued tickets. Pip install and pytest were then run directly in foreground shells. Recorded here per spec: the helper was run before the heavy commands; its slot accounting stalled, so waiting on it would have deadlocked the phase. No numbers were affected. |

## §9 defaults invoked

| # | Decision | Why / evidence |
| --- | --- | --- |
| 1 | Characterization areas are integrated sequentially by the sole integrator instead of fanned out to parallel subagents | All HTTP characterization tests share one seam (`tests/conftest.py` client fixtures + the seed generator), so file sets are not disjoint. Spec allows parallel subagents only when file sets are provably disjoint. |
| 2 | `seed_copy` generator (spec item 10) is implemented before the characterization commits that consume it, and CI wiring (also item 10) lands last | The generator is a shared test seam; writing five test files against a fixture that does not exist yet would force rewrites. Item 10 is split across two commits; both halves land in PR-01. |
| 3 | Heavy-job helper stall worked around by running pip/pytest in foreground shells (see invocation log) | Ticket remained "running" after its command exited; queued tickets never became claimable. |

## Known divergences found (Python actual vs spec inventory)

Tests in this PR encode actual Python behavior; divergences are logged here,
not fixed in Python.

| # | Divergence | Evidence |
| --- | --- | --- |
| D1 | Student PIN is stored (argon2 hash) and regenerable, but **never verified**: `submit_attendance` takes no PIN and the public form has no PIN field. The admin PIN page copy ("The old PIN will stop working", `students.html`) is therefore misleading. Go PR-05 enforces PIN. | `grep pin app/attendance_service.py` → no matches; `app/templates/attendance.html` fields are first/last/section only |
| D2 | Event code is stored (SHA-256 digest) and rotatable, but **never verified** on the public form. | `app/attendance_service.py` has no event-code check; same grep |
| D3 | `app/main.py` is 510 lines — matches spec. LOC estimate "~1,650 app/scripts/tests/templates": measured 1576 excl. static, 1738 incl. static. | `docs/baseline-metrics.md` |
| D4 | Python dashboard does **5** queries in `dashboard_data` (3 COUNTs + recent + groups), 8 per poll with auth/event lookup — not the "4×COUNT fan-out" described in spec §4. With no event today it runs 0 aggregate queries (3 total). | Measured, see `docs/baseline-metrics.md` |
| D5 | `itsdangerous` is a declared dependency with zero references in `app/`. | `grep itsdangerous app/` → no matches |
| D6 | `ATTENDANCE_SECRET_KEY` is read into `settings.secret_key` and never used anywhere else. | `grep secret_key app/` → only `app/config.py:15` |
| D7 | `attendance_service.active_event` / `find_current_event` are defined but never called (duplicates of `main.current_event` logic). | `grep` → definitions only |
| D8 | `events.description`, `events.checkout_open/close`, `attendance.time_out` columns exist and are never read or written by any route. | `grep` → model definitions only |
| D9 | Backup service hardcodes `ROOT/data/attendance.db`, ignoring `ATTENDANCE_DATABASE_URL` — proven over HTTP: with a valid configured DB but no file at the hardcoded path, `POST /admin/backup` returns 500. | `app/backup_service.py:14`; characterization test `test_backup_ignores_database_url_and_500s_without_hardcoded_file` |
| D10 | `GET /admin/events/{id}/report.csv` never checks the event exists (unknown id → 200 header-only CSV), while `report.pdf` 404s for unknown ids. | `app/main.py` csv_report vs pdf_report; characterization tests in `test_characterization_reports.py` |
| D11 | Role denial on every admin route is a 303 redirect to `/admin/login`, never 403 (even for an authenticated low-role user). Login has no rate limiting. | `admin_context` in `app/main.py`; `test_characterization_admin_auth.py` role matrix |

## Blockers and resolutions

| Blocker | Resolution |
| --- | --- |
| OpenChamber heavy-job helper slot stuck "running" (see invocation log) | Ran the install/test commands in foreground shells; logged here. No effect on recorded numbers. |
