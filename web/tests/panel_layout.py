"""Check chart clearance and operator labels against a disposable 81xx engine."""

import asyncio
import copy
import json
import re

from playwright.async_api import async_playwright, expect
from browser_smoke import BASE, CHROME, OUT, PASSWORD


async def main():
    checks = []
    async with async_playwright() as pw:
        browser = await pw.chromium.launch(
            executable_path=str(CHROME),
            headless=True,
            args=["--no-sandbox", "--disable-dev-shm-usage"],
        )
        context = await browser.new_context(viewport={"width": 390, "height": 844})
        page = await context.new_page()
        errors = []
        page.on("pageerror", lambda error: errors.append(str(error)))
        response = await page.request.post(
            BASE + "/api/admin/login",
            data={
                "password": PASSWORD.read_text().strip(),
            },
        )
        assert response.status == 200
        for width, height in [(390, 844), (1440, 900)]:
            await page.set_viewport_size({"width": width, "height": height})
            for name, route in [("dashboard", "/"), ("usage", "/usage")]:
                await page.goto(BASE + route)
                chart = page.locator('.area-chart[role="img"]')
                await expect(chart.locator("svg")).to_be_visible()
                await expect(chart.locator("svg")).to_have_attribute(
                    "height",
                    str(
                        (144 if name == "dashboard" else 192)
                        if width == 390
                        else (224 if name == "dashboard" else 248)
                    ),
                )
                assert not await page.evaluate(
                    "document.documentElement.scrollWidth > innerWidth"
                )
                geometry = await chart.evaluate("""chart => {
                    const rect = el => {
                        const r = el.getBoundingClientRect();
                        return {top:r.top,bottom:r.bottom,left:r.left,right:r.right,height:r.height};
                    };
                    return {
                        chart: rect(chart), card: rect(chart.closest('section')),
                        viewport: rect(document.querySelector('.app-scroll')),
                        nav: rect(document.querySelector('nav[aria-label="Primary"]')),
                        svg: rect(chart.querySelector('svg')),
                        labels: [...chart.querySelectorAll('svg text')].map(rect),
                        xLabels: [...chart.querySelectorAll('svg text')]
                            .filter(el => +el.getAttribute('y') === +chart.querySelector('svg').getAttribute('height') - 6)
                            .map(rect).sort((a,b) => a.left - b.left),
                    };
                }""")
                assert len(geometry["labels"]) >= 3
                assert geometry["chart"]["height"] == geometry["svg"]["height"]
                assert all(
                    left["right"] + 4 <= right["left"]
                    for left, right in zip(geometry["xLabels"], geometry["xLabels"][1:])
                ), (name, geometry)
                if width == 390:
                    assert (
                        geometry["viewport"]["bottom"] + 24
                        <= geometry["nav"]["top"] + 1
                    )
                    assert (
                        geometry["card"]["bottom"] <= geometry["viewport"]["bottom"]
                    ), (name, geometry)
                    assert all(
                        label["bottom"] <= geometry["viewport"]["bottom"] - 12
                        for label in geometry["labels"]
                    ), (name, geometry)
                    assert all(
                        label["top"] >= geometry["svg"]["top"] - 1
                        and label["bottom"] <= geometry["svg"]["bottom"]
                        and label["left"] >= geometry["svg"]["left"]
                        and label["right"] <= geometry["svg"]["right"]
                        for label in geometry["labels"]
                    ), (name, geometry)
                    # The real scroll viewport must move, while the tabs stay docked.
                    await page.mouse.move(180, 450)
                    await page.mouse.wheel(0, 600)
                    await page.wait_for_timeout(250)
                    assert (
                        await page.locator(".app-scroll").evaluate("el => el.scrollTop")
                        > 0
                    )
                    nav = await page.get_by_role(
                        "navigation", name="Primary", exact=True
                    ).bounding_box()
                    assert nav["y"] == geometry["nav"]["top"]
                    await page.locator(".app-scroll").evaluate(
                        "el => el.scrollTo(0, 0)"
                    )
                await page.screenshot(path=str(OUT / f"{name}-{width}.png"))
                checks.append({"page": name, "width": width, "geometry": geometry})

            await page.goto(BASE + "/catalog")
            await expect(
                page.get_by_role("heading", name="Models", exact=True)
            ).to_be_visible()
            groups = page.locator('section[aria-label$=" models"]')
            search = page.get_by_role("textbox", name="Search models by id or name")
            assert await search.evaluate(
                "el => parseFloat(getComputedStyle(el).paddingLeft) >= 36 && parseFloat(getComputedStyle(el).paddingRight) >= 44"
            )
            assert await groups.count() > 0
            for group in await groups.all():
                heading = group.locator(".model-columns").get_by_text(
                    "Allowed", exact=True
                )
                if width >= 768:
                    await expect(heading).to_be_visible()
                else:
                    await expect(heading).not_to_be_visible()
                await expect(group.get_by_text("Model", exact=True)).to_be_visible()
                await expect(
                    group.get_by_text(re.compile(r"^[\d,]+ allowed of [\d,]+$"))
                ).to_be_visible()
            # On phones the column header is gone (the toggle column is
            # self-evident) and rows stay compact enough to scan.
            await page.set_viewport_size({"width": 390, "height": 844})
            row = groups.first.locator('[role="row"]').nth(1)
            row_box = await row.bounding_box()
            assert row_box and row_box["height"] <= 60, row_box
            await expect(
                page.get_by_text(re.compile("hidden models aren’t listed now"))
            ).to_be_visible()
            await page.screenshot(path=str(OUT / f"models-{width}.png"))
            checks.append(
                {"page": "models", "width": width, "groups": await groups.count()}
            )

        # A serving account need not have sent quota data; the copy must distinguish them.
        await page.set_viewport_size({"width": 390, "height": 844})
        quota = await (
            await page.request.get(BASE + "/api/admin/quota-history?window=24h")
        ).json()

        async def mock_quota(route):
            await route.fulfill(json=quota)

        await page.route("**/api/admin/quota-history?*", mock_quota)
        for short, weekly in [(1, 1), (1, 0), (0, 0)]:
            quota = copy.deepcopy(quota)
            quota["pooled"]["accounts"] = short
            quota["pooled_weekly"]["accounts"] = weekly
            if weekly == 0:
                quota["pooled_weekly"]["total_pct"] = 0
            if short == 0:
                quota["pooled"]["total_pct"] = 0
            await page.goto(BASE + "/")
            await expect(
                page.get_by_text(
                    "Check account availability and recorded quota.", exact=True
                )
            ).to_be_visible()
            await expect(
                page.get_by_role("button", name="Refresh", exact=True)
            ).to_have_count(0)
            expected = (
                "These averages use quota data from 1 of 2 accounts."
                if short == weekly == 1
                else (
                    "No accounts have reported quota yet."
                    if short == weekly == 0
                    else "Short window: 1 account; weekly window: 0 accounts."
                )
            )
            await expect(page.get_by_text(expected, exact=False)).to_be_visible()
            await expect(
                page.get_by_text(re.compile("reporting account"))
            ).to_have_count(0)
        await page.unroute("**/api/admin/quota-history?*")
        assert not errors, errors
        await browser.close()
    (OUT / "layout-checks.json").write_text(
        json.dumps({"checks": checks, "page_errors": errors}, indent=2)
    )
    print(
        "Passed: Dashboard and Usage chart/card clearance, mobile scrolling, Models columns and quota coverage copy"
    )


if __name__ == "__main__":
    asyncio.run(main())
