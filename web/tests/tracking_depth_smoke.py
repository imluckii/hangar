"""Headless checks for the rebuilt Insights page, against the built bundle.

Unlike the engine-backed suites, this one needs nothing but the build: mock_panel
serves web/dist and answers /api/admin/* from fixtures, so every state the
page can show is reachable on purpose, and every request it makes is on
record. The page reads five routes of its own (streams, tools, plan-limits,
forecast, accounts) and nothing else, so this suite can say exactly what it
asked for and when.

    HANGAR_TEST_OUTPUT="$PWD/.work/tracking-depth-smoke" python3 web/tests/tracking_depth_smoke.py

What it holds the page to, in order:
  - what it reads on its first showing, and what it must never read
    (the legacy aggregate, its `all` window, Overview);
  - the reading summary, the urgency order of the plan windows and the
    status in words on each row, with and without a disclosure;
  - a stalled-reply rank with its evidence, no bar for a speed or a gap,
    measured zero against no measurement, two providers under one name;
  - one exact tool leaderboard on one scale, its two totals, the engine's
    own coverage flags;
  - the range: Insights' own selection, its three windows, a custom span
    inside the horizon, Usage's range left alone, nothing re-read that the
    range does not change;
  - reads that are cancelled when they stop being wanted, a late reply that
    never lands, one section failing while the rest stand, a failed refresh
    that keeps the last reading and says how old it is, a slow or failed
    name read that gates nothing, a common outage with one way back;
  - the empty states, the polite announcements, the refresh cadence, and no
    traffic while the view is hidden;
  - at 360, 390, 768 and 1440: the first urgent window in the first
    viewport, no overflow, 44px targets, no text under 12px, 4.5:1 text and
    3:1 graphics measured from computed styles, aligned columns on a desk
    (from 880px, where the view is wide enough for them).

Screenshots land in HANGAR_TEST_OUTPUT (default /tmp/hangar-ui-smoke). The
exit code is non-zero on the first failed check.

While a step is being written, HANGAR_SMOKE_DEBUG=1 keeps the run going past
a failure and prints, with each one, its traceback and what was on screen at
the time. Later steps then start from wherever the failed one stopped, so
their failures are not evidence; a verdict is a run without the flag.
"""

import asyncio
import json
import os
import pathlib
import re
import sys
import traceback
from datetime import datetime, timedelta, timezone
from urllib.parse import parse_qs, urlparse
from zoneinfo import ZoneInfo

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))

from playwright.async_api import async_playwright, expect  # noqa: E402

from browser_smoke import CHROME, OUT  # noqa: E402
from mock_panel import (  # noqa: E402
    MockPanel,
    forecast_fixture,
    plan_limits_fixture,
    section_reply,
    streams_fixture,
    tools_fixture,
)

PASSWORD = "any-password-the-mock-accepts"
DEBUG = bool(os.environ.get("HANGAR_SMOKE_DEBUG"))
# one zone for every check, so a clock time read off the page can be
# computed here to the minute (the owner's)
TZ = ZoneInfo("Asia/Kolkata")
UTC = timezone.utc
WIDTHS = [(360, 800), (390, 844), (768, 1024), (1440, 900)]
STREAMS = "/api/admin/insights/streams"
TOOLS = "/api/admin/insights/tools"
PLAN = "/api/admin/insights/plan-limits"
FORECAST = "/api/admin/forecast"
ACCOUNTS = "/api/admin/accounts"


def local(dt: datetime) -> str:
    """A fixture instant as the page prints it inside a week: "Tue 08:03"."""
    d = dt.astimezone(TZ)
    return f"{['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'][d.weekday()]} {d:%H:%M}"


def clock(dt: datetime) -> str:
    return f"{dt.astimezone(TZ):%H:%M}"


def span(start_text: str, end_text: str, now: datetime) -> timedelta:
    """The length of the span two "Dec 7 01:18" stamps off the page describe.
    Neither says its year: the end is the one near now, the start is the one
    before it (across New Year, in the year before)."""
    end = datetime.strptime(end_text, "%b %d %H:%M").replace(year=now.year, tzinfo=now.tzinfo)
    if end < now - timedelta(days=2):
        end = end.replace(year=now.year + 1)
    start = datetime.strptime(start_text, "%b %d %H:%M").replace(year=end.year, tzinfo=now.tzinfo)
    if start > end:
        start = start.replace(year=end.year - 1)
    return end - start


WINDOW_LINE = r"(\w{3} \d{1,2} \d\d:\d\d)\s*·?\s*→\s*·?\s*(\w{3} \d{1,2} \d\d:\d\d)"


# ---------- driving the page ----------
#
# Every press goes through `tap`. Playwright's own click actionability check
# fails while an animation or transition is still running on its target, and
# it then retries by scrolling the page to a new alignment — measured: a
# click issued during the fold's 280ms opening transition moved the page
# 520px, and the same click 400ms later moved it 0px; a raw mouse click at
# the same point never moves it. So the harness settles the page first.

# (The shell's range progress bar runs for as long as a read is out: it is
# a state, not a motion, so it never counts as an animation to wait for.)
NO_ANIMATION = (
    "() => document.getAnimations().every(a => a.playState !== 'running'"
    " || (a.timeline && a.timeline !== document.timeline)"
    " || (a.effect && a.effect.target && a.effect.target.closest && a.effect.target.closest('.range-progress')))"
)
TWO_FRAMES = "() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)))"


async def settle(page):
    """Wait for every animation and transition on the page to finish."""
    await page.wait_for_function(NO_ANIMATION, timeout=10_000)


async def tap(page, locator, timeout=10_000):
    """Press a control the way a person gets to one: scroll it into view,
    let the page come to rest, then press. A control that a re-render
    replaced under the first attempt is found again: a locator, not a
    handle, is what a finger aims at."""
    for attempt in (1, 2):
        try:
            await locator.scroll_into_view_if_needed(timeout=timeout)
            break
        except Exception as exc:
            if attempt == 2 or "not attached" not in str(exc):
                raise
            await asyncio.sleep(0.2)
    await page.evaluate(TWO_FRAMES)
    await settle(page)
    await locator.click(timeout=timeout)


def view(page):
    """The Insights view, when it is the one on screen."""
    return page.locator("main .insights:visible")


def sec(page, title):
    return view(page).locator("section.ins-sec").filter(has=page.get_by_role("heading", name=title, exact=True))


def quota_row(page, *texts):
    """The plan window rows that say every one of the given strings: one row
    when the strings name it ("Coding plan", "5-hour window")."""
    rows = sec(page, "Plan limits").locator("li.ins-qw")
    for text in texts:
        rows = rows.filter(has_text=text)
    return rows


async def eventually(predicate, timeout=8.0):
    for _ in range(int(timeout / 0.05)):
        if predicate():
            return True
        await asyncio.sleep(0.05)
    return False


async def overflow(page):
    return await page.evaluate("document.documentElement.scrollWidth - innerWidth")


async def open_view(page, name):
    """Switch views the way a person does: the rail on a desk, the dock on a
    phone (one landmark, "Views"; only the one on screen is in the
    accessibility tree). The view being left stays on screen for a moment
    and is marked aria-hidden while it does; the heading asked for is the
    arriving view's own."""
    await tap(page, page.locator("nav[aria-label='Views']").get_by_role("button", name=name, exact=True))
    await expect(page.locator("main > .view-host:not(.hidden):not([aria-hidden]) h1:visible")).to_have_text(name)
    await settle(page)


async def goto_view(page, url, path, title):
    """A fresh document showing one view, waited out to its settled state.
    A navigation that only changes the fragment does not reload the app, so
    the reload is explicit: no state from an earlier check survives."""
    await page.goto(url + path)
    await page.reload()
    await expect(page.locator("main > .view-host:not(.hidden):not([aria-hidden]) h1:visible")).to_have_text(title, timeout=20_000)
    await settle(page)


async def sign_in(page, url):
    await page.goto(url)
    await page.get_by_label("Admin password", exact=True).fill(PASSWORD)
    await page.get_by_role("button", name="Sign in", exact=True).click()
    await expect(page.locator("main h1:visible").first).to_have_text("Usage")


async def wait_reads(page, timeout=12_000):
    """Wait until the selection's reads have settled: the shell's progress
    bar is the signal that they are still out."""
    await expect(page.get_by_role("progressbar", name="Updating time range")).to_have_count(0, timeout=timeout)


async def pick_range(page, label, settle_reads=True, insights=True):
    """Choose a preset from the shell's range control, on a desk or a phone.
    Unless told not to, wait until the page answers to it: on Insights the
    header names the selection, and the shell's progress bar is gone."""
    await tap(page, page.get_by_role("button", name="Time range", exact=True).locator("visible=true"))
    await settle(page)
    await tap(page, page.get_by_role("button", name=re.compile(r"^" + re.escape(label) + r"\b")).locator("visible=true").last)
    if settle_reads:
        if insights:
            await expect(view(page).locator(".ins-window-label")).to_have_text(label, timeout=12_000)
        await wait_reads(page)


async def picker_options(page):
    """The presets the range control offers the view on screen. On a desk the
    card lists a Custom range row too; a phone's sheet carries the calendar
    itself in its place."""
    card = page.get_by_role("dialog", name="Time range")
    await tap(page, page.get_by_role("button", name="Time range", exact=True).locator("visible=true"))
    await expect(card.locator(".range-option").first).to_be_visible()
    await settle(page)
    names = []
    for b in await card.locator(".range-option").all():
        names.append((await b.inner_text()).strip().split("\n")[0].strip())
    calendar = await card.locator(".rcal").count()
    await page.keyboard.press("Escape")
    await expect(card.locator(".range-option")).to_have_count(0)
    return names, calendar > 0


async def stuck_skeletons(page):
    """Loading blocks still inside the view being shown. A skeleton the view
    has already dropped is drawn once more outside it, dissolving for half a
    second under what replaced it; that one is on its way out, not stuck."""
    return await view(page).locator(".skeleton:visible").count()


# ---------- measuring the page ----------

