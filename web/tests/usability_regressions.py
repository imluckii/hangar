"""Browser regressions for findings from the independent usability audit."""
import asyncio, json, re, os, pathlib
from browser_smoke import BASE, CHROME, OUT, PASSWORD
from playwright.async_api import async_playwright, expect

async def main():
 results=[]
 async with async_playwright() as pw:
  browser=await pw.chromium.launch(executable_path=str(CHROME),headless=True,args=['--no-sandbox','--disable-dev-shm-usage'])
  context=await browser.new_context(viewport={'width':390,'height':844},has_touch=True)
  await context.grant_permissions(['clipboard-read','clipboard-write'],origin=BASE)
  page=await context.new_page();errors=[];page.on('pageerror',lambda e:errors.append(str(e)))
  async def shot(name):await page.screenshot(path=str(OUT/f'audit-fixed-{name}.png'))
  async def login():
   await page.get_by_label('Admin password',exact=True).fill(PASSWORD.read_text().strip())
   await page.get_by_role('button',name='Sign in',exact=True).click()
  await page.goto(BASE+'/login');await login();await expect(page.get_by_role('heading',name='Dashboard',exact=True)).to_be_visible()
  # Round two: quota range chips are 44px targets on both axes at phone width.
  for chip in ('6h','24h','7d'):
   box=await page.get_by_role('button',name=chip,exact=True).bounding_box()
   assert box and box['width']>=44 and box['height']>=44,(chip,box)
  results.append('dashboard quota chips meet the 44px touch target')
  await page.goto(BASE+'/settings');await context.clear_cookies();await page.goto(BASE+'/keys')
  await expect(page.get_by_role('heading',name='Sign in',exact=True)).to_be_visible();await login()
  await expect(page).to_have_url(BASE+'/keys');results.append('expired session returns to the interrupted page')
  keys=(await (await page.request.get(BASE+'/api/admin/keys')).json())['keys']
  await page.get_by_role('button',name='Create key',exact=True).click();dialog=page.get_by_role('dialog')
  name=dialog.get_by_label('Key name');await expect(name).to_be_focused();await name.fill(keys[0]['name'])
  await dialog.get_by_role('button',name='Create key',exact=True).click()
  await expect(dialog.get_by_role('alert')).to_have_text('That key name is already in use. Choose another name.')
  await page.wait_for_timeout(4200);await expect(dialog.get_by_role('alert')).to_be_visible();await shot('key-inline-error-390')
  await page.keyboard.press('Escape');results.append('key failure remains visible inside the dialog; initial focus is the name field')

  starts=[];cancels=[];release=asyncio.Event()
  device={'device_code':'disposable-browser-test','user_code':'TEST-CODE','verification_url':'https://example.invalid/device','expires_at':'2099-01-01T00:00:00Z','interval_sec':10}
  async def start(route):starts.append(1);await release.wait();await route.fulfill(json=device)
  async def cancel(route):cancels.append(route.request.post_data_json);await route.fulfill(json={'ok':True})
  await context.route('**/api/admin/accounts/login/start',start)
  await context.route('**/api/admin/accounts/login/poll',lambda route:route.fulfill(json={'status':'pending'}))
  engine_log = pathlib.Path(os.environ.get("HANGAR_TEST_ENGINE_LOG", "/tmp/hangar-usability-20261110/8199/engine.log"))
  assert engine_log.exists(), "Set HANGAR_TEST_ENGINE_LOG to your isolated instance log"
  def cancellation_count(): return engine_log.read_text().count("method=POST path=/api/admin/accounts/login/cancel ")
  cancel_baseline = cancellation_count()
  await page.goto(BASE+'/accounts');await page.get_by_role('button',name='Add account',exact=True).click()
  await page.get_by_role('button',name=re.compile('^Codex')).click()
  await expect(dialog.get_by_text(re.compile('Starting sign-in'))).to_be_visible();await shot('wizard-pending-390')
  release.set();await expect(dialog.get_by_role('heading',name='Authorize Hangar')).to_be_visible()
  await page.reload()
  for _ in range(50):
   if cancellation_count() > cancel_baseline:break
   await page.wait_for_timeout(100)
  assert cancellation_count() == cancel_baseline + 1
  await page.goto(BASE+'/keys');await page.goto(BASE+'/accounts');await page.get_by_role('button',name='Add account',exact=True).click();await page.get_by_role('button',name=re.compile('^Codex')).click()
  await expect(dialog.get_by_role('heading',name='Authorize Hangar')).to_be_visible();await page.go_back()
  for _ in range(50):
   if cancellation_count() >= cancel_baseline + 2:break
   await page.wait_for_timeout(100)
  assert cancellation_count() == cancel_baseline + 2
  results.append('sign-in startup has feedback; reload and Back each cancel authorization once')

  await page.set_viewport_size({'width':768,'height':1024})
  await page.goto(BASE+'/settings')
  await page.get_by_role('button',name=re.compile('^Panel access')).click()
  await page.get_by_label('Current password',exact=True).fill('deliberately-wrong')
  await page.get_by_label('New password',exact=True).fill('disposable-new-password')
  await page.get_by_label('Confirm new password',exact=True).fill('disposable-new-password')
  await page.get_by_label('Confirm new password',exact=True).press('Enter')
  await expect(page.get_by_role('alert')).to_have_text('The current password is wrong. Re-enter it and try again.')
  await expect(page).to_have_url(BASE+'/settings');await shot('wrong-password-inline-768')
  await page.get_by_role('button',name=re.compile('^Server address')).click()
  port=page.get_by_label('Port',exact=True);old_port=await port.input_value();await port.fill('');await port.blur()
  await expect(port).to_have_value(old_port);await expect(page.get_by_role('button',name='Save bind address',exact=True)).to_be_disabled();await shot('empty-port-preserved-768')
  await page.set_viewport_size({'width':834,'height':1112});await page.goto(BASE+'/environments')
  await page.get_by_role('button',name='Add environment',exact=True).click()
  await expect(dialog.get_by_label('Machine name',exact=True)).to_be_focused()
  mint_release=asyncio.Event()
  async def mint(route):
   await mint_release.wait()
   await route.fulfill(json={'token':'disposable-test-token','name':'audit-machine','expires_at':'2099-01-01T00:00:00Z'})
  await page.route('**/api/admin/enroll-tokens',mint)
  await dialog.get_by_label('Machine name',exact=True).fill('audit-machine')
  await dialog.get_by_role('button',name='Create connect command',exact=True).click()
  guards=[]
  async def stay(d):guards.append(d.type);await d.dismiss()
  page.once('dialog',stay)
  try:await page.reload(timeout=3000)
  except Exception:pass
  assert guards==['beforeunload'],guards
  await expect(dialog.get_by_role('button',name='Creating',exact=True)).to_be_disabled();await shot('mint-unload-guard-834')
  mint_release.set();await expect(dialog.get_by_role('button',name='Copy connect command',exact=True)).to_be_focused()
  await shot('mint-focus-834');await dialog.get_by_role('button',name='Done',exact=True).click()
  await page.unroute('**/api/admin/enroll-tokens')
  results.append('Tablet: wrong password stays inline and Enter submits; blank port preserves its value; mint warns on reload and focuses the copy action')

  # Initial SSE connectivity must not turn a pending history query into an empty history.
  pending=asyncio.Event()
  async def backlog(route):await pending.wait();await route.fulfill(json={'events':[]})
  await page.route('**/api/admin/events/recent?*',backlog)
  await page.set_viewport_size({'width':1024,'height':768});await page.goto(BASE+'/feed')
  await expect(page.get_by_role('status',name='Loading requests')).to_be_visible();await expect(page.get_by_text('No requests yet',exact=True)).not_to_be_visible();await shot('feed-loading-1024')
  foot=page.get_by_text(re.compile('The feed keeps the last'))
  await expect(foot).to_contain_text('Loading recent requests');await expect(foot).not_to_contain_text('Showing 0')
  pending.set();await expect(page.get_by_role('status',name='Loading requests')).not_to_be_visible();await expect(foot).to_contain_text('Showing 0 requests.');await page.unroute('**/api/admin/events/recent?*')
  await page.reload();await expect(page.locator('[role=log] article').first).to_be_visible()
  await page.get_by_role('button',name='Filters',exact=True).click();await page.get_by_label('Model',exact=True).select_option(index=1)
  await page.get_by_role('button',name=re.compile('^Filters')).click()
  await expect(page.get_by_role('button',name='Filters (1)',exact=True)).to_be_visible()
  await page.get_by_role('button',name='Errors',exact=True).click()
  if await page.get_by_text('No matching requests',exact=True).count():
   await expect(page.get_by_role('button',name='Clear filters',exact=True)).to_be_visible()
   await shot('feed-hidden-filters-1024')
   await page.get_by_role('button',name='Clear filters',exact=True).click()
  else:
   await page.get_by_role('button',name='Filters (2)',exact=True).click();await page.get_by_role('button',name='Clear filters',exact=True).click()
  results.append('feed history has a loading state and active filters are counted')

  models=[{'provider':'codex','id':f'model-{i:03d}','visible':i<2,'display_name':f'Model {i}','context_window':500000,'reasoning_levels':['low','max']} for i in range(205)]+[{'provider':'claude','id':'zero-allowed','visible':False}]
  state={'models':models,'unknown_hidden':['opencode-go/absent']}
  await page.route('**/api/admin/models',lambda route:route.fulfill(json=state))
  reject=True;save_release=asyncio.Event();sent=[]
  async def save(route):
   nonlocal reject
   sent.append(route.request.post_data_json)
   await save_release.wait()
   if reject:await route.fulfill(status=503,json={'error':{'message':'Couldn’t save model access. Try again.'}})
   else:
    hidden=set(route.request.post_data_json['hidden'])
    for model in models:model['visible']=f"{model['provider']}/{model['id']}" not in hidden
    await route.fulfill(json=state)
  await page.route('**/api/admin/models/visibility',save)
  await page.set_viewport_size({'width':320,'height':568});await page.goto(BASE+'/catalog')
  search=page.get_by_role('textbox',name='Search models by id or name');await search.fill('Model 204')
  group=page.get_by_role('region',name='codex models');await expect(group.get_by_text('2 allowed of 205',exact=True)).to_be_visible()
  switch=page.get_by_role('switch');await switch.click();await expect(switch).to_have_attribute('aria-checked','true');await expect(switch).to_be_disabled()
  save_release.set();await expect(switch).to_be_enabled();await expect(switch).to_have_attribute('aria-checked','false');await expect(page.get_by_role('alert')).to_be_visible();await shot('models-rollback-320')
  reject=False
  await group.get_by_role('button',name='Allow all',exact=True).click()
  await expect(dialog.get_by_role('heading',name='Allow 203 models?',exact=True)).to_be_visible();await expect(dialog.get_by_text(re.compile('including 204 outside your search'))).to_be_visible()
  await shot('models-bulk-confirm-320');await page.keyboard.press('Escape');await expect(dialog).not_to_be_visible()
  await group.get_by_role('button',name='Allow all',exact=True).click();await dialog.get_by_role('button',name='Allow 203 models',exact=True).click()
  await expect(dialog).not_to_be_visible();await expect(group.get_by_text('205 allowed of 205',exact=True)).to_be_visible();assert 'opencode-go/absent' in sent[-1]['hidden'] and 'claude/zero-allowed' in sent[-1]['hidden']
  await search.focus();await page.keyboard.press('Escape');await expect(search).to_have_value('');assert await page.get_by_role('switch').count()==206
  assert not await page.evaluate('document.documentElement.scrollWidth > innerWidth')
  await shot('models-large-320');await page.set_viewport_size({'width':1440,'height':900});await shot('models-large-1440')
  results.append('Models: 206 rows, zero-allowed provider, live name search, truthful counts, optimistic rollback, bulk scope/confirmation, Escape')
  # Round two: at a 200%-zoom-equivalent width the nav labels hide and the
  # links keep their accessible names.
  await page.set_viewport_size({'width':160,'height':284});await page.goto(BASE+'/')
  nav=page.locator('nav[aria-label="Primary"]')
  for link in ('Home','Accounts','Feed','Usage','More pages'):
   anchor=nav.get_by_role('link',name=link,exact=True) if link!='More pages' else nav.get_by_role('button',name=link,exact=True)
   await expect(anchor).to_be_visible()
  labels=await nav.locator('a > span.truncate').all()
  hidden=[]
  for l in labels:hidden.append(await l.evaluate('el => getComputedStyle(el).display')=='none')
  assert labels and all(hidden),hidden
  await shot('nav-icon-only-160');await page.set_viewport_size({'width':320,'height':568})
  await page.goto(BASE+'/routing')
  await page.get_by_label('Affinity lifetime, minutes',exact=True).fill('999999')
  await page.keyboard.press('Enter')
  await expect(page.get_by_label('Affinity lifetime, minutes',exact=True)).to_have_value('43200')
  await expect(page.get_by_text(re.compile('Kept 43,200'))).to_be_visible()
  await page.get_by_label('Model id',exact=True).fill('a-model-id-that-is-longer-than-the-entire-phone-width')
  await page.get_by_label('Provider',exact=True).select_option('claude')
  await page.get_by_role('button',name='Add override',exact=True).click()
  row=page.locator('div.flex').filter(has=page.get_by_text('a-model-id-that-is-longer-than-the-entire-phone-width',exact=True)).filter(has=page.get_by_role('button',name='Remove',exact=True)).last
  await expect(row.get_by_text('claude',exact=True)).to_be_visible()
  await page.set_viewport_size({'width':320,'height':568})
  assert await page.locator('.routing-save-dock').evaluate('el => getComputedStyle(el).position') == 'relative'
  await page.get_by_role('button',name='Save changes',exact=True).scroll_into_view_if_needed()
  await shot('routing-save-flow-320')
  page.once('dialog',lambda dialog:dialog.accept())
  await page.reload()
  await expect(page.get_by_text('Your unsaved routing edits were restored. Review them, then save or discard.',exact=True)).to_be_visible()
  await expect(page.get_by_label('Affinity lifetime, minutes',exact=True)).to_have_value('43200')
  await page.set_viewport_size({'width':320,'height':568})
  await page.get_by_role('button',name='Save changes',exact=True).scroll_into_view_if_needed()
  await shot('routing-restored-320')
  assert await page.locator('.routing-save-dock').evaluate('el => getComputedStyle(el).position') == 'relative'
  # Round two: the save bar stays in flow on desktop too, so it never covers
  # the last form row.
  await page.set_viewport_size({'width':1440,'height':900})
  assert await page.locator('.routing-save-dock').evaluate('el => getComputedStyle(el).position') == 'relative'
  await page.get_by_role('button',name='Discard',exact=True).click()
  results.append('Routing: numeric range feedback, separate provider label, save bar stays in flow at 320 and 1440, restored draft after reload')

  # Round two: a failed refresh shows clean operator copy; the raw backend
  # message stays in the console instead of the banner.
  console_lines=[];page.on('console',lambda m:console_lines.append(m.text) if m.type=='error' else None)
  await page.goto(BASE+'/accounts');await expect(page.get_by_role('heading',name='Accounts',exact=True)).to_be_visible()
  async def fail_refresh(route):
   if route.request.method=='GET':await route.fulfill(status=503,json={'error':{'message':'upstream timeout'}})
   else:await route.continue_()
  await page.route('**/api/admin/accounts*',fail_refresh)
  await page.get_by_role('button',name=re.compile(r'^Pause')).first.click()
  banner=page.get_by_text("Couldn’t refresh account usage. Showing the last known values. Check the connection, then retry.",exact=True)
  await expect(banner).to_be_visible();await expect(page.get_by_text('upstream timeout',exact=True)).not_to_be_visible()
  await shot('accounts-clean-banner-320')
  await page.unroute('**/api/admin/accounts*')
  await page.get_by_role('button',name=re.compile(r'^Resume')).first.click()
  await expect(banner).not_to_be_visible()
  assert any('account refresh failed' in line for line in console_lines),console_lines
  results.append('failed account refresh keeps the banner clean and logs the cause')
  assert not errors,errors
  (OUT/'usability-regressions.json').write_text(json.dumps({'passed':results,'browser_errors':errors},indent=2));print(json.dumps(results,indent=2))
  await browser.close()
asyncio.run(main())
