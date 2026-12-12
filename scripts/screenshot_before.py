"""Screenshot harness: capture the Python UI 'before' set at 360/768/1280.

For each viewport: boots the real app (uvicorn) against a fresh
seed_copy database, drives it with Playwright (role/label-based
locators, waits on page text/URL — no fixed sleeps), and writes PNGs
to docs/screenshots/before/ by default. A fresh DB per viewport is
required because the public submission is a one-time check-in: on a
shared DB the second viewport's submit is a duplicate, not a result.

Playwright is a dev-only harness dependency and is intentionally not in
requirements.txt (runtime stays Python-only):

    pip install playwright && python -m playwright install chromium

Usage:
    python -m scripts.screenshot_before [--output-dir docs/screenshots/before]
                                        [--port 18766]
"""
from __future__ import annotations

import argparse
import os
import subprocess
import sys
import tempfile
import time
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT))

VIEWPORTS = {360: {"width": 360, "height": 740},
             768: {"width": 768, "height": 1024},
             1280: {"width": 1280, "height": 800}}
PAGES = ["public", "result", "login", "dashboard", "events",
         "students", "sessions", "users", "audit"]
ADMIN_PATHS = {"dashboard": "/admin", "events": "/admin/events",
               "students": "/admin/students", "sessions": "/admin/sessions",
               "users": "/admin/users", "audit": "/admin/audit"}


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


def capture(base_url: str, out_dir: Path, width: int, browser) -> list[Path]:
    from tests.seed_copy import ADMIN_USERS

    out_dir.mkdir(parents=True, exist_ok=True)
    page = browser.new_page(viewport=VIEWPORTS[width])
    try:
        page.goto(f"{base_url}/")
        page.get_by_label("First name").fill("Gabriel")
        page.get_by_label("Last name").fill("Wong")
        page.get_by_label("Section").select_option("1-1")
        page.screenshot(path=str(out_dir / f"public-{width}.png"))
        page.get_by_role("button", name="Submit attendance").click()
        page.get_by_text("Attendance recorded").wait_for()
        page.screenshot(path=str(out_dir / f"result-{width}.png"))

        page.goto(f"{base_url}/admin/login")
        page.screenshot(path=str(out_dir / f"login-{width}.png"))
        page.get_by_label("Username").fill("admin")
        page.get_by_label("Password").fill(ADMIN_USERS["admin"][2])
        page.get_by_role("button", name="Sign in").click()
        page.wait_for_url("**/admin")
        for name, path in ADMIN_PATHS.items():
            page.goto(f"{base_url}{path}")
            page.wait_for_load_state("networkidle")
            page.screenshot(path=str(out_dir / f"{name}-{width}.png"))
    finally:
        page.close()
    return [out_dir / f"{p}-{width}.png" for p in PAGES]


def run_one_width(width: int, port: int, out_dir: Path, browser) -> list[Path]:
    from tests.seed_copy import build_seed_db

    with tempfile.TemporaryDirectory(prefix="screenshot-seed-",
                                     ignore_cleanup_errors=True) as tmp:
        db_path = build_seed_db(Path(tmp) / "seed.db", with_used_session=True)
        env = {**os.environ,
               "ATTENDANCE_DATABASE_URL": f"sqlite:///{db_path.as_posix()}"}
        proc = subprocess.Popen(
            [sys.executable, "-m", "uvicorn", "app.main:app",
             "--host", "127.0.0.1", "--port", str(port)],
            cwd=str(ROOT), env=env,
            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            wait_for_health(port, proc)
            return capture(f"http://127.0.0.1:{port}", out_dir, width, browser)
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output-dir", default=str(ROOT / "docs" / "screenshots" / "before"))
    parser.add_argument("--port", type=int, default=18766)
    args = parser.parse_args()

    try:
        import playwright  # noqa: F401
    except ImportError:
        print("playwright is not installed; run: pip install playwright "
              "&& python -m playwright install chromium", file=sys.stderr)
        return 2

    from playwright.sync_api import sync_playwright

    written: list[Path] = []
    with sync_playwright() as pw:
        browser = pw.chromium.launch()
        try:
            for width in VIEWPORTS:
                written += run_one_width(width, args.port, Path(args.output_dir), browser)
        finally:
            browser.close()
    for path in written:
        print(f"wrote {path} ({path.stat().st_size} bytes)")
    print(f"captured {len(written)} screenshots")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
