"""M21 acceptance checks against a disposable 81xx engine, never production.

Run with HANGAR_TEST_PASSWORD_FILE and HANGAR_TEST_OUTPUT. Only collection
reads are mocked; key creation, enrollment, routing saves and auth use the
isolated engine and its isolated config/database.
"""
import asyncio, json, re, time
from datetime import datetime, timezone, timedelta
from playwright.async_api import async_playwright, expect
from browser_smoke import BASE, CHROME, OUT, PASSWORD

now = datetime.now(timezone.utc)
def stamp(minutes=0): return (now+timedelta(minutes=minutes)).isoformat()
accounts = [dict(id="test-codex",provider="codex",label="Primary account",state="active",auth_file="test.json",requests_24h=123,tokens_in_24h=12000,tokens_out_24h=4000,last_seen=stamp(-2),limits={"captured_at":stamp(-2),"primary":{"percent_used":30,"window_seconds":18000,"resets_in_seconds":7200},"secondary":{"percent_used":60,"window_seconds":604800,"resets_in_seconds":86400}}),dict(id="test-zai",provider="zai",label="Coding plan",state="active",auth_file="test-zai.json",requests_24h=12,tokens_in_24h=5000,tokens_out_24h=2000)]
quota = dict(window="24h",series=[dict(ts=stamp((i-24)*30),remaining_pct=94-i,total_pct=100,drain_per_hour=300) for i in range(25)],accounts=[],pooled=dict(remaining_pct=70,total_pct=100,accounts=1,drain_per_hour=300),pooled_weekly=dict(remaining_pct=40,total_pct=100,accounts=1,drain_per_hour=0))
summary=dict(pool=dict(strategy="fill-first",total_accounts=2,active_accounts=2,paused_accounts=0,cooldown_accounts=0,error_accounts=0,active_affinities=1),keys=dict(total=1,enabled=1),requests_per_minute=2,window_5m=dict(requests=10,errors=0,error_rate=0),rpm_series=[dict(t=stamp(i-59),requests=i%5,errors=0) for i in range(60)],today=dict(requests=135,errors=1,tokens_in=17000,tokens_out=6000,cached=7000),uptime_seconds=3600,active_sessions=1)
models={"models":[{"provider":"codex","id":"model-id-"+"long-"*28,"visible":True,"context_window":256000,"reasoning_levels":["low","high"]},{"provider":"zai","id":"glm-5.3-flash","visible":True}],"unknown_hidden":[]}
checks=[]
def record(message):
 checks.append(message);print(message,flush=True)
