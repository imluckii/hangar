"""Headless checks for the panel's Update strip, against the built bundle.

Nothing here touches an installed server or systemd. mock_panel serves
web/dist and answers /api/admin/update from fixtures this script rewrites
step by step, so every state the strip can be in is reached on purpose: a
release offered, the same offer refused with the engine's sentence, a click
that files the request, the restart the page must survive, a run that ends
well, one that fails and rolls back, a request nothing comes for, and the
switch in Settings that turns the whole check off.

    HANGAR_TEST_OUTPUT="$PWD/.work/update-smoke" python3 web/tests/update_smoke.py

What it holds the page to, in order:
  - the offer is one sentence and one button, at 390 and 1440, with 44px
    targets, no overflow and no text under 12px;
  - the engine's refusal replaces the button with its own sentence, the
    command in it set in the mono face;
  - a click sends one POST and nothing else; the strip follows the request
    through "requested" and "running", keeps its word through a failed read
    (the restart), and ends in a toast and no strip;
  - a tab reloaded mid-update picks the wait back up from sessionStorage;
  - a failure shows the helper's reason, its log under Details, and the same
    button as "Try again"; the request is forgotten only once it is answered;
  - Settings carries the switch (updates.check) and its one status line, and
    sends PUT /api/admin/update/settings with the boolean and nothing else;
  - an engine that cannot answer the route leaves the panel exactly as it was.

Screenshots land in HANGAR_TEST_OUTPUT. The exit code is non-zero on the
first failed check.
"""

import asyncio
import json
import os
import pathlib
import sys
import time
from datetime import datetime, timezone

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))

from playwright.async_api import async_playwright, expect  # noqa: E402

from browser_support import CHROME, OUT, select_view  # noqa: E402
from mock_panel import MockPanel, iso, update_fixture  # noqa: E402

PASSWORD = "any-password-the-mock-accepts"
DEBUG = bool(os.environ.get("HANGAR_SMOKE_DEBUG"))
UTC = timezone.utc
STATUS = "/api/admin/update"
SETTINGS = "/api/admin/update/settings"
REQ = "update-smoke-request-0001"
CURRENT, LATEST = "v1.0.0", "v2.0.0"
NOW = datetime.now(UTC)

NO_ANIMATION = "() => document.getAnimations().every(a => a.playState !== 'running' || (a.effect && a.effect.getComputedTiming().iterations === Infinity))"
TWO_FRAMES = "() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)))"
TEXT_AUDIT = r"""root => {
  const out = [];
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  for (let n = walker.nextNode(); n; n = walker.nextNode()) {
    const el = n.parentElement;
    if (!el || !n.textContent.trim()) continue;
    const r = el.getBoundingClientRect();
    if (r.width < 1 || r.height < 1) continue;
    out.push({ text: n.textContent.trim().slice(0, 60), size: parseFloat(getComputedStyle(el).fontSize) });
  }
  return out;
}"""


async def settle(page):
    await page.wait_for_function(NO_ANIMATION, timeout=10_000)


async def tap(page, locator, timeout=10_000):
    await locator.scroll_into_view_if_needed(timeout=timeout)
    await page.evaluate(TWO_FRAMES)
    await settle(page)
    await locator.click(timeout=timeout)


def offered(**over):
    """A status with a newer release the panel can install."""
    fields = {"current": CURRENT, "latest": LATEST, "has_update": True, "can_update": True}
    fields.update(over)
    return update_fixture(**fields)


