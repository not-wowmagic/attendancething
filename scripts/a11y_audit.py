"""PR-12 accessibility audit harness (dev-only, never runtime).

Runs axe-core (vendored scripts/a11y/axe.min.js, axe-core 4.14.1) on every
page/state, plus Playwright checks: keyboard traversal/focus visibility,
touch-target bounding boxes at 360px, overflow at 320px (WCAG 1.4.10
reflow), prefers-reduced-motion and forced-colors emulation screenshots,
and FCP/LCP performance entries for public + dashboard.

Usage:
    python -m scripts.a11y_audit [--output docs/a11y-results.json]
                                  [--shots-dir docs/screenshots/after]
                                  [--port 18768] [--binary PATH]
Exits 1 when any critical/serious axe violation exists (after fixing) --
pass --baseline to only record and exit 0.
"""
from __future__ import annotations

import argparse
import json
import subprocess
import sys
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT))
AXE = ROOT / "scripts" / "a11y" / "axe.min.js"

# (name, path, seed_kwargs, window, login)
PAGES = [
    ("login", "/admin/login", {}, "open", False),
    ("public", "/", {}, "open", False),
    ("public-locked", "/", {}, "upcoming", False),
    ("error", "/no-such-page", {}, "open", False),
    ("dashboard", "/admin", {"with_used_session": True}, "open", True),
    ("events", "/admin/events", {}, "open", True),
    ("event-detail", "/admin/events/1", {}, "open", True),
    ("event-edit", "/admin/events/1/edit", {}, "open", True),
    ("bulk-assign", "/admin/events/1/bulk-assign", {}, "open", True),
    ("students", "/admin/students?per_page=1", {}, "open", True),
    ("students-empty", "/admin/students?q=zzzznomatch", {}, "open", True),
    ("student-edit", "/admin/students/1/edit", {}, "open", True),
    ("sessions", "/admin/sessions", {"with_used_session": True}, "open", True),
    ("users", "/admin/users", {}, "open", True),
    ("audit", "/admin/audit?action=admin_login", {}, "open", True),
    ("account-password", "/admin/account/password", {}, "open", True),
    ("backups", "/admin/backups", {}, "open", True),
    ("prune-preview", "/admin/maintenance/prune-preview", {}, "open", True),
    ("poster", "/admin/events/1/poster", {}, "open", True),
]

TOUCH_JS = """() => {
  const els = [...document.querySelectorAll(
    'a[href], button, input, select, textarea, summary, [tabindex]')];
  const out = [];
  for (const el of els) {
    const r = el.getBoundingClientRect();
    if (r.width === 0 || r.height === 0) continue;
    const style = getComputedStyle(el);
    if (style.visibility === 'hidden' || style.display === 'none') continue;
    // skip elements clipped off-screen (skip link at rest, sr-only thead handled by CSS)
    if (r.bottom < 0 || r.right < 0) continue;
    const tag = el.tagName.toLowerCase();
    const label = (el.getAttribute('aria-label') || el.innerText || el.value || el.name || el.id || '').trim().slice(0, 40);
    out.push({tag, label, w: Math.round(r.width), h: Math.round(r.height),
              type: el.getAttribute('type') || ''});
  }
  return out;
}"""

KEYBOARD_JS = """() => {
  const a = document.activeElement;
  if (!a || a === document.body) return null;
  const cs = getComputedStyle(a);
  return {tag: a.tagName.toLowerCase(), id: a.id || '', name: a.getAttribute('name') || '',
          text: (a.innerText || a.value || a.getAttribute('aria-label') || '').trim().slice(0, 40),
          outline: cs.outlineStyle + ' ' + cs.outlineWidth + ' ' + cs.outlineColor,
          href: a.getAttribute('href') || ''};
}"""


