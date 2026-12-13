"""Screenshot harness: capture the Go UI 'after' set at 320/360/768/1280.

Captures, per viewport, against the built Go binary and a deterministic
fixture database produced by ``tools/screenshots/fixture`` (Go, never the
Python tree):

- ``login``            GET /admin/login (PR-04), plus a seeded-admin
                       round-trip check landing on /admin with both cookies.
- ``public``           GET / on a fresh open-window seed: the real check-in
                       form (python before-set name ``public``).
- ``result``           a successful submission (same synthetic Gabriel
                       Wong row the before set uses), giving the result page.
- ``public-locked``    GET / on a fresh upcoming-window seed: the locked
                       "not open yet" state.
- ``public-used``      GET / with the seed's already-used device cookies on
                       a used_session seed: the prior result page.
- ``dashboard``        GET /admin after login on an open-window seed with
                       one recorded check-in: metrics, recent list, switcher.
- ``dashboard-zero``   GET /admin on a no-event seed: empty states.
- ``events``           GET /admin/events: create form and event list.
- ``event-detail``     GET /admin/events/1: schedule, counts and actions.
- ``students``         GET /admin/students?per_page=1: search, pager, import
                       form, edit links, PIN column and the manual form.
- ``students-search``  GET /admin/students?q=BSIT: filtered rows.
- ``students-empty``   GET /admin/students?q=zzzznomatch: empty state.
- ``students-import``  the import form panel (file, conflict checkboxes).
- ``students-import-report`` a real POST import's per-row report.
- ``student-pin``      the one-time regenerated PIN page (synthetic student).
- ``student-edit``     GET /admin/students/1/edit.
- ``students-manual``  the per-row manual attendance form.
- ``sessions``         GET /admin/sessions on a used-session seed: the
                       device override list with the reason form.
- ``users``            GET /admin/users: create form, account list, toggle
                       and password-reset forms.
- ``audit``            GET /admin/audit with the action filter applied.
- ``account-password`` GET /admin/account/password: self-service change form.
- ``poster``           GET /admin/events/1/poster: printable QR sheet.
- ``poster-print``     the poster with print media emulated at A4 size.
- ``checkout-done``    the result page after clicking Check out.
- ``bulk-assign``      GET /admin/events/1/bulk-assign: criteria form.
- ``bulk-preview``     the bulk preview counts for program=BSCS (Ben).
- ``bulk-applied``     the event detail participants after a bulk apply.
- ``event-participants`` the participants panel (remove + checked-in + pager).
- ``backups``          GET /admin/backups after creating one backup.
- ``backups-verify``   the backups list with the ok verify flash.
- ``prune-preview``    GET /admin/maintenance/prune-preview (super admin).

Each state gets its own server + seed DB: the public check-in consumes the
device session, so a shared DB would turn the later captures into
already-used states (PR-01 §9 default 4).

Playwright is a dev-only harness dependency, not in requirements.txt:

    pip install playwright && python -m playwright install chromium

Usage:
    python tools/screenshots/run.py [--output-dir docs/screenshots/after]
                                    [--port 18767] [--binary PATH]
                                    [--only dashboard,event-detail]
"""
from __future__ import annotations

import argparse
import os
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT))

# Deterministic fixture constants (tools/screenshots/fixture/main.go). The
# PINs are synthetic test values; the admin pair and event code are the
# documented demo credentials, seed-only either way.
ADMIN = {"username": "admin", "password": "ChangeMeNow!2026"}
STUDENT = {"number": "2026000001", "first": "Gabriel", "last": "Wong",
           "section": "1-1", "pin": "582193"}
EVENT_CODE = "741926"

# PR-12 item 108: 320px is the WCAG 1.4.10 reflow width (200% zoom on a
# 640px viewport / 400% on 1280px). The overflow assertion in screenshot()
# now also proves no horizontal scroll at 320 on every captured state.
VIEWPORTS = {320: {"width": 320, "height": 640},
             360: {"width": 360, "height": 740},
             768: {"width": 768, "height": 1024},
             1280: {"width": 1280, "height": 800}}


