"""Headless checks for the tracking-depth panels, against the built bundle.

Unlike the engine-backed suites, this one needs nothing but the build: mock_panel
serves web/dist and answers /api/admin/* from fixtures, so every state the
surfaces can show is reachable on purpose — each forecast verdict, a stale
reading, a removed account, the 20-tool cap, both spellings of a change kind,
a failed first read and a failed refresh.

    python3 web/tests/tracking_depth_smoke.py

Screenshots land in /tmp/hangar-ui-smoke (or HANGAR_TEST_OUTPUT). The exit
code is non-zero on the first failed check.
"""

import asyncio
import json
import pathlib
import re
import sys
from datetime import datetime, timezone
from urllib.parse import parse_qs

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))

from playwright.async_api import async_playwright, expect  # noqa: E402

from browser_smoke import CHROME, OUT  # noqa: E402
from mock_panel import MockPanel, plan_limits_fixture  # noqa: E402

PASSWORD = "any-password-the-mock-accepts"
# the panel's semantic colors (index.css: --color-warn / ok / bad, ink-2)
ORANGE = "rgb(233, 162, 59)"
GREEN = "rgb(79, 191, 138)"
RED = "rgb(234, 96, 86)"
NEUTRAL = "rgb(170, 163, 152)"
WIDTHS = [(320, 568), (390, 844), (768, 1024), (1440, 900)]


# ---------- driving the page ----------
#
# Every press goes through `tap`. Playwright's own click actionability check
# fails while an animation or transition is still running on its target, and
# it then retries by scrolling the page to a new alignment — measured: a
# click issued during the fold's 280ms opening transition moved the page
# 520px, and the same click 400ms later moved it 0px; a raw mouse click at
# the same point never moves it. So the harness settles the page first, and
# what a real tap does mid-animation is asserted separately, with raw input.

NO_ANIMATION = (
    "() => document.getAnimations().every(a => a.playState !== 'running'"
    " || (a.timeline && a.timeline !== document.timeline))"
)
TWO_FRAMES = "() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)))"


async def settle(page):
    """Wait for every animation and transition on the page to finish."""
    await page.wait_for_function(NO_ANIMATION, timeout=10_000)


async def tap(page, locator):
    """Press a control the way a person gets to one: scroll it into view,
    let the page come to rest (two frames, so the scroll has been delivered),
    then press. Pressing in the same breath as a scroll is its own artefact:
    the pull-down menu dismisses on any scroll, so a scroll landing the frame
    after it opens would close it — something no thumb can do."""
    await locator.scroll_into_view_if_needed()
    await page.evaluate(TWO_FRAMES)
    await settle(page)
    await locator.click()


def section(page, title):
    return page.locator("main section").filter(has=page.get_by_role("heading", name=title, exact=True))


def plan_card(page, name):
    """An account's card in the Insights Plan limits section — where the
    quota depth lives now: current windows, their forecast lines, cycles."""
    return section(page, "Plan limits").locator(".quota-card").filter(has_text=name)


async def eventually(predicate, timeout=8.0):
    for _ in range(int(timeout / 0.05)):
        if predicate():
            return True
        await asyncio.sleep(0.05)
    return False


async def overflow(page):
    return await page.evaluate("document.documentElement.scrollWidth - innerWidth")


async def small_targets(page):
    """Visible controls under 44px on either axis, inside the main column."""
    return await page.locator("main button:visible, main a:visible").evaluate_all(
        "els => els.filter(e => { const r = e.getBoundingClientRect();"
        "  return r.width > 1 && r.height > 1 && (r.height < 44 || r.width < 44);"
        "}).map(e => (e.getAttribute('aria-label') || e.textContent || '').trim().slice(0, 40))"
    )


async def open_view(page, name):
    """Switch views the way a person does: the dock on a phone, the sidebar
    on a desktop. Both carry the view's name. The view being left stays on
    screen for a moment, fading over the one arriving, and is marked
    aria-hidden while it does; the heading asked for is the arriving
    view's own (a plain `h1:visible` resolves to two mid-switch; the hosts
    that are display: none carry theirs too, so both filters are needed)."""
    await tap(page, page.get_by_role("button", name=name, exact=True).locator("visible=true"))
    await expect(page.locator('main > .view-host:not([aria-hidden]) h1:visible')).to_have_text(name)
    await settle(page)


async def stuck_skeletons(page):
    """Loading blocks still inside the view being shown. A skeleton the view
    has already dropped is drawn once more outside it, dissolving for half a
    second under what replaced it; that one is on its way out, not stuck."""
    return await page.locator('main > .view-host:not([aria-hidden]) .skeleton:visible').count()


async def goto_view(page, url, path, title):
    """A fresh document showing one view, waited out to its settled state.
    A navigation that only changes the fragment does not reload the app, so
    the reload is explicit: no state from an earlier check survives."""
    await page.goto(url + path)
    await page.reload()
    await expect(page.locator("h1:visible")).to_have_text(title)
    await settle(page)