def run_axe(page):
    # CSP (default-src 'self') blocks injected <script> tags; CDP
    # Runtime.evaluate is trusted and bypasses it.
    cdp = page.context.new_cdp_session(page)
    cdp.send("Runtime.evaluate", {"expression": AXE.read_text(encoding="utf-8")})
    res = page.evaluate(
        """async () => {
          const r = await axe.run(document, {resultTypes: ['violations']});
          return r.violations.map(v => ({id: v.id, impact: v.impact,
            help: v.help, nodes: v.nodes.length,
            targets: v.nodes.slice(0,3).map(n => (n.target||[]).join(' '))}));
        }""")
    counts = {"critical": 0, "serious": 0, "moderate": 0, "minor": 0}
    for v in res:
        imp = v["impact"] or "minor"
        counts[imp] = counts.get(imp, 0) + v["nodes"]
    return counts, res


def overflow(page):
    return page.evaluate(
        "() => ({sw: document.documentElement.scrollWidth, iw: window.innerWidth})")


def audit_page(browser, base, name, path, login, shots_dir):
    page = browser.new_page(viewport={"width": 1280, "height": 900})
    result = {"page": name, "path": path}
    try:
        if login:
            from scripts.screenshot_after import admin_login
            admin_login(page, base)
        page.goto(f"{base}{path}")
        page.locator("main").first.wait_for()
        counts, violations = run_axe(page)
        result["axe"] = counts
        result["violations"] = violations
        # Keyboard: first Tab must be skip link (admin/public shells) or first control
        page.keyboard.press("Tab")
        result["first_tab"] = page.evaluate(KEYBOARD_JS)
        seq = []
        for _ in range(5):
            info = page.evaluate(KEYBOARD_JS)
            if info:
                seq.append(f"{info['tag']}#{info['id']} '{info['text']}' outline={info['outline']}")
            page.keyboard.press("Tab")
        result["tab_sequence_first6"] = seq
        # Skip link activation when present
        skip = page.locator(".skip-link")
        if skip.count():
            skip.first.focus()
            page.keyboard.press("Enter")
            page.wait_for_timeout(150)
            result["skip_link_target_focus"] = page.evaluate(
                "() => document.activeElement && document.activeElement.id")
        # Touch targets at 360
        page.set_viewport_size({"width": 360, "height": 740})
        page.wait_for_timeout(300)
        targets = page.evaluate(TOUCH_JS)
        result["touch_sub44"] = [t for t in targets if (t["h"] < 44 or t["w"] < 44)
                                 and t["type"] not in ("checkbox", "radio", "hidden")]
        ov360 = overflow(page)
        result["overflow_360"] = ov360
        # Reflow at 320 (200% zoom / 400% equivalents)
        page.set_viewport_size({"width": 320, "height": 700})
        page.wait_for_timeout(300)
        result["overflow_320"] = overflow(page)
        if shots_dir:
            page.screenshot(path=str(shots_dir / f"reflow320-{name}.png"))
        # Reduced motion: transitions must compute to 0s
        page.set_viewport_size({"width": 1280, "height": 900})
        page.emulate_media(reduced_motion="reduce")
        page.wait_for_timeout(200)
        result["reduced_motion_transition"] = page.evaluate(
            "() => { const b = document.querySelector('button, a[href]');"
            " return b ? getComputedStyle(b).transitionDuration : 'n/a'; }")
        page.emulate_media(reduced_motion="no-preference")
        # Forced colors screenshot on key pages
        if name in ("public", "dashboard", "login") and shots_dir:
            try:
                page.emulate_media(forced_colors="active")
                page.wait_for_timeout(300)
                fc = overflow(page)
                result["forced_colors_overflow"] = fc
                page.screenshot(path=str(shots_dir / f"forced-colors-{name}.png"))
                page.emulate_media(forced_colors="none")
            except Exception as e:  # noqa: BLE001
                result["forced_colors_error"] = str(e)[:200]
        # Labels audit (DOM): every input/select/textarea has label or aria-label
        result["unlabelled"] = page.evaluate(
            """() => [...document.querySelectorAll('input,select,textarea')]
              .filter(e => e.type !== 'hidden')
              .filter(e => {
                const id = e.id;
                const labelled = (id && document.querySelector(`label[for="${id}"]`))
                  || e.closest('label') || e.getAttribute('aria-label')
                  || e.getAttribute('aria-labelledby');
                return !labelled;
              }).map(e => e.name || e.id || e.type)""")
        # Table headers
        result["tables_no_scope"] = page.evaluate(
            "() => [...document.querySelectorAll('table')].filter(t => "
            "t.querySelectorAll('thead th').length && "
            "[...t.querySelectorAll('thead th')].some(th => !th.hasAttribute('scope'))).length")
        return result
    finally:
        page.close()