TEXT_AUDIT = r"""root => {
  const num = c => (c.match(/[\d.]+/g) || []).map(Number);
  const lum = c => { const m = num(c); if (m.length < 3) return NaN;
    const f = v => { v /= 255; return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; };
    return 0.2126 * f(m[0]) + 0.7152 * f(m[1]) + 0.0722 * f(m[2]); };
  const opaque = c => { const m = num(c); return m.length >= 3 && (m.length < 4 || m[3] > 0.999); };
  const bgOf = el => { for (let e = el; e && e !== document.documentElement; e = e.parentElement) {
      const c = getComputedStyle(e).backgroundColor; if (opaque(c)) return c; }
    return getComputedStyle(document.body).backgroundColor; };
  const ratio = (a, b) => { const [x, y] = [lum(a), lum(b)]; return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05); };
  const out = [];
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    const el = n.parentElement;
    if (!el || !n.textContent.trim()) continue;
    const r = el.getBoundingClientRect();
    if (r.width < 1 || r.height < 1) continue;
    if (el.closest('.sr-only') || el.closest('[aria-hidden="true"]') || el.closest('[inert]')) continue;
    const cs = getComputedStyle(el);
    if (cs.visibility === 'hidden' || cs.display === 'none') continue;
    const bg = bgOf(el);
    out.push({ text: n.textContent.trim().slice(0, 48), size: parseFloat(cs.fontSize),
      ratio: Math.round(ratio(cs.color, bg) * 100) / 100, color: cs.color, bg, opacity: parseFloat(cs.opacity) });
  }
  return out;
}"""

GRAPHIC_AUDIT = r"""root => {
  const num = c => (c.match(/[\d.]+/g) || []).map(Number);
  const lum = c => { const m = num(c); const f = v => { v /= 255; return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; };
    return 0.2126 * f(m[0]) + 0.7152 * f(m[1]) + 0.0722 * f(m[2]); };
  const opaque = c => { const m = num(c); return m.length >= 3 && (m.length < 4 || m[3] > 0.999); };
  const bgOf = el => { for (let e = el; e && e !== document.documentElement; e = e.parentElement) {
      const c = getComputedStyle(e).backgroundColor; if (opaque(c)) return c; }
    return getComputedStyle(document.body).backgroundColor; };
  const out = [];
  const see = (el, color, what) => { const r = el.getBoundingClientRect(); if (r.width < 2 || r.height < 1) return;
    const bg = bgOf(el.parentElement || el); const [x, y] = [lum(color), lum(bg)];
    out.push({ what, ratio: Math.round((Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05) * 100) / 100, color, bg }); };
  for (const el of root.querySelectorAll('.insights .dot, .insights .mark, .insights .pctbar > i, .insights .rk-track > i, .insights .ev-dot')) {
    const cs = getComputedStyle(el);
    // a transform scale flattens the box without changing its layout width:
    // measure what is drawn
    const r = el.getBoundingClientRect();
    if (r.width < 2) continue;
    see(el, cs.backgroundColor, (el.className || '').toString().split(' ')[0]);
  }
  for (const el of root.querySelectorAll('.insights .ins-finding')) see(el, getComputedStyle(el, '::before').backgroundColor, 'finding-rule');
  return out;
}"""

SMALL_TARGETS = r"""els => els.filter(e => { const r = e.getBoundingClientRect();
  return r.width > 1 && r.height > 1 && (r.height < 44 || r.width < 44); })
  .map(e => ((e.getAttribute('aria-label') || e.textContent || '').trim().slice(0, 44)) + ` ${Math.round(e.getBoundingClientRect().width)}x${Math.round(e.getBoundingClientRect().height)}`)"""

CLIPPED = r"""root => [...root.querySelectorAll('.ins-sr-fig, .ins-sr-note, .ins-qw-state, .ins-qw-outlook, .ins-qw-reset, .ins-qw-who, .ins-tl-name, .ins-tl-calls, .ins-tl-requests, .ins-window, .ins-finding')]
  .filter(e => { if (e.getBoundingClientRect().width <= 0) return false;
    if (e.scrollWidth > e.clientWidth + 1) return true;
    const card = e.closest('.card'); return Boolean(card && card.scrollWidth > card.clientWidth + 1); })
  .map(e => e.className + ': ' + e.textContent.trim().slice(0, 40))"""


def hits_snapshot(panel, *paths):
    return {path: panel.hit_count("GET", path) for path in paths}


def fixture_window(panel, account, key):
    for w in plan_limits_fixture(panel.now)["windows"]:
        if w["account_id"] == account and w["window_key"] == key:
            return w
    raise AssertionError(f"no window {account}/{key} in the fixture")


def streams_reply(rows):
    """A streams override carrying the given rows, on the wire's own shape."""
    return lambda q: section_reply({"streams": rows, "models_truncated": False}, q, datetime.now(UTC))


def tools_reply(board):
    return lambda q: section_reply(board, q, datetime.now(UTC))


def mock_panel() -> MockPanel:
    """The mock on the first free port of the suites' range, from 8198 down.
    Another package's suite may be running beside this one on the same box,
    and two mocks cannot share a port."""
    for port in range(8198, 8189, -1):
        try:
            return MockPanel(port=port)
        except OSError:
            continue
    return MockPanel(port=0)