def launch_chromium(pw):
    """Launch Chromium, falling back to any local Playwright chromium build
    when the pip pin's expected revision is not downloaded (sol-loop R1 S6:
    never mask the launch error when no local build exists)."""
    try:
        return pw.chromium.launch()
    except Exception:
        import glob as _glob
        exes = sorted(_glob.glob(str(Path.home() / "AppData/Local/ms-playwright/chromium-*/chrome-win64/chrome.exe")))
        if not exes:
            raise
        return pw.chromium.launch(executable_path=exes[-1])


def wait_for_health(port: int, proc: subprocess.Popen, timeout: float = 60.0) -> None:
    deadline = time.time() + timeout
    while time.time() < deadline:
        if proc.poll() is not None:
            raise RuntimeError(f"server exited early with code {proc.returncode}")
        try:
            with urllib.request.urlopen(f"http://127.0.0.1:{port}/health", timeout=2) as r:
                if r.status == 200:
                    return
        except Exception:
            time.sleep(0.25)
    raise RuntimeError("server did not become healthy in time")


def go_tool() -> str:
    go = shutil.which("go") or os.environ.get("GO_BINARY") or r"C:\Program Files\Go\bin\go.exe"
    if not Path(go).exists() and shutil.which(go) is None:
        raise RuntimeError(f"go toolchain not found (looked for {go!r}); pass --binary")
    return go


def build_binary(tmp: Path) -> Path:
    exe = tmp / ("attendancething.exe" if os.name == "nt" else "attendancething")
    env = {**os.environ, "CGO_ENABLED": "0"}
    subprocess.run([go_tool(), "build", "-trimpath", "-o", str(exe), "."], cwd=str(ROOT),
                   env=env, check=True)
    return exe


def build_fixture(tmp: Path) -> Path:
    """Build the Go fixture writer (tools/screenshots/fixture)."""
    exe = tmp / ("fixture.exe" if os.name == "nt" else "fixture")
    env = {**os.environ, "CGO_ENABLED": "0"}
    subprocess.run([go_tool(), "build", "-trimpath", "-o", str(exe),
                    "./tools/screenshots/fixture"], cwd=str(ROOT), env=env, check=True)
    return exe


def admin_login(page, base_url: str, login_shot: Path | None = None) -> None:
    """Sign in with the seeded demo admin and prove both cookies landed."""
    page.goto(f"{base_url}/admin/login")
    page.get_by_text("Admin sign in").first.wait_for()
    if login_shot is not None:
        screenshot(page, login_shot)
    page.get_by_label("Username").fill("admin")
    page.get_by_label("Password").fill(ADMIN["password"])
    page.get_by_role("button", name="Sign in").click()
    page.wait_for_url("**/admin")
    names = {c["name"] for c in page.context.cookies()}
    assert {"admin_session", "admin_csrf"} <= names, f"missing cookies: {names}"


def assert_no_overflow(page, shot: Path) -> None:
    """PR-11 item 103: no horizontal scroll at any viewport. Fails the
    capture when the document is wider than the viewport."""
    vals = page.evaluate(
        "() => ({sw: document.documentElement.scrollWidth, iw: window.innerWidth})")
    print(f"overflow check {shot.name}: scrollWidth={vals['sw']} innerWidth={vals['iw']}")
    if vals["sw"] > vals["iw"]:
        raise AssertionError(
            f"horizontal overflow on {shot.name}: scrollWidth {vals['sw']} > innerWidth {vals['iw']}")


def screenshot(page, shot: Path) -> None:
    assert_no_overflow(page, shot)
    page.screenshot(path=str(shot))


def screenshot_element(page, element, shot: Path) -> None:
    assert_no_overflow(page, shot)
    element.screenshot(path=str(shot))


def capture_login(base_url: str, out_dir: Path, width: int, browser) -> Path:
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"login-{width}.png"
    try:
        admin_login(page, base_url, login_shot=shot)
        print(f"login round-trip ok at {width}px")
    finally:
        page.close()
    return shot


def capture_admin_page(path: str, name: str, base_url: str, out_dir: Path,
                       width: int, browser, logged_in: bool = False) -> Path:
    """Screenshot one authenticated admin page (logging in first unless the
    caller already did)."""
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"{name}-{width}.png"
    try:
        if not logged_in:
            admin_login(page, base_url)
        page.goto(f"{base_url}{path}")
        page.locator("main h1").first.wait_for()
        screenshot(page, shot)
        return shot
    finally:
        page.close()


