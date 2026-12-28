"""Mutation and revision regressions against a disposable panel. No real credentials."""
import asyncio
import json
import threading
from playwright.async_api import async_playwright, expect
from browser_support import CHROME, OUT, select_view
from mock_panel import MockPanel

ROUTING = "/api/admin/routing"
KEYS = "/api/admin/keys"
MODELS = "/api/admin/models"
CATALOG = {
    "models": [
        {"provider": "codex", "id": "test-1", "display_name": "North Star", "kind": "chat", "visible": True},
        {"provider": "zai", "id": "test-2", "visible": False, "catalog_stale": True},
        {"provider": "zai", "id": "vectors", "kind": "embedding", "visible": True},
    ],
    "providers": [{"provider": "zai", "state": "stale", "model_count": 2}],
    "unknown_hidden": ["codex/gone"],
    "unverified_hidden": ["zai/unknown"],
    "relay_strays": {"example": ["old-id"]},
}
BASE_ROUTING = {
    "rev": "r1", "strategy": "round-robin", "session_affinity": False, "affinity_ttl": "12h",
    "failover": {"max_attempts": 3, "cooldown": "90s", "transient_statuses": [429, 502]},
}


def button(scope, name):
    return scope.get_by_role("button", name=name, exact=True)


async def main(panel):
    panel.override("GET", MODELS, CATALOG)
    panel.override("GET", ROUTING, BASE_ROUTING)
    panel.override("GET", KEYS, {"keys": []})
    errors = []
    async with async_playwright() as pw:
        browser = await pw.chromium.launch(executable_path=CHROME)
        context = await browser.new_context(viewport={"width": 390, "height": 844}, has_touch=True,
                                            permissions=["clipboard-read", "clipboard-write"])
        page = await context.new_page()
        page.set_default_timeout(8_000)
        page.on("pageerror", lambda exc: errors.append(str(exc)))
        await page.goto(panel.url + "/#/ops")
        password = page.get_by_label("Admin password")
        await password.fill("fixture-password")
        panel.fail("POST", "/api/admin/login", "Invalid password", 401)
        await password.press("Enter")
        await expect(page.get_by_role("alert")).to_contain_text("Invalid password")
        panel.remove("POST", "/api/admin/login")
        await password.fill("fixture-password")
        await password.press("Enter")
        await expect(page.get_by_role("heading", name="Routing")).to_be_visible()
        assert page.url.endswith("#/settings")
        assert not panel.hit_count("GET", MODELS) and not panel.hit_count("GET", KEYS)
        print("ok   sign-in errors stay inline, aliases work, unrelated sections defer their reads")

        sections = page.get_by_role("group", name="Settings sections")
        cooldown = page.get_by_label("Cooldown", exact=True)
        await expect(cooldown).to_have_value("90s")
        await cooldown.fill("90")
        await cooldown.blur()
        await expect(cooldown).to_have_value("90")
        await expect(button(page, "Save")).to_be_disabled()
        await cooldown.fill("15s")
        await button(sections, "System").click()
        await button(sections, "Accounts").click()
        await expect(cooldown).to_have_value("15s")
        panel.override("GET", ROUTING, {**BASE_ROUTING, "rev": "r2"})
        panel.fail("PUT", ROUTING, "Edited elsewhere", 409)
        await button(page, "Save").click()
        await expect(button(page, "Discard and reload")).to_be_visible()
        await expect(cooldown).to_have_value("15s")
        assert json.loads(panel.bodies[-1][1])["rev"] == "r1"
        await button(page, "Discard and reload").click()
        await expect(cooldown).to_have_value("90s")
        panel.override("PUT", ROUTING, {**BASE_ROUTING, "rev": "r3"})
        await page.get_by_label("Failover attempts").fill("4")
        await button(page, "Save").click()
        await expect(button(page, "Save")).to_be_disabled()
        assert json.loads(panel.bodies[-1][1])["rev"] == "r2"
        print("ok   duration accuracy, validation and routing conflict recovery")

        login = "/api/admin/accounts/login/"
        device = {"device_code": "only-a-fixture", "user_code": "FAKE-1234", "interval_sec": 60,
                  "verification_url": "https://example.invalid/login"}
        panel.override("POST", login + "cancel", {"ok": True})
        release = threading.Event()

        def start(_):
            release.wait(timeout=6)
            return device

        panel.override("POST", login + "start", start)
        await button(page, "Add account").click()
        sheet = page.get_by_role("dialog", name="Add account")
        async with page.expect_request("**/accounts/login/start"):
            await sheet.get_by_role("button", name="Codex").click()
        async with page.expect_response("**/accounts/login/cancel"):
            await button(sheet, "Change").click()
            release.set()
        await expect(sheet.get_by_label("Sign-in code")).to_have_count(0)
        await sheet.get_by_role("button", name="Codex").click()
        await expect(sheet.get_by_label("Sign-in code")).to_have_text(device["user_code"])
        async with page.expect_response("**/accounts/login/cancel"):
            await page.go_back()
        await expect(sheet).to_have_count(0)
        assert panel.hit_count("POST", login + "cancel") == 2
        assert json.loads(panel.bodies[-1][1]) == {"device_code": device["device_code"]}
        print("ok   changing provider and Back cancel pending and active browser sign-ins")

        await button(sections, "Keys & devices").click()
        await button(page, "Create key").click()
        key = {"name": "local-check", "disabled": False, "key_hash": "a" * 64}
        panel.override("POST", KEYS, {"key": key, "raw": "test-secret"})
        panel.override("GET", KEYS, {"keys": [key]})
        await page.get_by_label("Key name").fill(key["name"])
        await button(page, "Create").click()
        await button(page, "Copy key").click()
        await expect(button(page, "Copied")).to_be_visible()
        assert await page.evaluate("navigator.clipboard.readText()") == "test-secret"
        await button(page, "Done").click()
        await expect(page.get_by_role("dialog")).to_have_count(0)
        assert "test-secret" not in await page.content()
        await button(page, "API key local-check").click()
        panel.override("PATCH", KEYS + "/local-check", {"ok": True})
        for action, disabled in [("Disable", True), ("Enable", False)]:
            panel.override("GET", KEYS, {"keys": [{**key, "disabled": disabled}]})
            await button(page, action).click()
            await expect(page.locator(".sheet-sub")).to_have_text(action + "d")
            assert json.loads(panel.bodies[-1][1]) == {"disabled": disabled}
        panel.override("GET", KEYS, {"keys": []})
        panel.override("DELETE", KEYS + "/local-check", {"ok": True})
        await button(page, "Revoke").click()
        await button(page.get_by_role("dialog", name="Revoke local-check?"), "Revoke").click()
        await expect(page.get_by_role("dialog")).to_have_count(0)
        await expect(button(page, "API key local-check")).to_have_count(0)
        assert panel.hit_count("DELETE", KEYS + "/local-check") == 1
        print("ok   mint, copy, dismiss, disable, enable and revoke a disposable key")

        await button(page, "Connect machine").click()
        await page.get_by_label("Machine name").fill("Test laptop")
        panel.override("POST", "/api/admin/enroll-tokens", {"token": "disposable-token"})
        await button(page, "Create token").click()
        await button(page, "Copy command").click()
        assert json.loads(panel.bodies[-1][1]) == {"name": "test-laptop"}
        command = await page.evaluate("navigator.clipboard.readText()")
        assert "HANGAR_ENROLL_TOKEN=disposable-token" in command and "FORCE=1" not in command
        await button(page, "Done").click()
        await expect(page.get_by_role("dialog")).to_have_count(0)
        assert "disposable-token" not in await page.content()
        print("ok   machine names, enrollment command and token dismissal")

        await button(sections, "Models").click()
        await expect(page.get_by_text("1 of 2 chat models enabled")).to_be_visible()
        await expect(page.get_by_text("Using saved catalog", exact=False)).to_be_visible()
        await button(page, "Edit Codex models").click()
        scoped = page.get_by_role("dialog", name="Model visibility")
        await expect(scoped.get_by_label("Provider", exact=True)).to_have_value("codex")
        await expect(scoped.get_by_role("switch")).to_have_count(1)
        await page.keyboard.press("Escape")
        await expect(scoped).to_have_count(0)
        await page.locator("summary", has_text="Hidden IDs").click()
        unknown = page.locator(".row", has_text="zai/unknown")
        await expect(unknown).to_contain_text("Unverified")
        await expect(button(unknown, "Show")).to_have_count(0)
        await expect(button(page.locator(".row", has_text="codex/gone"), "Show")).to_be_visible()
        await button(page, "Edit visibility").click()
        editor = page.get_by_role("dialog", name="Model visibility")
        await expect(editor.get_by_text("Not offered to pickers")).to_be_visible()
        search = editor.get_by_label("Search models")
        await search.fill("north")
        switch = editor.get_by_role("switch", name="Enable codex/test-1")
        await expect(switch).to_be_visible()
        await switch.click()
        await switch.click()
        await expect(button(editor, "Save")).to_be_disabled()
        await search.fill("codex/test-1")
        await switch.click()
        await search.fill("missing")
        await expect(editor.get_by_text("No matching models")).to_be_visible()
        await button(editor, "Clear search").click()
        await editor.get_by_label("Provider", exact=True).select_option("zai")
        await editor.get_by_role("switch", name="Enable zai/test-2").click()
        await page.screenshot(path=str(OUT / "visibility.png"))
        await page.keyboard.press("Escape")
        await button(page.get_by_role("dialog", name="Discard changes?"), "Cancel").click()
        await expect(page.get_by_role("dialog", name="Discard changes?")).to_have_count(0)
        gate = threading.Event()
        updated = {**CATALOG, "models": [{**m, "visible": m["id"] != "test-1"} for m in CATALOG["models"]]}

        def reply(_):
            gate.wait(timeout=6)
            return updated

        panel.override("PUT", MODELS + "/visibility", reply)
        await button(editor, "Save (2)").click()
        await expect(button(editor, "Saving…")).to_be_disabled()
        await page.keyboard.press("Escape")
        await expect(editor.locator(".sheet-body > [inert]")).to_have_count(2)
        gate.set()
        await expect(editor).to_have_count(0)
        assert json.loads(panel.bodies[-1][1]) == {"hide": ["codex/test-1"], "show": ["zai/test-2"]}
        assert panel.hit_count("GET", MODELS) == 1
        await page.locator("summary", has_text="OpenCode").click()
        panel.override("DELETE", MODELS + "/relay-strays", {**updated, "relay_strays": {}})
        await button(page, "Review").click()
        assert not panel.hit_count("DELETE", MODELS)
        await button(page, "Prune").click()
        await expect(page.get_by_role("dialog")).to_have_count(0)
        assert json.loads(panel.bodies[-1][1]) == {"block": "example", "ids": ["old-id"]}
        await expect(button(page, "Review")).to_have_count(0)
        print("ok   catalog search, safe visibility updates, confirmation and relay cleanup")

        await select_view(page, "Live")
        await expect(page.get_by_label("Search model, environment or account")).to_be_visible()
        await page.go_back()
        await expect(button(page, "Edit visibility")).to_be_visible()
        await button(sections, "System").click()
        await button(page, "Sign out").click()
        await expect(page.get_by_label("Admin password")).to_be_visible()
        assert not errors, errors
        print("ok   browser Back and sign-out")
        await browser.close()


if __name__ == "__main__":
    with MockPanel(port=0) as mock:
        asyncio.run(main(mock))