async def pick_range(page, label):
    trigger = page.get_by_role("button", name="Time range", exact=True).locator("visible=true")
    await tap(page, trigger)
    # the menu card animates in; an item pressed mid-animation is the same
    # trap, and the scroll it would cause is what dismisses the menu
    await settle(page)
    await tap(page, page.get_by_role("button", name=re.compile(r"^" + re.escape(label) + r"\b")).locator("visible=true").last)
    await expect(page.get_by_role("progressbar", name="Updating time range")).to_have_count(0)


def insights_reply(streams=None, tools=None, plan_limits=None):
    """An insights reply override carrying the named sections; the others
    answer empty. Bound to the fixtures' shape, so a section never sees a
    missing key where the engine always sends an array."""
    plan = plan_limits or {"windows": [], "cycles": [], "events": []}
    return lambda q: {"window": q, "streams": streams or [], "tools": tools or [], "plan_limits": plan}


async def main():
    passed, failures = [], []
    errors = []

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
            failures.append({"check": message, "error": f"{type(exc).__name__}: {str(exc).splitlines()[0][:300]}"})
            print("FAIL " + message, flush=True)
            raise

    async with async_playwright() as pw:
        browser = await pw.chromium.launch(
            executable_path=str(CHROME), headless=True, args=["--no-sandbox", "--disable-dev-shm-usage"]
        )
        with MockPanel() as panel:
            url = panel.url
            phone = await browser.new_context(viewport={"width": 390, "height": 844}, has_touch=True)
            page = await phone.new_page()
            page.on("pageerror", lambda e: errors.append(str(e)))

            # ---------- Usage: the quota area stays slim ----------
            await page.goto(url)
            await page.get_by_label("Admin password", exact=True).fill(PASSWORD)
            await page.get_by_role("button", name="Sign in", exact=True).click()
            await expect(page.locator("h1:visible")).to_have_text("Usage")
            await expect(section(page, "Quota").locator(".quota-card").filter(has_text="OpenCode Plus")).to_be_visible()
            await settle(page)
            check(panel.hit_count("GET", "/api/admin/insights") == 0, "insights was read while Usage was on screen")
            quota_text = await section(page, "Quota").inner_text()
            check("estimate" not in quota_text and "/h" not in quota_text, "the Usage quota area grew forecast lines")
            check("full ≈" not in quota_text, "the Usage quota area shows projections")
            record("sign-in lands on Usage: slim quota cards, no forecast lines, and Insights is not read before it is first shown")

            # ---------- Insights: first viewport, sections, range ----------
            async def first_showing():
                await open_view(page, "Insights")
                check(await eventually(lambda: panel.hit_count("GET", "/api/admin/insights", "window=all") >= 1), "the first showing did not read the window")
                for title in ("Streaming quality", "Tool usage", "Plan limits"):
                    await expect(page.get_by_role("heading", name=title, exact=True)).to_be_visible()
            await step("Insights opens on the dock and reads the shared range on its first showing", first_showing)

            async def skeleton_dissolves():
                # the loading state the view stood on is drawn once more under
                # the sections arriving over it and fades; once nothing moves,
                # no trace of it may be left anywhere in the document
                await settle(page)
                check(await page.locator(".exit-ghost").count() == 0, "a dissolved skeleton stayed on screen")
                check(await stuck_skeletons(page) == 0, "the first showing left its skeleton on screen")
            await step("the skeleton a first showing stands on dissolves under the sections arriving over it and is gone once they are in",
                       skeleton_dissolves)

            async def forecast_verdicts():
                for card, rate, line in [("OpenCode Plus", "3.21%/h", "full ≈"), ("OpenCode Plus", "0.84%/h", "low confidence · 3 samples"),
                                         ("Coding plan", "12.4%/h", "full ≈"), ("Grok Heavy", "128%/h", "full now")]:
                    body = await plan_card(page, card).inner_text()
                    check(rate in body and line in body, f"{card}: missing {rate!r} or {line!r} in {body!r}")
                opencode = await plan_card(page, "OpenCode Plus").inner_text()
                check("resets before full" in opencode, "the resets-before-full state is missing")
                check("estimate" in opencode and "high confidence" in opencode, "projections are not marked as estimates with their confidence")
                check("seen 2m ago" in opencode, "last seen is missing")
                plan = await plan_card(page, "Coding plan").inner_text()
                check("not rising · no projection" in plan, "a flat slope must say so instead of inventing a time")
                check("12.4%/h" in plan and "full ≈" in plan and "/h" not in plan.split("Weekly")[1], "a flat window grew a burn rate")
                codex = await plan_card(page, "Codex Plus").inner_text()
                check("/h" not in codex and "estimate" not in codex, "a header-only account must not grow a forecast")
                caption = await section(page, "Plan limits").inner_text()
                check("Forecast lines are estimates" in caption, "the section does not say its forecast lines are estimates")
            await step("every forecast verdict renders on its Plan limits card: burn rate, projected time, resets before full, full now, "
                       "not rising, confidence, last seen, estimate; none on a header-only account", forecast_verdicts)

            async def forecast_tones():
                green = await plan_card(page, "OpenCode Plus").get_by_text("resets before full", exact=True).evaluate("e => getComputedStyle(e).color")
                check(green == GREEN, f"resets before full reads {green}, want the green semantic")
                red = await plan_card(page, "Grok Heavy").get_by_text("full now", exact=True).evaluate("e => getComputedStyle(e).color")
                check(red == RED, f"full now reads {red}, want the red semantic")
                stale = plan_card(page, "Grok Heavy").get_by_text("seen 3h ago", exact=True)
                check(await stale.evaluate("e => getComputedStyle(e).color") == ORANGE, "a three-hour-old reading is not flagged")
                # two no-longer-configured accounts both file under the
                # provider's name; neither may expose its internal id, and
                # the one the engine still projects keeps its line
                check("zai-old" not in await page.locator("main").inner_text(), "an internal account id reached the page")
                projected = plan_card(page, "Zai").filter(has_text="4.4%/h")
                check(await projected.count() == 1, "the removed account's window lost its line")
            await step("forecast states carry their semantic color; a stale reading is flagged; a removed account keeps its line and is never named by its id",
                       forecast_tones)

            async def gap_chart_first():
                card = page.get_by_text("Gap between tokens", exact=True).locator("xpath=ancestor::div[contains(@class,'card')][1]")
                box = await card.bounding_box()
                dock = await page.locator("nav.tabbar").bounding_box()
                check(box and dock and box["y"] >= 0 and box["y"] + box["height"] <= dock["y"],
                      f"the gap chart is not whole in the first phone viewport: chart {box}, dock {dock}")
                # seven models streamed, six lead and the seventh sits under the fade
                check(await card.locator(".gapbar").count() == 7, "the chart should hold every model that streamed")
                toggle = card.locator("button.link-btn")
                folded = card.locator(".gapbar").last

                async def fold_state():
                    return await folded.evaluate(
                        "e => ({inert: e.closest('[inert]') !== null, shown: Math.round(e.closest('.expandable').getBoundingClientRect().height)})")
                state = await fold_state()
                check((await toggle.inner_text()).strip() == "Show 1 more model" and state["inert"] and state["shown"] <= 33,
                      f"the seventh model is not folded away: {state}")
                await tap(page, toggle)
                await expect(toggle).to_have_text("Show fewer")
                await settle(page)  # measure the opened fold at rest, not mid-transition
                state = await fold_state()
                check(not state["inert"] and state["shown"] > 40, f"the fold did not open onto its row: {state}")
                await tap(page, toggle)
                await expect(toggle).to_have_text("Show 1 more model")
            await step("the gap chart is the first card and sits whole above the dock in the first phone viewport", gap_chart_first)

            async def chart_readout():
                # inner_text puts each idiom and each line on its own: compare on one line
                text = (await section(page, "Streaming quality").inner_text()).replace("\n", " ")
                for piece in ("49ms → 212ms", "142ms → 1.84s", "992", "33", "57", "18–63.4", "63.4 tok/s", "22.5 tok/s"):
                    check(piece in text, f"{piece!r} is missing from the streaming section")
                check("412 streams · 9 stalled · 14 stalls" in text, "per-model stream and stall counts are missing")
                check("238 streams · no stalls" in text, "a model without stalls does not say so")
            await step("streaming quality shows per-model p50/p95 gaps, stream and stall counts and tok/s, with range totals", chart_readout)

            async def tools_readout():
                tools = section(page, "Tool usage")
                text = await tools.inner_text()
                check("1,484" in text and "396" in text, "tool totals are wrong")
                leads = tools.locator(".card").nth(1).locator(".rank-row")
                first = await leads.nth(0).inner_text()
                second = await leads.nth(1).inner_text()
                check(first.startswith("read") and "631" in first, f"leaderboard does not lead with read/631: {first!r}")
                check(second.startswith("bash") and "265" in second, f"leaderboard order is not by calls: {second!r}")
                by_model = tools.locator(".card").nth(2)
                check("804 calls" in await by_model.inner_text(), "per-model call totals are missing")
                nested = await by_model.locator(".rank-row").nth(0).inner_text()
                check("190 req" in nested and "412" in nested, f"per-tool calls and request counts are missing: {nested!r}")
                # calls and requests are different numbers: `read` ran 412 times in 190 requests
                check(not re.search(r"\b412 req\b", nested), f"calls were reported as requests: {nested!r}")
            await step("tool usage ranks tools by total calls, then groups per model with per-tool calls and request counts", tools_readout)

            async def tool_cap():
                capped = [{"provider": "codex", "model": "gpt-6.2-sol", "requests": 300, "calls": 900,
                           "tools": [{"name": f"tool{i:02d}", "calls": 900 - i, "requests": 100} for i in range(20)]}]
                panel.override("GET", "/api/admin/insights", insights_reply(tools=capped))
                await pick_range(page, "Today")
                await expect(page.get_by_text("20 most-used tools", exact=False)).to_be_visible()
                main_text = await page.locator("main").inner_text()
                check("No tool calls" not in main_text, "a capped model lost its tools")
                check("900" in main_text, "the capped model's call total is missing")
                panel.remove("GET", "/api/admin/insights")
                await pick_range(page, "All time")
                await expect(page.get_by_text("Gap between tokens", exact=True)).to_be_visible()
            await step("a model at the 20-name cap says so, and its totals still show", tool_cap)

            async def plan_windows():
                plans = section(page, "Plan limits")
                text = await plans.inner_text()
                check("Last 30 days" in text, "the section does not say it covers the last 30 days")
                card = plans.locator(".quota-card").filter(has_text="OpenCode Plus")
                body = await card.inner_text()
                check("cycle began" in body and "289 checks" in body, "windows do not show since when and on how many checks")
                check(body.index("Rolling") < body.index("Weekly") < body.index("Monthly"), "windows are not in the provider's order")
                # one card per account. An account outside the configured list
                # shares its rank with every other one, so only its id keeps
                # its windows together.
                accounts = {w["account_id"] for w in plan_limits_fixture(datetime.now(timezone.utc))["windows"]}
                cards = plans.locator(".quota-card")
                check(await cards.count() == len(accounts),
                      f"{await cards.count()} cards for {len(accounts)} accounts: an account's windows were split apart")
            await step("plan limits show each window with when its cycle began and how many checks back it, in the provider's order",
                       plan_windows)

            async def cycle_history():
                plans = section(page, "Plan limits")
                rows = plans.locator(".rank-row").filter(has_text="req")
                weekly = plans.get_by_role("button", name="4 completed cycles", exact=False)
                await weekly.scroll_into_view_if_needed()
                await settle(page)
                before = await weekly.bounding_box()
                scroll = await page.evaluate("scrollY")
                await tap(page, weekly)
                await expect(weekly).to_have_attribute("aria-expanded", "true")
                after = await weekly.bounding_box()
                check(abs(after["y"] - before["y"]) < 1 and await page.evaluate("scrollY") == scroll,
                      "opening a window's cycles moved the control or the page")
                await expect(rows).to_have_count(4)
                text = await rows.first.inner_text()
                # one cycle on its three lines: the span, the peak, the traffic inside it
                check(re.fullmatch(r".+ → .+\n\d+%\n[\d,]+ req · [\d.,]+[kMB]? in · [\d.,]+[kMB]? out", text),
                      f"a cycle must say what it delivered: {text!r}")
                # a 5-hour window holds 30 cycles here: eight lead, 22 fold.
                # The fold keeps its tail in the DOM (clipped, inert), so its
                # state is read off the fold itself, not off a row count.
                rolling = plans.get_by_role("button", name="30 completed cycles", exact=False)
                await tap(page, rolling)
                await expect(rows).to_have_count(34)
                fold_toggle = plans.locator(".hairtop button.link-btn")
                tail = plans.locator(".hairtop .expandable")

                async def tail_state():
                    return await tail.evaluate(
                        "e => ({inert: e.hasAttribute('inert'), shown: Math.round(e.getBoundingClientRect().height)})")
                await expect(fold_toggle).to_have_text("Show 22 more cycles")
                state = await tail_state()
                check(state["inert"] and state["shown"] <= 45, f"22 cycles are not folded away: {state}")
                await tap(page, fold_toggle)
                await expect(fold_toggle).to_have_text("Show fewer")
                await settle(page)  # the tail eases open over 280ms; measure it at rest
                state = await tail_state()
                check(not state["inert"] and state["shown"] > 800, f"the fold did not open onto its cycles: {state}")
                await tap(page, weekly)
                await expect(rows).to_have_count(30)
                await tap(page, rolling)
                await expect(rows).to_have_count(0)
            await step("per-cycle history opens in place under its window with peak, requests and tokens, and folds a long tail", cycle_history)

            async def change_timeline():
                plans = section(page, "Plan limits")
                card = plans.locator(".card").last
                stamps = await card.locator(".timeline > li > span:first-child").all_inner_texts()
                check(stamps == sorted(stamps, reverse=True), f"changes are not newest first: {stamps}")
                text = await card.inner_text()
                for piece in ("Monthly added", "renamed Weekly → Weekly Plus", "5-hour window removed", "length 1h → 5h"):
                    check(piece in text, f"{piece!r} is missing from the timeline")
                check("Zai · 5-hour window" in text, "a removed window lost its name")
                colors = await card.locator(".tl-dot").evaluate_all("els => els.slice(0, 5).map(e => getComputedStyle(e).backgroundColor)")
                check(colors[0] == GREEN and colors[1] == NEUTRAL and colors[2] == RED and colors[3] == ORANGE,
                      f"change kinds do not carry their colors: {colors}")
                await tap(page, card.get_by_role("button", name="Show 2 more changes", exact=True))
                await expect(card.locator(".timeline > li")).to_have_count(8)
            await step("the change timeline is newest first, words every kind with old → new, colors the dots, and folds its tail", change_timeline)

            async def bare_kinds():
                base = {"ts": "2026-11-25T10:00:00Z", "account_id": "zai-coding", "provider": "zai", "window_key": "weekly"}
                kinds = [("added", "", "Weekly", "Weekly added"), ("removed", "Weekly", "", "Weekly removed"),
                         ("length_changed", "604800", "86400", "length 7d → 1d"), ("label_changed", "A", "B", "renamed A → B")]
                events = [{**base, "kind": k, "old_value": o, "new_value": n} for k, o, n, _ in kinds]
                events.append({**base, "ts": "2026-11-25T09:00:00Z", "kind": "window_split", "old_value": "x", "new_value": "y"})
                panel.override("GET", "/api/admin/insights",
                               insights_reply(plan_limits={"windows": [], "cycles": [], "events": events}))
                await pick_range(page, "This week")
                card = section(page, "Plan limits").locator(".card").last
                text = await card.inner_text()
                for _, _, _, title in kinds:
                    check(title in text, f"bare kind did not read as {title!r}: {text!r}")
                check("window_split (x → y)" in text, "an unknown change kind was dropped instead of shown raw")
                panel.remove("GET", "/api/admin/insights")
                await pick_range(page, "All time")
                await expect(page.get_by_text("Gap between tokens", exact=True)).to_be_visible()
            await step("change kinds read the same in the engine's spelling and the bare one, and an unknown kind is shown, not dropped", bare_kinds)

            async def shared_range():
                reads = panel.hit_count("GET", "/api/admin/insights")
                await pick_range(page, "Today")
                check(await eventually(lambda: panel.hit_count("GET", "/api/admin/insights") > reads),
                      "the range change did not re-read the new window")
                await open_view(page, "Usage")
                await expect(page.get_by_role("button", name="Time range", exact=True).locator("visible=true")).to_have_text(re.compile(r"\s*Today"))
                await pick_range(page, "All time")
            await step("the range is one control for both views: a change on Insights is the range Usage shows", shared_range)

            # ---------- layout: overflow, targets, position ----------
            async def layout():
                for width, height in WIDTHS:
                    await page.set_viewport_size({"width": width, "height": height})
                    for view, title in (("usage", "Usage"), ("insights", "Insights")):
                        await goto_view(page, url, "/#/" if view == "usage" else "/#/insights", title)
                        if view == "insights":
                            await expect(page.get_by_text("Gap between tokens", exact=True)).to_be_visible()
                        else:
                            await expect(section(page, "Quota").locator(".quota-card").filter(has_text="OpenCode Plus")).to_be_visible()
                        over = await overflow(page)
                        check(over <= 0, f"{view} overflows by {over}px at {width}px")
                        if width < 768:
                            dock = await page.locator("nav.tabbar").bounding_box()
                            check(dock["x"] >= 0 and dock["x"] + dock["width"] <= width, f"the dock leaves the screen at {width}px: {dock}")
                            check(len(await page.locator("nav.tabbar button").all()) == 5, "the dock should hold four views and its hide control")
                            if view == "insights":
                                small = await small_targets(page)
                                check(not small, f"controls under 44px at {width}px: {small}")
                        await page.screenshot(path=str(OUT / f"tracking-{view}-{width}.png"), full_page=True)
                await page.set_viewport_size({"width": 390, "height": 844})
            await step("no horizontal overflow on Usage or Insights at 320, 390, 768 and 1440px; the four-tab dock stays on screen; "
                       "every Insights control is a 44px target on a phone", layout)

            async def model_ids():
                await goto_view(page, url, "/#/insights", "Insights")
                for width in (320, 390):
                    await page.set_viewport_size({"width": width, "height": 800})
                    await page.wait_for_timeout(300)
                    stubs = await page.locator(".model-title").evaluate_all(
                        "els => els.filter(el => el.getBoundingClientRect().width > 0)"
                        ".map(el => el.querySelector('.model-title-id')).filter(id => getComputedStyle(id).display !== 'none')"
                        ".filter(id => id.scrollWidth > id.clientWidth + 1 && id.clientWidth < 110)"
                        ".map(id => id.textContent)")
                    check(not stubs, f"model ids cut to a stub at {width}px: {stubs}")
                    await page.screenshot(path=str(OUT / f"tracking-insights-ids-{width}.png"))
                await page.set_viewport_size({"width": 390, "height": 844})
            await step("a model id is shown whole, or the registration mark carries the row — never a stub of a few letters", model_ids)

            async def steady_controls():
                await goto_view(page, url, "/#/insights", "Insights")
                heading = page.get_by_role("heading", name="Streaming quality", exact=True)

                async def anchors():
                    return (await page.evaluate("scrollY"), await heading.bounding_box(),
                            await page.evaluate("document.documentElement.scrollHeight"))

                before = await anchors()
                # the range menu opens over the page and closes without moving it
                trigger = page.get_by_role("button", name="Time range", exact=True).locator("visible=true")
                await tap(page, trigger)
                await expect(page.get_by_role("menu")).to_be_visible()
                await page.keyboard.press("Escape")
                await expect(page.get_by_role("menu")).not_to_be_visible()
                after = await anchors()
                check(before == after, f"the range menu moved the page: {before} → {after}")
                # a fold opens below its heading: the heading stays, the page does not scroll
                toggle = section(page, "Streaming quality").locator("button.link-btn").first
                await toggle.scroll_into_view_if_needed()
                await settle(page)
                before = await anchors()
                top = (await toggle.bounding_box())["y"]
                await tap(page, toggle)
                await expect(toggle).to_have_text("Show fewer")
                await settle(page)
                after = await anchors()
                moved = (await toggle.bounding_box())["y"] - top
                check(before[1]["y"] == after[1]["y"] and before[0] == after[0] and after[2] > before[2] and moved > 20,
                      f"a fold must open in place, below its heading: {before} → {after}, toggle moved {moved}")
                # what a control revealed is on screen without going looking for it
                await expect(section(page, "Streaming quality").locator(".gapbar").last).to_be_in_viewport()
            await step("controls do not shift the page: the range menu opens and closes in place, and a fold opens below its heading", steady_controls)

            async def tap_during_entrance():
                # A fresh document, so the fold starts closed. Then raw taps —
                # no harness actionability — on the fold while the cards are
                # still rising, and again while the fold is still opening.
                # Either is a tap a person can make.
                await goto_view(page, url, "/#/", "Usage")
                await tap(page, page.get_by_role("button", name="Insights", exact=True).locator("visible=true"))
                toggle = section(page, "Streaming quality").locator("button.link-btn").first
                await toggle.wait_for(state="visible")

                async def raw_tap():
                    box = await toggle.bounding_box()
                    await page.mouse.click(box["x"] + box["width"] / 2, box["y"] + box["height"] / 2)

                running = await page.evaluate("document.getAnimations().filter(a => a.playState === 'running').length")
                scroll = await page.evaluate("scrollY")
                await raw_tap()
                check(running > 0, "the first tap no longer landed mid-animation")
                mid = await page.evaluate("document.getAnimations().filter(a => a.playState === 'running').length")
                await expect(toggle).to_have_text("Show fewer")
                await raw_tap()
                check(mid > 0, "the second tap no longer landed mid-transition")
                await settle(page)
                check(await page.evaluate("scrollY") == scroll, f"taps mid-animation scrolled the page to {await page.evaluate('scrollY')}")
                await expect(toggle).to_have_text("Show 1 more model")
            await step("taps during the entrance animation and during the fold's own transition open and close it without moving the page",
                       tap_during_entrance)

            # ---------- failure and empty states ----------
            async def first_read_fails():
                panel.fail("GET", "/api/admin/insights", "couldn’t read insights; retry")
                await goto_view(page, url, "/#/insights", "Insights")
                await expect(page.get_by_text("couldn’t read insights; retry", exact=False)).to_be_visible()
                check(await stuck_skeletons(page) == 0, "a failed read left a skeleton on screen")
                panel.remove("GET", "/api/admin/insights")
                await tap(page, page.get_by_role("button", name="Retry", exact=True))
                await expect(page.get_by_text("Gap between tokens", exact=True)).to_be_visible()
            await step("a failed first read shows the engine's message with a retry, never a stuck skeleton; retry recovers", first_read_fails)

            async def refresh_fails():
                panel.fail("GET", "/api/admin/insights")
                await page.evaluate("window.dispatchEvent(new Event('focus'))")
                await expect(page.get_by_text("showing the last good reading", exact=False)).to_be_visible()
                await expect(page.get_by_text("Gap between tokens", exact=True)).to_be_visible()
                panel.remove("GET", "/api/admin/insights")
                await tap(page, page.get_by_role("button", name="Retry", exact=True))
                await expect(page.get_by_text("showing the last good reading", exact=False)).not_to_be_visible()
            await step("a failed refresh keeps the last good reading on screen and says so", refresh_fails)

            async def range_read_fails():
                panel.override("GET", "/api/admin/insights",
                               lambda q: (503, {"error": {"message": "insights query timed out; use a narrower window"}}) if "from" in parse_qs(q) else None)
                await pick_range(page, "Today")
                await expect(page.get_by_text("insights query timed out", exact=False)).to_be_visible()
                check(await page.get_by_text("Gap between tokens", exact=True).count() == 0, "another range's numbers sit under the new range's title")
                check(await stuck_skeletons(page) == 0, "a failed range change left a skeleton on screen")
                panel.remove("GET", "/api/admin/insights")
                await tap(page, page.get_by_role("button", name="Retry", exact=True))
                await expect(page.get_by_text("Gap between tokens", exact=True)).to_be_visible()
                await pick_range(page, "All time")
            await step("a range that fails to load shows the error, not the previous range's numbers under the new title", range_read_fails)

            async def forecast_fails():
                # the forecast is an Insights read now: a failed one must
                # leave the windows standing, with no lines and no error card
                panel.fail("GET", "/api/admin/forecast")
                await page.evaluate("window.dispatchEvent(new Event('focus'))")
                check(await eventually(lambda: panel.hit_count("GET", "/api/admin/forecast") >= 2), "the failed forecast was not re-read on focus")
                plans = section(page, "Plan limits")
                await expect(plans.locator(".quota-card").filter(has_text="OpenCode Plus")).to_be_visible()
                check(await plans.locator(".quota-row").count() >= 8, "the plan windows did not survive a failed forecast")
                text = await plans.inner_text()
                check("forecast unavailable" not in text, "a failed forecast became an error card")
                check("3.21%/h" not in text and "full ≈" not in text, "a failed forecast left stale projection lines behind")
                panel.remove("GET", "/api/admin/forecast")
                await page.evaluate("window.dispatchEvent(new Event('focus'))")
                await expect(plans.get_by_text("full ≈", exact=False).first).to_be_visible()
            await step("a failed forecast leaves the plan windows untouched with no error card, and the lines return on the next read", forecast_fails)

            async def empty_states():
                panel.override("GET", "/api/admin/insights", insights_reply())
                panel.override("GET", "/api/admin/forecast", {"from": "", "to": "", "forecast": []})
                await open_view(page, "Insights")
                await pick_range(page, "This week")
                await expect(page.get_by_text("No tool calls in this range", exact=True)).to_be_visible()
                text = await page.locator("main").inner_text()
                for piece in ("No streamed replies with a gap to measure", "No tool calls in this range",
                              "No polled quota windows in the last 30 days", "No plan changes recorded"):
                    check(piece in text, f"empty state missing: {piece!r}")
                check("NaN" not in text and "undefined" not in text, "an empty reply leaked NaN or undefined")
                check(await overflow(page) <= 0, "the empty page overflows")
                await page.screenshot(path=str(OUT / "tracking-insights-empty-390.png"), full_page=True)
                await open_view(page, "Usage")
                # the shared reads re-run on focus, like every view's
                await page.evaluate("window.dispatchEvent(new Event('focus'))")
                quota = section(page, "Quota")
                await expect(quota.get_by_text("removed", exact=True)).not_to_be_visible()
                await expect(quota.get_by_text("full ≈", exact=False)).not_to_be_visible()
                quota_text = await quota.inner_text()
                check("estimates" not in quota_text, "the estimate caption shows with nothing estimated")
                check("forecast unavailable" not in quota_text, "an empty forecast is not a failure")
                check(await quota.locator(".quota-row").count() >= 8, "an empty forecast took the quota readings with it")
                panel.remove("GET", "/api/admin/insights")
                panel.remove("GET", "/api/admin/forecast")
            await step("empty sections say so and show no figures; an empty forecast adds no lines, no card and no error", empty_states)

            async def reduced_motion():
                await page.emulate_media(reduced_motion="reduce")
                await open_view(page, "Insights")
                await pick_range(page, "All time")
                await expect(page.get_by_text("Gap between tokens", exact=True)).to_be_visible()
                for selector in (".card-in:visible", ".rank-row:visible"):
                    name = await page.locator(selector).first.evaluate("e => getComputedStyle(e).animationName")
                    check(name == "none", f"{selector} still animates under reduced motion: {name}")
                duration = await page.locator(".gapbar > i").first.evaluate("e => getComputedStyle(e).transitionDuration")
                check(all(float(t.strip().rstrip("s")) < 0.01 for t in duration.split(",")), f"bars still transition under reduced motion: {duration}")
                await page.screenshot(path=str(OUT / "tracking-insights-reduced-motion-390.png"))
                await page.emulate_media(reduced_motion=None)
            await step("reduced motion renders the final state: no entrance animation, no bar transition", reduced_motion)

            async def other_views():
                await open_view(page, "Settings")
                await expect(page.get_by_role("heading", name="Accounts", exact=True)).to_be_visible()
                await open_view(page, "Live")
                await expect(page.locator("h1:visible")).to_have_text("Live")
                await page.set_viewport_size({"width": 1440, "height": 900})
                await goto_view(page, url, "/#/insights", "Insights")
                names = await page.locator("aside nav button").all_inner_texts()
                # each row is "01\nUsage": the bay number prefixes the label
                check([n.strip().split("\n")[-1] for n in names] == ["Usage", "Insights", "Settings", "Live"], f"sidebar reads {names}")
            await step("Settings and Live still open from the four-view navigation; the desktop sidebar lists the four views", other_views)

            # ---------- Add account: two steps, and nothing started that is not kept ----------
            # The engine's sign-in endpoints are answered here, at the browser's
            # edge: the mock panel has none. What the engine "sees" is recorded.
            login = {"starts": [], "cancels": [], "polls": 0, "delay": 0.0}
            key_calls = []
            sheet = page.get_by_role("dialog")
            panel_box = page.locator(".sheet-panel")

            async def reply(route, body):
                await route.fulfill(status=200, content_type="application/json", body=json.dumps(body))

            async def login_start(route):
                login["starts"].append(route.request.post_data_json)
                if login["delay"]:
                    await asyncio.sleep(login["delay"])
                await reply(route, {"device_code": f"dev-{len(login['starts'])}", "user_code": "ABCD-1234", "verification_url": "https://auth.example.invalid/device", "interval_sec": 1, "expires_at": "2099-01-01T00:00:00Z"})

            async def login_poll(route):
                login["polls"] += 1
                await reply(route, {"status": "pending", "message": "Waiting"})

            async def login_cancel(route):
                login["cancels"].append(route.request.post_data_json)
                await reply(route, {})

            async def account_key(route):
                key_calls.append(route.request.post_data_json)
                await reply(route, {"status": "complete", "message": "Account added"})

            await page.route("**/api/admin/accounts/login/start", login_start)
            await page.route("**/api/admin/accounts/login/poll", login_poll)
            await page.route("**/api/admin/accounts/login/cancel", login_cancel)
            await page.route("**/api/admin/accounts/key", account_key)
            await page.set_viewport_size({"width": 390, "height": 844})
            await goto_view(page, url, "/#/settings", "Settings")

            async def add_account_sign_in():
                await tap(page, page.get_by_role("button", name="Add account", exact=True))
                await expect(panel_box).to_be_visible()
                await settle(page)
                labels = [(await b.inner_text()).strip() for b in await sheet.get_by_role("button").all()]
                check(labels == ["Cancel", "Codex", "Grok", "Zai", "OpenCode", "Tinygrad"], f"the list step reads {labels}")
                check(login["starts"] == [], "a sign-in started before a provider was picked")
                heights = await sheet.locator(".btn, .row-btn").evaluate_all("els => els.map(e => Math.round(e.getBoundingClientRect().height))")
                check(min(heights) >= 44, f"a control under 44px on touch: {heights}")
                await tap(page, sheet.get_by_role("button", name="Codex", exact=True))
                await expect(sheet.get_by_text("ABCD-1234")).to_be_visible()
                await settle(page)
                check([s.get("provider") for s in login["starts"]] == ["codex"], f"the engine saw {login['starts']}")
                link = sheet.get_by_role("link")
                await expect(link).to_have_text("Open auth.example.invalid/device")
                check(await link.get_attribute("target") == "_blank", "the provider's page replaces the panel")
                heights = await sheet.locator(".btn").evaluate_all("els => els.map(e => Math.round(e.getBoundingClientRect().height))")
                check(min(heights) >= 44, f"a control under 44px on touch: {heights}")
                edge = await sheet.locator(".sheet-body").evaluate("e => e.getBoundingClientRect().left + parseFloat(getComputedStyle(e).paddingLeft)")
                lefts = await sheet.locator(".sheet-foot .btn, .code-tile").evaluate_all("els => els.map(e => e.getBoundingClientRect().left)")
                check(all(abs(x - edge) <= 0.5 for x in lefts), f"footer buttons at {lefts}, the body's text edge at {edge}")
                await page.screenshot(path=str(OUT / "add-account-sign-in-390.png"))
                await tap(page, sheet.get_by_role("button", name="Change", exact=True))
                await expect(sheet.get_by_role("button", name="Grok", exact=True)).to_be_visible()
                check([c.get("device_code") for c in login["cancels"]] == ["dev-1"], f"the engine saw cancels {login['cancels']}")
                polls = login["polls"]
                await page.wait_for_timeout(1300)
                check(login["polls"] == polls, f"polling went on after Change: {polls} -> {login['polls']}")
            await step("Add account lists the five providers as rows; picking a browser sign-in starts it at once, the code large with Copy beside it and the provider's page as the primary action, every control 44px on the body's text edge; Change cancels the sign-in on the engine and polling stops", add_account_sign_in)

            async def add_account_key():
                await tap(page, sheet.get_by_role("button", name="Zai", exact=True))
                field = sheet.get_by_label("API key", exact=True)
                await expect(field).to_be_focused()
                connect = sheet.get_by_role("button", name="Connect", exact=True)
                await expect(connect).to_be_disabled()
                widths = await sheet.locator(".sheet-body, input.field").evaluate_all("els => els.map(e => e.getBoundingClientRect().width - (e.tagName === 'INPUT' ? 0 : parseFloat(getComputedStyle(e).paddingLeft) + parseFloat(getComputedStyle(e).paddingRight)))")
                check(abs(widths[0] - widths[1]) <= 1, f"the field is {widths[1]}px in a {widths[0]}px column")
                await field.fill("sk-smoke-1234")
                await expect(connect).to_be_enabled()
                await tap(page, connect)
                await expect(sheet).to_have_count(0)
                check(key_calls == [{"provider": "zai", "label": "", "key": "sk-smoke-1234"}], f"the engine saw {key_calls}")
                await expect(page.get_by_text("Account added", exact=True).first).to_be_visible()
            await step("a key provider opens on a focused field as wide as the sheet, Connect stays disabled until there is a key, and Connect sends it, closes the sheet and confirms", add_account_key)

            async def add_account_leaving():
                # closed while the engine is still starting the sign-in: its
                # reply lands on a sheet that is gone, and is cancelled there
                login["delay"] = 0.5
                login["cancels"].clear()
                login["polls"] = 0
                await tap(page, page.get_by_role("button", name="Add account", exact=True))
                await expect(panel_box).to_be_visible()
                await tap(page, sheet.get_by_role("button", name="Codex", exact=True))
                await expect(sheet.get_by_role("button", name="Start over", exact=True)).to_be_visible()
                await tap(page, sheet.get_by_role("button", name="Cancel", exact=True))
                await expect(sheet).to_have_count(0)
                await page.wait_for_timeout(1100)
                check([c.get("device_code") for c in login["cancels"]] == ["dev-2"], f"the engine saw cancels {login['cancels']}")
                check(login["polls"] == 0, f"polled {login['polls']} times after the sheet closed")
                login["delay"] = 0.0
                for leave in ("Escape", "backdrop"):
                    await tap(page, page.get_by_role("button", name="Add account", exact=True))
                    await expect(panel_box).to_be_visible()
                    await settle(page)
                    if leave == "Escape":
                        await page.keyboard.press("Escape")
                    else:
                        await page.mouse.click(4, 4)
                    await expect(sheet).to_have_count(0)
            await step("a sign-in the engine is still starting when the sheet closes is cancelled when its reply lands and is never polled; the sheet also closes on Escape and on a backdrop tap", add_account_leaving)

            await phone.close()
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