def capture_public(base_url: str, out_dir: Path, width: int, browser) -> list[Path]:
    page = browser.new_page(viewport=VIEWPORTS[width])
    try:
        page.goto(f"{base_url}/")
        page.get_by_label("First name").fill(STUDENT["first"])
        page.get_by_label("Last name").fill(STUDENT["last"])
        page.get_by_label("Section").select_option(STUDENT["section"])
        page.get_by_label("Attendance PIN").fill(STUDENT["pin"])
        page.get_by_label("Event code").fill(EVENT_CODE)
        shots = []
        shot = out_dir / f"public-{width}.png"
        screenshot(page, shot)
        shots.append(shot)
        page.get_by_role("button", name="Submit attendance").click()
        page.get_by_text("Attendance recorded").wait_for()
        shot = out_dir / f"result-{width}.png"
        screenshot(page, shot)
        shots.append(shot)
        print(f"check-in round-trip ok at {width}px ({STUDENT['number']})")
        page.goto(f"{base_url}/")
        page.get_by_text("Attendance recorded").wait_for()
        print(f"revisit shows prior result at {width}px")
    finally:
        page.close()
    return shots


def capture_locked(base_url: str, out_dir: Path, width: int, browser) -> Path:
    page = browser.new_page(viewport=VIEWPORTS[width])
    try:
        page.goto(f"{base_url}/")
        page.get_by_text("Attendance is not open yet.").wait_for()
        shot = out_dir / f"public-locked-{width}.png"
        screenshot(page, shot)
        assert page.locator('form[action="/attendance"]').count() == 0
        return shot
    finally:
        page.close()


def capture_used(base_url: str, out_dir: Path, width: int, browser) -> Path:
    """The used-device result page, via the fixture's synthetic session cookies
    (tools/screenshots/fixture -used-session: token "seed-session-token",
    csrf "seed-csrf-token", attendance already recorded for Ana)."""
    page = browser.new_page(viewport=VIEWPORTS[width])
    try:
        page.context.add_cookies([
            {"name": "attendance_session", "value": "seed-session-token", "url": base_url},
            {"name": "attendance_csrf", "value": "seed-csrf-token", "url": base_url},
        ])
        page.goto(f"{base_url}/")
        page.get_by_text("Attendance recorded").wait_for()
        shot = out_dir / f"public-used-{width}.png"
        screenshot(page, shot)
        assert page.locator('form[action="/attendance"]').count() == 0
        return shot
    finally:
        page.close()


# (seed window, capture function, seed kwargs) per state that needs its own server.
def capture_dashboard(base_url: str, out_dir: Path, width: int, browser) -> Path:
    return capture_admin_page("/admin", "dashboard", base_url, out_dir, width, browser)


def capture_dashboard_zero(base_url: str, out_dir: Path, width: int, browser) -> Path:
    return capture_admin_page("/admin", "dashboard-zero", base_url, out_dir, width, browser)


def capture_events(base_url: str, out_dir: Path, width: int, browser) -> Path:
    return capture_admin_page("/admin/events", "events", base_url, out_dir, width, browser)


def capture_event_detail(base_url: str, out_dir: Path, width: int, browser) -> Path:
    return capture_admin_page("/admin/events/1", "event-detail", base_url, out_dir, width, browser)


def capture_students(base_url: str, out_dir: Path, width: int, browser) -> Path:
    """List page with the pager visible (per_page=1 over the three seed rows)."""
    return capture_admin_page("/admin/students?per_page=1", "students", base_url, out_dir, width, browser)


def capture_students_search(base_url: str, out_dir: Path, width: int, browser) -> Path:
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"students-search-{width}.png"
    try:
        admin_login(page, base_url)
        page.goto(f"{base_url}/admin/students?q=BSIT")
        page.get_by_text("Ana Cruz").wait_for()
        screenshot(page, shot)
        return shot
    finally:
        page.close()


def capture_students_empty(base_url: str, out_dir: Path, width: int, browser) -> Path:
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"students-empty-{width}.png"
    try:
        admin_login(page, base_url)
        page.goto(f"{base_url}/admin/students?q=zzzznomatch")
        page.get_by_text("No matching students.").wait_for()
        screenshot(page, shot)
        return shot
    finally:
        page.close()


