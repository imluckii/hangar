"""Browser regressions for a disposable loopback engine; never production."""

import asyncio, json, os, pathlib, re, time
from urllib.parse import urlparse
from playwright.async_api import async_playwright, expect

ROOT = pathlib.Path(__file__).resolve().parents[2]
BASE = os.environ.get("HANGAR_TEST_BASE", "http://127.0.0.1:8199").rstrip("/")
_target = urlparse(BASE)
if (
    _target.scheme != "http"
    or _target.hostname != "127.0.0.1"
    or _target.port is None
    or not 8100 <= _target.port <= 8199
    or _target.path
    or _target.username
    or _target.password
    or _target.query
    or _target.fragment
):
    raise ValueError("Browser tests require an isolated 127.0.0.1:81xx instance")
CHROME = next(
    pathlib.Path("/root/.t3/tools/chrome-headless-shell/linux64").glob(
        "*/chrome-headless-shell"
    )
)
OUT = pathlib.Path(os.environ.get("HANGAR_TEST_OUTPUT", "/tmp/hangar-ui-smoke"))
OUT.mkdir(parents=True, exist_ok=True)
PASSWORD = pathlib.Path(
    os.environ.get("HANGAR_TEST_PASSWORD_FILE", str(ROOT / ".admin-secret"))
)


