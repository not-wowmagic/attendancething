# Dev tooling

Development-only helpers. None of these ship in the binary; the runtime is the
single Go executable built from the repository root.

## Gate

```powershell
.\tools\check.ps1
```

```bash
./tools/check.sh
```

Same steps as CI (`gofmt -l`, `go vet`, `go test -cover`, `govulncheck`, builds for
windows/amd64 and linux/amd64). Stops at the first failing step; exit code is the verdict.

## Screenshot harness

```powershell
python tools/screenshots/run.py                     # full set into docs/screenshots/after
python tools/screenshots/run.py --only dashboard,event-detail
python tools/screenshots/run.py --binary tmp/attendancething.exe
```

Requires Playwright for Python (a dev-only dependency, not used by the app):

```powershell
python -m pip install playwright
python -m playwright install chromium
```

The harness builds the Go binary and the fixture writer, starts a fresh server per
capture with a fresh fixture database (`internal/fixture`), asserts no horizontal overflow
at 320/360/768/1280, then writes the PNGs. Captures are deterministic except timestamps,
the generated PIN and backup names.

## Fixture writer

`tools/screenshots/fixture` writes the demo database the harness and the Go tests use: the
captured Python schema (`internal/fixture/python_schema.sql`) plus three students with
fixed PINs, the demo admin, one event with the demo code, and an optional used device
session.

```powershell
go run ./tools/screenshots/fixture -out tmp/seed.db -window open -used-session
```

## Accessibility audit

```powershell
python tools/a11y/audit.py --baseline     # record docs/a11y-results.json, exit 0
python tools/a11y/audit.py                # strict gate: any axe violation fails
```

Runs the vendored axe-core (`tools/a11y/axe.min.js`) plus keyboard, touch-target, reflow,
reduced-motion, forced-colors and paint-timing checks across the pages and flows.