def capture_students_import(base_url: str, out_dir: Path, width: int, browser) -> Path:
    """The import form panel (file + conflict checkboxes + PIN policy copy)."""
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"students-import-{width}.png"
    try:
        admin_login(page, base_url)
        page.goto(f"{base_url}/admin/students")
        panel = page.locator("section.panel:has(form[action='/admin/students/import'])")
        panel.wait_for()
        screenshot_element(page, panel, shot)
        return shot
    finally:
        page.close()


def capture_import_report(base_url: str, out_dir: Path, width: int, browser) -> Path:
    """Import one good row and two rejected rows, then shoot the report."""
    import tempfile
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"students-import-report-{width}.png"
    path = Path(tempfile.mkstemp(suffix=".csv")[1])
    path.write_text(
        "student_number,first_name,last_name,program,year_level,section,pin\n"
        "2030000001,Imported,Student,BSIT,1,1-3,246810\n"
        "2030000002,Bad,Pin,BSIT,1,1-3,12345\n"
        "2030000003,,NoName,BSIT,1,1-3,135790\n",
        encoding="utf-8")
    try:
        admin_login(page, base_url)
        page.goto(f"{base_url}/admin/students")
        page.set_input_files("#roster", str(path))
        page.get_by_role("button", name="Import", exact=True).click()
        page.get_by_text("Import result").wait_for()
        page.get_by_text("PIN must be exactly 6 digits.").wait_for()
        screenshot(page, shot)
        assert "12345" not in page.content()
        print(f"import report ok at {width}px")
        return shot
    finally:
        page.close()
        try:
            path.unlink(missing_ok=True)
        except PermissionError:
            pass  # Chromium may still hold the upload handle on Windows


def capture_student_pin(base_url: str, out_dir: Path, width: int, browser) -> Path:
    """One-time PIN page for a synthetic seed student (locally generated PIN)."""
    import re
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"student-pin-{width}.png"
    try:
        admin_login(page, base_url)
        page.goto(f"{base_url}/admin/students")
        page.get_by_role("button", name="Regenerate PIN").first.click()
        page.wait_for_url("**/pin")
        page.locator(".pin-value").wait_for()
        assert re.fullmatch(r"\d{6}", page.locator(".pin-value").inner_text().strip())
        screenshot(page, shot)
        print(f"one-time PIN page ok at {width}px")
        return shot
    finally:
        page.close()


def capture_student_edit(base_url: str, out_dir: Path, width: int, browser) -> Path:
    return capture_admin_page("/admin/students/1/edit", "student-edit", base_url, out_dir, width, browser)


def capture_manual_form(base_url: str, out_dir: Path, width: int, browser) -> Path:
    """The per-row manual attendance form (status, reason, save)."""
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"students-manual-{width}.png"
    try:
        admin_login(page, base_url)
        page.goto(f"{base_url}/admin/students")
        form = page.locator("form[action='/admin/manual-attendance']").first
        form.wait_for()
        screenshot_element(page, form, shot)
        return shot
    finally:
        page.close()


def capture_sessions(base_url: str, out_dir: Path, width: int, browser) -> Path:
    """Used device sessions list; at 360px the table scrolls sideways, so
    shoot the override form element itself (the manual-form pattern)."""
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"sessions-{width}.png"
    try:
        admin_login(page, base_url)
        page.goto(f"{base_url}/admin/sessions")
        page.get_by_text("Ana Cruz").wait_for()
        if width == 360:
            page.locator("form.override-form").first.evaluate(
                "e => e.scrollIntoView({inline: 'end', block: 'center'})")
            page.wait_for_timeout(400)
            screenshot(page, shot)
        else:
            screenshot(page, shot)
        return shot
    finally:
        page.close()


def capture_users(base_url: str, out_dir: Path, width: int, browser) -> Path:
    return capture_admin_page("/admin/users", "users", base_url, out_dir, width, browser)


def capture_audit(base_url: str, out_dir: Path, width: int, browser) -> Path:
    """Audit page with a filter applied (action dropdown shows selection)."""
    return capture_admin_page("/admin/audit?action=admin_login", "audit",
                              base_url, out_dir, width, browser)


