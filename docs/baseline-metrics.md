> **Historical record (Phase 0).** This page is the frozen measurement of the
> Python application that the Go rewrite replaced. The Python runtime was
> removed in v0.2.0 (tag `v0.1.0-python-final` keeps its source); the commands
> below are quoted exactly as they were run, for the final scorecard's
> baseline column. Nothing here describes the shipped runtime.

# Python baseline metrics (Phase 0 freeze)

Measured on the pre-change tree at tag `v0.1.0-python-final`
(commit `416d69c2bc8ec555944e851a1933306f72c88458`, branch `main` before PR-01),
2026-12-13. Every number below was measured in this environment with the
exact command shown. Nothing was estimated.

## Machine

| Item | Value | How measured |
| --- | --- | --- |
| CPU | AMD Ryzen 5 3550H with Radeon Vega Mobile Gfx | `Get-CimInstance Win32_Processor` |
| RAM | 14,966,218,752 bytes (~13.9 GiB) | `Get-CimInstance Win32_ComputerSystem` |
| OS | Microsoft Windows 11 Home | `Get-CimInstance Win32_OperatingSystem` |
| Python | 3.12.10 (project requires >=3.11; CI uses 3.11) | `.\.venv\Scripts\python.exe --version` |

## Code size (lines, `splitlines()` count per file, summed)

| Area | Files | Lines | Command |
| --- | --- | --- | --- |
| `app/*.py` | 8 | 1008 | Python `Path.glob("app/*.py")` line count |
| `scripts/*.py` | 8 | 246 | same, `scripts/*.py` |
| `tests/*.py` | 3 | 150 | same, `tests/*.py` |
| `app/templates/*` | 12 | 172 | same, `app/templates/*` |
| `app/static/*` (recursive) | 3 | 162 | `(Get-Content).Count` summed over files |
| **Total app+scripts+tests+templates** | | **1576** | sum of the four rows above |
| **Total incl. static** | | **1738** | |
| `app/main.py` alone | 1 | 510 | file line count |

Note: the rewrite spec (§2) estimates "~1,650 lines app/scripts/tests/templates".
Measured: 1576 without static, 1738 with static. The estimate is in range; the
measured figures above are authoritative for later comparisons.

## Dependencies

| Item | Value | How measured |
| --- | --- | --- |
| `requirements.txt` entries | 11 (9 runtime + `pytest`, `httpx`) | read of `requirements.txt` |
| `pyproject.toml` runtime dependencies | 9 | read of `pyproject.toml` |
| Packages installed in `.venv` | 41 | `python -m pip list --format=json` count |
| Installed size (`.venv/Lib/site-packages`, all files) | 93,494,266 bytes = 89.16 MiB | recursive file-size sum |

## Tests (before PR-01)

```
$ .\.venv\Scripts\python.exe -m pytest -q
9 passed, 93 warnings in 2.58s
```

9 tests matches the spec's expectation ("9 expected"). Warnings are
`datetime.utcnow()` deprecations from `app/models.py` / `tests/conftest.py`.

## Cold start

| Metric | Value | Command |
| --- | --- | --- |
| `import app.main` (warm, run 2 of 3) | 1298 ms | `.\.venv\Scripts\python.exe -c "import app.main"` timed with `Stopwatch` |
| `import app.main` (warm, run 3 of 3) | 1288 ms | same |
| `import app.main` (first/cold run) | 2769 ms | same |
| uvicorn process start → first `GET /health` 200 | 2462 ms | `python -m uvicorn app.main:app --host 127.0.0.1 --port 18765`, poll `/health` every 250 ms |

## `/health` load (existing `scripts/load_check.py`)

```
$ .\.venv\Scripts\python.exe -m scripts.load_check --url http://127.0.0.1:18765/health --requests 200 --workers 20
requests=200 p50=51.5ms p95=80.5ms max=379.8ms
```

(URL overridden to the measurement port; script defaults are 1000 requests /
50 workers against port 8000. 200/20 was chosen so the measurement finishes
quickly on this machine; the exact flags are recorded here so the number is
reproducible.)

## Dashboard query count per poll

Measured with a SQLAlchemy `before_cursor_execute` counter around
`GET /admin/dashboard.json` via FastAPI `TestClient`, against a throwaway
SQLite DB seeded with `admin` + (for the second row) one open event today.

| Scenario | Total SQL statements | Breakdown |
| --- | --- | --- |
| No active event today | 3 | auth session lookup + user lookup (2) + `current_event` lookup (1); `dashboard_data` short-circuits with zeros and runs no aggregate queries |
| One open event today | 8 | auth (2) + `current_event` (1) + `dashboard_data` (5): 3× `COUNT` (participants, present, late) + recent check-ins join + per-program group-by |

Note: the Go spec (§4) describes the Python dashboard as a "4×COUNT fan-out".
Measured: 3 COUNT queries plus 2 more queries (recent + groups) = 5 queries
inside `dashboard_data`, 8 per poll including auth and event resolution.
