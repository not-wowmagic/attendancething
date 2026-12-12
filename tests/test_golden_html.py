"""Golden HTML snapshots for every page (9 spec pages + pin_result).

Pages are fetched live from the real app against a seed_copy DB, then
normalized (CSRF tokens, clocks, dates, the one-time PIN) before
comparison with tests/goldens/*.html. Regenerate goldens with:

    UPDATE_GOLDENS=1 python -m pytest tests/test_golden_html.py
"""
from __future__ import annotations

import os
import re
from pathlib import Path

import pytest

from app.main import app
from tests.conftest import login_admin, make_client, public_csrf
from tests.seed_copy import build_seed_db

GOLDEN_DIR = Path(__file__).parent / "goldens"
PAGES = ["public", "result", "login", "dashboard", "events",
         "students", "sessions", "users", "audit", "pin_result"]


def normalize(html: str) -> str:
    # Canonicalize TestClient's absolute base URL to a relative path, so
    # goldens carry no http://testserver script/link URLs (CodeQL flags
    # those in committed HTML; they are fixture-rendered, not served).
    html = re.sub(r'(src|href)="http://testserver/', r'\1="/', html)
    html = re.sub(r'name="csrf" value="[^"]*"', 'name="csrf" value="CSRF"', html)
    html = re.sub(r'(<div class="pin-value"[^>]*>)\d{6}(</div>)', r"\1PIN\2", html)
    html = re.sub(r"\d{2}:\d{2}:\d{2} [AP]M", "TIME", html)
    html = re.sub(r"\d{2}:\d{2} [AP]M", "TIME", html)
    html = re.sub(r"[A-Z][a-z]+ \d{2}, \d{4}", "DATE", html)
    html = re.sub(r"\d{4}-\d{2}-\d{2}", "DATE", html)
    return html


@pytest.fixture(scope="module")
def fetched_pages(tmp_path_factory):
    db_path = build_seed_db(tmp_path_factory.mktemp("goldens") / "seed.db",
                            with_used_session=True)
    client, engine = make_client(db_path)
    pages = {}
    pages["public"] = normalize(client.get("/").text)
    csrf = client.cookies.get("attendance_csrf")
    pages["result"] = normalize(client.post("/attendance", data={
        "first_name": "Gabriel", "last_name": "Wong", "section": "1-1", "csrf": csrf,
    }, follow_redirects=False).text)
    pages["login"] = normalize(client.get("/admin/login").text)
    admin_csrf = login_admin(client, "admin")
    pages["dashboard"] = normalize(client.get("/admin").text)
    pages["events"] = normalize(client.get("/admin/events").text)
    pages["students"] = normalize(client.get("/admin/students").text)
    pages["sessions"] = normalize(client.get("/admin/sessions").text)
    pages["users"] = normalize(client.get("/admin/users").text)
    pages["audit"] = normalize(client.get("/admin/audit").text)
    pages["pin_result"] = normalize(client.post(
        "/admin/students/1/regenerate-pin", data={"csrf": admin_csrf},
        follow_redirects=False).text)
    yield pages
    app.dependency_overrides.clear()
    engine.dispose()


@pytest.mark.parametrize("page", PAGES)
def test_golden_html(page, fetched_pages):
    golden = GOLDEN_DIR / f"{page}.html"
    actual = fetched_pages[page]
    if os.environ.get("UPDATE_GOLDENS") == "1":
        golden.parent.mkdir(parents=True, exist_ok=True)
        golden.write_text(actual, encoding="utf-8")
        return
    assert golden.exists(), f"missing golden {golden} (run with UPDATE_GOLDENS=1)"
    expected = golden.read_text(encoding="utf-8")
    assert actual == expected, (
        f"{page} differs from golden; if intentional, regenerate with "
        "UPDATE_GOLDENS=1 python -m pytest tests/test_golden_html.py"
    )