def capture_account_password(base_url: str, out_dir: Path, width: int, browser) -> Path:
    return capture_admin_page("/admin/account/password", "account-password",
                              base_url, out_dir, width, browser)


def _wait_qr_loaded(page) -> None:
    page.locator("img.poster-qr").wait_for()
    ok = page.evaluate(
        "document.querySelector('img.poster-qr').naturalWidth > 0")
    assert ok, "poster QR image did not load (admin session must authorize qr.png)"


def capture_poster(base_url: str, out_dir: Path, width: int, browser) -> Path:
    """Printable poster at a normal viewport (admin chrome visible)."""
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"poster-{width}.png"
    try:
        admin_login(page, base_url)
        page.goto(f"{base_url}/admin/events/1/poster")
        _wait_qr_loaded(page)
        screenshot(page, shot)
        return shot
    finally:
        page.close()


def capture_poster_print(base_url: str, out_dir: Path, browser) -> Path:
    """One print-emulated A4 capture: print CSS must hide the admin chrome."""
    page = browser.new_page(viewport={"width": 794, "height": 1123})  # A4 @96dpi
    shot = out_dir / "poster-print.png"
    try:
        admin_login(page, base_url)
        page.emulate_media(media="print")
        page.goto(f"{base_url}/admin/events/1/poster")
        _wait_qr_loaded(page)
        screenshot(page, shot)
        print("poster print emulation ok (A4)")
        return shot
    finally:
        page.close()


def capture_event_edit(base_url: str, out_dir: Path, width: int, browser) -> Path:
    return capture_admin_page("/admin/events/1/edit", "event-edit", base_url, out_dir, width, browser)


def capture_student_pin_print(base_url: str, out_dir: Path, browser) -> Path:
    """PR-11 item 102: the one-time PIN page under print media must hide
    the PIN (section carries no-print, section 9-112)."""
    page = browser.new_page(viewport={"width": 794, "height": 1123})  # A4 @96dpi
    shot = out_dir / "student-pin-print.png"
    try:
        admin_login(page, base_url)
        page.goto(f"{base_url}/admin/students")
        page.get_by_role("button", name="Regenerate PIN").first.click()
        page.wait_for_url("**/pin")
        page.locator(".pin-value").wait_for()
        page.emulate_media(media="print")
        assert not page.locator(".pin-value").is_visible(), "PIN visible in print media"
        screenshot(page, shot)
        print("student PIN print suppression ok (A4)")
        return shot
    finally:
        page.close()


def capture_checkout_done(base_url: str, out_dir: Path, width: int, browser) -> Path:
    """Check in (seed code/PIN), then click Check out: the done result page."""
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"checkout-done-{width}.png"
    try:
        page.goto(f"{base_url}/")
        page.get_by_label("First name").fill(STUDENT["first"])
        page.get_by_label("Last name").fill(STUDENT["last"])
        page.get_by_label("Section").select_option(STUDENT["section"])
        page.get_by_label("Attendance PIN").fill(STUDENT["pin"])
        page.get_by_label("Event code").fill(EVENT_CODE)
        page.get_by_role("button", name="Submit attendance").click()
        page.get_by_text("Attendance recorded").wait_for()
        page.get_by_role("button", name="Check out").click()
        page.get_by_text("Checked out at").wait_for()
        screenshot(page, shot)
        print(f"checkout done ok at {width}px")
        return shot
    finally:
        page.close()


def capture_bulk_assign(base_url: str, out_dir: Path, width: int, browser) -> Path:
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"bulk-assign-{width}.png"
    try:
        admin_login(page, base_url)
        page.goto(f"{base_url}/admin/events/1/bulk-assign")
        page.get_by_text("Bulk assign students").wait_for()
        screenshot(page, shot)
        return shot
    finally:
        page.close()


def _bulk_preview_bscs(page, base_url: str) -> None:
    page.goto(f"{base_url}/admin/events/1/bulk-assign")
    page.locator("#program").select_option("BSCS")
    page.get_by_role("button", name="Preview").click()
    page.get_by_text("To be added").first.wait_for()


def capture_bulk_preview(base_url: str, out_dir: Path, width: int, browser) -> Path:
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"bulk-preview-{width}.png"
    try:
        admin_login(page, base_url)
        _bulk_preview_bscs(page, base_url)
        screenshot(page, shot)
        print(f"bulk preview ok at {width}px")
        return shot
    finally:
        page.close()