def run_out(state, **over):
    """The helper's record of the request this script files."""
    out = {"id": REQ, "state": state, "started_at": iso(NOW), "from": CURRENT, "to": LATEST}
    if state != "running":
        out["finished_at"] = iso(NOW)
    out.update(over)
    return out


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
        except Exception as exc:
            lines = [line for line in str(exc).splitlines() if line.strip()]
            failures.append({"check": message, "error": f"{type(exc).__name__}: " + " | ".join(line[:220] for line in lines[:4])})
            print("FAIL " + message, flush=True)
            print("     " + " | ".join(line[:220] for line in lines[:4]), flush=True)
            if DEBUG:
                import traceback
                traceback.print_exc()
            if not DEBUG:
                raise

    async def sign_in(page, url):
        await page.goto(url)
        await page.get_by_label("Admin password", exact=True).fill(PASSWORD)
        await page.get_by_role("button", name="Sign in", exact=True).click()
        await expect(page.locator("main h1:visible").first).to_have_text("Usage")

    def strip(page):
        return page.locator(".strip--update")

    async def post_requests(panel):
        return [h for h in panel.hits if h == "POST " + STATUS]

    async with async_playwright() as pw:
        browser = await pw.chromium.launch(
            executable_path=CHROME, headless=True, args=["--no-sandbox", "--disable-dev-shm-usage"]
        )
        with MockPanel() as panel:
            url = panel.url
            contexts = []

            async def new_page(width, height, has_touch=False):
                ctx = await browser.new_context(viewport={"width": width, "height": height}, has_touch=has_touch)
                contexts.append(ctx)
                page = await ctx.new_page()
                page.set_default_timeout(10_000)
                page.on("pageerror", lambda e: errors.append(str(e)))
                return page

            # ---------- nothing newer: nothing shown, one read ----------
            async def quiet():
                page = await new_page(1440, 900)
                await sign_in(page, url)
                await expect(strip(page)).to_have_count(0)
                check(panel.hit_count("GET", STATUS) == 1, f"the status was read {panel.hit_count('GET', STATUS)} times, want once")
                check(await post_requests(panel) == [], "nothing was posted")
                await page.screenshot(path=str(OUT / "update-quiet-1440.png"))
                await contexts[-1].close()
            await step("with no newer release the panel reads the status once and shows nothing", quiet)

            # ---------- the offer ----------
            panel.override("GET", STATUS, offered())
            panel.override("POST", STATUS, lambda q: (202, {"ok": True, "id": REQ, "state": "requested", "to": LATEST}))
            for width, height, touch in ((1440, 900, False), (390, 844, True)):
                page = await new_page(width, height, touch)

                async def the_offer():
                    await sign_in(page, url)
                    band = strip(page)
                    await expect(band).to_have_attribute("data-update", "available")
                    await expect(band).to_contain_text(f"Hangar {LATEST} is available")
                    await expect(band).to_contain_text(f"this is {CURRENT}")
                    buttons = band.get_by_role("button")
                    check(await buttons.count() == 1, f"the strip has {await buttons.count()} buttons, want exactly one")
                    check((await buttons.first.inner_text()).strip() == "Update", "the one button is Update")
                    check(await band.locator(".dot").count() == 1, "the state is a lamp, not a glyph")
                    box = await buttons.first.bounding_box()
                    if touch:
                        check(box["height"] >= 44 and box["width"] >= 44, f"Update is {box['width']:.0f}x{box['height']:.0f}, want 44px targets")
                    check(await page.evaluate("document.documentElement.scrollWidth - innerWidth") <= 0, "the strip overflows the page")
                    sizes = await band.evaluate(TEXT_AUDIT)
                    check(all(t["size"] >= 12 for t in sizes), f"text under 12px: {[t for t in sizes if t['size'] < 12]}")
                    await page.screenshot(path=str(OUT / f"update-available-{width}.png"))
                    await contexts[-1].close()
                await step(f"the offer: one sentence, one Update button, measured at {width}", the_offer)

            # ---------- refused by the engine: its sentence, no button ----------
            async def refused():
                page = await new_page(390, 844, True)
                sentence = "This install has no update helper yet. Run `sudo hangar update` once in a terminal to add it."
                panel.override("GET", STATUS, offered(can_update=False, cant_update=sentence))
                await sign_in(page, url)
                band = strip(page)
                await expect(band).to_have_attribute("data-update", "available")
                await expect(band.get_by_role("button")).to_have_count(0)
                await expect(band.locator("code")).to_have_text("sudo hangar update")
                check(sentence.replace("`", "") in (await band.inner_text()).replace("\n", " "), "the engine's sentence is shown as it was sent")
                check(await post_requests(panel) == [], "a refusal leaves nothing to click")
                await page.screenshot(path=str(OUT / "update-refused-390.png"))
                await contexts[-1].close()
                panel.override("GET", STATUS, offered())
            await step("when the engine cannot update from here its one sentence replaces the button, the command set in mono", refused)

            # ---------- a click, the restart, the outcome ----------
            phone = await new_page(390, 844, True)
            page = phone

            async def the_click():
                await sign_in(page, url)
                panel.hits.clear()
                await tap(page, strip(page).get_by_role("button", name="Update", exact=True))
                await expect(strip(page)).to_have_attribute("data-update", "updating")
                check(await post_requests(panel) == ["POST " + STATUS], f"one POST and nothing else: {panel.hits}")
                check(panel.hit_count("GET", SETTINGS) == 0, "the click wrote no setting")
                stored = await page.evaluate("sessionStorage.getItem('hangar.update.pending')")
                check(stored and json.loads(stored)["id"] == REQ, f"the wait is remembered across a reload: {stored}")
                await expect(strip(page)).to_contain_text(f"Updating to {LATEST}")
                await expect(strip(page)).to_contain_text("Hangar restarts, then this panel reconnects")
                await expect(strip(page).get_by_role("button")).to_have_count(0)
            await step("a click sends one POST; the strip says what is happening and offers nothing to press", the_click)

            async def the_restart():
                # the helper is running it
                panel.override("GET", STATUS, offered(pending=True, pending_state="running", pending_to=LATEST))
                await expect(strip(page)).to_contain_text("The update is installing", timeout=10_000)
                await page.screenshot(path=str(OUT / "update-running-390.png"))
                # the engine goes away: two reads fail, the strip keeps its word
                panel.fail("GET", STATUS, "Engine unreachable", 502)
                reads = panel.hit_count("GET", STATUS)
                await asyncio.sleep(2.6)
                check(panel.hit_count("GET", STATUS) >= reads + 1, "the page stopped asking while the engine was down")
                await expect(strip(page)).to_have_attribute("data-update", "updating")
                check("unreachable" not in (await page.locator("body").inner_text()).lower(), "a failed read during the restart was reported as a failure")
                await expect(page.get_by_role("alert")).to_have_count(0)
            await step("through the restart: 'installing', then failed reads that change nothing on screen", the_restart)

            async def the_outcome():
                panel.override("GET", STATUS, update_fixture(current=LATEST, can_update=True, last=run_out("done", version=LATEST)))
                await expect(page.locator(".toast")).to_contain_text(f"Updated to {LATEST}", timeout=10_000)
                await expect(strip(page)).to_have_count(0)
                stored = await page.evaluate("sessionStorage.getItem('hangar.update.pending')")
                check(stored is None, "the answered request is forgotten")
                seen = await page.evaluate("localStorage.getItem('hangar.update.seen')")
                check(seen == REQ, f"the finished update is marked as told: {seen}")
                await page.screenshot(path=str(OUT / "update-done-390.png"))
                # a reload does not tell it again
                await page.reload()
                await expect(page.locator("main h1:visible").first).to_have_text("Usage")
                await asyncio.sleep(0.8)
                await expect(page.locator(".toast")).to_have_count(0)
                await expect(strip(page)).to_have_count(0)
            await step("the new version answers: one toast, no strip, the request forgotten, and no repeat after a reload", the_outcome)
            await contexts[-1].close()

            # ---------- a tab reloaded mid-update ----------
            async def resumed():
                page = await new_page(1440, 900)
                await sign_in(page, url)
                panel.override("GET", STATUS, offered(pending=True, pending_state="requested", pending_to=LATEST, pending_id=REQ))
                await page.evaluate(f"sessionStorage.setItem('hangar.update.pending', {json.dumps(json.dumps({'id': REQ, 'to': LATEST, 'since': int(time.time() * 1000)}))})")
                await page.reload()
                await expect(strip(page)).to_have_attribute("data-update", "updating")
                await expect(strip(page)).to_contain_text(f"Updating to {LATEST}")
                # and it still ends in the toast, under the id it asked with
                panel.override("GET", STATUS, update_fixture(current=LATEST, last=run_out("done", version=LATEST)))
                await expect(page.locator(".toast")).to_contain_text(f"Updated to {LATEST}", timeout=10_000)
                await expect(strip(page)).to_have_count(0)
                await contexts[-1].close()
            await step("a tab reloaded mid-update picks the wait back up and still sees the outcome", resumed)

            # ---------- a failure, rolled back, with the reason and the log ----------
            async def the_failure():
                page = await new_page(390, 844, True)
                reason = "checksum mismatch for hangar_v2.0.0_linux_amd64 — keeping the current binary"
                log = ">> downloading hangar_v2.0.0_linux_amd64\n   0 B … 40 MB\n!! checksum mismatch — rolling back\n   previous binary restored"
                # the tab that asked has been closed; the record is what a
                # tab opened later reads
                panel.override("GET", STATUS, offered(last=run_out("failed", error=reason, rolled_back=True, log=log)))
                await sign_in(page, url)
                band = strip(page)
                await expect(band).to_have_attribute("data-update", "failed")
                await expect(band).to_contain_text(f"The update to {LATEST} didn’t finish")
                await expect(band).to_contain_text("The previous version is back and running")
                await expect(band).to_contain_text(reason)
                check(await band.locator("svg").count() >= 1, "a failure wears the alert glyph")
                retry = band.get_by_role("button", name="Try again", exact=True)
                check(await retry.count() == 1, "the same button, as Try again")
                box = await retry.bounding_box()
                check(box["height"] >= 44, f"Try again is {box['height']:.0f}px tall")
                check(await page.evaluate("document.documentElement.scrollWidth - innerWidth") <= 0, "the failure strip overflows the page")
                await page.screenshot(path=str(OUT / "update-failed-390.png"))
                await tap(page, band.locator("summary"))
                await expect(band.locator("pre")).to_contain_text("previous binary restored")
                await page.screenshot(path=str(OUT / "update-failed-details-390.png"))
                stored = await page.evaluate("sessionStorage.getItem('hangar.update.pending')")
                check(stored is None, "a failure nobody in this tab asked for is no wait")
                # the retry files a new request
                panel.hits.clear()
                panel.override("GET", STATUS, offered(last=run_out("failed", error=reason, rolled_back=True, log=log)))
                await tap(page, retry)
                await expect(strip(page)).to_have_attribute("data-update", "updating")
                check(await post_requests(panel) == ["POST " + STATUS], f"the retry is one POST: {panel.hits}")
                await contexts[-1].close()
            await step("a failed update shows the helper's reason and log, says the old version is back, and offers the button again", the_failure)

            # ---------- a request nothing comes for ----------
            async def never_picked_up():
                page = await new_page(1440, 900)
                text = ("Nothing started the update. This install has no update helper yet. "
                        "Run `sudo hangar update` once in a terminal to add it.")
                panel.override("GET", STATUS, offered(can_update=False, cant_update="This install has no update helper yet. Run `sudo hangar update` once in a terminal to add it.",
                                                       last=run_out("failed", error=text)))
                await sign_in(page, url)
                band = strip(page)
                await expect(band).to_have_attribute("data-update", "failed")
                await expect(band).to_contain_text("Nothing started the update")
                await expect(band.get_by_role("button")).to_have_count(0)
                await expect(band.locator("code")).to_have_text("sudo hangar update")
                await contexts[-1].close()
            await step("a request nothing came for is answered with why, and what to run, instead of a button", never_picked_up)

            # ---------- the switch in Settings ----------
            async def the_switch():
                page = await new_page(390, 844, True)
                panel.override("GET", STATUS, offered())
                await sign_in(page, url)
                await select_view(page, "Settings")
                await expect(page.locator("main h1:visible").first).to_have_text("Settings")
                await tap(page, page.get_by_role("button", name="System", exact=True))
                block = page.locator(".update-check")
                await expect(block.get_by_role("switch", name="Check for updates")).to_have_attribute("aria-checked", "true")
                await expect(block.get_by_role("status")).to_have_text("Checked 2h ago")
                # off: one PUT with the boolean and nothing else
                panel.bodies.clear()
                panel.override("PUT", SETTINGS, lambda q: (200, {"check": False}))
                panel.override("GET", STATUS, offered(check_enabled=False, has_update=False))
                await tap(page, block.get_by_role("switch", name="Check for updates"))
                await expect(block.get_by_role("switch", name="Check for updates")).to_have_attribute("aria-checked", "false")
                check([b for b in panel.bodies if b[0] == "PUT " + SETTINGS] == [("PUT " + SETTINGS, '{"check":false}')],
                      f"the toggle sent {panel.bodies}")
                await expect(block.get_by_role("status")).to_have_text("Off. Hangar won’t ask GitHub about new releases")
                await expect(strip(page)).to_have_count(0)
                await page.screenshot(path=str(OUT / "update-setting-off-390.png"))
                # and back on
                panel.bodies.clear()
                panel.override("PUT", SETTINGS, lambda q: (200, {"check": True}))
                panel.override("GET", STATUS, offered())
                await tap(page, block.get_by_role("switch", name="Check for updates"))
                await expect(block.get_by_role("switch", name="Check for updates")).to_have_attribute("aria-checked", "true")
                check([b for b in panel.bodies if b[0] == "PUT " + SETTINGS] == [("PUT " + SETTINGS, '{"check":true}')],
                      f"the toggle sent {panel.bodies}")
                await contexts[-1].close()
            await step("Settings carries the switch for updates.check, its status line, and sends only the boolean", the_switch)

            # ---------- an engine that cannot answer ----------
            async def no_route():
                page = await new_page(1440, 900)
                panel.fail("GET", STATUS, "unknown admin endpoint", 404)
                await sign_in(page, url)
                await asyncio.sleep(1.0)
                await expect(strip(page)).to_have_count(0)
                await expect(page.locator("main h1:visible").first).to_have_text("Usage")
                check(await page.evaluate("document.documentElement.scrollWidth - innerWidth") <= 0, "the page is as it was")
                await contexts[-1].close()
            await step("an engine that cannot answer the route leaves the panel exactly as it was", no_route)

        await browser.close()

    check(not errors, f"page errors: {errors}")
    record("no page errors across the run")
    (OUT / "update-results.json").write_text(json.dumps({"passed": passed, "failed": failures, "page_errors": errors}, indent=2))
    print(json.dumps({"passed": len(passed), "failed": len(failures), "page_errors": errors}))


if __name__ == "__main__":
    try:
        asyncio.run(main())
    except Exception as exc:
        print(f"\nupdate_smoke: FAILED — {type(exc).__name__}: {str(exc).splitlines()[0][:400]}", file=sys.stderr)
        sys.exit(1)