def flow_pages(browser, base, shots_dir):
    """Result page (after submit), import report, PIN page, dashboard poll focus."""
    out = {}
    from tests.seed_copy import STUDENTS, ADMIN_USERS
    number, first, _m, last, _p, _y, section, pin = STUDENTS[0]
    page = browser.new_page(viewport={"width": 1280, "height": 900})
    try:
        page.goto(f"{base}/")
        page.get_by_label("First name").fill(first)
        page.get_by_label("Last name").fill(last)
        page.get_by_label("Section").select_option(section)
        page.get_by_label("Attendance PIN").fill(pin)
        page.get_by_label("Event code").fill("741926")
        page.get_by_role("button", name="Submit attendance").click()
        page.get_by_text("Attendance recorded").wait_for()
        counts, violations = run_axe(page)
        out["result"] = {"axe": counts, "violations": violations}
        # Checkout keyboard: Tab to Check out, Enter activates
        page.keyboard.press("Tab")
        out["result_first_tab"] = page.evaluate(KEYBOARD_JS)
    finally:
        page.close()
    # Import report + PIN (admin)
    page = browser.new_page(viewport={"width": 1280, "height": 900})
    try:
        from scripts.screenshot_after import admin_login
        admin_login(page, base)
        csv = Path(tempfile.mkstemp(suffix=".csv")[1])
        csv.write_text("student_number,first_name,last_name,program,year_level,section,pin\n"
                       "2030000099,Imported,Student,BSIT,1,1-3,246810\n"
                       "2030000098,Bad,Pin,BSIT,1,1-3,12345\n", encoding="utf-8")
        page.goto(f"{base}/admin/students")
        page.set_input_files("#roster", str(csv))
        page.get_by_role("button", name="Import", exact=True).click()
        page.get_by_text("Import result").wait_for()
        counts, violations = run_axe(page)
        out["students-import-report"] = {"axe": counts, "violations": violations}
        page.goto(f"{base}/admin/students")
        page.get_by_role("button", name="Regenerate PIN").first.click()
        page.wait_for_url("**/pin")
        page.locator(".pin-value").wait_for()
        counts, violations = run_axe(page)
        out["student-pin"] = {"axe": counts, "violations": violations}
        # Dashboard poll must not steal focus
        page.goto(f"{base}/admin")
        page.locator("main h1").first.wait_for()
        sel = page.locator("#event-switcher, select[name='event_id']").first
        if sel.count():
            sel.focus()
            before = page.evaluate("() => document.activeElement && (document.activeElement.id || document.activeElement.name)")
            page.wait_for_timeout(6500)  # > one 5s poll
            after = page.evaluate("() => document.activeElement && (document.activeElement.id || document.activeElement.name)")
            out["dashboard_poll_focus"] = {"before": before, "after": after, "stolen": before != after}
    finally:
        page.close()
    return out