def capture_bulk_applied(base_url: str, out_dir: Path, width: int, browser) -> Path:
    """Apply the BSCS preview, then shoot the participants panel."""
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"bulk-applied-{width}.png"
    try:
        admin_login(page, base_url)
        _bulk_preview_bscs(page, base_url)
        page.get_by_role("button", name="Assign 1 students").click()
        page.wait_for_url("**/admin/events/1")
        panel = page.locator("section.panel:has(h2:text-is('Participants'))")
        panel.wait_for()
        screenshot_element(page, panel, shot)
        print(f"bulk applied ok at {width}px")
        return shot
    finally:
        page.close()


def capture_event_participants(base_url: str, out_dir: Path, width: int, browser) -> Path:
    """Participants panel on a used-session seed: one checked-in student
    (Ana, no remove form) and one removable (Gabriel), pager at per_page=1."""
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"event-participants-{width}.png"
    try:
        admin_login(page, base_url)
        page.goto(f"{base_url}/admin/events/1?per_page=1")
        panel = page.locator("section.panel:has(h2:text-is('Participants'))")
        panel.wait_for()
        if width == 360:
            # The table scrolls sideways at 360px; show the Action column
            # (the sessions-shot pattern).
            panel.locator(".table-wrap").evaluate(
                "e => { e.scrollLeft = e.scrollWidth; }")
            page.wait_for_timeout(300)
        screenshot_element(page, panel, shot)
        return shot
    finally:
        page.close()


def _create_backup(page, base_url: str) -> None:
    page.goto(f"{base_url}/admin")
    page.get_by_text("LIVE EVENT").wait_for()
    page.get_by_role("button", name="Create backup").click()
    page.wait_for_url("**/admin")


def capture_backups(base_url: str, out_dir: Path, width: int, browser) -> Path:
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"backups-{width}.png"
    try:
        admin_login(page, base_url)
        _create_backup(page, base_url)
        page.goto(f"{base_url}/admin/backups")
        page.get_by_text("Restore a backup").wait_for()
        screenshot(page, shot)
        print(f"backups list ok at {width}px")
        return shot
    finally:
        page.close()


def capture_backups_verify(base_url: str, out_dir: Path, width: int, browser) -> Path:
    page = browser.new_page(viewport=VIEWPORTS[width])
    shot = out_dir / f"backups-verify-{width}.png"
    try:
        admin_login(page, base_url)
        _create_backup(page, base_url)
        page.goto(f"{base_url}/admin/backups")
        page.get_by_role("button", name="Verify").first.click()
        page.get_by_text("Integrity check result: ok").wait_for()
        screenshot(page, shot)
        print(f"backup verify ok at {width}px")
        return shot
    finally:
        page.close()


def capture_prune_preview(base_url: str, out_dir: Path, width: int, browser) -> Path:
    return capture_admin_page("/admin/maintenance/prune-preview", "prune-preview",
                              base_url, out_dir, width, browser)


STATES = [
    ("open", capture_dashboard, {"used_session": True}),
    (None, capture_dashboard_zero, {}),
    ("open", capture_events, {}),
    ("open", capture_event_detail, {}),
    ("open", capture_event_edit, {}),
    ("open", capture_students, {}),
    ("open", capture_students_search, {}),
    ("open", capture_students_empty, {}),
    ("open", capture_students_import, {}),
    ("open", capture_import_report, {}),
    ("open", capture_student_pin, {}),
    ("open", capture_student_edit, {}),
    ("open", capture_manual_form, {}),
    ("open", capture_sessions, {"used_session": True}),
    ("open", capture_users, {}),
    ("open", capture_audit, {}),
    ("open", capture_account_password, {}),
    ("open", capture_poster, {}),
    ("open", capture_checkout_done, {}),
    ("open", capture_bulk_assign, {}),
    ("open", capture_bulk_preview, {}),
    ("open", capture_bulk_applied, {}),
    ("open", capture_event_participants, {"used_session": True}),
    ("open", capture_backups, {}),
    ("open", capture_backups_verify, {}),
    ("open", capture_prune_preview, {}),
    ("open", capture_public, {}),
    ("upcoming", capture_locked, {}),
    ("open", capture_used, {"used_session": True}),
]


