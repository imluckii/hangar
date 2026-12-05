"""Scrub tooltips list only what a bucket measured.

A model or provider unused on a day has no row for that day on either Usage
chart, never an "N/A" placeholder; a day nothing measured says so once.
Usage rows are mocked so every state is reached. Run like browser_smoke.py:
an isolated 127.0.0.1:81xx instance and HANGAR_TEST_PASSWORD_FILE.
"""
import asyncio, json
from datetime import datetime, timedelta
from urllib.parse import parse_qs, urlparse
from playwright.async_api import async_playwright, expect
from browser_smoke import BASE, CHROME, OUT, PASSWORD

M = 1_000_000
# days ago, model, provider, tokens in, tokens out, requests, latency ms sum, ttft ms sum, ttft samples
TRAFFIC = [
    (6, "gpt-6.1-alpha", "codex", 1.5 * M, 500_000, 10, 100_000, 400, 10),
    (6, "glm-5.3-gamma", "zai", 1.0 * M, 500_000, 5, 15_000, 250, 5),
    (5, "gpt-6.1-alpha", "codex", 2.5 * M, 500_000, 12, 60_000, 240, 12),
    (5, "gpt-6.1-beta", "codex", 1.5 * M, 500_000, 8, 40_000, 160, 8),
    # requests, but not one TTFT sample: the TTFT chart has nothing to say this day
    (4, "glm-5.3-gamma", "zai", 3.0 * M, 1_000_000, 20, 20_000, 0, 0),
    # 3 days ago and yesterday: no traffic at all
    (2, "gpt-6.1-alpha", "codex", 1.0 * M, 200_000, 6, 30_000, 120, 6),
    (2, "gpt-6.1-beta", "codex", 2.0 * M, 400_000, 9, 90_000, 270, 9),
    (0, "gpt-6.1-alpha", "codex", 4.0 * M, 1_000_000, 30, 240_000, 600, 30),
]
DAYS = 7  # the fixed custom span: bucket i is DAYS - 1 - i days ago


def bucket(days_ago):
    """Local midnight as an instant — the panel re-buckets into browser days."""
    day = datetime.now().replace(hour=0, minute=0, second=0, microsecond=0) - timedelta(days=days_ago)
    return day.astimezone().isoformat()


def wire_rows(group_by):
    """The engine's hour rows, merged by what the panel groups on. The
    previous-period delta (group_by=none) is left empty."""
    if group_by == "none":
        return []
    zero = dict(requests=0, errors=0, input_tokens=0, output_tokens=0, cached_tokens=0,
                latency_ms_sum=0, ttft_ms_sum=0, ttft_count=0)
    merged = {}
    for ago, model, provider, tin, tout, req, lat, ttft, n in TRAFFIC:
        group = {"model": model, "provider": provider}.get(group_by, "test")
        row = merged.setdefault((ago, group), dict(zero))
        row.update(requests=row["requests"] + req, input_tokens=row["input_tokens"] + tin,
                   output_tokens=row["output_tokens"] + tout, latency_ms_sum=row["latency_ms_sum"] + lat,
                   ttft_ms_sum=row["ttft_ms_sum"] + ttft, ttft_count=row["ttft_count"] + n)
    return [dict(bucket=bucket(ago), group=group, **row) for (ago, group), row in merged.items()]


async def hover(page, chart, index, days):
    """Point at bucket `index` of a chart and read the tooltip the eye sees."""
    await chart.scroll_into_view_if_needed()
    box = await chart.bounding_box()
    for _ in range(20):  # a scroll still settling would leave a stale box
        await page.wait_for_timeout(50)
        again = await chart.bounding_box()
        if again == box:
            break
        box = again
    hit = await chart.evaluate("""el => { const r = el.querySelector('rect[fill=transparent]');
        return {x: r.x.baseVal.value, y: r.y.baseVal.value, w: r.width.baseVal.value, h: r.height.baseVal.value}; }""")
    await page.mouse.move(box["x"] + hit["x"] + hit["w"] * (index + 0.5) / days, box["y"] + hit["y"] + hit["h"] / 2)
    tip = chart.locator(".tip")
    await expect(tip).to_be_visible()
    return await tip.evaluate("""el => ({
        head: el.children[0].innerText.replace(/\\s+/g, ' ').trim(),
        rows: [...el.children].slice(1).map(c => c.innerText.replace(/\\s+/g, ' ').trim()),
        labels: [...el.querySelectorAll('.truncate')].map(s => s.innerText),
        aria: el.getAttribute('aria-label')})""")


