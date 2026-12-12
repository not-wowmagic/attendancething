"""Screenshot harness: capture the Go UI 'after' set at 360/768/1280.

Sibling of scripts/screenshot_before.py (smallest extension of the PR-01
harness: same viewport/health-wait pattern, fresh seed DB per viewport).
This phase captures only the Go login page (GET /admin/login): it boots
the built Go binary against a fresh seed_copy database (demo admin
admin / ChangeMeNow!2026, synthetic seed-only credentials), screenshots
the blank login form exactly like the before set, then proves the
seeded login round-trips (submit lands on /admin with session cookies).
Later phases extend PAGES as Go pages land.

Playwright is a dev-only harness dependency, not in requirements.txt:

    pip install playwright && python -m playwright install chromium

Usage:
    python -m scripts.screenshot_after [--output-dir docs/screenshots/after]
                                       [--port 18767] [--binary PATH]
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

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT))

VIEWPORTS = {360: {"width": 360, "height": 740},
             768: {"width": 768, "height": 1024},
             1280: {"width": 1280, "height": 800}}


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


def build_binary(tmp: Path) -> Path:
    go = shutil.which("go") or os.environ.get("GO_BINARY") or r"C:\Program Files\Go\bin\go.exe"
    if not Path(go).exists() and shutil.which(go) is None:
        raise RuntimeError(f"go toolchain not found (looked for {go!r}); pass --binary")
    exe = tmp / ("attendancething.exe" if os.name == "nt" else "attendancething")
    env = {**os.environ, "CGO_ENABLED": "0"}
    subprocess.run([go, "build", "-trimpath", "-o", str(exe), "."], cwd=str(ROOT),
                   env=env, check=True)
    return exe


def capture(base_url: str, out_dir: Path, width: int, browser) -> Path:
    from tests.seed_copy import ADMIN_USERS

    out_dir.mkdir(parents=True, exist_ok=True)
    page = browser.new_page(viewport=VIEWPORTS[width])
    try:
        page.goto(f"{base_url}/admin/login")
        page.get_by_text("Admin sign in").first.wait_for()
        shot = out_dir / f"login-{width}.png"
        page.screenshot(path=str(shot))
        # Prove the seeded demo admin round-trips through the Go login.
        page.get_by_label("Username").fill("admin")
        page.get_by_label("Password").fill(ADMIN_USERS["admin"][2])
        page.get_by_role("button", name="Sign in").click()
        page.wait_for_url("**/admin")
        names = {c["name"] for c in page.context.cookies()}
        assert {"admin_session", "admin_csrf"} <= names, f"missing cookies: {names}"
        print(f"login round-trip ok at {width}px (cookies: {sorted(names)})")
    finally:
        page.close()
    return shot


def run_one_width(width: int, port: int, out_dir: Path, browser, binary: Path) -> Path:
    from tests.seed_copy import build_seed_db

    with tempfile.TemporaryDirectory(prefix="screenshot-go-seed-",
                                     ignore_cleanup_errors=True) as tmp:
        db_path = build_seed_db(Path(tmp) / "seed.db")
        proc = subprocess.Popen(
            [str(binary), "serve", "--host", "127.0.0.1", "--port", str(port),
             "--db", str(db_path)],
            cwd=str(ROOT), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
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
    parser.add_argument("--output-dir", default=str(ROOT / "docs" / "screenshots" / "after"))
    parser.add_argument("--port", type=int, default=18767)
    parser.add_argument("--binary", default=None,
                        help="prebuilt attendancething binary (default: go build to a temp dir)")
    args = parser.parse_args()

    try:
        import playwright  # noqa: F401
    except ImportError:
        print("playwright is not installed; run: pip install playwright "
              "&& python -m playwright install chromium", file=sys.stderr)
        return 2

    from playwright.sync_api import sync_playwright

    written: list[Path] = []
    with tempfile.TemporaryDirectory(prefix="screenshot-go-bin-",
                                     ignore_cleanup_errors=True) as tmp:
        binary = Path(args.binary) if args.binary else build_binary(Path(tmp))
        print(f"using Go binary: {binary}")
        with sync_playwright() as pw:
            browser = pw.chromium.launch()
            try:
                for width in VIEWPORTS:
                    written.append(run_one_width(width, args.port,
                                                 Path(args.output_dir), browser, binary))
            finally:
                browser.close()
    for path in written:
        print(f"wrote {path} ({path.stat().st_size} bytes)")
    print(f"captured {len(written)} screenshots")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