def with_fresh_server(window, port: int, binary: Path, capture,
                      fixture: Path, used_session: bool = False):
    """Run `capture(base_url)` against a fresh fixture DB + server.

    Returns the capture's list of written paths. A fresh DB per state is
    required: a public check-in consumes the device session (ledger 9-4).
    """
    with tempfile.TemporaryDirectory(prefix="screenshot-go-seed-",
                                     ignore_cleanup_errors=True) as tmp:
        db_path = Path(tmp) / "seed.db"
        cmd = [str(fixture), "-out", str(db_path), "-window", window or "open"]
        if used_session:
            cmd.append("-used-session")
        subprocess.run(cmd, cwd=str(ROOT), check=True)
        proc = subprocess.Popen(
            [str(binary), "serve", "--host", "127.0.0.1", "--port", str(port),
             "--db", str(db_path)],
            cwd=str(ROOT), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            wait_for_health(port, proc)
            result = capture(f"http://127.0.0.1:{port}")
            return result if isinstance(result, list) else [result]
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()


def run_one_width(width: int, port: int, out_dir: Path, browser, binary: Path,
                  fixture: Path, only: set[str] | None = None) -> list[Path]:
    written: list[Path] = []
    # Login first on a plain open-window DB (no submission side effects).
    written.extend(with_fresh_server(
        "open", port, binary, lambda base: capture_login(base, out_dir, width, browser),
        fixture))
    for window, capture, seed_kwargs in STATES:
        if only is not None and capture.__name__.removeprefix("capture_").replace("_", "-") not in only:
            continue
        written.extend(with_fresh_server(
            window, port, binary,
            lambda base, c=capture: c(base, out_dir, width, browser), fixture,
            seed_kwargs.get("used_session", False)))
    return written


def run_poster_print(port: int, out_dir: Path, browser, binary: Path,
                     fixture: Path) -> list[Path]:
    """The single print-emulated capture (not per-width)."""
    return with_fresh_server(
        "open", port, binary,
        lambda base: capture_poster_print(base, out_dir, browser), fixture)


def run_pin_print(port: int, out_dir: Path, browser, binary: Path,
                  fixture: Path) -> list[Path]:
    """The single PIN print-suppression capture (not per-width)."""
    return with_fresh_server(
        "open", port, binary,
        lambda base: capture_student_pin_print(base, out_dir, browser), fixture)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output-dir", default=str(ROOT / "docs" / "screenshots" / "after"))
    parser.add_argument("--port", type=int, default=18767)
    parser.add_argument("--binary", default=None,
                        help="prebuilt attendancething binary (default: go build to a temp dir)")
    parser.add_argument("--only", default="",
                        help="comma-separated capture names (e.g. dashboard,event-detail) "
                             "to capture a subset; empty means every state")
    args = parser.parse_args()

    try:
        import playwright  # noqa: F401
    except ImportError:
        print("playwright is not installed; run: python -m pip install playwright "
              "&& python -m playwright install chromium", file=sys.stderr)
        return 2

    from playwright.sync_api import sync_playwright

    written: list[Path] = []
    with tempfile.TemporaryDirectory(prefix="screenshot-go-bin-",
                                     ignore_cleanup_errors=True) as tmp:
        binary = Path(args.binary) if args.binary else build_binary(Path(tmp))
        fixture = build_fixture(Path(tmp))
        print(f"using Go binary: {binary}")
        print(f"using Go fixture writer: {fixture}")
        with sync_playwright() as pw:
            browser = launch_chromium(pw)
            only = {n.strip() for n in args.only.split(",") if n.strip()} or None
            try:
                for width in VIEWPORTS:
                    written.extend(run_one_width(width, args.port,
                                                 Path(args.output_dir), browser, binary,
                                                 fixture, only))
                if only is None:
                    written.extend(run_poster_print(args.port, Path(args.output_dir),
                                                    browser, binary, fixture))
                    written.extend(run_pin_print(args.port, Path(args.output_dir),
                                                 browser, binary, fixture))
            finally:
                browser.close()
    for path in written:
        print(f"wrote {path} ({path.stat().st_size} bytes)")
    print(f"captured {len(written)} screenshots")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