async def main():
    checks = []
    async with async_playwright() as pw:
        browser = await pw.chromium.launch(executable_path=str(CHROME), headless=True, args=["--no-sandbox", "--disable-dev-shm-usage"])
        context = await browser.new_context(viewport={"width": 1440, "height": 900})
        page = await context.new_page()
        errors = []
        page.on("pageerror", lambda e: errors.append(str(e)))
        password = PASSWORD.read_text().strip()
        await page.goto(BASE + "/login")
        status = await (await page.request.get(BASE + "/api/admin/auth/status")).json()
        if not status["password_set"]:
            await page.get_by_label("New admin password", exact=True).fill(password)
            await page.get_by_label("Confirm password", exact=True).fill(password)
            await page.get_by_role("button", name="Set password", exact=True).click()
        else:
            await page.get_by_label("Admin password", exact=True).fill(password)
            await page.get_by_role("button", name="Sign in", exact=True).click()
        # the session must land before the page leaves /login
        await expect(page.get_by_role("navigation", name="Views", exact=True)).to_be_visible()

        async def usage(route):
            group_by = parse_qs(urlparse(route.request.url).query).get("group_by", [""])[0]
            await route.fulfill(json={"rows": wire_rows(group_by), "truncated": False, "data_start": 0})

        models = {"models": [{"provider": provider, "id": model, "visible": True} for model, provider in sorted({m[1:3] for m in TRAFFIC})], "unknown_hidden": []}
        await page.route("**/api/admin/usage?*", usage)
        await page.route("**/api/admin/models", lambda route: route.fulfill(json=models))
        await page.goto(BASE + "/usage")
        # The range menu dismisses on any scroll event, and a click that
        # scrolls its trigger into view can land one just after it opens:
        # open it on a still page, and open it again if that happened.
        await expect(page.locator(".range-btn:visible").first).to_be_visible()
        await page.evaluate("window.scrollTo(0, 0)")
        await page.wait_for_timeout(500)
        range_button = page.locator(".range-btn:visible").first
        custom = page.get_by_role("button", name="Custom range", exact=False)
        for _ in range(3):
            if await range_button.get_attribute("aria-expanded") != "true":
                await range_button.click()
            try:
                if await custom.is_visible():
                    await custom.click(timeout=3000)
                first = (datetime.now() - timedelta(days=DAYS - 1)).strftime("%Y-%m-%d")
                last = datetime.now().strftime("%Y-%m-%d")
                calendar = page.locator(".rcal")
                await calendar.locator(f'[data-key="{first}"]').click(timeout=3000)
                if not await calendar.locator(f'[data-key="{last}"]').count():
                    await calendar.get_by_role("button", name="Next month").click()
                await calendar.locator(f'[data-key="{last}"]').click()
                break
            except Exception:
                await page.wait_for_timeout(300)
        else:
            raise AssertionError("the Range menu did not stay open")
        speed = page.get_by_role("group", name="latency per model over the window", exact=True)
        await expect(speed).to_be_visible()

        async def clean(tip, name):
            # no placeholder survives anywhere on the page, the screen-reader table included
            assert "N/A" not in await page.locator("body").inner_text(), (name, "N/A on the page")
            assert "unavailable" not in tip["aria"], (name, tip["aria"])
            await page.screenshot(path=str(OUT / f"tooltip-{name}.png"))

        # Response time per model: three lines, each named only on the days it ran
        tip = await hover(page, speed, 0, DAYS)
        assert tip["labels"] == ["6.1 ALPHA", "5.3 GAMMA"], tip  # no 6.1 BETA row
        assert tip["aria"].startswith("Scrubbing " + tip["head"] + ": 6.1 ALPHA ") and "5.3 GAMMA" in tip["aria"], tip["aria"]
        await clean(tip, "latency-two-of-three")
        tip = await hover(page, speed, 1, DAYS)
        assert tip["labels"] == ["6.1 ALPHA", "6.1 BETA"], tip
        tip = await hover(page, speed, 2, DAYS)
        assert tip["labels"] == ["5.3 GAMMA"], tip
        for index in (3, 5):  # no traffic at all
            tip = await hover(page, speed, index, DAYS)
            assert tip["rows"] == ["No data"] and tip["labels"] == [], tip
            assert tip["aria"] == "Scrubbing " + tip["head"] + ": no data", tip["aria"]
        await clean(tip, "latency-no-data")
        cell = speed.locator("table tbody tr").nth(3).locator("td").first
        await expect(cell).to_have_text("no data")
        checks.append("response time: unused models have no row that day; an empty day reads No data")

        await page.get_by_role("navigation", name="Speed metric").get_by_role("button", name="TTFT", exact=True).click()
        ttft = page.get_by_role("group", name="TTFT per model over the window", exact=True)
        tip = await hover(page, ttft, 2, DAYS)  # requests, but nothing measured
        assert tip["rows"] == ["No data"] and tip["labels"] == [], tip
        tip = await hover(page, ttft, 6, DAYS)
        assert tip["labels"] == ["6.1 ALPHA"], tip
        await clean(tip, "ttft")
        checks.append("TTFT: a day with requests but no samples reads No data")

        # Usage by provider and by model: only what the day carried
        usage_chart = page.get_by_role("group", name="tokens by provider for the selected range", exact=True)
        tip = await hover(page, usage_chart, 0, DAYS)
        assert tip["labels"] == ["Codex", "Zai"], tip
        assert tip["head"].endswith("3.5M"), tip["head"]  # alpha 2M + gamma 1.5M
        tip = await hover(page, usage_chart, 3, DAYS)
        assert tip["labels"] == [] and tip["rows"] == [] and tip["head"].endswith("0"), tip
        await clean(tip, "usage-provider-empty-day")
        await page.get_by_role("navigation", name="Series").get_by_role("button", name="Model", exact=True).click()
        by_model = page.get_by_role("group", name="tokens by model for the selected range", exact=True)
        tip = await hover(page, by_model, 0, DAYS)
        assert tip["labels"] == ["6.1 ALPHA", "5.3 GAMMA"], tip
        tip = await hover(page, by_model, 2, DAYS)
        assert tip["labels"] == ["5.3 GAMMA"], tip
        await clean(tip, "usage-model")
        checks.append("usage by provider and by model: an unused series has no row that day")
        assert not errors, errors
        await browser.close()
    (OUT / "hover-tooltip.json").write_text(json.dumps({"passed": checks, "browser_errors": errors}, indent=2))
    print(json.dumps({"passed": checks, "browser_errors": errors}, indent=2))


asyncio.run(main())