async def extra_checks(p, results):
    async def layout(name):
        assert not await p.evaluate(
            "document.documentElement.scrollWidth > innerWidth"
        ), name
        assert not await p.locator("[aria-busy=true]").count(), name
        if p.viewport_size["width"] == 390:
            assert await p.locator(
                "input:visible, select:visible, textarea:visible"
            ).evaluate_all(
                "(elements) => elements.every(el => parseFloat(getComputedStyle(el).fontSize) >= 16)"
            ), name
        await p.screenshot(
            path=str(OUT / f'{name}-{p.viewport_size["width"]}.png'),
            mask=[p.locator("textarea")] if name == "settings-expanded" else [],
            mask_color="#23292e",
        )

    # Empty collections must resolve to usable, bounded pages.
    await p.route("**/api/admin/accounts", lambda r: r.fulfill(json={"accounts": []}))
    await p.goto(BASE + "/accounts")
    await expect(p.get_by_text("No accounts yet", exact=True)).to_be_visible()
    await layout("empty-accounts")
    await p.route("**/api/admin/usage?*", lambda r: r.fulfill(json={"rows": []}))
    await p.goto(BASE + "/usage")
    await expect(
        p.get_by_text("No traffic in this range.", exact=False)
    ).to_be_visible()
    await layout("empty-usage")
    await p.unroute("**/api/admin/usage?*")
    await p.unroute("**/api/admin/accounts")
    results.append("empty accounts and usage resolve with next steps")

    # Long identifiers and large counts stay inside the mobile work surface.
    long_id = "release-" + "model-identifier-" * 24
    await p.route(
        "**/api/admin/models",
        lambda r: r.fulfill(
            json={
                "models": [{"provider": "codex", "id": long_id, "visible": True}],
                "unknown_hidden": [],
            }
        ),
    )
    await p.goto(BASE + "/catalog")
    await expect(p.get_by_role("switch")).to_be_visible()
    await layout("long-model")
    await p.unroute("**/api/admin/models")
    await p.route(
        "**/api/admin/keys",
        lambda r: r.fulfill(
            json={
                "keys": [
                    {
                        "name": long_id,
                        "key_hash": "test-hash",
                        "disabled": False,
                        "rpm": 9007199254740991,
                        "accounts": [],
                    }
                ]
            }
        ),
    )
    await p.goto(BASE + "/keys")
    await expect(p.get_by_role("switch")).to_be_visible()
    await layout("long-key")
    await p.unroute("**/api/admin/keys")
    results.append("long model ids, key names and large numbers fit at 390px")

    # A successful pause still waits for its read-back; failure labels stale data.
    await p.goto(BASE + "/accounts")
    pause = p.get_by_role("button", name="Pause", exact=True).first
    await expect(pause).to_be_visible()
    release = asyncio.Event()
    reading = asyncio.Event()

    async def delayed_read(route):
        reading.set()
        await release.wait()
        await route.fulfill(
            status=503,
            json={"error": {"message": "The request failed (503). Try again."}},
        )

    await p.route(
        "**/api/admin/accounts/*/pause", lambda r: r.fulfill(json={"ok": True})
    )
    await p.route("**/api/admin/accounts", delayed_read)
    await pause.click()
    await asyncio.wait_for(reading.wait(), timeout=5)
    await expect(pause).to_be_disabled()
    await expect(
        p.get_by_text(re.compile("paused, requests route elsewhere"))
    ).to_be_visible()
    release.set()
    await expect(p.get_by_role("alert")).to_contain_text(
        "Account readings may be stale"
    )
    await expect(pause).to_be_enabled()
    await layout("stale-accounts")
    await p.unroute("**/api/admin/accounts/*/pause")
    await p.unroute("**/api/admin/accounts")
    results.append(
        "account controls stay pending until read-back; failed refresh is visible"
    )

    # Closing while login/start is pending cancels its late result without polling.
    await p.goto(BASE + "/accounts")
    await p.get_by_role("button", name="Add account", exact=True).first.click()
    release = asyncio.Event()
    started = asyncio.Event()
    cancelled = asyncio.Event()
    polls = []

    async def delayed_start(route):
        started.set()
        await release.wait()
        await route.fulfill(
            json={
                "device_code": "smoke-late",
                "user_code": "TEST-1234",
                "verification_url": "https://example.invalid/device",
                "interval_sec": 1,
            }
        )

    async def cancel_login(route):
        assert route.request.post_data_json["device_code"] == "smoke-late"
        cancelled.set()
        await route.fulfill(json={"ok": True})

    async def poll_login(route):
        polls.append(route.request.url)
        await route.fulfill(json={"status": "pending"})

    await p.route("**/api/admin/accounts/login/start", delayed_start)
    await p.route("**/api/admin/accounts/login/cancel", cancel_login)
    await p.route("**/api/admin/accounts/login/poll", poll_login)
    d = p.get_by_role("dialog")
    await layout("add-account")
    await d.get_by_role("button", name=re.compile("Codex")).click()
    await asyncio.wait_for(started.wait(), timeout=5)
    await d.get_by_role("button", name="Cancel", exact=True).click()
    release.set()
    await asyncio.wait_for(cancelled.wait(), timeout=5)
    await expect(d).not_to_be_visible()
    await p.wait_for_timeout(1200)
    assert not polls, polls
    await p.unroute("**/api/admin/accounts/login/start")
    await p.unroute("**/api/admin/accounts/login/cancel")
    await p.unroute("**/api/admin/accounts/login/poll")
    results.append("late login start is cancelled after dialog closes, without polling")

    # Saving either settings section submits both drafts and retains them on failure.
    await p.goto(BASE + "/settings")
    await p.get_by_role("button", name=re.compile("^Server address")).click()
    await p.get_by_role("button", name=re.compile("^config.yaml")).click()
    await p.get_by_label("Bind host", exact=False).fill("localhost")
    yaml = p.get_by_role("textbox", name="config.yaml contents")
    draft = await yaml.input_value() + "\n# browser smoke draft\n"
    await yaml.fill(draft)
    sent = []

    async def reject_save(route):
        sent.append(route.request.post_data_json)
        await route.fulfill(
            status=503,
            json={"error": {"message": "Couldn’t save settings. Try again."}},
        )

    await p.route("**/api/admin/settings", reject_save)
    save = p.get_by_role("button", name="Save changes", exact=True)
    await expect(save.first).to_be_enabled()
    await save.first.click()
    await expect(save.first).to_be_enabled()
    assert sent[0]["bind"]["host"] == "localhost" and sent[0]["config_yaml"] == draft
    assert await yaml.input_value() == draft
    await expect(p.get_by_label("Bind host", exact=False)).to_have_value("localhost")
    for width, height in [(390, 844), (1440, 900)]:
        await p.set_viewport_size({"width": width, "height": height})
        await layout("settings-expanded")
    await p.unroute("**/api/admin/settings")
    await p.set_viewport_size({"width": 390, "height": 844})
    results.append("combined settings drafts submit together and survive a failed save")


