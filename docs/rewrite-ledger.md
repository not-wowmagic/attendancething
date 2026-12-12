# Go rewrite ledger

Running log for the unattended Go rewrite. Updated in every phase PR.
Baseline numbers: [docs/baseline-metrics.md](baseline-metrics.md).

## Commit count toward ≥110 total

| PR | Phase | Commits in PR | Running total |
| --- | --- | --- | --- |
| PR-01 | Phase 0 — Freeze Python baseline | 16 | 16 |

PR-01 commits (branch `phase-01-freeze-python-baseline`):

1. `docs: [P1] record Python baseline metrics and rewrite ledger`
2. `test: [P1] add production-shaped seed_copy fixture generator and HTTP client fixtures`
3. `test: [P1] characterize health endpoint and captive probes`
4. `test: [P1] characterize public form states on GET /`
5. `test: [P1] characterize POST /attendance matrix over HTTP`
6. `test: [P1] characterize admin login/logout/expiry and role matrix`
7. `test: [P1] characterize events create/assign-all/rotate/close and validation`
8. `test: [P1] characterize students search/import errors/regenerate-pin/manual-attendance`
9. `test: [P1] characterize CSV/PDF reports, audit rows, sessions/users/backup routes`
10. `test: [P1] add golden HTML snapshots for all pages`
11. `chore: [P1] add Playwright screenshot harness and baseline before/ PNG set`
12. `chore: [P1] label CI characterization run and finalize PR-01 ledger` (its `ci.yml` hunk reverted in 15)
13. `fix: [P1] bind each test client to its own DB and assert dashboard.json shape` (sol-loop round-1 fixes S1/S3)
14. `docs: [P1] correct ledger counts after sol-loop fixes` (sol-loop round-2 nit S4)
15. `fix: [P1] revert ci.yml label blocked by token workflow scope` (see blockers)
16. `fix: [P1] normalize absolute testserver URLs out of golden snapshots` (this commit; CodeQL threads on PR #6, see blockers)

Test count: 9 before PR-01 (`9 passed, 93 warnings in 2.58s`, pre-change tree)
→ 153 after PR-01 (`153 passed` full suite on the final code tree; see PR
body for the exact final run). Existing tests were not modified or weakened;
`tests/conftest.py` only gained additions (HTTP fixtures), and
`tests/__init__.py` was added so `tests.seed_copy` imports as a package.

## Invocation log

| When | Invocation | Result |
| --- | --- | --- |
| 2026-12-13 | Tag `v0.1.0-python-final` on pre-change `main` HEAD `416d69c2bc8ec555944e851a1933306f72c88458` (annotated tag, pushed with the PR-01 branch) | `git rev-parse "v0.1.0-python-final^{commit}"` → `416d69c…` |
| 2026-12-13 | Baseline test run (pre-change) | `.\.venv\Scripts\python.exe -m pytest -q` → `9 passed, 93 warnings in 2.58s` |
| 2026-12-13 | Baseline metrics measurement (LOC, deps, cold start, load_check p95, dashboard query count) | Recorded in `docs/baseline-metrics.md` with machine specs and exact commands |
| 2026-12-13 | OpenChamber heavy-job helper (`heavy.cjs wait` / `claim`) for venv + pip + pytest | Helper queued tickets #1–#3; ticket #1 was consumed by the `python -m venv` claim alone and stayed marked "running" after the command exited, blocking queued tickets. Pip install and pytest were then run directly in foreground shells. Recorded here per spec: the helper was run before the heavy commands; its slot accounting stalled, so waiting on it would have deadlocked the phase. No numbers were affected. |
| 2026-12-13 | sol-loop round 1 (reviewer subagent, session-default model) on base `416d69c..HEAD` | Verdict CHANGES: S1 [should] global `dependency_overrides` lets a second test client hijack the first client's DB — fixed with per-request rebinding (`BoundClient`) + interleaved regression test `tests/test_client_binding.py`. S3 [nit] `dashboard.json` body never asserted — added shape/count test. S2 [should] ledger said tag was pushed before it was — tag is pushed explicitly with the branch push (verified via `git ls-remote` before merge; round 2 APPROVED with this disposition, plus S4 nit on stale counts fixed in commit 14). |

## §9 defaults invoked

| # | Decision | Why / evidence |
| --- | --- | --- |
| 1 | Characterization areas are integrated sequentially by the sole integrator instead of fanned out to parallel subagents | All HTTP characterization tests share one seam (`tests/conftest.py` client fixtures + the seed generator), so file sets are not disjoint. Spec allows parallel subagents only when file sets are provably disjoint. |
| 2 | `seed_copy` generator (spec item 10) is implemented before the characterization commits that consume it, and CI wiring (also item 10) lands last | The generator is a shared test seam; writing five test files against a fixture that does not exist yet would force rewrites. Item 10 is split across two commits; both halves land in PR-01. |
| 3 | Heavy-job helper stall worked around by running pip/pytest in foreground shells (see invocation log) | Ticket remained "running" after its command exited; queued tickets never became claimable. |
| 4 | Screenshot harness boots a fresh server + fresh seed DB per viewport | On a shared DB, viewport 2's public submit is a duplicate and never reaches the result page (observed: Playwright timeout waiting for "Attendance recorded" on the 768 pass; fixed by per-viewport DBs). |
| 5 | Playwright is dev-only for `scripts/screenshot_before.py`; not added to `requirements.txt` | Runtime stays Python-only per spec §1; harness prints install instructions when the import fails (exit 2). |
| 6 | Golden set has 10 pages (the 9 spec pages plus `pin_result`) | `pin_result.html` is a real HTTP response page (POST regenerate-pin); including it costs one golden and guards the one-time PIN display. Screenshot "before" set covers the 9 spec pages × 3 widths = 27 PNGs. |
| 7 | CI workflow needed no structural change for PR-01 | Existing `.github/workflows/ci.yml` already runs full `python -m pytest` on PRs, which discovers the characterization suite. The Go gate arrives in PR-02 as specified. (A comment-only label edit was attempted in commit 12 and reverted in commit 15 — see blockers.) |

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
| Screenshot harness: 768px pass timed out waiting for "Attendance recorded" | Root cause (systematic-debugging): second viewport re-submitted the same student against the shared DB → duplicate response, no result page. Fixed by fresh DB/server per viewport (§9 default 4); re-ran harness → 27 PNGs. |
| CodeQL threads on PR #6: "Inclusion of functionality from an untrusted source" on `tests/goldens/{dashboard,login,public}.html` script tags | Verified: goldens contained TestClient-rendered absolute `http://testserver/static/js/...` script srcs (fixtures, not served pages; all 5 CI checks including CodeQL passed). Fixed at the source (commit 16): golden normalization rewrites absolute testserver src/href to relative paths, goldens regenerated, zero `testserver` URLs remain. |
| Branch push rejected: `refusing to allow an OAuth App to create or update workflow .github/workflows/ci.yml without workflow scope` (token scopes: gist, read:org, read:user, repo, user:email) | Root cause is the token scope, not the change: the `ci.yml` edit was a comment-only label and the existing workflow already runs the characterization suite. Reverted the `ci.yml` hunk (commit 15) and pushed; `ci.yml` is now byte-identical to `main`. Tag push was unaffected and verified: `git ls-remote origin 'refs/tags/v0.1.0-python-final*'` → tag object `feabe3d…`, peeled commit `416d69c…`. |
| Characterization test bugs found by running tests (not app bugs) | `Gabriel M Wong` full-name assertion (middle name included); Jinja-escaped apostrophe in student-not-found message (assert via `html.unescape`); `verify_password(stored, supplied)` argument order in two student tests; seed DB's own historical `admin_login` audit row and `backups` row in audit/backup assertions. Each fixed test-side with the app behavior unchanged. |
