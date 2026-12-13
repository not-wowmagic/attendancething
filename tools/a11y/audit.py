"""Accessibility audit harness (dev-only, never runtime).

Runs axe-core (vendored tools/a11y/axe.min.js, axe-core 4.14.1) on every
page/state, plus Playwright checks: keyboard traversal/focus visibility,
touch-target bounding boxes at 360px, overflow at 320px (WCAG 1.4.10
reflow), prefers-reduced-motion and forced-colors emulation screenshots,
and FCP/LCP performance entries for public + dashboard.

Usage:
    python tools/a11y/audit.py [--output docs/a11y-results.json]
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

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "tools" / "screenshots"))
AXE = ROOT / "tools" / "a11y" / "axe.min.js"

# (name, path, seed_kwargs, window, login)
PAGES = [
    ("login", "/admin/login", {}, "open", False),
    ("public", "/", {}, "open", False),
    ("public-locked", "/", {}, "upcoming", False),
    ("error", "/no-such-page", {}, "open", False),
    ("dashboard", "/admin", {"used_session": True}, "open", True),
    ("events", "/admin/events", {}, "open", True),
    ("event-detail", "/admin/events/1", {}, "open", True),
    ("event-edit", "/admin/events/1/edit", {}, "open", True),
    ("bulk-assign", "/admin/events/1/bulk-assign", {}, "open", True),
    ("students", "/admin/students?per_page=1", {}, "open", True),
    ("students-empty", "/admin/students?q=zzzznomatch", {}, "open", True),
    ("student-edit", "/admin/students/1/edit", {}, "open", True),
    ("sessions", "/admin/sessions", {"used_session": True}, "open", True),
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
          type: a.getAttribute('type') || '',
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
            from run import admin_login
            admin_login(page, base)
        page.goto(f"{base}{path}")
        page.locator("main").first.wait_for()
        counts, violations = run_axe(page)
        result["axe"] = counts
        result["violations"] = violations
        # Keyboard: full Tab traversal until focus wraps to the first stop.
        # Every stop must show a focus outline; first stop must be the skip
        # link on shells that have one.
        seq = []
        stops = []
        nostop = []
        first_key = None
        wrapped = False
        nones = 0
        for _ in range(600):
            page.keyboard.press("Tab")
            info = page.evaluate(KEYBOARD_JS)
            if info is None:
                # Focus is in browser chrome between cycles; keep tabbing
                # to re-enter the page (then wrap-to-first is detectable).
                nones += 1
                if nones > 6:
                    break
                continue
            nones = 0
            key = (info["tag"], info["type"], info["id"], info["name"], info["href"], info["text"])
            if first_key is None:
                first_key = key
                if seq == []:
                    result["first_tab"] = info
            elif key == first_key:
                wrapped = True
                break
            seq.append(f"{info['tag']}#{info['id']} '{info['text']}' outline={info['outline']}")
            stops.append(info)
            if info["outline"].startswith("none"):
                nostop.append(info)
        result["tab_walk_wrapped"] = wrapped
        # Chromium date/datetime inputs take one Tab stop per internal
        # segment; at one stop the host reports :focus=false and no outer
        # outline (the segment stays highlighted internally). That stop is
        # a logged exception when the same control (same name) showed a
        # solid outline at another stop; anything else is a gate failure.
        def _key(s):
            return (s["tag"], s["type"], s["id"], s["name"])
        outlined_keys = {_key(s) for s in stops if s["outline"].startswith("solid")}
        result["tab_outline_exceptions"] = [
            f"{i['tag']}#{i['id']} name={i['name']} (internal date segment)"
            for i in nostop
            if i["tag"] == "input" and i["type"] in ("date", "datetime-local")
            and _key(i) in outlined_keys]
        result["tab_no_outline"] = [
            f"{i['tag']}#{i['id']} name={i['name']} type={i['type']}"
            for i in nostop
            if not (i["tag"] == "input" and i["type"] in ("date", "datetime-local")
                    and _key(i) in outlined_keys)]
        result["tab_stop_count"] = len(seq)
        result["tab_sequence_first6"] = seq[:6]
        result["tab_sequence_last"] = seq[-1] if seq else ""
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
        # Logged exceptions (item 107): native checkbox/radio boxes are
        # sized by the OS/browser; their <label> rows carry the 44px target.
        result["touch_exceptions"] = [
            {**t, "reason": "native checkbox/radio box; label row is the 44px target"}
            for t in targets if (t["h"] < 44 or t["w"] < 44)
            and t["type"] in ("checkbox", "radio")]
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


def _axe_entry(page, extra_touch=True):
    counts, violations = run_axe(page)
    entry = {"axe": counts, "violations": violations}
    if extra_touch:
        # Error-state pages are measured at 360 too (sol-loop R1 S1: the
        # summary link is an inline anchor that must still meet 44px).
        page.set_viewport_size({"width": 360, "height": 740})
        page.wait_for_timeout(200)
        targets = page.evaluate(TOUCH_JS)
        entry["touch_sub44"] = [t for t in targets if (t["h"] < 44 or t["w"] < 44)
                                and t["type"] not in ("checkbox", "radio", "hidden")]
        page.set_viewport_size({"width": 1280, "height": 900})
    return entry


def flow_pages(browser, base):
    """Result/checkout/error states, import report, PIN page, backups verify,
    dashboard poll focus (item 109: every page AND state)."""
    out = {}
    from run import STUDENT, EVENT_CODE
    first, last = STUDENT["first"], STUDENT["last"]
    section, pin = STUDENT["section"], STUDENT["pin"]
    # Login error re-render (generic credential error, role=alert summary)
    page = browser.new_page(viewport={"width": 1280, "height": 900})
    try:
        page.goto(f"{base}/admin/login")
        page.get_by_label("Username").fill("admin")
        page.get_by_label("Password").fill("wrong-password")
        page.get_by_role("button", name="Sign in").click()
        page.get_by_text("Invalid username or password.").wait_for()
        out["login-error"] = _axe_entry(page)
    finally:
        page.close()
    # Public error re-render (generic PIN/code error) + success + checkout
    page = browser.new_page(viewport={"width": 1280, "height": 900})
    try:
        page.goto(f"{base}/")
        page.get_by_label("First name").fill(first)
        page.get_by_label("Last name").fill(last)
        page.get_by_label("Section").select_option(section)
        page.get_by_label("Attendance PIN").fill("000000")
        page.get_by_label("Event code").fill(EVENT_CODE)
        page.get_by_role("button", name="Submit attendance").click()
        page.get_by_text("PIN or event code").wait_for()
        out["public-error"] = _axe_entry(page)
        page.get_by_label("Attendance PIN").fill(pin)
        page.get_by_label("Event code").fill(EVENT_CODE)  # never echoed on errors
        page.get_by_role("button", name="Submit attendance").click()
        page.get_by_text("Attendance recorded").wait_for()
        out["result"] = _axe_entry(page)
        page.keyboard.press("Tab")
        out["result_first_tab"] = page.evaluate(KEYBOARD_JS)
        # Checkout-done state (keyboard + axe)
        page.get_by_role("button", name="Check out").click()
        page.get_by_text("Checked out at").wait_for()
        out["checkout-done"] = _axe_entry(page)
    finally:
        page.close()
    # Import report + PIN (admin)
    page = browser.new_page(viewport={"width": 1280, "height": 900})
    try:
        from run import admin_login
        admin_login(page, base)
        csv = Path(tempfile.mkstemp(suffix=".csv")[1])
        csv.write_text("student_number,first_name,last_name,program,year_level,section,pin\n"
                       "2030000099,Imported,Student,BSIT,1,1-3,246810\n"
                       "2030000098,Bad,Pin,BSIT,1,1-3,12345\n", encoding="utf-8")
        page.goto(f"{base}/admin/students")
        page.set_input_files("#roster", str(csv))
        page.get_by_role("button", name="Import", exact=True).click()
        page.get_by_text("Import result").wait_for()
        out["students-import-report"] = _axe_entry(page)
        page.goto(f"{base}/admin/students")
        page.get_by_role("button", name="Regenerate PIN").first.click()
        page.wait_for_url("**/pin")
        page.locator(".pin-value").wait_for()
        out["student-pin"] = _axe_entry(page)
        # Event-create error re-render (sol-loop R2 S8: everything valid
        # except the schedule order, so the times-order message is the
        # one validated; assert its exact invalid-field set)
        page.goto(f"{base}/admin/events")
        page.locator("#name").fill("Bad Order Event")
        page.evaluate(
            "() => { const f = document.querySelector('form[action=\"/admin/events\"]');"
            " const set = (n, v) => { f.querySelector('[name=' + n + ']').value = v; };"
            " set('venue', 'Gymnasium'); set('event_date', '2026-12-13');"
            " set('attendance_open', '2026-12-13T10:00'); set('event_start', '2026-12-13T09:00');"
            " set('late_after', '2026-12-13T11:00'); set('attendance_close', '2026-12-13T12:00');"
            " set('event_code', '135790'); f.submit(); }")
        page.get_by_text("Event times must be in opening, start, late, closing order").wait_for()
        entry = _axe_entry(page)
        entry["invalid_fields"] = page.evaluate(
            "() => [...document.querySelectorAll('[aria-invalid=\"true\"]')]"
            ".map(e => e.getAttribute('name'))")
        out["event-create-error"] = entry
        assert entry["invalid_fields"] == [
            "attendance_open", "event_start", "late_after", "attendance_close"], entry["invalid_fields"]
        # Backups verify flash state
        page.goto(f"{base}/admin")
        page.get_by_role("button", name="Create backup").click()
        page.wait_for_url("**/admin")
        page.goto(f"{base}/admin/backups")
        page.get_by_role("button", name="Verify").first.click()
        page.get_by_text("Integrity check result: ok").wait_for()
        out["backups-verify"] = _axe_entry(page)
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
                from run import admin_login
                admin_login(page, base)
            page.goto(f"{base}{path}", wait_until="load")
            page.wait_for_timeout(500)
            perf[name] = page.evaluate("() => window.__paint || {}")
        finally:
            page.close()
    return perf


def with_server(binary, fixture, port, window, seed_kwargs, fn):
    from run import wait_for_health
    with tempfile.TemporaryDirectory(prefix="a11y-seed-", ignore_cleanup_errors=True) as tmp:
        db = Path(tmp) / "seed.db"
        cmd = [str(fixture), "-out", str(db), "-window", window or "open"]
        if seed_kwargs.get("used_session"):
            cmd.append("-used-session")
        subprocess.run(cmd, cwd=str(ROOT), check=True)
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
    from run import build_binary, build_fixture
    shots_dir = Path(args.shots_dir)
    shots_dir.mkdir(parents=True, exist_ok=True)
    results = []
    with tempfile.TemporaryDirectory(prefix="a11y-bin-") as tmp:
        binary = Path(args.binary) if args.binary else build_binary(Path(tmp))
        fixture = build_fixture(Path(tmp))
        with sync_playwright() as pw:
            from run import launch_chromium
            browser = launch_chromium(pw)
            try:
                for name, path, seed, window, login in PAGES:
                    r = with_server(binary, fixture, args.port, window, seed,
                                    lambda base, n=name, p=path, l=login:
                                    audit_page(browser, base, n, p, l, shots_dir))
                    results.append(r)
                    print(name, r["axe"], "sub44:", len(r["touch_sub44"]),
                          "320:", r["overflow_320"], "unlabelled:", r["unlabelled"])
                flows = with_server(binary, fixture, args.port, "open", {},
                                    lambda base: flow_pages(browser, base))
                perf = with_server(binary, fixture, args.port, "open", {"used_session": True},
                                   lambda base: perf_entries(browser, base))
            finally:
                browser.close()
    payload = {"axe_version_file": "tools/a11y/axe.min.js (axe-core 4.14.1)",
               "pages": results, "flows": flows, "perf_ms": perf}
    Path(args.output).write_text(json.dumps(payload, indent=1), encoding="utf-8")
    print(f"wrote {args.output}")
    # Strict gate (sol-loop R1 S5): any axe violation of any impact, any
    # sub-44 target outside the logged exceptions, any 320/360 overflow,
    # unlabelled field, unscoped header, outline-less tab stop, a first
    # Tab that is not the skip link (where present), or poll focus theft
    # fails the run. --baseline records the same evidence with exit 0.
    bad = []
    for r in results:
        if any(r["axe"].values()):
            bad.append(f"{r['page']}: axe {r['axe']}")
        if r["touch_sub44"]:
            bad.append(f"{r['page']}: touch_sub44 {len(r['touch_sub44'])}")
        for w in ("overflow_360", "overflow_320"):
            if r[w]["sw"] > r[w]["iw"]:
                bad.append(f"{r['page']}: {w} {r[w]}")
        if r["unlabelled"]:
            bad.append(f"{r['page']}: unlabelled {r['unlabelled']}")
        if r["tables_no_scope"]:
            bad.append(f"{r['page']}: tables_no_scope {r['tables_no_scope']}")
        if r.get("tab_no_outline"):
            bad.append(f"{r['page']}: tab_no_outline {r['tab_no_outline'][:3]}")
        if not r.get("tab_walk_wrapped"):
            bad.append(f"{r['page']}: tab walk did not wrap to first stop")
        ft = r.get("first_tab") or {}
        # Every shell ships the skip link first in the DOM (login included,
        # now that autofocus is gone), so the first Tab stop must be it.
        if ft.get("href") != "#main":
            bad.append(f"{r['page']}: first_tab {ft.get('tag')} href={ft.get('href')!r}")
    for name, v in flows.items():
        if not isinstance(v, dict):
            continue
        if v.get("axe") and any(v["axe"].values()):
            bad.append(f"flow {name}: axe {v['axe']}")
        if v.get("touch_sub44"):
            bad.append(f"flow {name}: touch_sub44 {v['touch_sub44']}")
        if v.get("stolen"):
            bad.append("flow dashboard_poll_focus: focus stolen by poll")
    if bad and not args.baseline:
        print("A11Y GATE FAILURES:")
        for b in bad:
            print(" -", b)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