def perf_entries(browser, base):
    perf = {}
    for name, path, login in [("public", "/", False), ("dashboard", "/admin", True)]:
        page = browser.new_page(viewport={"width": 1280, "height": 900})
        try:
            cdp = page.context.new_cdp_session(page)
            cdp.send("Page.enable")
            cdp.send("Page.addScriptToEvaluateOnNewDocument", {"source":
                """window.__paint = {};
                  new PerformanceObserver(l => { for (const e of l.getEntries())
                    window.__paint[e.name] = Math.round(e.startTime); }).observe({type:'paint', buffered:true});
                  new PerformanceObserver(l => { for (const e of l.getEntries())
                    window.__paint['largest-contentful-paint'] = Math.round(e.startTime); }).observe({type:'largest-contentful-paint', buffered:true});
                """})
            if login:
                from scripts.screenshot_after import admin_login
                admin_login(page, base)
            page.goto(f"{base}{path}", wait_until="load")
            page.wait_for_timeout(500)
            perf[name] = page.evaluate("() => window.__paint || {}")
        finally:
            page.close()
    return perf


def with_server(binary, port, window, seed_kwargs, fn):
    from tests.seed_copy import build_seed_db
    from scripts.screenshot_after import wait_for_health
    with tempfile.TemporaryDirectory(prefix="a11y-seed-", ignore_cleanup_errors=True) as tmp:
        db = build_seed_db(Path(tmp) / "seed.db", event_window=window, **seed_kwargs)
        proc = subprocess.Popen([str(binary), "serve", "--host", "127.0.0.1",
                                 "--port", str(port), "--db", str(db)],
                                cwd=str(ROOT), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            wait_for_health(port, proc)
            return fn(f"http://127.0.0.1:{port}")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--output", default=str(ROOT / "docs" / "a11y-results.json"))
    ap.add_argument("--shots-dir", default=str(ROOT / "docs" / "screenshots" / "after"))
    ap.add_argument("--port", type=int, default=18768)
    ap.add_argument("--binary", default=None)
    ap.add_argument("--baseline", action="store_true", help="record only, exit 0")
    args = ap.parse_args()
    from playwright.sync_api import sync_playwright
    from scripts.screenshot_after import build_binary
    shots_dir = Path(args.shots_dir)
    shots_dir.mkdir(parents=True, exist_ok=True)
    results = []
    with tempfile.TemporaryDirectory(prefix="a11y-bin-") as tmp:
        binary = Path(args.binary) if args.binary else build_binary(Path(tmp))
        with sync_playwright() as pw:
            try:
                browser = pw.chromium.launch()
            except Exception:
                # Installed browser revision may differ from the pip pin;
                # fall back to any local Playwright chromium build.
                import glob as _glob
                exes = sorted(_glob.glob(str(Path.home() / "AppData/Local/ms-playwright/chromium-*/chrome-win64/chrome.exe")))
                browser = pw.chromium.launch(executable_path=exes[-1])
            try:
                for name, path, seed, window, login in PAGES:
                    r = with_server(binary, args.port, window, seed,
                                    lambda base, n=name, p=path, l=login:
                                    audit_page(browser, base, n, p, l, shots_dir))
                    results.append(r)
                    print(name, r["axe"], "sub44:", len(r["touch_sub44"]),
                          "320:", r["overflow_320"], "unlabelled:", r["unlabelled"])
                flows = with_server(binary, args.port, "open", {},
                                    lambda base: flow_pages(browser, base, shots_dir))
                perf = with_server(binary, args.port, "open", {"with_used_session": True},
                                   lambda base: perf_entries(browser, base))
            finally:
                browser.close()
    payload = {"axe_version_file": "scripts/a11y/axe.min.js (axe-core 4.14.1)",
               "pages": results, "flows": flows, "perf_ms": perf}
    Path(args.output).write_text(json.dumps(payload, indent=1), encoding="utf-8")
    print(f"wrote {args.output}")
    bad = [r for r in results if r["axe"].get("critical", 0) or r["axe"].get("serious", 0)]
    bad += [v for v in flows.values() if isinstance(v, dict) and v.get("axe") and
            (v["axe"].get("critical", 0) or v["axe"].get("serious", 0))]
    if bad and not args.baseline:
        print("CRITICAL/SERIOUS axe violations remain on", len(bad), "pages")
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