async def main():
    passed, failures, errors = [], [], []

    def record(message):
        passed.append(message)
        print("ok   " + message, flush=True)

    def check(condition, message):
        if not condition:
            raise AssertionError(message)

    async def step(message, run):
        try:
            await run()
            record(message)
        except Exception as exc:  # the run stops at the first failed check
            lines = [line for line in str(exc).splitlines() if line.strip()]
            failures.append({"check": message, "error": f"{type(exc).__name__}: " + " | ".join(line[:200] for line in lines[:4])})
            print("FAIL " + message, flush=True)
            print("     " + " | ".join(line[:200] for line in lines[:4]), flush=True)
            if DEBUG:
                traceback.print_exc()
                try:
                    print("     on screen:", await page.evaluate(
                        "[...document.querySelectorAll('main > .view-host')].map(e => e.className + ':' + (e.querySelector('h1')?.textContent || 'NO H1'))"
                        " + ' | ' + document.body.innerText.slice(0, 200).replace(/\\n+/g, ' | ')"), flush=True)
                except Exception as inner:
                    print("     (nothing to show for it:", inner, ")", flush=True)
            if not DEBUG:
                raise

    async with async_playwright() as pw:
        browser = await pw.chromium.launch(
            executable_path=str(CHROME), headless=True, args=["--no-sandbox", "--disable-dev-shm-usage"]
        )
        with mock_panel() as panel:
            url = panel.url
            phone = await browser.new_context(viewport={"width": 390, "height": 844}, has_touch=True, timezone_id=str(TZ))
            page = await phone.new_page()
            page.set_default_timeout(10_000)
            page.on("pageerror", lambda e: errors.append(str(e)))
            aborted = []
            page.on("requestfailed", lambda r: aborted.append((r.url, r.failure)) if "/api/admin/insights/" in r.url else None)

            await sign_in(page, url)

            # ---------- the first showing ----------
            async def not_before_shown():
                check(panel.hit_count("GET", STREAMS) == 0 and panel.hit_count("GET", PLAN) == 0,
                      "Insights was read while Usage was on screen")
            await step("Insights reads nothing before it is first shown", not_before_shown)

            async def first_showing():
                before = hits_snapshot(panel, STREAMS, TOOLS, PLAN, FORECAST)
                log = len(panel.hits)
                await open_view(page, "Insights")
                await wait_reads(page)
                await expect(quota_row(page, "Grok Heavy")).to_be_visible()
                check(panel.hit_count("GET", STREAMS, "window=24h") == 1, f"streams was not asked for by name: {panel.hits}")
                check(panel.hit_count("GET", TOOLS, "window=24h") == 1, f"tools was not asked for by name: {panel.hits}")
                check(panel.hit_count("GET", PLAN) == before[PLAN] + 1, "plan limits was not read")
                check(panel.hit_count("GET", PLAN, "?") == 0, "plan limits takes no query")
                check(panel.hit_count("GET", FORECAST) == before[FORECAST] + 1, "the forecast was not read")
                check(any(h == f"GET {ACCOUNTS}" for h in panel.hits[log:]), "account labels were not read")
                reads = [h for h in panel.hits[log:] if "/api/admin/insights" in h]
                check(not any(h.startswith("GET /api/admin/insights?") for h in reads), f"the legacy aggregate was read: {reads}")
                check(not any("overview" in h for h in reads), f"Overview was read: {reads}")
                check(not any("window=all" in h for h in panel.hits[log:]), f"an all-time window was asked for: {panel.hits[log:]}")
                check(all(("window=24h" in h) or ("?" not in h) for h in reads), f"a windowed read went without its window: {reads}")
                check(await stuck_skeletons(page) == 0, "the first showing left a skeleton on screen")
            await step("Insights opens on the last 24 hours and reads its five routes by name: streams and tools with window=24h, "
                       "plan limits and forecast with no query, accounts; never the legacy aggregate, Overview or an all-time window",
                       first_showing)

            async def header():
                await expect(view(page).get_by_role("heading", name="Insights", exact=True)).to_be_visible()
                line = (await view(page).locator(".ins-window").inner_text()).replace("\n", " ")
                # the bounds are the engine's, from the reply: a whole day apart
                m = re.search(r"Last 24 hours\s*·?\s*" + WINDOW_LINE, line)
                check(m, f"the header does not state the applied window: {line!r}")
                now = datetime.now(TZ)
                check(span(m.group(1), m.group(2), now) == timedelta(hours=24), f"the applied bounds are not 24 hours apart: {m.group(1)} → {m.group(2)}")
                # the engine resolves a preset at the minute: never ahead, never more than a minute behind
                lag = (now - datetime.strptime(m.group(2), "%b %d %H:%M").replace(year=now.year, tzinfo=now.tzinfo)).total_seconds()
                check(-5 <= lag < 125, f"the window does not end at the request: {m.group(2)} vs {now:%b %d %H:%M}")
                check(re.search(r"read (just now|\d+s ago|\dm ago)", line), f"the header does not age its reading: {line!r}")
                # the picker and the date row tell the same story
                if page.viewport_size["width"] >= 640:
                    await expect(page.get_by_role("button", name="Time range", exact=True).locator("visible=true")).to_have_text(re.compile(r"Last 24 hours"))
            await step("the page opens on a visible title, the applied window (the engine's own bounds, ending at the request) and the reading's age",
                       header)

            async def no_disclosure():
                text = (await view(page).inner_text()).replace("\n", " ")
                # the at-risk window: its account, its window, its percent and when it fills
                check(re.search(r"Coding plan Z.ai 5-hour window 96%[\s\S]{0,40}?May fill \d\d:\d\d", text),
                      f"the at-risk window is not named on the page: {text[:400]!r}")
                # the headline stall rate, with both counts
                check("most stalled replies by rate: 21 of 187 (11%)" in text, "the headline stall rate is not on the page")
                # the most-called tool, with its count
                tools = sec(page, "Tool usage")
                first = tools.locator("li.ins-tl").first
                check(await first.locator(".ins-tl-name").inner_text() == "read" and "631 calls" in await first.inner_text(),
                      f"the most-called tool does not lead: {(await first.inner_text())!r}")
                # nothing had to be opened: no disclosure is open
                check(await view(page).locator("[aria-expanded='true']").count() == 0, "a disclosure was open")
            await step("without opening a disclosure a person can name the at-risk window, the headline stall rate and the most-called tool",
                       no_disclosure)

            async def summary():
                findings = await view(page).locator(".ins-summary .ins-finding").all_inner_texts()
                full = fixture_window(panel, "grok-main", "weekly")
                check(len(findings) == 2, f"expected two findings, got {findings}")
                check(findings[0].startswith("Grok Heavy: Weekly is full and resets at "), f"the quota finding does not lead: {findings[0]!r}")
                check(local(datetime.fromisoformat(full["resets_at"])) in findings[0], f"the reset time is not the fixture's: {findings[0]!r}")
                check(findings[1] == "deepseek-v4.1-flash on OpenCode Go had the most stalled replies by rate: 21 of 187 (11%).",
                      f"the stall finding is wrong: {findings[1]!r}")
            await step("the reading summary leads with the most urgent credible quota issue, then the highest measured stall rate with its counts",
                       summary)

            async def presets():
                options, calendar = await picker_options(page)
                if page.viewport_size["width"] < 640:
                    check(options == ["Last 24 hours", "Last 7 days", "Last 30 days"], f"the phone sheet offers {options}")
                    check(calendar, "a phone offers no calendar for a custom span")
                else:
                    check(options == ["Last 24 hours", "Last 7 days", "Last 30 days", "Custom range"], f"the picker offers {options}")
            await step("the range control offers Insights' three elapsed windows and a custom span, and nothing older", presets)

            # ---------- plan limits ----------
            async def urgency_order():
                rows = sec(page, "Plan limits").locator("li.ins-qw")
                texts = [(await r.inner_text()).replace("\n", " ") for r in await rows.all()]
                order = []
                for t in texts:
                    for name in ("Grok Heavy", "Coding plan", "88%", "64%", "61%", "58%", "45%", "41%", "31%", "13%", "Quota reading is stale"):
                        if name in t and (name not in order):
                            order.append(name)
                            break
                check(order[:3] == ["Grok Heavy", "Coding plan", "88%"], f"the windows are not in urgency order: {order}")
                check("Quota reading is stale" in texts[-1] and not any("Quota reading is stale" in t for t in texts[:-1]),
                      f"a stale reading is not last: {texts[-1]!r}")
                by_percent = [t for t in texts if re.search(r"\d+%", t)][3:-1]
                pcts = [int(re.search(r" (\d+)%", t).group(1)) for t in by_percent]
                check(pcts == sorted(pcts, reverse=True), f"the remaining valid rows are not by percent used: {pcts}")
                check("Full now" in texts[0] and "Near limit" in texts[2], f"statuses are missing: {texts[0]!r} / {texts[2]!r}")
            await step("plan windows rank by urgency across accounts: full, the window a projection fills, near limit, then by percent used, the stale reading last",
                       urgency_order)

            async def quota_states():
                full = (await quota_row(page, "Grok Heavy").inner_text()).replace("\n", " ")
                check("100%" in full and "Full now" in full and f"Resets {local(datetime.fromisoformat(fixture_window(panel, 'grok-main', 'weekly')['resets_at']))}" in full,
                      f"the full window: {full!r}")
                may = quota_row(page, "Coding plan", "5-hour window")
                may_text = await may.inner_text()
                check("96%" in may_text and re.search(r"May fill \d\d:\d\d", may_text), f"the may-fill window: {may_text!r}")
                # the reset is the wire's own instant, to the second, with its precise form attached
                resets = fixture_window(panel, "zai-coding", "5h")["resets_at"]
                stamp = may.locator(".ins-qw-reset time")
                check((await stamp.get_attribute("datetime")).startswith(resets[:19]),
                      f"the reset instant is not the wire's: {await stamp.get_attribute('datetime')} vs {resets}")
                check(await stamp.get_attribute("title") == datetime.fromisoformat(resets).astimezone(TZ).strftime("%b %-d, %Y %H:%M"),
                      f"the accessible precise timestamp is wrong: {await stamp.get_attribute('title')}")
                may_flat = may_text.replace("\n", " ")
                check(f"Resets {clock(datetime.fromisoformat(resets))}" in may_flat, f"the reset is not in local time: {may_flat!r}")
                check(f"May fill {clock(datetime.fromisoformat(forecast_fixture(panel.now)['forecast'][0]['projected_full_at']))}" in may_flat,
                      f"the fill time is not the projection's, in local time: {may_flat!r}")
                near = (await quota_row(page, "88%").inner_text()).replace("\n", " ")
                check("Near limit" in near and "Z.ai" in near and "zai-gone" not in near, f"the near-limit window: {near!r}")
                rolling = (await quota_row(page, "31%").inner_text()).replace("\n", " ")
                check("Rolling window" in rolling and not re.search(r"Resets \w|May fill|No estimate", rolling), f"a rolling window grew an estimate: {rolling!r}")
                unknown = (await quota_row(page, "64%").inner_text()).replace("\n", " ")
                check("Window timing unavailable" in unknown and not re.search(r"Resets \w|No estimate", unknown), f"an unknown window: {unknown!r}")
                stale = (await quota_row(page, "Quota reading is stale").inner_text()).replace("\n", " ")
                check("100%" in stale and "Full now" not in stale, f"a stale hundred claims to be full: {stale!r}")
                check("Forecast unavailable" not in " ".join(await sec(page, "Plan limits").locator("li.ins-qw").all_inner_texts()),
                      "a forecast that loaded is called unavailable")
                # progress and risk are said in text, not only in color: a
                # window at 70% or more, or one that cannot vouch for itself,
                # carries a status in words
                rows = sec(page, "Plan limits").locator("li.ins-qw")
                statuses = await rows.evaluate_all(
                    "els => els.map(e => ({ pct: parseInt(e.querySelector('.ins-qw-pct').textContent), status: e.querySelector('.ins-qw-outlook').textContent.trim() }))")
                for r in statuses:
                    check(r["pct"] < 70 or r["status"] in ("May fill", "Full now", "Near limit") or r["status"] != "",
                          f"a window at {r['pct']}% has no status in words: {r}")
                    check(not r["status"].startswith("May fill") or r["pct"] < 100, f"a full window is said to fill: {r}")
                meta = await sec(page, "Plan limits").locator(".ins-sec-meta").inner_text()
                check(meta.startswith("Last 30 days") and re.search(r"read (just now|\d+s ago|\dm ago)", meta), f"the plan meta: {meta!r}")
            await step("each plan window says its state in words: Full now, May fill with the wire's own reset instant, Near limit, Rolling window, "
                       "Window timing unavailable, and a stale reading that claims nothing; the history is labelled Last 30 days with its age",
                       quota_states)

            async def tones():
                full = await quota_row(page, "Grok Heavy").locator(".ins-qw-outlook").evaluate("e => getComputedStyle(e).color")
                may = await quota_row(page, "Coding plan", "5-hour window").locator(".ins-qw-outlook").evaluate("e => getComputedStyle(e).color")
                recovers = await quota_row(page, "61%").locator(".ins-qw-outlook").evaluate("e => getComputedStyle(e).color")
                check(full != may and full != recovers, f"full, may-fill and resets-before-full share a color: {full} {may} {recovers}")
            await step("an urgent status carries its tone: full, may fill and a window that recovers first are three different colors", tones)

            async def quota_detail():
                row = quota_row(page, "Coding plan", "5-hour window")
                button = row.locator("button.ins-qw-row")
                await tap(page, button)
                await expect(button).to_have_attribute("aria-expanded", "true")
                detail = (await row.locator(".ins-qw-detail").inner_text()).replace("\n", " ")
                check(re.search(r"58 checks since \w{3} \d{1,2} \d\d:\d\d, the latest (just now|\d+s ago|\dm ago)\.", detail),
                      f"the checks line: {detail[:200]!r}")
                check("Rising 12% an hour" in detail or "Rising 12.4% an hour" in detail, f"the rate is missing: {detail!r}")
                check("At this rate it fills before it resets." in detail, "the estimate is not explained")
                check("High confidence, from 58 samples." in detail, "the confidence and sample count are missing")
                check("a cycle is the time between two quota resets" in detail, "a cycle is not explained")
                # six cycles with traffic stand; four idle ones wait under their own fold
                check(await row.locator(".ins-cy").count() == 6, f"cycles with traffic on the first view: {await row.locator('.ins-cy').count()}")
                check(await row.locator(".ins-cy").filter(has_text="0 requests").count() == 0, "an idle cycle is not folded away")
                idle = row.get_by_role("button", name="Show idle cycles (4)", exact=True)
                await tap(page, idle)
                await expect(row.locator(".ins-cy")).to_have_count(10)
                check(await row.locator(".ins-cy").filter(has_text="0 requests · 0 in · 0 out").count() == 4, "the idle cycles did not show")
                # one cycle says its span, its peak and the traffic inside it, cancels included
                first = (await row.locator(".ins-cy").first.inner_text()).replace("\n", " ")
                # a span inside one day reads "Dec 6 · 16:29 → 21:29"; across days it names both
                check(re.search(r"(\w{3} \d{1,2} · [\d:]+ → [\d:]+|\w{3} \d{1,2} [\d:]+ → \w{3} \d{1,2} [\d:]+) \d+% peak [\d,]+ requests( \(\d+ cancelled\))? · [\d.]+[kMB]? in · [\d.]+[kMB]? out", first),
                      f"a cycle must say what it delivered: {first!r}")
                await tap(page, button)
                await expect(button).to_have_attribute("aria-expanded", "false")
                await expect(row.locator(".ins-qw-detail")).to_have_count(0)
                # a low-confidence projection stays in the detail
                low = quota_row(page, "58%")
                check("No estimate" in await low.inner_text(), "a low-confidence projection leads its row")
                await tap(page, low.locator("button.ins-qw-row"))
                low_text = await low.locator(".ins-qw-detail").inner_text()
                check("Low confidence" in low_text and "from 3 samples" in low_text and re.search(r"it may fill \w{3} \d\d:\d\d", low_text),
                      f"the low-confidence estimate: {low_text!r}")
                await tap(page, low.locator("button.ins-qw-row"))
            await step("a row opens on its evidence: checks and when the latest landed, what the estimate rests on, and its cycles; "
                       "idle cycles fold away, a low-confidence projection appears only here, with its sample count",
                       quota_detail)

            async def changes():
                plans = sec(page, "Plan limits")
                toggle = plans.get_by_role("button", name="Show changes (8)", exact=True)
                await tap(page, toggle)
                # the control keeps its verb honest: what is open can be hidden
                await expect(plans.get_by_role("button", name="Hide changes (8)", exact=True)).to_have_attribute("aria-expanded", "true")
                toggle = plans.get_by_role("button", name="Hide changes (8)", exact=True)
                rows = plans.locator(".ins-ev")
                await expect(rows).to_have_count(2)
                check("Monthly added" in await rows.nth(0).inner_text(), "changes are not newest first")
                # the window is said once: by the change, not again beneath it
                check("OpenCode Plus" in await rows.nth(0).inner_text() and "· Monthly" not in await rows.nth(0).inner_text(),
                      f"the change's window is printed twice: {await rows.nth(0).inner_text()!r}")
                await tap(page, plans.get_by_role("button", name="Show 6 more changes", exact=True))
                await expect(rows).to_have_count(8)
                texts = " ".join([(await r.inner_text()).replace("\n", " ") for r in await rows.all()])
                for piece in ("renamed Weekly → Weekly Plus", "5-hour window removed", "length 1h → 5h"):
                    check(piece in texts, f"{piece!r} is missing from the changes")
                # a length change has no name of its own: its window rides the line under it
                length_change = rows.filter(has_text="length 1h → 5h")
                check("OpenCode Plus · Rolling" in (await length_change.inner_text()).replace("\n", " "), "a length change lost its window")
                check("zai-old" not in texts and "zai-spare" not in texts, "an internal account id reached the page")
                # one disclosure, and it closes
                await tap(page, plans.get_by_role("button", name="Hide changes (8)", exact=True))
                await expect(rows).to_have_count(0)
            await step("the changes sit in one disclosure at the foot: two on the first view, the rest one press away, newest first, "
                       "each window named once, never an account id", changes)

            async def history_states():
                base = plan_limits_fixture(datetime.now(UTC))
                gone = {k: v for k, v in base.items() if k != "cycles"}
                panel.override("GET", PLAN, gone)
                await goto_view(page, url, "/#/insights", "Insights")
                await wait_reads(page)
                await tap(page, quota_row(page, "Coding plan", "5-hour window").locator("button.ins-qw-row"))
                await expect(quota_row(page, "Coding plan").get_by_text("Cycle history unavailable.", exact=True)).to_be_visible()
                check("96%" in await quota_row(page, "Coding plan", "5-hour window").inner_text(), "a missing history took the current quota with it")
                # one cycle more than the first view holds: the count is singular
                single = dict(base)
                own = [c for c in base["cycles"] if c["account_id"] == "zai-coding" and c["requests"] > 0]
                extra = dict(own[0], start_ts=own[-1]["start_ts"], end_ts=own[-1]["end_ts"])
                single["cycles"] = own + [extra]
                panel.override("GET", PLAN, single)
                await goto_view(page, url, "/#/insights", "Insights")
                await wait_reads(page)
                row = quota_row(page, "Coding plan", "5-hour window")
                await tap(page, row.locator("button.ins-qw-row"))
                more = row.get_by_role("button", name="Show 1 more cycle", exact=True)
                await expect(more).to_be_visible()
                await tap(page, more)
                await expect(row.locator(".ins-cy")).to_have_count(7)
                await expect(row.get_by_role("button", name=re.compile(r"more cycle"))).to_have_count(0)
                panel.remove("GET", PLAN)
                await goto_view(page, url, "/#/insights", "Insights")
                await wait_reads(page)
            await step("missing history reads Cycle history unavailable and leaves the quota standing; one more cycle reads 1 more cycle",
                       history_states)

            # ---------- streaming quality ----------
            async def stream_rank():
                streams = sec(page, "Streaming quality")
                rows = streams.locator("li.ins-sr:not(.ins-sr--few)")
                texts = [(await r.inner_text()).replace("\n", " ") for r in await rows.all()]
                check([re.match(r"\S+", t).group(0) for t in texts] == [
                    "deepseek-v4.1-flash", "glm-5.4", "gpt-6.2-sol", "grok-4.7", "tinygrad/zai-org/GLM-5.3-Flash", "glm-5.3-flash"],
                    f"rows are not ranked by stalled share: {texts}")
                check("11% · 21 of 187" in texts[0] and "1,841 ms · 38 pauses" in texts[0] and "22.5 tok/s · 120 samples" in texts[0],
                      f"the lead row's evidence: {texts[0]!r}")
                check("2.5% · 1 of 40" in texts[1] and "2.3% · 9 of 396" in texts[2] and "2.1% · 2 of 96" in texts[3],
                      f"the share, then the count, orders the rows: {texts[1:4]}")
                check("0% · 0 of 230" in texts[-1] and "0 pauses" in texts[-1], f"a clean row: {texts[-1]!r}")
                # no bar for a speed or a gap anywhere in the section
                check(await streams.locator(".gapbar, .rk-track, .pctbar").count() == 0, "a speed or a gap is drawn as a bar")
                # the same model name on two providers: two rows, each with its provider's name
                check("tinygrad/zai-org/GLM-5.3-Flash Tinygrad" in texts[4] and "glm-5.3-flash Z.ai" in texts[5], f"the alias rows: {texts[4:]}")
                # the id is the id, in every layout
                check(not any(t.startswith(("5.4 ", "4.1 FLASH", "5.3 FLASH")) for t in texts), f"a model id was shortened to its tail: {texts}")
            await step("streaming rows rank by the share of replies that stalled with the counts beside each figure, on one line per "
                       "provider/model series, with no bar; the same model on two providers stays two rows, each under its provider's name",
                       stream_rank)

            async def few_measurements():
                streams = sec(page, "Streaming quality")
                check(await streams.locator(".ins-sr--few").count() == 0, "the small rows are not folded")
                await tap(page, streams.get_by_role("button", name="Show 3 models with few measurements", exact=True))
                await expect(streams.get_by_role("button", name="Hide 3 models with few measurements", exact=True)).to_have_attribute("aria-expanded", "true")
                few = [(await r.inner_text()).replace("\n", " ") for r in await streams.locator("li.ins-sr--few").all()]
                check("0 ms" in few[1] and "No gap measured" not in few[1], f"a measured zero must print 0 ms: {few[1]!r}")
                check("No gap measured" in few[2], f"an absent gap must say so: {few[2]!r}")
                check("Not enough speed measurements" in few[0], f"a speed under the sample floor: {few[0]!r}")
                check(not any("%" in f.split("Longest pause")[0] for f in few), f"a small cohort was given a share: {few}")
                await tap(page, streams.get_by_role("button", name="Hide 3 models with few measurements", exact=True))
                await expect(streams.locator(".ins-sr--few")).to_have_count(0)
            await step("rows under the sample floor sit in Few measurements with their counts and no share; a measured zero prints 0 ms, "
                       "no measurement prints No gap measured, too few speed samples say so", few_measurements)

            async def nothing_ranked():
                await pick_range(page, "Last 24 hours")
                rows = [r for r in streams_fixture() if r["measured_streams"] < 20]
                panel.override("GET", STREAMS, streams_reply(rows))
                await pick_range(page, "Last 7 days")
                streams = sec(page, "Streaming quality")
                await expect(streams.get_by_text("No model has 20 measured replies in this range, so none is ranked.", exact=True)).to_be_visible()
                check(await streams.locator("li.ins-sr--few").count() == len(rows), "with nothing well-sampled the small rows are the section")
                panel.override("GET", STREAMS, streams_reply([]))
                await pick_range(page, "Last 24 hours")
                await expect(streams.get_by_text("No streamed replies in this range.", exact=True)).to_be_visible()
                panel.remove("GET", STREAMS)
                await pick_range(page, "Last 30 days")
                await pick_range(page, "Last 24 hours")
            await step("with nothing to rank the section says so: the small rows open when none is ranked, and no streamed replies reads as itself",
                       nothing_ranked)

            # ---------- tool usage ----------
            async def tool_board():
                tools = sec(page, "Tool usage")
                text = await tools.inner_text()
                check(re.search(r"Tool calls\s*\n?\s*1,484 calls", text) and re.search(r"Requests that used tools\s*\n?\s*396 requests", text),
                      f"the two totals: {text[:160]!r}")
                for absent in ("Distinct tool names", "Model/provider pairs"):
                    check(absent not in text, f"a total the engine does not vouch for is shown: {absent}")
                rows = tools.locator("li.ins-tl")
                check(await rows.count() == 6, f"the first view shows {await rows.count()} tools, not six")
                names = [(await r.locator(".ins-tl-name").inner_text()) for r in await rows.all()]
                check(names == ["read", "bash", "shell", "edit", "apply_patch", "grep"], f"the leaderboard is not the engine's order: {names}")
                first = (await rows.nth(0).inner_text()).replace("\n", " ")
                check("631 calls" in first and "322 requests" in first, f"calls and requests are not both shown: {first!r}")
                # every bar is a share of the leader's calls
                widths = [await r.locator(".ins-tl-track i").evaluate("e => e.getBoundingClientRect().width") for r in await rows.all()]
                shares = [w / widths[0] for w in widths]
                expect_shares = [631 / 631, 265 / 631, 230 / 631, 118 / 631, 110 / 631, 73 / 631]
                check(all(abs(a - b) < 0.02 for a, b in zip(shares, expect_shares)), f"the bars do not share one scale: {shares}")
                for absent in ("Reported tool names", "Some model tool lists are shortened.", "Some models are not listed in the breakdown.",
                               "20 most-used"):
                    check(absent not in text, f"coverage is claimed without the engine's flag: {absent}")
            await step("tool usage shows the two totals the engine vouches for and the top six tools in the engine's order, every bar on the "
                       "leader's scale, calls and requests on each row, and no coverage the engine did not flag", tool_board)

            async def tool_more_and_models():
                tools = sec(page, "Tool usage")
                await tap(page, tools.get_by_role("button", name="Show 4 more", exact=True))
                await expect(tools.locator("li.ins-tl")).to_have_count(10)
                await expect(tools.get_by_role("button", name="Show 4 more", exact=True)).to_have_count(0)
                by_model = tools.get_by_role("button", name="Show tools by model (5)", exact=True)
                check(await tools.locator(".ins-tm").count() == 0, "the model breakdown is not closed")
                await tap(page, by_model)
                await expect(tools.locator(".ins-tm")).to_have_count(5)
                glm = tools.locator(".ins-tm").filter(has_text="glm-5.3-flash")
                glm_text = (await glm.inner_text()).replace("\n", " ")
                check("804 calls · 190 requests" in glm_text and "read 412 calls · 190 requests" in glm_text, f"the model's counts: {glm_text!r}")
                check(await tools.locator(".ins-rows--models .rk-track, .ins-rows--models .pctbar").count() == 0, "a model's tools are drawn as bars")
                await expect(tools.locator(".ins-tm").filter(has_text="glm-5.4").get_by_text("No tool names recorded", exact=True)).to_be_visible()
                await tap(page, tools.get_by_role("button", name="Hide tools by model (5)", exact=True))
                await expect(tools.locator(".ins-tm")).to_have_count(0)
            await step("the leaderboard grows by a Show 4 more press and the model breakdown sits closed behind one disclosure, as plain counts",
                       tool_more_and_models)

            async def cap_flags():
                board = tools_fixture(datetime.now(UTC))
                board["tool_names_truncated"] = True
                board["models_truncated"] = True
                board["tools"][0]["tool_names_truncated"] = True
                panel.override("GET", TOOLS, tools_reply(board))
                await pick_range(page, "Last 24 hours")
                await pick_range(page, "Last 7 days")
                tools = sec(page, "Tool usage")
                for piece in ("Reported tool names", "Only the most-called tool names are listed.",
                              "Some model tool lists are shortened.", "Some models are not listed in the breakdown."):
                    await expect(tools.get_by_text(piece, exact=True)).to_be_visible()
                check("Top tools" not in await tools.inner_text(), "a partial leaderboard is called top tools")
                # tools were called, but no names were recorded
                blank = tools_fixture(datetime.now(UTC))
                blank["top_tools"] = []
                blank["tool_names_truncated"] = False
                panel.override("GET", TOOLS, tools_reply(blank))
                await pick_range(page, "Last 30 days")
                await expect(tools.get_by_text("Tools were called, but no tool names were recorded in this range.", exact=True)).to_be_visible()
                panel.remove("GET", TOOLS)
                await pick_range(page, "Last 24 hours")
            await step("coverage is the engine's word: a cut name list reads Reported tool names, a shortened model list and a cut model list each say so, "
                       "and calls without names say that too", cap_flags)

            # ---------- the range ----------
            async def range_change():
                before = hits_snapshot(panel, STREAMS, TOOLS, PLAN, FORECAST, ACCOUNTS)
                seven = {p: panel.hit_count("GET", p, "window=7d") for p in (STREAMS, TOOLS)}
                await pick_range(page, "Last 7 days")
                check(panel.hit_count("GET", STREAMS, "window=7d") == seven[STREAMS] + 1, f"streams was read {panel.hit_count('GET', STREAMS, 'window=7d') - seven[STREAMS]} times for one change")
                check(panel.hit_count("GET", STREAMS, "window=7d") >= 1 and panel.hit_count("GET", TOOLS, "window=7d") >= 1, "the traffic sections were not re-read")
                check(panel.hit_count("GET", PLAN) == before[PLAN], f"plan limits was re-read on a range change: {panel.hits[-6:]}")
                check(panel.hit_count("GET", FORECAST) == before[FORECAST], "the forecast was re-read on a range change")
                check(panel.hit_count("GET", ACCOUNTS) == before[ACCOUNTS], "accounts were re-read on a range change")
                line = (await view(page).locator(".ins-window").inner_text()).replace("\n", " ")
                check(line.startswith("Last 7 days"), f"the header still names the old range: {line!r}")
                m = re.search(r"Last 7 days\s*·?\s*" + WINDOW_LINE, line)
                check(m, f"the header does not state the applied window: {line!r}")
                check(span(m.group(1), m.group(2), datetime.now(TZ)) == timedelta(days=7), f"the applied bounds are not 7 days: {line!r}")
                await pick_range(page, "Last 30 days")
                check(panel.hit_count("GET", STREAMS, "window=30d") >= 1 and panel.hit_count("GET", TOOLS, "window=30d") >= 1, "a 30-day selection was not read")
                check((await view(page).locator(".ins-window").inner_text()).startswith("Last 30 days"), "the header does not say Last 30 days")
                await pick_range(page, "Last 24 hours")
            await step("a range change re-reads the two traffic sections for the new window and nothing else: plan limits, the forecast and "
                       "account labels stay; the header names the new range with the engine's bounds", range_change)

            async def custom_range():
                # a span of the last four days, picked from the calendar the
                # way a person picks it: a start day, then an end day
                async def turn_to(key):
                    """Bring a day into the calendar's view, month by month."""
                    day = page.locator(f".rcal-day[data-key='{key}']")
                    for _ in range(4):
                        if await day.count():
                            return
                        shown = await page.locator(".rcal-day[data-key]").evaluate_all("els => els.map(e => e.dataset.key)")
                        await tap(page, page.get_by_role("button", name="Next month" if key > max(shown) else "Previous month", exact=True))
                    check(await day.count(), f"the calendar never reaches {key}")

                await page.set_viewport_size({"width": 1440, "height": 900})
                await goto_view(page, url, "/#/insights", "Insights")
                await wait_reads(page)
                await tap(page, page.get_by_role("button", name="Time range", exact=True).locator("visible=true"))
                await settle(page)
                await tap(page, page.get_by_role("button", name=re.compile(r"^Custom range")).locator("visible=true"))
                await expect(page.get_by_role("group", name="Days")).to_be_visible()
                # the calendar offers exactly the horizon: nothing before the oldest day is selectable
                today = datetime.now(TZ)
                end_key = f"{today:%Y-%m-%d}"
                start_key = f"{today - timedelta(days=3):%Y-%m-%d}"
                oldest = f"{today - timedelta(days=29):%Y-%m-%d}"
                await turn_to(end_key)
                keys = await page.locator(".rcal-day").evaluate_all("els => els.map(e => [e.dataset.key, e.disabled])")
                check(min(k for k, off in keys if not off) >= oldest, f"the calendar offers a day older than the horizon: {keys[:3]}")
                check(all(off for k, off in keys if k < oldest), "a day before the horizon can be picked")
                await turn_to(start_key)
                await tap(page, page.locator(f".rcal-day[data-key='{start_key}']"))
                await turn_to(end_key)
                await tap(page, page.locator(f".rcal-day[data-key='{end_key}']"))
                await wait_reads(page)
                hits = [h for h in panel.hits if h.startswith(f"GET {STREAMS}?from=")]
                check(hits, f"the custom span did not go as both ends: {panel.hits[-4:]}")
                q = parse_qs(urlparse(hits[-1].split(" ")[1]).query)
                check(set(q) == {"from", "to"}, f"a custom read sent more than its ends: {q}")
                want_from = int((today - timedelta(days=3)).replace(hour=0, minute=0, second=0, microsecond=0).timestamp())
                check(int(q["from"][0]) == want_from, f"the span's start: {q['from']} vs {want_from}")
                check(abs(int(q["to"][0]) - datetime.now(TZ).timestamp()) < 120, f"the span's end is not the request: {q['to']}")
                check(int(q["from"][0]) >= int(datetime.now(TZ).timestamp()) - 30 * 86_400, "the span starts before the API's horizon")
                line = (await view(page).locator(".ins-window").inner_text()).replace("\n", " ")
                check(re.search(r"\w{3} \d{1,2} → \w{3} \d{1,2}", line), f"a custom range is not named by its days: {line!r}")
                await pick_range(page, "Last 24 hours")
                await page.set_viewport_size({"width": 390, "height": 844})
            await step("a custom span goes as both ends in seconds, inside the last 30 days, and is named by its days; the calendar offers no day older",
                       custom_range)

            async def own_selection():
                await pick_range(page, "Last 7 days")
                streams_reads = panel.hit_count("GET", STREAMS, "window=7d")
                await open_view(page, "Usage")
                options, calendar = await picker_options(page)
                expected = ["Today", "This week", "This month", "All time"] + ([] if calendar else ["Custom range"])
                check(options == expected and calendar == (page.viewport_size["width"] < 640), f"Usage's picker offers {options}")
                await pick_range(page, "This week", insights=False)
                await open_view(page, "Insights")
                # back inside the minute: the reading still answers, so it is not read again
                check(panel.hit_count("GET", STREAMS, "window=7d") == streams_reads, "a fresh reading was re-read on the way back")
                options, _ = await picker_options(page)
                check(options[:3] == ["Last 24 hours", "Last 7 days", "Last 30 days"], f"Insights' picker follows Usage's: {options}")
                line = (await view(page).locator(".ins-window").inner_text()).replace("\n", " ")
                check(line.startswith("Last 7 days"), f"Usage's range change moved Insights: {line!r}")
                await open_view(page, "Usage")
                options, _ = await picker_options(page)
                check(options[:3] == ["Today", "This week", "This month"], f"Usage's picker follows Insights': {options}")
                await open_view(page, "Insights")
                await pick_range(page, "Last 24 hours")
            await step("Usage and Insights keep a selection each: a change on one never moves the other, each picker offers its own windows, "
                       "and a reading still inside its minute is not re-read on the way back", own_selection)

            # ---------- reads that are no longer wanted ----------
            def stall_unless(keep):
                """Hold the request open past any deadline, unless it carries `keep`."""
                import time as _time
                def _stall(q):
                    if keep in q:
                        return None
                    _time.sleep(45)
                    return None
                return _stall

            async def cancelled_rapid():
                panel.override("GET", STREAMS, stall_unless("window=24h"))
                aborted.clear()
                plan_reads = panel.hit_count("GET", PLAN)
                # three selections inside a second, each read still out
                await pick_range(page, "Last 7 days", settle_reads=False)
                await asyncio.sleep(0.15)
                await pick_range(page, "Last 30 days", settle_reads=False)
                await asyncio.sleep(0.15)
                await pick_range(page, "Last 24 hours", settle_reads=False)
                await wait_reads(page)
                await eventually(lambda: len([u for u, _f in aborted if "window=30d" in u]) > 0)
                urls = [u for u, _f in aborted]
                check(any("window=7d" in u for u in urls) and any("window=30d" in u for u in urls), f"the superseded reads were not cancelled: {urls}")
                check(all(re.search(r"/api/admin/insights/(streams|tools)\?window=(7d|30d)", u) for u in urls),
                      f"a read that was not a superseded traffic read was cancelled: {urls}")
                check(all("ERR_ABORTED" in (f or "") for _u, f in aborted), f"a read failed for another reason than its cancel: {aborted}")
                check((await view(page).locator(".ins-window").inner_text()).startswith("Last 24 hours"), "the page did not settle on the last selection")
                panel.remove("GET", STREAMS)
                check(panel.hit_count("GET", PLAN) == plan_reads, "a rapid selection change re-read plan limits")
            await step("a selection that changes before its read lands cancels that read: three quick selections leave the earlier streams reads aborted "
                       "and the page on the last one", cancelled_rapid)

            async def hidden_aborts():
                panel.override("GET", STREAMS, stall_unless("window=never"))
                aborted.clear()
                await pick_range(page, "Last 7 days", settle_reads=False)
                await asyncio.sleep(0.3)
                await open_view(page, "Usage")
                check(any("window=7d" in u for u, _f in aborted), f"hiding the view did not abort its read: {aborted}")
                count = {p: panel.hit_count("GET", p) for p in (STREAMS, TOOLS, PLAN, FORECAST, ACCOUNTS)}
                await asyncio.sleep(2.5)
                after = {p: panel.hit_count("GET", p) for p in count}
                check(count == after, f"Insights read while hidden: {count} → {after}")
                panel.remove("GET", STREAMS)
                await open_view(page, "Insights")
                await wait_reads(page)
            await step("a mounted but hidden Insights view aborts the read in flight and makes no request while it is hidden", hidden_aborts)

            # ---------- failures ----------
            async def one_section_fails():
                # nothing has arrived for one section: its card says so, once
                panel.fail("GET", STREAMS, "insights streams timed out; try a narrower window", status=504)
                await goto_view(page, url, "/#/insights", "Insights")
                streams = sec(page, "Streaming quality")
                failed = streams.locator("[data-failed]")
                await expect(failed).to_be_visible()
                text = await failed.inner_text()
                check("Couldn’t load streaming quality" in text, f"the failure does not name its section: {text!r}")
                check("insights streams timed out" in text, f"the engine's message is not shown: {text!r}")
                check(await streams.get_by_role("button", name="Retry", exact=True).count() == 1, "a section error must have exactly one retry")
                check(await streams.get_by_role("button", name="Read last 24 hours", exact=True).count() == 0,
                       "a 24-hour selection has nothing shorter to offer")
                check(await view(page).locator("[data-failed]").count() == 1, "one section's failure was repeated elsewhere")
                # the other data stays, whole
                await expect(quota_row(page, "Grok Heavy")).to_be_visible()
                await expect(sec(page, "Tool usage").locator("li.ins-tl").first).to_be_visible()
                check(await stuck_skeletons(page) == 0, "a failed read left a skeleton on screen")
                live = await page.locator("main p.sr-only[role=status]").inner_text()
                check(live == "Loaded. Couldn’t load streaming quality.", f"the announcement: {live!r}")
                panel.remove("GET", STREAMS)
                await tap(page, streams.get_by_role("button", name="Retry", exact=True))
                await expect(streams.locator("li.ins-sr").first).to_be_visible()
                await expect(streams.locator("[data-failed]")).to_have_count(0)
                told = await page.locator("main p.sr-only[role=status]").inner_text()
                check(told == "Insights loaded for the last 24 hours.", f"a retry that recovered is not announced: {told!r}")
            await step("one section's 504 on a first reading leaves every other section whole, says Couldn’t load with the engine's message, "
                       "offers one Retry there and nothing shorter on a 24-hour selection, and recovers on that Retry",
                       one_section_fails)

            async def read_last_day():
                # a section with nothing on screen, on a selection longer than a day: the shorter read is the second way back
                panel.fail("GET", TOOLS, "insights tools timed out", status=504)
                await goto_view(page, url, "/#/insights", "Insights")
                tools = sec(page, "Tool usage")
                await expect(tools.locator("[data-failed]")).to_be_visible()
                await pick_range(page, "Last 30 days")
                await expect(tools.locator("[data-failed]")).to_be_visible()
                shorter = tools.get_by_role("button", name="Read last 24 hours", exact=True)
                await expect(shorter).to_be_visible()
                before = hits_snapshot(panel, PLAN, FORECAST)
                day = {p: panel.hit_count("GET", p, "window=24h") for p in (STREAMS, TOOLS)}
                await tap(page, shorter)
                await wait_reads(page)
                check(panel.hit_count("GET", STREAMS, "window=24h") == day[STREAMS] + 1, f"streams was not re-read once for 24h: {panel.hits[-6:]}")
                check(panel.hit_count("GET", TOOLS, "window=24h") == day[TOOLS] + 1, f"the tools were not re-read once for 24h: {panel.hits[-6:]}")
                check(panel.hit_count("GET", PLAN) == before[PLAN] and panel.hit_count("GET", FORECAST) == before[FORECAST],
                      "Read last 24 hours re-read a read the range does not change")
                check((await view(page).locator(".ins-window").inner_text()).startswith("Last 24 hours"), "the selection did not move")
                # the read was made and refused again: the card stays, honest, and offers nothing shorter now
                check("insights tools timed out" in await tools.locator("[data-failed]").inner_text(), "a refused read was hidden")
                await expect(tools.get_by_role("button", name="Read last 24 hours", exact=True)).to_have_count(0)
                panel.remove("GET", TOOLS)
                await tap(page, tools.get_by_role("button", name="Retry", exact=True))
                await expect(tools.locator("li.ins-tl").first).to_be_visible()
            await step("Read last 24 hours moves the selection itself: both traffic sections re-read for the window, plan limits and the forecast do not, "
                       "and a read that is refused again stays a failure", read_last_day)

            async def keeps_last_reading():
                # the 24-hour reading is on screen; the week's streams read fails
                await pick_range(page, "Last 24 hours")
                panel.fail("GET", STREAMS, "streams unavailable", status=503)
                day_reads = panel.hit_count("GET", STREAMS, "window=24h")
                week_reads = panel.hit_count("GET", STREAMS, "window=7d")
                await pick_range(page, "Last 7 days")
                streams = sec(page, "Streaming quality")
                await expect(streams.locator("[data-failed]")).to_have_count(0)
                await expect(streams.get_by_role("button", name="Retry", exact=True)).to_be_visible()
                text = (await streams.inner_text()).replace("\n", " ")
                check(re.search(r"Showing last reading", text), f"the old reading is not marked: {text[:200]!r}")
                check(re.search(r"Couldn’t load the last 7 days\. Showing the last 24 hours, from (just now|\d+s ago|\dm ago)\.", text),
                      f"the old reading's range and age are not stated: {text[:260]!r}")
                # the old rows are still there, under the old range's name
                check("deepseek-v4.1-flash" in text, "the last good reading was replaced")
                check(await stuck_skeletons(page) == 0, "a failed refresh drew a skeleton over good data")
                # the header describes the window that is on screen (the tools answered for the week)
                await expect(view(page).locator(".ins-window-label")).to_have_text("Last 7 days")
                # and the summary does not pass the old reading's stall figure off as the week's
                findings = await view(page).locator(".ins-summary .ins-finding").all_inner_texts()
                check(len(findings) == 1 and "stalled" not in findings[0],
                      f"the summary speaks for a reading that is not the selection's: {findings}")
                # no retry happened on its own: the page looks round every
                # ten seconds, so a whole look-round passes before this is said
                await asyncio.sleep(10.5)
                check(panel.hit_count("GET", STREAMS, "window=7d") == week_reads + 1, f"the failed read was repeated on its own: {panel.hits[-8:]}")
                check(panel.hit_count("GET", STREAMS, "window=24h") == day_reads, "the old selection was read again")
                panel.remove("GET", STREAMS)
                await tap(page, streams.get_by_role("button", name="Retry", exact=True))
                await wait_reads(page)
                await expect(streams.get_by_text("Showing last reading")).to_have_count(0)
                await expect(streams.locator(".ins-stale")).to_have_count(0)
                await expect(streams.locator("li.ins-sr").first).to_be_visible()
                await pick_range(page, "Last 24 hours")
            await step("a failed read for a new selection keeps the last good reading on screen under its own range and age, offers the Retry "
                       "there, and is not repeated on its own; the Retry replaces it", keeps_last_reading)

            async def updating_keeps_rows():
                panel.slow("GET", STREAMS, 2.5)
                await pick_range(page, "Last 30 days", settle_reads=False)
                streams = sec(page, "Streaming quality")
                await expect(streams.locator(".ins-sec-meta")).to_have_text(re.compile(r"Updating\."))
                check(await streams.locator("li.ins-sr").count() > 0, "the rows vanished while updating")
                check(await stuck_skeletons(page) == 0, "a refresh drew a skeleton over good data")
                await wait_reads(page, timeout=15_000)
                await expect(streams.locator(".ins-sec-meta")).to_have_text("")
                panel.remove("GET", STREAMS)
                await pick_range(page, "Last 24 hours")
            await step("a slow refresh keeps the rows on screen and says Updating; no skeleton replaces good data", updating_keeps_rows)

            async def accounts_dont_gate():
                panel.slow("GET", ACCOUNTS, 3)
                await goto_view(page, url, "/#/insights", "Insights")
                plans = sec(page, "Plan limits")
                await expect(plans.locator("li.ins-qw").first).to_be_visible(timeout=6000)
                early = await plans.inner_text()
                check("Grok" in early and "Z.ai" in early, f"the rows did not render under their provider names: {early[:200]!r}")
                check("Coding plan" not in early and "Grok Heavy" not in early, "account labels were awaited")
                await expect(quota_row(page, "Grok Heavy")).to_be_visible(timeout=9000)
                panel.remove("GET", ACCOUNTS)
                # a failed name read is only missing names
                panel.fail("GET", ACCOUNTS, "accounts unavailable")
                await goto_view(page, url, "/#/insights", "Insights")
                await wait_reads(page)
                text = await view(page).inner_text()
                check("Grok" in text and "accounts unavailable" not in text, "a failed name read reached the page")
                cards = await view(page).locator("[data-failed]").all_inner_texts()
                check(not cards, f"a failed name read became an error: {cards}")
                panel.remove("GET", ACCOUNTS)
            await step("plan windows render at once under their provider names and take their account labels when those arrive; "
                       "a failed or slow name read gates nothing and shows no error", accounts_dont_gate)

            async def forecast_fails():
                panel.fail("GET", FORECAST, "forecast unavailable")
                await goto_view(page, url, "/#/insights", "Insights")
                await wait_reads(page)
                plans = sec(page, "Plan limits")
                await expect(plans.locator("li.ins-qw")).to_have_count(12)
                text = (await plans.inner_text()).replace("\n", " ")
                check("Forecast unavailable" in text, "the forecast's failure is not explained on the rows")
                check("May fill" not in text and "Resets before full" not in text, "a failed forecast left verdicts behind")
                check("Fill times are estimates" not in text, "the estimate note shows with nothing estimated")
                check("100%" in text and "Full now" in text and re.search(r"Resets \w{3} \d\d:\d\d", text), "the percent and reset did not survive")
                check(await plans.locator("[data-failed]").count() == 0, "a failed forecast became an error card")
                panel.remove("GET", FORECAST)
                await goto_view(page, url, "/#/insights", "Insights")
                await wait_reads(page)
                await expect(plans.get_by_text(re.compile(r"^May fill"))).to_be_visible()
                await expect(plans.get_by_text("Fill times are estimates: each window's use since its cycle began, over the last 48 hours of checks.", exact=True)
                             ).to_be_visible()
            await step("a failed forecast leaves every percent and reset on screen, says Forecast unavailable where a verdict would be, "
                       "adds no note and no error, and the verdicts return on the next good read", forecast_fails)

            async def outage():
                for path in (STREAMS, TOOLS, PLAN):
                    panel.fail("GET", path, "the store is closed", status=503)
                await goto_view(page, url, "/#/insights", "Insights")
                await expect(view(page).locator(".ins-outage")).to_be_visible()
                failed = await view(page).locator("[data-failed]").all_inner_texts()
                check(len(failed) == 1, f"a common outage is shown {len(failed)} times")
                check("Couldn’t load Insights" in failed[0] and "the store is closed" in failed[0], f"the outage: {failed[0]!r}")
                check(await view(page).get_by_role("button", name="Retry", exact=True).count() == 1, "an outage must have one retry")
                check(await view(page).get_by_role("button", name="Read last 24 hours", exact=True).count() == 0,
                       "a 24-hour selection offers nothing shorter")
                for title in ("Plan limits", "Streaming quality", "Tool usage"):
                    await expect(sec(page, title)).to_be_visible()
                check(await stuck_skeletons(page) == 0, "the outage left a skeleton on screen")
                check((await view(page).locator(".ins-summary").count()) == 0, "the summary guessed through an outage")
                # the headings stay; a gloss would describe what is not there
                check((await view(page).locator(".ins-gloss").count()) == 0, "an outage kept a section's gloss")
                live = await page.locator("main p.sr-only[role=status]").inner_text()
                check(live == "Couldn’t load Insights.", f"the announcement: {live!r}")
                # on a longer selection the same outage offers the shorter read
                await pick_range(page, "Last 7 days")
                await expect(view(page).get_by_role("button", name="Read last 24 hours", exact=True)).to_be_visible()
                for path in (STREAMS, TOOLS, PLAN):
                    panel.remove("GET", path)
                await tap(page, view(page).get_by_role("button", name="Retry", exact=True))
                await wait_reads(page)
                await expect(view(page).locator(".ins-outage")).to_have_count(0)
                await expect(quota_row(page, "Grok Heavy")).to_be_visible()
                await pick_range(page, "Last 24 hours")
            await step("when every section fails at first a common outage is one failure with one Retry (and Read last 24 hours on a longer "
                       "selection), the section headings stay, the summary says nothing, and Retry recovers", outage)

            # ---------- nothing to show ----------
            async def empty_states():
                panel.override("GET", STREAMS, streams_reply([]))
                panel.override("GET", TOOLS, tools_reply({"totals": {"requests": 0, "calls": 0}, "top_tools": [], "tool_names_truncated": False,
                                                           "tools": [], "models_truncated": False}))
                panel.override("GET", PLAN, {"from": "", "to": "", "as_of": "", "server_ms": 0, "windows": [], "cycles": [], "events": [],
                                             "cycles_truncated": False})
                panel.override("GET", FORECAST, {"from": "", "to": "", "forecast": []})
                await goto_view(page, url, "/#/insights", "Insights")
                await wait_reads(page)
                text = await view(page).inner_text()
                for piece in ("No streamed replies in this range.", "No tool calls in this range.",
                              "No quota readings in the last 30 days. Accounts report quota after their first check."):
                    check(piece in text, f"empty state missing: {piece!r}")
                for leak in ("NaN", "undefined", "null", "Infinity"):
                    check(not re.search(rf"\b{leak}\b", text), f"an empty reply leaked {leak}: {text[:300]!r}")
                check(await view(page).locator(".ins-summary").count() == 0, "the summary guessed through empty sections")
                check(await view(page).locator("[data-failed]").count() == 0, "an empty reply became an error")
                check(await overflow(page) <= 0, "the empty page overflows")
                await page.screenshot(path=str(OUT / "tracking-insights-empty-390.png"), full_page=True)
                for path in (STREAMS, TOOLS, PLAN, FORECAST):
                    panel.remove("GET", path)
                await goto_view(page, url, "/#/insights", "Insights")
                await wait_reads(page)
            await step("empty sections say so in their own words and show no figure, no NaN, no error and no summary", empty_states)

            # ---------- layout ----------
            async def layout():
                for width, height in WIDTHS:
                    await page.set_viewport_size({"width": width, "height": height})
                    await goto_view(page, url, "/#/insights", "Insights")
                    await wait_reads(page)
                    await expect(quota_row(page, "Coding plan", "5-hour window")).to_be_visible()
                    over = await overflow(page)
                    check(over <= 0, f"Insights overflows by {over}px at {width}px")
                    # the first urgent window, with its status, is inside the first viewport
                    box = await quota_row(page, "Grok Heavy").bounding_box()
                    status = await quota_row(page, "Grok Heavy").locator(".ins-qw-outlook").bounding_box()
                    check(box["y"] >= 0 and box["y"] + box["height"] <= height, f"the first quota row is not whole in the first viewport at {width}px: {box}")
                    check(status and status["y"] + status["height"] <= height, f"the first quota status is below the fold at {width}px")
                    # the view's name is the bar's title; the reading line leads the page under it
                    title = await page.locator(".topbar .view-title").bounding_box()
                    check(title and title["y"] + title["height"] <= (await view(page).locator(".ins-window").bounding_box())["y"] < box["y"],
                          "the title and the window do not lead the page")
                    clipped = await view(page).evaluate(CLIPPED)
                    check(not clipped, f"text is clipped at {width}px: {clipped}")
                    # no text under 12px, and every text 4.5:1 against its surface
                    audit = await view(page).evaluate(TEXT_AUDIT)
                    small = [(t["text"], t["size"]) for t in audit if t["size"] < 12]
                    check(not small, f"text under 12px at {width}px: {small}")
                    faint = [(t["text"], t["ratio"], t["color"], t["bg"]) for t in audit if t["ratio"] < 4.5]
                    check(not faint, f"text under 4.5:1 at {width}px: {faint}")
                    graphics = await view(page).evaluate(GRAPHIC_AUDIT)
                    faint_g = [g for g in graphics if g["ratio"] < 3]
                    check(not faint_g, f"graphics under 3:1 at {width}px: {faint_g}")
                    check(len(graphics) >= 10, f"too few graphics measured at {width}px: {len(graphics)}")
                    if width < 640:
                        small_targets = await view(page).locator("button:visible").evaluate_all(SMALL_TARGETS)
                        check(not small_targets, f"controls under 44px at {width}px: {small_targets}")
                    elif width < 880:
                        # a small tablet reads each window top down (the rail takes
                        # 64px and the view 56 more; the seven plan columns need 750):
                        # every row keeps the one-line block it has on a phone
                        heights = await sec(page, "Plan limits").locator("li.ins-qw .ins-qw-row").evaluate_all(
                            "els => els.map(e => Math.round(e.getBoundingClientRect().height))")
                        check(min(heights) >= 44, f"a plan window row is under 44px at {width}px: {heights}")
                    else:
                        # aligned columns: every row's window, reset and outlook start at the same x
                        for cls in (".ins-qw-window", ".ins-qw-reset", ".ins-qw-outlook", ".ins-qw-pct"):
                            xs = await sec(page, "Plan limits").locator(f"li.ins-qw {cls}").evaluate_all(
                                "els => els.map(e => Math.round(e.getBoundingClientRect().left))")
                            check(len(set(xs)) == 1, f"{cls} is not one column at {width}px: {sorted(set(xs))}")
                        # a stream row keeps its model, provider and numbers on one line
                        heights = await sec(page, "Streaming quality").locator("li.ins-sr:not(.ins-sr--few) .ins-sr-fig").evaluate_all(
                            "els => els.map(e => Math.round(e.getBoundingClientRect().height))")
                        check(max(heights) <= 20, f"a stream figure wraps on a wide view at {width}px: {heights}")
                        # the row is one line wherever the id fits; a long
                        # id (a namespaced alias) wraps inside its own cell
                        rows_y = await sec(page, "Streaming quality").locator("li.ins-sr:not(.ins-sr--few)").evaluate_all(
                            "els => els.map(e => Math.round(e.getBoundingClientRect().height))")
                        id_lines = await sec(page, "Streaming quality").locator("li.ins-sr:not(.ins-sr--few) .ins-model-id").evaluate_all(
                            "els => Math.max(...els.map(e => Math.round(e.getBoundingClientRect().height / 20)))")
                        check(max(rows_y) <= 16 + 20 * id_lines + 2, f"a stream row is taller than its id needs at {width}px: {rows_y} ({id_lines} id lines)")
                        if width >= 1000:
                            check(id_lines == 1 and max(rows_y) <= 40, f"a stream row is not one line on a wide view: {rows_y}")
                    await page.screenshot(path=str(OUT / f"tracking-insights-{width}.png"), full_page=True)
                await page.set_viewport_size({"width": 390, "height": 844})
            await step("at 360, 390, 768 and 1440: no overflow, the first urgent window and its status whole in the first viewport under the title "
                       "and window, no clipped text, no text under 12px, text at 4.5:1 and graphics at 3:1 from computed styles, 44px targets on a "
                       "phone, aligned columns and one-line stream rows on a desk", layout)

            async def ids_at_phone():
                for width in (360, 390):
                    await page.set_viewport_size({"width": width, "height": 800})
                    await page.wait_for_timeout(400)
                    ids = await sec(page, "Streaming quality").locator("li.ins-sr:not(.ins-sr--few) .ins-model-id").evaluate_all(
                        "els => els.filter(e => e.getBoundingClientRect().width > 0).map(e => e.textContent)")
                    check(ids[:2] == ["deepseek-v4.1-flash", "glm-5.4"] and "tinygrad/zai-org/GLM-5.3-Flash" in ids,
                          f"the ids are not themselves at {width}px: {ids}")
                    await page.screenshot(path=str(OUT / f"tracking-insights-ids-{width}.png"))
                await page.set_viewport_size({"width": 390, "height": 844})
            await step("a model id is the id in every layout: the whole id on a phone, with its family, never a tail code", ids_at_phone)

            async def keyboard():
                await page.set_viewport_size({"width": 1440, "height": 900})
                await goto_view(page, url, "/#/insights", "Insights")
                await wait_reads(page)
                row = quota_row(page, "Grok Heavy").locator("button.ins-qw-row")
                await row.focus()
                await page.keyboard.press("Enter")
                await expect(row).to_have_attribute("aria-expanded", "true")
                await expect(quota_row(page, "Grok Heavy").locator(".ins-qw-detail")).to_be_visible()
                check(await row.evaluate("e => document.activeElement === e"), "opening a row moved the focus")
                await page.keyboard.press("Space")
                await expect(row).to_have_attribute("aria-expanded", "false")
                # the ring is the page's own, and visible
                ring = await row.evaluate("e => { const s = getComputedStyle(e); return [s.outlineStyle, s.outlineWidth]; }")
                check(ring[0] != "none", f"a focused row shows no focus ring: {ring}")
                toggle = sec(page, "Plan limits").get_by_role("button", name="Show changes (8)", exact=True)
                await toggle.focus()
                await page.keyboard.press("Enter")
                await expect(sec(page, "Plan limits").locator(".ins-ev")).to_have_count(2)
                await page.keyboard.press("Enter")
                await expect(sec(page, "Plan limits").locator(".ins-ev")).to_have_count(0)
                # the range control from the keyboard: Enter opens, arrows walk, Enter picks
                trigger = page.get_by_role("button", name="Time range", exact=True).locator("visible=true")
                await trigger.focus()
                await page.keyboard.press("Enter")
                card = page.get_by_role("dialog", name="Time range").locator("visible=true")
                await expect(card).to_be_visible()
                await page.keyboard.press("ArrowDown")
                await page.keyboard.press("Enter")
                await wait_reads(page)
                check((await view(page).locator(".ins-window").inner_text()).startswith("Last 7 days"), "the keyboard pick did not change the range")
                await pick_range(page, "Last 24 hours")
                await page.set_viewport_size({"width": 390, "height": 844})
            await step("by keyboard: a row opens and closes on Enter and Space with the focus kept and a visible ring, a disclosure toggles, "
                       "and the range control picks with arrows and Enter", keyboard)

            async def reduced_motion():
                await page.emulate_media(reduced_motion="reduce")
                await goto_view(page, url, "/#/insights", "Insights")
                await wait_reads(page)
                await settle(page)
                running = await page.evaluate("document.getAnimations().filter(a => a.playState === 'running' && (!a.timeline || a.timeline === document.timeline)).length")
                check(running == 0, f"{running} animations run under reduced motion")
                row = quota_row(page, "Coding plan", "5-hour window").locator("button.ins-qw-row")
                await tap(page, row)
                await expect(row).to_have_attribute("aria-expanded", "true")
                running = await page.evaluate("document.getAnimations().filter(a => a.playState === 'running' && (!a.timeline || a.timeline === document.timeline)).length")
                check(running == 0, f"opening a row started {running} animations under reduced motion")
                chev = await row.locator(".ins-chev").evaluate("e => getComputedStyle(e).transitionDuration")
                check(all(float(t.strip().rstrip("s")) < 0.01 for t in chev.split(",")), f"a chevron still transitions under reduced motion: {chev}")
                await page.screenshot(path=str(OUT / "tracking-insights-reduced-motion-390.png"))
                await page.emulate_media(reduced_motion=None)
                # without the preference, nothing on the page animates on its own
                await goto_view(page, url, "/#/insights", "Insights")
                await wait_reads(page)
                await settle(page)
                running = await page.evaluate("document.getAnimations().filter(a => a.playState === 'running' && (!a.timeline || a.timeline === document.timeline)).map(a => String(a.effect && a.effect.target && a.effect.target.className))")
                check(len(running) == 0, f"something animates on its own: {running}")
            await step("reduced motion renders the final state: nothing runs on load or on a press; without the preference nothing animates on its own",
                       reduced_motion)

            async def shell():
                await open_view(page, "Settings")
                await expect(page.locator("main h1:visible").first).to_have_text("Settings")
                await open_view(page, "Live")
                await expect(page.locator("main h1:visible").first).to_have_text("Live")
                await open_view(page, "Insights")
                names = await page.locator("nav[aria-label='Views'] button:visible").all_inner_texts()
                check(names == ["Usage", "Insights", "Settings", "Live"], f"the navigation reads {names}")
            await step("Settings and Live still open from the navigation, which lists the four views", shell)

            await phone.close()

            # ---------- a late reply, from a fetch that ignores the abort ----------
            late = await browser.new_context(viewport={"width": 390, "height": 844}, has_touch=True, timezone_id=str(TZ))
            late_page = await late.new_page()
            late_page.set_default_timeout(10_000)
            late_page.on("pageerror", lambda e: errors.append(str(e)))
            # a transport that does not honour the signal: the reply arrives
            # after the page has moved on, exactly what the guard is for
            await late_page.add_init_script("""
                (() => {
                  const real = window.fetch.bind(window);
                  window.fetch = (input, init) => {
                    const url = typeof input === 'string' ? input : input.url;
                    if (url.includes('/insights/streams?window=7d')) { const { signal, ...rest } = init || {}; return real(input, rest); }
                    return real(input, init);
                  };
                })();
            """)

            async def late_reply():
                import time as _time
                rows = streams_fixture()
                rows[0] = dict(rows[0], model="late-seven-day-model")
                def _seven(q):
                    if "window=7d" not in q:
                        return None
                    _time.sleep(2.5)
                    return section_reply({"streams": rows, "models_truncated": False}, q, datetime.now(UTC))
                panel.override("GET", STREAMS, _seven)
                await sign_in(late_page, url)
                await open_view(late_page, "Insights")
                await wait_reads(late_page)
                await pick_range(late_page, "Last 7 days", settle_reads=False)
                await asyncio.sleep(0.4)
                await pick_range(late_page, "Last 24 hours")
                await asyncio.sleep(3.5)
                text = await view(late_page).inner_text()
                check("late-seven-day-model" not in text, "a late reply for an abandoned selection landed on the page")
                check((await view(late_page).locator(".ins-window").inner_text()).startswith("Last 24 hours"), "the page did not stay on its last selection")
                check("deepseek-v4.1-flash" in text, "the current selection's rows are not on screen")
                check(await view(late_page).locator(".ins-sec-meta").filter(has_text=re.compile("Updating")).count() == 0, "a section is stuck on Updating")
                panel.remove("GET", STREAMS)
            await step("a reply that lands after its selection was abandoned, from a transport that ignores the abort, never reaches the page",
                       late_reply)
            await late.close()

            # ---------- the refresh cadence, on a clock the test turns ----------
            timed = await browser.new_context(viewport={"width": 390, "height": 844}, has_touch=True, timezone_id=str(TZ))
            clock_page = await timed.new_page()
            clock_page.set_default_timeout(10_000)
            clock_page.on("pageerror", lambda e: errors.append(str(e)))
            await clock_page.clock.install()
            await sign_in(clock_page, url)
            await open_view(clock_page, "Insights")
            await wait_reads(clock_page)

            async def cadence():
                paths = (STREAMS, FORECAST, TOOLS, PLAN)
                base = hits_snapshot(panel, *paths)
                # a minute: streams and the forecast are read again, nothing else
                await clock_page.clock.fast_forward("01:01")
                check(await eventually(lambda: panel.hit_count("GET", STREAMS) == base[STREAMS] + 1), f"streams was not refreshed after a minute: {panel.hits[-6:]}")
                check(await eventually(lambda: panel.hit_count("GET", FORECAST) == base[FORECAST] + 1), "the forecast was not refreshed after a minute")
                after = hits_snapshot(panel, *paths)
                check(after[TOOLS] == base[TOOLS] and after[PLAN] == base[PLAN], f"a slow section refreshed after a minute: {base} → {after}")
                # let those replies land in the page before the clock jumps again: a refresh still out would be skipped, as it should be
                await asyncio.sleep(0.8)
                # five minutes: tools and plan limits catch up, once each; the
                # fast sections have had their second read. (Four requests go
                # out together and reach the mock a few ms apart: wait for all.)
                await clock_page.clock.fast_forward("04:10")
                wanted = lambda: (panel.hit_count("GET", TOOLS) == base[TOOLS] + 1 and panel.hit_count("GET", PLAN) == base[PLAN] + 1
                                  and panel.hit_count("GET", STREAMS) == base[STREAMS] + 2 and panel.hit_count("GET", FORECAST) == base[FORECAST] + 2)
                check(await eventually(wanted), f"the cadence after five minutes is off: {panel.hits[-8:]}")
                five = hits_snapshot(panel, *paths)
                check(await asyncio.sleep(1.2) is None and hits_snapshot(panel, *paths) == five,
                      f"a section was read again within the same minute: {five} → {hits_snapshot(panel, *paths)}")
                # hidden: the clock runs on and nothing is read
                await open_view(clock_page, "Usage")
                await clock_page.clock.fast_forward("10:00")
                await asyncio.sleep(0.5)
                hidden = hits_snapshot(panel, *paths)
                check(hidden == five, f"Insights read while hidden: {five} → {hidden}")
                # shown again: a due section is read at once, a fresh one is not
                labels = panel.hit_count("GET", ACCOUNTS)
                await open_view(clock_page, "Insights")
                check(await eventually(lambda: panel.hit_count("GET", PLAN) == base[PLAN] + 2), "a due section was not refreshed on return")
                check(panel.hit_count("GET", ACCOUNTS) == labels + 1, f"account labels were not refreshed on activation: {panel.hit_count('GET', ACCOUNTS) - labels} reads")
            await step("the cadence: streams and the forecast re-read every minute, tools and plan limits every five, none more often; nothing is "
                       "read while the view is hidden, and a due section is read the moment it is shown again", cadence)
            await timed.close()
        await browser.close()

    check(not errors, f"page errors: {errors}")
    record("no page errors across the run")
    (OUT / "tracking-depth-results.json").write_text(json.dumps({"passed": passed, "failed": failures, "page_errors": errors}, indent=2))
    print(json.dumps({"passed": len(passed), "failed": len(failures), "page_errors": errors}))


if __name__ == "__main__":
    try:
        asyncio.run(main())
    except Exception as exc:  # the first failed check, reported by step()
        print(f"\ntracking_depth_smoke: FAILED — {type(exc).__name__}: {str(exc).splitlines()[0][:400]}", file=sys.stderr)
        sys.exit(1)
