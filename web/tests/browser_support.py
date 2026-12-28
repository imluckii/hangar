"""Common settings for Playwright. Use its bundled browser unless overridden."""
import os
from pathlib import Path

CHROME = os.environ.get("HANGAR_TEST_CHROME") or None
OUT = Path(os.environ.get("HANGAR_TEST_OUTPUT", "/tmp/hangar-ui-smoke"))
OUT.mkdir(parents=True, exist_ok=True)


async def select_view(page, name):
    navigation = page.get_by_role("navigation", name="Views", exact=True)
    await navigation.wait_for(state="visible")
    menu = navigation.locator('[aria-haspopup="menu"]')
    if await menu.is_visible():
        await menu.click()
        await page.get_by_role("menuitemradio", name=name, exact=True).click()
    else:
        await navigation.get_by_role("button", name=name, exact=True).click()