async def main():
    results = []
    async with async_playwright() as pw:
        b = await pw.chromium.launch(
            executable_path=str(CHROME),
            headless=True,
            args=["--no-sandbox", "--disable-dev-shm-usage"],
        )
        ctx = await b.new_context(
            viewport={"width": 390, "height": 844},
            permissions=["clipboard-read", "clipboard-write"],
        )
        p = await ctx.new_page()
        errors = []
        p.on("pageerror", lambda e: errors.append(str(e)))
        await p.goto(BASE + "/login")
        await p.get_by_label("Admin password", exact=True).fill(
            PASSWORD.read_text().strip()
        )
        await p.get_by_role("button", name="Sign in", exact=True).click()
        await expect(
            p.get_by_role("heading", name="Dashboard", exact=True)
        ).to_be_visible()
        results.append("password login")
        # Mobile More is a native modal: focus stays inside and returns to trigger.
        await p.get_by_role("button", name="More pages").click()
        d = p.get_by_role("dialog")
        await expect(d).to_be_visible()
        await p.keyboard.press("Shift+Tab")
        assert await p.evaluate(
            'document.querySelector("dialog").contains(document.activeElement)'
        )
        await p.keyboard.press("Escape")
        await expect(d).not_to_be_visible()
        results.append("mobile navigation focus and Escape")
        # Mint a real key in the isolated config. Keep raw secret only in memory.
        await p.goto(BASE + "/keys")
        await p.get_by_role("button", name="Create key", exact=True).first.click()
        d = p.get_by_role("dialog")
        name = "polish-smoke-" + str(int(time.time()))
        await d.get_by_label("Key name").fill(name)
        rpm = d.get_by_label("Requests per minute", exact=True)
        await rpm.fill("")
        assert await rpm.input_value() == ""
        await rpm.fill("15")
        await rpm.press("Tab")
        await d.get_by_role("button", name="Create key", exact=True).click()
        await expect(d.get_by_role("heading", name="Copy your API key")).to_be_visible()
        raw = await d.locator("code").inner_text()
        await expect(d.get_by_role("button", name="Close", exact=True)).to_be_disabled()
        await d.get_by_role("button", name="Copy key", exact=True).click()
        assert await p.evaluate("navigator.clipboard.readText()") == raw
        await d.get_by_role("button", name="Done", exact=True).click()
        results.append("mint key, numeric raw input, one-time secret and copy")
        try:
            headers = {"Authorization": "Bearer " + raw}
            model_state = await (await p.request.get(BASE + "/api/admin/models")).json()
            original_hidden = [
                f"{m['provider']}/{m['id']}"
                for m in model_state["models"]
                if not m["visible"]
            ] + model_state.get("unknown_hidden", [])
            row = next(
                m
                for m in model_state["models"]
                if m["provider"] == "opencode-go" and m["visible"]
            )
            model = row["id"]
            before = await (
                await p.request.get(BASE + "/v1/models", headers=headers)
            ).json()
            assert model in [m["id"] for m in before["data"]]
            try:
                await p.goto(BASE + "/catalog")
                await p.get_by_role("textbox", name="Search models by id").fill(model)
                switch = p.get_by_role("switch").first
                await switch.click()
                save = p.get_by_role("button", name="Save changes", exact=True)
                await expect(save).to_be_visible()
                box = await save.bounding_box()
                assert box["y"] + box["height"] <= 844 - 64
                async with p.expect_response(
                    lambda response: response.url.endswith(
                        "/api/admin/models/visibility"
                    )
                    and response.request.method == "PUT"
                ) as response:
                    await save.click()
                saved = await response.value
                assert saved.status == 200
                await saved.body()
                await expect(save).not_to_be_visible()
                hidden = await (
                    await p.request.get(BASE + "/v1/models", headers=headers)
                ).json()
                assert model not in [m["id"] for m in hidden["data"]]
                await p.screenshot(path=str(OUT / "model-hidden-390.png"))
                await switch.click()
                async with p.expect_response(
                    lambda response: response.url.endswith(
                        "/api/admin/models/visibility"
                    )
                    and response.request.method == "PUT"
                ) as response:
                    await p.get_by_role(
                        "button", name="Save changes", exact=True
                    ).click()
                saved = await response.value
                assert saved.status == 200
                await saved.body()
                await expect(
                    p.get_by_role("button", name="Save changes", exact=True)
                ).not_to_be_visible()
                visible = await (
                    await p.request.get(BASE + "/v1/models", headers=headers)
                ).json()
                assert model in [m["id"] for m in visible["data"]]
                results.append(
                    "model visibility changes reflected in /v1/models and save dock clears tabs"
                )
            finally:
                await p.request.put(
                    BASE + "/api/admin/models/visibility",
                    data={"hidden": original_hidden},
                )
            await p.goto(BASE + "/keys")
            article = p.locator("article").filter(has=p.get_by_text(name, exact=True))
            await article.get_by_role("button", name="Revoke", exact=True).click()
            await article.get_by_role("button", name="Revoke key?", exact=True).click()
            await expect(article).not_to_be_visible()
            assert (
                await p.request.get(BASE + "/v1/models", headers=headers)
            ).status == 401
            results.append("revoke test key and reject it")
            # Check NumField does not clamp until blur, then the real save uses the committed value.
            await p.goto(BASE + "/routing")
            n = p.get_by_label("Total attempts per request", exact=True)
            await n.fill("")
            assert await n.input_value() == ""
            await n.fill("9999")
            assert await n.input_value() == "9999"
            await n.press("Tab")
            assert await n.input_value() == "20"
            await p.get_by_role("button", name="Discard", exact=True).click()
            results.append("number clamp on blur only")
            # Failure surfaces do not remain a loading skeleton.
            for route, endpoint, title in [
                ("/accounts", "accounts", "Accounts"),
                ("/catalog", "models", "Models"),
                ("/routing", "routing", "Routing"),
                ("/keys", "keys", "API keys"),
                ("/environments", "environments", "Environments"),
                ("/settings", "settings", "Settings"),
                ("/usage", "usage*", "Usage"),
            ]:
                pattern = "**/api/admin/" + endpoint
                await p.route(
                    pattern,
                    lambda r: r.fulfill(
                        status=503,
                        content_type="application/json",
                        body='{"error":{"message":"Temporary failure. Retry the request."}}',
                    ),
                )
                await p.goto(BASE + route)
                await expect(
                    p.get_by_role("button", name="Try again", exact=True)
                ).to_be_visible()
                assert not await p.locator("[aria-busy=true]").count()
                await p.unroute(pattern)
            results.append("seven initial API failures have retry states")
            # A permanently closed event feed is named and has a manual reconnect path.
            await p.route("**/api/admin/events/stream", lambda r: r.fulfill(status=204))
            await p.goto(BASE + "/feed")
            await expect(p.get_by_text("Disconnected", exact=True)).to_be_visible(
                timeout=18000
            )
            await expect(
                p.get_by_role("button", name="Reconnect", exact=True)
            ).to_be_visible()
            await p.screenshot(path=str(OUT / "feed-disconnected-390.png"))
            await p.unroute("**/api/admin/events/stream")
            results.append("closed SSE feed shows Disconnected and Reconnect")
            await extra_checks(p, results)
            assert errors == [], errors
        finally:
            await p.request.delete(BASE + "/api/admin/keys/" + name)
        await b.close()
    (OUT / "results.json").write_text(
        json.dumps({"passed": results, "page_errors": errors}, indent=2)
    )
    print(json.dumps({"passed": results, "page_errors": errors}, indent=2))


if __name__ == "__main__":
    asyncio.run(main())