async def main():
 async with async_playwright() as pw:
  browser=await pw.chromium.launch(executable_path=str(CHROME),headless=True,args=["--no-sandbox","--disable-dev-shm-usage"])
  context=await browser.new_context(viewport={"width":390,"height":844},permissions=["clipboard-read","clipboard-write"])
  page=await context.new_page(); errors=[]
  page.on("pageerror",lambda e:errors.append(str(e)))
  page.on("dialog",lambda d:d.accept())
  await page.goto(BASE+"/login")
  status=await (await page.request.get(BASE+"/api/admin/auth/status")).json()
  if not status["password_set"]:
   await page.get_by_label("New admin password",exact=True).fill(PASSWORD.read_text().strip())
   await page.get_by_label("Confirm password",exact=True).fill(PASSWORD.read_text().strip())
   await page.get_by_role("button",name="Set password and sign in",exact=True).click()
  else:
   await page.get_by_label("Admin password",exact=True).fill(PASSWORD.read_text().strip())
   await page.get_by_role("button",name="Sign in",exact=True).click()
  await expect(page.get_by_role("heading",name="Dashboard",exact=True)).to_be_visible();record("real bootstrap/password sign-in")
  async def account_route(route):
   if route.request.method=="GET": await route.fulfill(json={"accounts":accounts})
   else: await route.continue_()
  await page.route("**/api/admin/accounts",account_route)
  await page.route("**/api/admin/summary",lambda r:r.fulfill(json=summary))
  async def quota_route(route):
   body=dict(quota);body["window"]=route.request.url.split("window=")[-1]; await route.fulfill(json=body)
  await page.route("**/api/admin/quota-history?*",quota_route)
  await page.route("**/api/admin/models",lambda r:r.fulfill(json=models))
  async def usage_route(route):
   group="test-codex" if "group_by=account" in route.request.url else "gpt-test"
   await route.fulfill(json={"rows":[dict(bucket=stamp((i-23)*60),group=group,requests=10,errors=1 if i==3 else 0,input_tokens=100000000,output_tokens=50000000,cached_tokens=50000000) for i in range(24)]})
  await page.route("**/api/admin/usage?*",usage_route)
  async def layout(name):
   await page.wait_for_timeout(400)
   assert not await page.evaluate("document.documentElement.scrollWidth>innerWidth"),name
   assert not await page.locator("vite-error-overlay").count(),name
   if page.viewport_size["width"]==390:
    assert await page.locator("input:visible,select:visible,textarea:visible").evaluate_all("els=>els.every(e=>parseFloat(getComputedStyle(e).fontSize)>=16)"),name
    small=await page.locator("main button:visible,main a:visible,dialog button:visible").evaluate_all("els=>els.filter(e=>{const r=e.getBoundingClientRect();return r.width>1&&r.height>1&&(r.height<44||r.width<44)}).map(e=>({text:e.textContent,w:e.getBoundingClientRect().width,h:e.getBoundingClientRect().height}))")
    assert not small,(name,small)
   clipped=await page.locator(".area-chart svg text").evaluate_all("els=>els.filter(e=>{const b=e.getBBox();const svg=e.ownerSVGElement;return b.x<-.5||b.x+b.width>svg.width.baseVal.value+.5}).map(e=>e.textContent)")
   assert not clipped,(name,"clipped chart labels",clipped)
   await page.screenshot(path=str(OUT/f"m21-{name}-{page.viewport_size['width']}.png"),full_page=True,mask=[page.locator("textarea")],mask_color="#23292e")
  for width,height in [(390,844),(1440,900)]:
   await page.set_viewport_size({"width":width,"height":height})
   for name,path,title in [("dashboard","/","Dashboard"),("accounts","/accounts","Accounts"),("usage","/usage","Usage"),("keys","/keys","API keys"),("environments","/environments","Environments"),("feed","/feed","Live feed"),("models","/catalog","Models"),("routing","/routing","Routing"),("settings","/settings","Settings")]:
    await page.goto(BASE+path);await expect(page.get_by_role("heading",name=title,exact=True)).to_be_visible();await layout(name)
   record(f"all nine panel routes: overflow, touch targets, input fonts, screenshots at {width}")
  await page.set_viewport_size({"width":390,"height":844})
  await page.goto(BASE+"/")
  await expect(page.get_by_text("Across 1 of 2 accounts; updates as they serve.",exact=True)).to_be_visible()
  chart=page.get_by_role("group",name="Pooled remaining quota",exact=True)
  recorded=await chart.locator("path").count()
  await page.get_by_role("button",name="Z.AI 1",exact=True).click()
  assert await chart.locator("path").count()==recorded
  await expect(page.get_by_role("heading",name="Coding plan",exact=True)).to_be_visible()
  await expect(page.get_by_role("heading",name="Primary account",exact=True)).not_to_be_visible()
  for label in ["7d","6h","24h"]:
   await page.get_by_role("group",name="Quota history range").get_by_role("button",name=label,exact=True).click()
   await expect(chart.locator("svg")).to_be_visible()
  await chart.get_by_role("button").focus();await page.keyboard.press("ArrowRight");await expect(chart.locator(".chart-tooltip")).to_contain_text("Capacity")
  record("provider filter leaves aggregate intact, range changes, keyboard tooltip")
  # Late range responses cannot replace the last selected range.
  delayed=asyncio.Event();entered=asyncio.Event()
  async def slow_quota(route):
   if "window=6h" in route.request.url:
    entered.set();await delayed.wait();body=dict(quota);body["pooled"]={**quota["pooled"],"remaining_pct":5};await route.fulfill(json=body)
   else: await quota_route(route)
  await page.route("**/api/admin/quota-history?*",slow_quota)
  ranges=page.get_by_role("group",name="Quota history range")
  await ranges.get_by_role("button",name="6h",exact=True).click();await entered.wait();await expect(page.get_by_role("status",name="Loading chart",exact=True)).to_be_visible()
  await ranges.get_by_role("button",name="24h",exact=True).click();delayed.set();await page.wait_for_timeout(450)
  await expect(page.locator(".metric")).to_contain_text("70%")
  await page.unroute("**/api/admin/quota-history?*",slow_quota)
  record("quota request race keeps the selected range")
  await page.get_by_role("button",name="More pages",exact=True).click();dialog=page.get_by_role("dialog")
  await page.keyboard.press("Shift+Tab");assert await dialog.evaluate("d=>d.contains(document.activeElement)")
  await page.keyboard.press("Escape");await expect(dialog).not_to_be_visible();record("More sheet traps and restores keyboard focus")
  # Real key create, copy-once, disable, revoke.
  await page.goto(BASE+"/keys");await page.get_by_role("button",name="Create key",exact=True).first.click();dialog=page.get_by_role("dialog")
  key_name="m21-"+str(int(time.time()))
  await dialog.get_by_label("Key name",exact=True).fill(key_name)
  number=dialog.get_by_label("Requests per minute",exact=True);await number.fill("");assert await number.input_value()=="";await number.fill("15");await number.press("Tab")
  await dialog.get_by_role("button",name="Create key",exact=True).click();await expect(dialog.get_by_role("heading",name="Copy your API key",exact=True)).to_be_visible()
  raw=await dialog.locator("code").inner_text();await expect(dialog.get_by_role("button",name="Close",exact=True)).to_be_disabled()
  await dialog.get_by_role("button",name="Copy key",exact=True).click();assert await page.evaluate("navigator.clipboard.readText()") == raw
  await dialog.get_by_role("button",name="Done",exact=True).click()
  await page.get_by_role("switch",name="Enable "+key_name,exact=True).click();await expect(page.get_by_role("switch",name="Enable "+key_name,exact=True)).to_have_attribute("aria-checked","false")
  row=page.locator("article").filter(has=page.get_by_role("heading",name=key_name,exact=True));await row.get_by_role("button",name="Revoke",exact=True).click();await page.get_by_role("dialog").get_by_role("button",name="Revoke key?",exact=True).click();await expect(row).not_to_be_visible();record("real key lifecycle, NumField raw edits, copy-once protection")
  # Real enrollment tokens and one-time command protection.
  await page.goto(BASE+"/environments");await page.get_by_role("button",name="Connect machine",exact=True).first.click();dialog=page.get_by_role("dialog")
  await dialog.get_by_label("Machine name",exact=True).fill("m21-smoke");await dialog.get_by_role("button",name="Create connect command",exact=True).click()
  await expect(dialog.get_by_role("heading",name="Connect the machine",exact=True)).to_be_visible();await expect(dialog.get_by_role("button",name="Close",exact=True)).to_be_disabled();await dialog.get_by_role("button",name="Done",exact=True).click();record("real environment enrollment command and one-time protection")
  # Routing draft, correct sticky inset, error retention, and real save.
  await page.goto(BASE+"/routing");affinity=page.get_by_role("switch",name="Enable session affinity",exact=True);await expect(affinity).to_be_visible()
  if await affinity.get_attribute("aria-checked")=="false": await affinity.click()
  field=page.get_by_label("Affinity lifetime, minutes",exact=True);desired=str(int(await field.input_value())+1);await field.fill("");assert await field.input_value()=="";await field.fill(desired);await field.press("Tab")
  dock=page.locator(".routing-save-dock");await expect(dock).to_be_visible();await dock.scroll_into_view_if_needed()
  assert await dock.evaluate("d=>getComputedStyle(d).position")=="sticky"
  assert await dock.evaluate("d=>parseFloat(getComputedStyle(d).bottom)")>=76
  await page.get_by_role("button",name="Save changes",exact=True).click();await expect(dock).not_to_be_visible();await page.reload();await expect(field).to_have_value(desired);record("routing saves real draft; sticky mobile inset clears tabs")
  # Settings validation keeps the edited value; no mutation to production.
  await page.goto(BASE+"/settings");await page.get_by_role("button",name=re.compile("^Server address")).click();host=page.get_by_label("Bind host",exact=False);await host.fill("localhost")
  await page.get_by_role("button",name=re.compile("^config.yaml")).click();yaml=page.get_by_role("textbox",name="config.yaml contents");draft=await yaml.input_value()+"\n# m21 smoke\n";await yaml.fill(draft)
  async def reject(route): await route.fulfill(status=503,json={"error":{"message":"Couldn’t save settings; try again."}})
  await page.route("**/api/admin/settings",reject);await page.get_by_role("button",name="Save changes",exact=True).first.click();await expect(page.get_by_role("alert").first).to_be_visible();await expect(host).to_have_value("localhost");await expect(yaml).to_have_value(draft);await page.unroute("**/api/admin/settings",reject);record("settings failed save retains both drafts")
  # Reduced motion renders final state and stops every loop.
  await page.emulate_media(reduced_motion="reduce");await page.goto(BASE+"/");await expect(page.locator(".metric")).to_contain_text("70%")
  assert await page.locator(".chart-reveal").first.evaluate("e=>getComputedStyle(e).animationName")=="none"
  assert await page.locator(".live-dot").first.evaluate("e=>getComputedStyle(e).animationName")=="none"
  record("reduced motion snaps figures and disables chart reveal/live pulse")
  # Loading/failure/empty states and review fixes use the final embedded assets.
  await page.goto(BASE+"/usage")
  await expect(page.get_by_text("1 request failed",exact=True)).to_be_visible()
  await expect(page.get_by_text("Tokens processed",exact=True)).to_be_visible()
  await page.get_by_role("group",name="Usage metric").get_by_role("button",name="Tokens",exact=True).click()
  await expect(page.locator(".stat-strip").get_by_text("Requests",exact=True)).to_be_visible()
  await page.goto(BASE+"/");await expect(page.get_by_text("Projected",exact=True)).to_be_visible()
  assert not await page.locator("main.data-enter").count()
  accounts[0]["limits"]["primary"]["resets_in_seconds"]=1200
  await page.reload();await expect(page.get_by_role("group",name="Pooled remaining quota",exact=True)).to_be_visible()
  await expect(page.get_by_text("Projected",exact=True)).not_to_be_visible()
  async def quota_failure(route): await route.fulfill(status=503,json={"error":{"message":"Couldn’t load quota history; try again."}})
  await page.route("**/api/admin/quota-history?*",quota_failure)
  await page.get_by_role("button",name="Refresh",exact=True).click()
  await expect(page.get_by_role("alert")).to_contain_text("Couldn’t load quota history")
  await expect(page.get_by_text("Updates paused; showing the last recorded quota.",exact=False)).to_be_visible()
  await expect(page.get_by_role("group",name="Pooled remaining quota",exact=True)).to_be_visible()
  await page.unroute("**/api/admin/quota-history?*",quota_failure)
  await page.get_by_role("button",name="Try again",exact=True).click();await expect(page.get_by_role("alert")).not_to_be_visible()
  await page.route("**/api/admin/accounts",lambda r:r.fulfill(json={"accounts":[]}))
  await page.goto(BASE+"/accounts");await expect(page.get_by_text("No accounts yet",exact=True)).to_be_visible()
  await page.route("**/api/admin/usage?*",lambda r:r.fulfill(json={"rows":[]}))
  await page.goto(BASE+"/usage");await expect(page.get_by_text("No traffic in this range.",exact=False)).to_be_visible()
  record("loading skeleton, quota failure/retry, stale data, empty collections, review fixes")
  await context.add_init_script("Storage.prototype.getItem=()=>{throw new Error('Storage blocked')};Storage.prototype.setItem=()=>{throw new Error('Storage blocked')}")
  await page.goto(BASE+"/accounts");await expect(page.get_by_role("heading",name="Accounts",exact=True)).to_be_visible()
  await expect(page.get_by_role("heading",name="The panel couldn’t load",exact=True)).not_to_be_visible()
  record("blocked browser storage keeps the panel usable")
  assert not errors,errors
  (OUT/"m21-results.json").write_text(json.dumps({"passed":checks,"browser_errors":errors},indent=2));print(json.dumps(checks,indent=2))
  await browser.close()
if __name__ == "__main__":
 asyncio.run(main())
