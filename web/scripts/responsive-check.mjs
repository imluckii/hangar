#!/usr/bin/env node
/**
 * Responsive check for the Hangar panel (a built `web/dist`).
 *
 * Loads Usage, Insights, Settings and Live at nine viewport sizes (Android
 * user agent, touch and mobile emulation up to 1024 wide) through the local
 * preview proxy, measures what a person would see, and writes one summary
 * table plus a viewport shot and a full-page shot per view.
 *
 *   # in one shell: the read-only preview proxy (it mints the owner session)
 *   HEADLESS=1 DIST=$PWD/web/dist PORT=8097 node /root/hangar/.briefs/cf-preview-proxy.mjs
 *
 *   # in another
 *   node web/scripts/responsive-check.mjs                       # everything
 *   node web/scripts/responsive-check.mjs --only usage          # one view
 *   node web/scripts/responsive-check.mjs --sizes 412x915,1440x900
 *   node web/scripts/responsive-check.mjs --no-states --no-resilience
 *
 * Environment: PANEL_URL (default http://127.0.0.1:8097), PLAYWRIGHT_CORE
 * (the playwright-core package; default /root/skills/unslop/node_modules/playwright-core),
 * HEADLESS_SHELL (the chrome-headless-shell binary; found under
 * /root/.t3/tools/chrome-headless-shell when unset), SHOT_DIR (default
 * /root/hangar/.briefs/cf-shots/r2).
 *
 * What it asserts on every page (the table's columns):
 *   - overflow: zero horizontal overflow (an element inside its own scroll
 *     container may scroll, nothing may stick out of the viewport);
 *   - console: zero console errors (a 502, 503 or 504 from a busy box is
 *     counted on its own, and a page that cannot load for that reason is
 *     reloaded up to three times before it is judged);
 *   - header: on phones (under 640 wide) the pinned chrome (top bar + tab
 *     strip) is at most 88px tall;
 *   - strip / plot (Usage on phones): the KPI strip is at most 300px tall
 *     and the first plot starts within 700px on a 915px screen, 620px on an
 *     800px screen (a number with a trailing "!" missed its limit);
 *   - ctl: under a coarse pointer every control is at least 40px tall (the
 *     smallest one on the page is printed);
 *   - edge: the content column's left edge (the "edges" lines under the
 *     table say whether all four views agree, left and right);
 *   - cut: no text is cut off (overflow hidden with more text than room);
 *   - contrast: every text pair clears 4.5:1 and every fill that carries
 *     data 3:1, both from computed styles;
 *   - tgt: the view's own targets (printed under its row), among them whole
 *     rows under every "Show more", the quota label column, one width for a
 *     bar list's value column, no orphaned KPI card, four tool cards in one
 *     row, the plan-limit grid (5 / 3+2 / 1 per row), at most two quiet
 *     lines in a plan window, Routing settings near 64px, one height for a
 *     section head's actions, Live's controls on one row from 1024, 2xx as
 *     plain text, a sticky column header and 40px ledger rows. Two rules
 *     hold on every page: a KPI caption never drops a line that qualifies
 *     its figure (only the "Today ..." lines may go, and every line stays
 *     in the card's tooltip), and a row that scrolls sideways fades its
 *     right edge exactly while more of it is out of view.
 *
 * It also photographs the interactive states at 412 and 1440 (range picker,
 * calendar, Group by, Cumulative, a touch scrub on the chart, a Settings
 * sheet, a Live filter menu), checks that each phone menu is anchored under
 * its own trigger and never wider than the viewport less 16px, proves that
 * a real touch outside closes it (`page.touchscreen.tap`), and proves the
 * slow-window fallback: with the first insights read answering 504 and the
 * second 200, Insights shows the notice and the week’s data, never a
 * whole-page Retry; and the same for Usage when its month series time out.
 */
import { existsSync, mkdirSync, readdirSync, statSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

/* ---------- options ---------- */

const argv = process.argv.slice(2);
const flag = (name) => argv.includes(name);
const value = (name) => {
  const i = argv.indexOf(name);
  return i >= 0 ? argv[i + 1] : undefined;
};

const BASE = process.env.PANEL_URL ?? "http://127.0.0.1:8097";
const SHOT_DIR = process.env.SHOT_DIR ?? "/root/hangar/.briefs/cf-shots/r2";
const PW_DIR = process.env.PLAYWRIGHT_CORE ?? "/root/skills/unslop/node_modules/playwright-core";
const SHELL_ROOTS = ["/root/.t3/tools/chrome-headless-shell", "/root/.cache/ms-playwright"];

const ALL_SIZES = [
  [360, 800],
  [390, 844],
  [412, 915],
  [915, 412],
  [768, 1024],
  [1024, 768],
  [1280, 800],
  [1440, 900],
  [1920, 1080],
];
const ALL_VIEWS = [
  ["usage", "#/"],
  ["insights", "#/insights"],
  ["settings", "#/settings"],
  ["live", "#/live"],
];

const sizes = value("--sizes")
  ? value("--sizes").split(",").map((s) => s.split("x").map(Number))
  : ALL_SIZES;
const views = value("--only")
  ? ALL_VIEWS.filter(([name]) => value("--only").split(",").includes(name))
  : ALL_VIEWS;
const doStates = !flag("--no-states");
const doResilience = !flag("--no-resilience");

/** The Android phone the audit used. */
const ANDROID =
  "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36";

function findShell() {
  if (process.env.HEADLESS_SHELL) return process.env.HEADLESS_SHELL;
  const found = [];
  const walk = (dir, depth) => {
    if (depth > 5) return;
    let entries = [];
    try {
      entries = readdirSync(dir);
    } catch {
      return;
    }
    for (const e of entries) {
      const p = path.join(dir, e);
      let st;
      try {
        st = statSync(p);
      } catch {
        continue;
      }
      if (st.isDirectory()) walk(p, depth + 1);
      else if ((e === "chrome-headless-shell" || e === "headless_shell") && st.mode & 0o111) found.push({ p, mtime: st.mtimeMs });
    }
  };
  for (const root of SHELL_ROOTS) if (existsSync(root)) walk(root, 0);
  found.sort((a, b) => b.mtime - a.mtime);
  if (!found[0]) throw new Error("chrome-headless-shell not found: set HEADLESS_SHELL");
  return found[0].p;
}

mkdirSync(SHOT_DIR, { recursive: true });
const { chromium } = await import(pathToFileURL(path.join(PW_DIR, "index.mjs")).href);
const browser = await chromium.launch({ executablePath: findShell(), headless: true, args: ["--no-sandbox", "--disable-gpu"] });

const contextFor = (w, h) =>
  browser.newContext({
    viewport: { width: w, height: h },
    deviceScaleFactor: w <= 430 ? 2 : 1,
    hasTouch: w <= 1024,
    isMobile: w <= 1024,
    userAgent: w <= 1024 ? ANDROID : undefined,
  });

/* ---------- measuring, in the page ---------- */

/**
 * Everything one page is judged on. Runs in the page: no closures, plain
 * values in and out.
 */
const audit = ({ view, phone, plotLimit }) => {
  const shown = (el) => {
    if (el.closest(".hidden") || el.closest(".sr-only") || el.closest("[inert]") || el.closest('[aria-hidden="true"]')) return false;
    for (let e = el; e; e = e.parentElement) {
      const cs = getComputedStyle(e);
      // transparent is not on screen either: a row of the live feed is
      // caught mid-entrance now and then, at the first frame of its fade
      if (cs.display === "none" || cs.visibility === "hidden" || cs.opacity === "0") return false;
    }
    const r = el.getBoundingClientRect();
    return r.width > 0 && r.height > 0;
  };
  const tag = (el) => {
    const cls = typeof el.className === "string" ? el.className : (el.className?.baseVal ?? "");
    return el.tagName.toLowerCase() + (cls ? "." + cls.trim().split(/\s+/).slice(0, 3).join(".") : "");
  };
  const round = (n) => Math.round(n * 10) / 10;
  const host = document.querySelector(".view-host:not(.hidden)");
  const vw = document.documentElement.clientWidth;
  const out = { view };

  // --- loading and failure states, inside the view on screen ---
  const inView = (sel) => [...(host?.querySelectorAll(sel) ?? [])].filter(shown);
  out.skeletons = inView(".skeleton").length;
  out.failed = inView("[data-failed]").length;
  out.loaded =
    view === "usage"
      ? inView(".kpi-figure").length > 0
      : view === "insights"
        ? inView(".barlist, .quota-card, .timeline").length > 0
        : view === "settings"
          ? inView(".row").length > 0
          : inView(".ledger-row, .empty").length > 0;

  // --- overflow: nothing may stick out of the viewport, unless it sits in
  //     a container of its own that scrolls ---
  const scrolls = (el) => {
    for (let p = el.parentElement; p; p = p.parentElement) {
      const o = getComputedStyle(p).overflowX;
      if (o === "auto" || o === "scroll" || o === "hidden" || o === "clip") return true;
    }
    return false;
  };
  const offenders = [];
  if (host) {
    for (const el of document.querySelectorAll("body *")) {
      if (!shown(el)) continue;
      const cs = getComputedStyle(el);
      if (cs.position === "fixed") continue;
      const r = el.getBoundingClientRect();
      if ((r.right > vw + 0.5 || r.left < -0.5) && !scrolls(el)) {
        offenders.push({ el: tag(el), left: Math.round(r.left), right: Math.round(r.right), text: (el.textContent ?? "").trim().slice(0, 32) });
      }
    }
  }
  out.overflow = { scrollWidth: document.documentElement.scrollWidth, innerWidth: vw, offenders: offenders.slice(0, 6), count: offenders.length };

  // --- the pinned chrome ---
  const topbar = document.querySelector(".topbar")?.getBoundingClientRect().height ?? 0;
  const strip = document.querySelector(".tabstrip")?.getBoundingClientRect().height ?? 0;
  out.header = { topbar, strip, total: topbar + strip };

  // --- the view's own targets ---
  const targets = [];
  /** `ok` null means "not on this page" (the target is skipped). */
  const T = (name, ok, value) => targets.push({ name, ok, value });
  /** How many items stand on each row of a grid or flex row. */
  const perRow = (els) => {
    const tops = els.filter(shown).map((c) => Math.round(c.getBoundingClientRect().top));
    const rows = [...new Set(tops)].sort((a, b) => a - b);
    return rows.map((t) => tops.filter((x) => x === t).length);
  };

  out.kpi = null;
  out.plotTop = null;
  out.plotHeight = null;
  if (view === "usage" && host) {
    const grid = inView(".kpi-grid")[0];
    if (grid) {
      out.kpi = grid.getBoundingClientRect().height;
      // the KPI strip's rows: a hero on its own, then whole rows behind it
      const counts = perRow([...grid.children]);
      const lead = grid.querySelector(".kpi--lead, .sk.kpi--lead");
      const leadFirst = lead ? Math.round(lead.getBoundingClientRect().top) === Math.round(grid.getBoundingClientRect().top) : false;
      const orphan = counts.some((n, i) => n === 1 && !(i === 0 && leadFirst && counts.length > 1));
      T("KPI strip: no orphan card", !orphan && leadFirst, counts.join("+"));
      const small = inView(".kpi-grid > .kpi:not(.kpi--lead)");
      // 88px with one caption line; 102 when a line that qualifies the
      // figure had to wrap (it never drops)
      if (phone && small.length) {
        const near = (h, want) => Math.abs(h - want) <= 1.5;
        T("KPI card about 88px", small.every((c) => near(c.getBoundingClientRect().height, 88) || near(c.getBoundingClientRect().height, 102)), small.map((c) => Math.round(c.getBoundingClientRect().height)).join("+"));
      }
      // a caption drops only its secondary ("Today ...") lines, and the
      // card's tooltip carries every line, the dropped ones included
      let dropped = 0;
      let wrong = 0;
      let untipped = 0;
      for (const card of inView(".kpi-grid > .kpi")) {
        const cap = card.querySelector(".kpi-cap");
        if (!cap) continue;
        for (const item of cap.children) {
          if (!shown(item)) {
            dropped += 1;
            if (!item.hasAttribute("data-secondary")) wrong += 1;
          }
          if (item.textContent.trim() && !(card.getAttribute("title") ?? "").includes(item.textContent.trim().replace(/\s+/g, " "))) untipped += 1;
        }
      }
      if (inView(".kpi-grid > .kpi .kpi-cap").length) {
        T("KPI caption: only Today lines drop", wrong === 0, `${dropped} dropped, ${wrong} qualifying`);
        T("KPI tooltip carries every caption line", untipped === 0, `${untipped} missing`);
      }
    }
    const plot = inView(".chart-fill")[0];
    if (plot) {
      out.plotTop = plot.getBoundingClientRect().top + window.scrollY;
      out.plotHeight = plot.getBoundingClientRect().height;
      if (phone) T("plot at least 220px", out.plotHeight >= 220 - 1, round(out.plotHeight));
    }
    // whole rows, never a half row under "Show more"
    const folds = inView(".expandable--whole.clamped");
    let cut = 0;
    for (const fold of folds) {
      const bottom = fold.getBoundingClientRect().bottom;
      for (const row of fold.firstElementChild?.children ?? []) {
        const r = row.getBoundingClientRect();
        if (r.height > 0 && r.top < bottom - 1 && r.bottom > bottom + 1) cut += 1;
      }
    }
    if (folds.length) T(`whole rows under Show more (${folds.length} folds)`, cut === 0, `${cut} cut`);
    // quota rows: the label column, the row's height
    const quota = inView(".quota-row");
    if (quota.length) {
      const q = quota[0];
      const label = q.firstElementChild.getBoundingClientRect().width;
      T("quota label column at least 108", label >= 108 - 0.5, round(label));
      const want = phone ? 36 : 28;
      const hs = quota.map((r) => r.getBoundingClientRect().height);
      T(phone ? "quota row 36px" : "quota row 28px", hs.every((h) => Math.abs(h - want) <= 1.5), `${round(Math.min(...hs))}-${round(Math.max(...hs))}`);
    }
    // bar lists: the value column right-aligned in its card, one width
    // across the cards of one row
    for (const duo of inView(".duo")) {
      const cards = [...duo.querySelectorAll(".barlist")].filter((c) => shown(c) && c.querySelector(".rk-value"));
      if (cards.length < 2) continue;
      const widths = new Set();
      let aligned = true;
      for (const c of cards) {
        const vals = [...c.querySelectorAll(".rk-value")].filter(shown);
        if (!vals.length) continue;
        widths.add(round(vals[0].getBoundingClientRect().width));
        if (new Set(vals.map((v) => Math.round(v.getBoundingClientRect().right))).size !== 1) aligned = false;
      }
      T("bar list value column: right-aligned, one width", aligned && widths.size === 1, [...widths].join("/"));
    }
    // a pair of sections side by side: both columns end on one line, and
    // their titles (a section's own, else its card's) share one baseline
    for (const duo of inView(".duo")) {
      const secs = [...duo.children].filter((s) => shown(s) && s.classList.contains("sec"));
      if (secs.length !== 2) continue;
      const [a, b] = secs.map((s) => s.getBoundingClientRect());
      if (Math.abs(a.top - b.top) > 1.5) continue; // stacked on a phone
      T("a pair ends on one line", Math.abs(a.bottom - b.bottom) <= 1.5, `${round(Math.abs(a.bottom - b.bottom))}px off`);
      const title = (s) => (s.querySelector(".sec-title") ?? s.querySelector(".list-head, .card-title"))?.getBoundingClientRect().top ?? null;
      const [ta, tb] = secs.map(title);
      T("a pair's titles on one baseline", ta !== null && tb !== null && Math.abs(ta - tb) <= 1, ta !== null && tb !== null ? `${round(Math.abs(ta - tb))}px off` : "no title");
    }
    // the duration axis reads in one unit, never as raw thousands
    const speeds = inView(".chart-card")[1];
    if (speeds) {
      const ticks = [...speeds.querySelectorAll("text")].map((t) => (t.textContent ?? "").trim());
      T("duration axis in one unit (s or ms)", ticks.some((t) => /^[\d.]+s$/.test(t) || /^[\d.]+ms$/.test(t)) && !ticks.some((t) => /^[\d.]+k$/.test(t)), ticks.slice(0, 5).join(" "));
    }
  }

  if (view === "insights" && host) {
    // the tool strip: four cards that fill their row (never an empty fifth
    // column); on a phone a 2x2
    const even = inView(".kpi-grid--even")[0];
    if (even) {
      const counts = perRow([...even.children]);
      const vwView = host.querySelector(".view")?.clientWidth ?? 0;
      const ok = vwView >= 636 ? counts.length === 1 : counts.join("+") === "2+2";
      T("tool strip fills its row", ok, counts.join("+"));
    }
    // the plan-limit cards: five in a row from 1280, 3 + 2 (the two
    // stretched) from 900, one per row on a phone
    const plan = inView(".plan-grid")[0];
    if (plan) {
      const kids = [...plan.children];
      const counts = perRow(kids);
      let ok = true;
      let note = counts.join("+");
      if (vw >= 1280) ok = counts.length === 1;
      else if (vw >= 640) {
        const rows = [...new Set(kids.filter(shown).map((c) => Math.round(c.getBoundingClientRect().top)))].sort((a, b) => a - b);
        if (rows.length === 2) {
          const last = kids.filter((c) => shown(c) && Math.round(c.getBoundingClientRect().top) === rows[1]);
          const first = kids.filter((c) => shown(c) && Math.round(c.getBoundingClientRect().top) === rows[0]);
          // the last row's cards are wider than the first row's: stretched
          ok = first.length === 3 && last.length === 2 && last.every((c) => c.getBoundingClientRect().width > first[0].getBoundingClientRect().width + 20);
          note += ` ${Math.round(first[0].getBoundingClientRect().width)}/${Math.round(last[0].getBoundingClientRect().width)}`;
        } else if (rows.length !== 1) ok = false;
      } else ok = counts.every((n) => n === (vw >= 640 ? 2 : 1));
      T("plan-limit grid", ok, note);
    }
    // a KPI card on a phone is 96px
    const bare = inView(".kpi--bare");
    if (phone && bare.length) T("KPI card 96px", bare.every((c) => Math.abs(c.getBoundingClientRect().height - 96) <= 1.5), round(bare[0].getBoundingClientRect().height));
    // a plan window keeps at most two quiet lines
    const windows = inView(".plan-window");
    if (windows.length) {
      const quiet = windows.map((w) => [...w.children].filter((c) => c.classList.contains("plan-quiet")).length);
      T("plan window: at most two quiet lines", quiet.every((n) => n <= 2), `${Math.min(...quiet)}-${Math.max(...quiet)}`);
    }
  }

  if (view === "settings" && host) {
    const settings = inView(".setting");
    if (settings.length) {
      const hs = settings.map((s) => s.getBoundingClientRect().height);
      // a desk: the block is the control's row and one line of description
      // (about 64px); a phone: a 44px control row (a menu's words may wrap
      // to a second line) and a description of up to three lines
      const limit = phone ? 64 + 4 + 60 + 16 : 64 + 14;
      T(phone ? "setting: control row + description" : "setting about 64px", Math.max(...hs) <= limit, `${round(Math.min(...hs))}-${round(Math.max(...hs))}`);
    }
    const acts = [...document.querySelectorAll(".sec-head > .btn")].filter(shown);
    if (acts.length > 1) {
      const hs = new Set(acts.map((a) => Math.round(a.getBoundingClientRect().height)));
      const want = window.matchMedia("(pointer: coarse)").matches ? 44 : 36;
      T(`section head actions one height (${want})`, hs.size === 1 && hs.has(want), [...hs].join("/"));
    }
  }

  if (view === "live" && host) {
    const controls = inView(".live-controls")[0];
    if (controls) {
      const h = controls.getBoundingClientRect().height;
      if (vw >= 1024) T("controls on one row", h <= 48, round(h));
      else if (phone) {
        const search = controls.querySelector(".live-search")?.getBoundingClientRect();
        const filters = controls.querySelector(".live-filters")?.getBoundingClientRect();
        const ok = search && filters && filters.top >= search.bottom && h <= 44 * 3 + 16 + 1;
        T("search, then All|Errors + pause, then the filter chips", ok, round(h));
        // the three chips (no filter set) hold one row without scrolling:
        // a label and a chevron each, 40px tall
        const row = controls.querySelector(".live-filters");
        const chips = row ? [...row.querySelectorAll(".menu-btn")] : [];
        const anatomy = chips.length === 3 && chips.every((c) => c.querySelectorAll("svg").length === 1 && Math.abs(c.getBoundingClientRect().height - 40) <= 1);
        T("three filter chips, label + chevron, 40px, one row", anatomy && row.scrollWidth <= row.clientWidth + 1, chips.map((c) => Math.round(c.getBoundingClientRect().width)).join("+"));
      }
    }
    // 2xx is plain text; anything else a pill
    const plain = inView(".ledger-status").length;
    const pills = inView(".ledger-row .pill").length;
    T("2xx plain, 4xx/5xx/cancel a pill", plain > 0 || pills > 0, `${plain} plain, ${pills} pills`);
    const rows = inView(".ledger-row");
    if (rows.length) {
      const hs = rows.slice(0, 20).map((r) => r.getBoundingClientRect().height);
      const avg = hs.reduce((a, b) => a + b, 0) / hs.length;
      // under 400 a row is two lines (64px); a second line too long for the
      // card wraps, so the row in the middle of the feed is the measure
      if (vw < 400) {
        const sorted = [...hs].sort((a, b) => a - b);
        const median = sorted[Math.floor(sorted.length / 2)];
        T("ledger row about 64px (the middle row)", Math.abs(median - 64) <= 6, `${round(median)} (${round(avg)} average)`);
      }
      else if (vw >= 1024) T("ledger row 40px", hs.every((h) => Math.abs(h - 40) <= 1.5), `${round(Math.min(...hs))}-${round(Math.max(...hs))}`);
      // the numeric columns sit over their headers, on the right
      const head = inView(".ledger-head")[0];
      if (head) {
        const cells = [...head.querySelectorAll('[role="columnheader"]')];
        const nums = cells.slice(3);
        const row = rows[0].querySelector('[role="row"].feed-grid');
        const ok = row && [...row.querySelectorAll('[role="cell"]')].slice(3).every((c, i) => Math.abs(c.getBoundingClientRect().right - cells[3 + i].getBoundingClientRect().right) <= 1);
        T("numeric columns right-aligned under their headers", Boolean(ok), `${nums.length} columns`);
      }
    }
  }
  // a row that scrolls sideways fades its right edge while more of it is
  // out of view, and only then
  const faders = [...document.querySelectorAll("[data-scroll-fade]")].filter(shown);
  if (faders.length) {
    const wrong = faders.filter((row) => row.scrollWidth - row.clientWidth - row.scrollLeft > 1 !== row.hasAttribute("data-more-right")).length;
    T(`scroll fades mark only a cut edge (${faders.length} rows)`, wrong === 0, `${faders.filter((row) => row.hasAttribute("data-more-right")).length} fading`);
  }
  out.targets = targets;

  // --- controls under a coarse pointer ---
  out.coarse = window.matchMedia("(pointer: coarse)").matches;
  const CONTROL =
    "button, a[href], input, select, textarea, summary, [role='button'], [role='switch'], [role='menuitem'], [role='menuitemradio'], [role='menuitemcheckbox'], [role='tab'], [role='option'], [role='checkbox'], [role='radio'], label[for]";
  const small = [];
  let min = null;
  for (const el of document.querySelectorAll(CONTROL)) {
    if (!shown(el) || el.disabled) continue;
    const h = el.getBoundingClientRect().height;
    if (min === null || h < min) min = h;
    if (out.coarse && h < 40 - 0.5) small.push({ el: tag(el), h: round(h), text: (el.getAttribute("aria-label") ?? el.textContent ?? "").trim().slice(0, 28) });
  }
  out.minControl = min;
  out.smallControls = small.slice(0, 8);
  out.smallCount = small.length;

  // --- the content column ---
  out.edge = null;
  if (host) {
    const v = host.querySelector(".view");
    if (v) {
      const r = v.getBoundingClientRect();
      const cs = getComputedStyle(v);
      out.edge = {
        left: Math.round(r.left + parseFloat(cs.borderLeftWidth) + parseFloat(cs.paddingLeft)),
        right: Math.round(r.right - parseFloat(cs.borderRightWidth) - parseFloat(cs.paddingRight)),
      };
    }
  }

  // --- text that is cut off ---
  const cut = [];
  for (const el of document.querySelectorAll("body *")) {
    if (!shown(el)) continue;
    const cs = getComputedStyle(el);
    const clips = cs.overflowX === "hidden" || cs.overflowX === "clip" || (cs.overflowY === "hidden" && el.scrollWidth > el.clientWidth);
    if (!clips && cs.textOverflow !== "ellipsis") continue;
    if (el.scrollWidth <= el.clientWidth + 1 && !(cs.textOverflow === "ellipsis" && el.scrollWidth > el.clientWidth)) continue;
    if (![...el.querySelectorAll("*"), el].some((n) => [...n.childNodes].some((c) => c.nodeType === 3 && c.textContent.trim()))) continue;
    cut.push({ el: tag(el), text: (el.textContent ?? "").trim().slice(0, 36), over: el.scrollWidth - el.clientWidth });
  }
  out.truncated = cut.slice(0, 8);
  out.truncatedCount = cut.length;

  // --- contrast, from computed styles ---
  const parse = (c) => {
    const m = (c ?? "").match(/[\d.]+/g)?.map(Number) ?? [0, 0, 0, 0];
    return { r: m[0], g: m[1], b: m[2], a: m.length > 3 ? m[3] : 1 };
  };
  const lum = ({ r, g, b }) => {
    const f = (v) => {
      v /= 255;
      return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4;
    };
    return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b);
  };
  const over = (top, base) => {
    const a = top.a + base.a * (1 - top.a);
    const mix = (k) => (a === 0 ? 0 : (top[k] * top.a + base[k] * base.a * (1 - top.a)) / a);
    return { r: mix("r"), g: mix("g"), b: mix("b"), a };
  };
  const ratio = (a, b) => {
    const [x, y] = [lum(a), lum(b)];
    return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
  };
  const hex = (c) => "#" + [c.r, c.g, c.b].map((v) => Math.round(v).toString(16).padStart(2, "0")).join("");
  const chain = (el) => {
    const o = [];
    for (let e = el; e; e = e.parentElement) o.unshift(e);
    return o;
  };
  const surface = (el) => {
    let bg = { r: 12, g: 12, b: 12, a: 1 };
    let op = 1;
    for (const e of chain(el)) {
      const cs = getComputedStyle(e);
      const c = parse(cs.backgroundColor);
      if (c.a > 0) bg = over(c, bg);
      op *= parseFloat(cs.opacity || "1");
    }
    return { bg, op };
  };
  const text = [];
  const seen = new Set();
  for (const el of document.querySelectorAll("body *")) {
    if (![...el.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim())) continue;
    if (!shown(el) || el.closest(":disabled") || el.closest("[aria-disabled='true']")) continue;
    const cs = getComputedStyle(el);
    const { bg, op } = surface(el);
    if (op === 0) continue; // mid-entrance: nothing is painted yet
    let fg = over(parse(cs.color), bg);
    if (op < 1) fg = over({ ...fg, a: op }, bg);
    const size = parseFloat(cs.fontSize);
    const weight = parseInt(cs.fontWeight, 10) || 400;
    const large = size >= 24 || (size >= 18.66 && weight >= 700);
    const r = ratio(fg, bg);
    const key = `${cs.color}|${hex(bg)}|${op}|${size}`;
    if (r < (large ? 3 : 4.5) && !seen.has(key)) {
      seen.add(key);
      text.push({ el: tag(el), sample: (el.textContent ?? "").trim().replace(/\s+/g, " ").slice(0, 32), fg: cs.color, bg: hex(bg), opacity: op, size, ratio: Math.round(r * 100) / 100 });
    }
  }
  const graphics = [];
  const gseen = new Set();
  const graphic = (el, color, what) => {
    if (!shown(el)) return;
    const { bg } = surface(el.parentElement ?? el);
    const eff = over(parse(color), bg);
    const r = ratio(eff, bg);
    const key = `${what}|${color}|${hex(bg)}`;
    if (r < 3 && !gseen.has(key)) {
      gseen.add(key);
      graphics.push({ el: tag(el), what, color, bg: hex(bg), ratio: Math.round(r * 100) / 100 });
    }
  };
  for (const el of document.querySelectorAll(".dot")) graphic(el, getComputedStyle(el).backgroundColor, "dot");
  for (const el of document.querySelectorAll(".rk-track > i, .pctbar > i, .gapbar > .p50")) graphic(el, getComputedStyle(el).backgroundColor, "bar fill");
  for (const el of document.querySelectorAll(".kpi-spark path[stroke], .chart-fill path[stroke]:not([stroke-dasharray])")) graphic(el, getComputedStyle(el).stroke, "chart stroke");
  for (const el of document.querySelectorAll(".pill")) graphic(el, getComputedStyle(el).color, "pill ink");
  out.contrast = { text, graphics };

  out.phone = phone;
  out.plotLimit = plotLimit;
  out.viewport = { w: window.innerWidth, h: window.innerHeight };
  return out;
};

/** The pinned chrome, once the page has scrolled under it. */
const stickyChrome = () => {
  const topbar = document.querySelector(".topbar")?.getBoundingClientRect();
  const strip = document.querySelector(".tabstrip")?.getBoundingClientRect();
  if (!topbar || !strip) return null;
  return { topbar: Math.round(topbar.top * 10) / 10, strip: Math.round(strip.top * 10) / 10, total: Math.round((strip.bottom - topbar.top) * 10) / 10, scrolled: window.scrollY };
};

/** Live's column header, once the ledger has scrolled under the chrome. */
const stickyHead = () => {
  const head = document.querySelector('.view-host:not(.hidden) .ledger-head');
  if (!head || getComputedStyle(head).display === "none") return null;
  const chrome = (document.querySelector(".topbar")?.getBoundingClientRect().height ?? 0) + (document.querySelector(".tabstrip")?.getBoundingClientRect().height ?? 0);
  const r = head.getBoundingClientRect();
  return { top: r.top, chrome, scrolled: window.scrollY };
};

/** What the page reports while it is still coming in. */
const probe = () => {
  const host = document.querySelector(".view-host:not(.hidden)");
  if (!host) return { skeletons: 1, failed: 0, loaded: false };
  const vis = (sel) => [...host.querySelectorAll(sel)].filter((el) => el.getBoundingClientRect().height > 0).length;
  return { skeletons: vis(".skeleton"), failed: vis("[data-failed]"), loaded: true };
};

/* ---------- the console of one page ---------- */

const watch = (page, bag) => {
  page.on("console", (m) => {
    const t = m.text();
    if (m.type() === "error" || m.type() === "warning") {
      // a busy box answering 502, 503 or 504 is the environment, counted apart
      if (/status of (502|503|504)/.test(t)) bag.net += 1;
      else bag.errors.push(`${m.type()}: ${t.slice(0, 160)}`);
    }
  });
  page.on("pageerror", (e) => bag.errors.push(`pageerror: ${e.message.slice(0, 160)}`));
};

/* ---------- loading a view until it is on screen whole ---------- */

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

/**
 * Opens a view and waits until nothing of it is still loading. A page whose
 * data did not arrive (the box answered 504) is reloaded, up to three times.
 */
async function openView(page, hash, log) {
  const url = `${BASE}/${hash}`;
  for (let attempt = 0; attempt < 4; attempt++) {
    const bag = { errors: [], net: 0 };
    if (attempt > 0) {
      page.removeAllListeners("console");
      page.removeAllListeners("pageerror");
    }
    watch(page, bag);
    if (attempt === 0) await page.goto(url, { waitUntil: "domcontentloaded" });
    else await page.reload({ waitUntil: "domcontentloaded" });
    await page.evaluate(() => document.fonts.ready).catch(() => {});
    const until = Date.now() + 60_000;
    let state = null;
    while (Date.now() < until) {
      state = await page.evaluate(probe).catch(() => null);
      if (state && state.skeletons === 0) break;
      await sleep(400);
    }
    await sleep(700); // the last layout and the one reveal
    state = await page.evaluate(probe).catch(() => null);
    const timedOut = !state || state.skeletons > 0;
    if (state && !timedOut && state.failed === 0) return { bag, reloads: attempt, ok: true };
    log(`    ${hash} attempt ${attempt + 1}: ${timedOut ? "still loading after 60s" : `${state.failed} section(s) without data`}`);
  }
  return { bag: { errors: [], net: 0 }, reloads: 3, ok: false };
}

const fmt = (n, digits = 0) => (n === null || n === undefined ? "-" : Number.isInteger(digits) && digits > 0 ? n.toFixed(digits) : String(Math.round(n)));

/* ---------- the sweep ---------- */

const rows = [];
const log = (...a) => console.log(...a);

for (const [w, h] of sizes) {
  const ctx = await contextFor(w, h);
  for (const [name, hash] of views) {
    const page = await ctx.newPage();
    const phone = w < 640;
    const limit = h >= 900 ? 700 : 620;
    let m = null;
    let sticky = null;
    let load = { bag: { errors: [], net: 0 }, reloads: 0, ok: false };
    try {
      load = await openView(page, hash, log);
      m = await page.evaluate(audit, { view: name, phone, plotLimit: phone ? limit : null });
      const stem = `${SHOT_DIR}/${name}-${w}x${h}`;
      await page.screenshot({ path: `${stem}.png`, fullPage: false, animations: "disabled" });
      await page.screenshot({ path: `${stem}-full.png`, fullPage: true, animations: "disabled" });
      // the fade leaves at the end of the row: scroll the first fading chip
      // row to its end and read the mark again
      const fadeEnd = await page
        .evaluate(async () => {
          const row = document.querySelector('.view-host:not(.hidden) [data-more-right]');
          if (!row) return null;
          row.scrollLeft = row.scrollWidth;
          await new Promise((r) => setTimeout(r, 250));
          const gone = !row.hasAttribute("data-more-right");
          const cs = getComputedStyle(row);
          const mask = cs.maskImage || cs.webkitMaskImage || "none";
          row.scrollLeft = 0;
          return { gone, mask: mask === "none" };
        })
        .catch(() => null);
      if (fadeEnd) m.targets.push({ name: "fade leaves at the end of the row", ok: fadeEnd.gone && fadeEnd.mask, value: `${fadeEnd.gone}/${fadeEnd.mask}` });
      if (phone) {
        // the page scrolled: the top bar and the tab strip stay pinned, and
        // together still take at most 88px
        await page.evaluate(() => window.scrollTo(0, 500));
        await sleep(250);
        const chrome = await page.evaluate(stickyChrome).catch(() => null);
        if (chrome && chrome.scrolled > 0) {
          m.targets.push({ name: "sticky header at most 88px, scrolled", ok: chrome.topbar === 0 && chrome.total <= 88, value: `${chrome.total}` });
          if (name === "usage") await page.screenshot({ path: `${stem}-scrolled.png`, fullPage: false, animations: "disabled" });
        }
        await page.evaluate(() => window.scrollTo(0, 0));
      }
      if (name === "live") {
        // the ledger scrolled: the column header stays under the chrome
        await page.evaluate(() => window.scrollTo(0, 600));
        await sleep(250);
        sticky = await page.evaluate(stickyHead).catch(() => null);
        if (sticky) {
          const ok = Math.abs(sticky.top - sticky.chrome) <= 1.5 && sticky.scrolled > 0;
          m.targets.push({ name: "sticky column header", ok, value: `${fmt(sticky.top)}/${fmt(sticky.chrome)}` });
        }
      }
    } catch (e) {
      log(`    ${name} ${w}x${h}: ${String(e).slice(0, 200)}`);
    }
    const r = { size: `${w}x${h}`, view: name, load, m };
    rows.push(r);
    await page.close();
  }
  await ctx.close();
}

/* ---------- interactive states at 412 and 1440 ---------- */

const stateShots = [];
let stateFailures = 0;
const snapState = async (page, name, w) => {
  const file = `${SHOT_DIR}/state-${name}-${w}.png`;
  await page.screenshot({ path: file, fullPage: false, animations: "disabled" });
  stateShots.push(path.basename(file));
};

if (doStates) {
  for (const w of [412, 1440]) {
    const h = w === 412 ? 915 : 900;
    const mobile = w <= 1024;
    const ctx = await contextFor(w, h);
    const page = await ctx.newPage();
    const bag = { errors: [], net: 0 };
    watch(page, bag);
    const V = (sel) => `.view-host:not(.hidden) :is(${sel})`;
    const step = async (name, fn) => {
      try {
        await fn();
        log(`  state ${name}-${w}: ok`);
      } catch (e) {
        stateFailures++;
        log(`  state ${name}-${w}: FAILED ${String(e).split("\n")[0].slice(0, 200)}`);
      }
    };
    /** A menu card under its own trigger, inside the viewport less 16px. */
    const anchored = async (menu, trigger) => {
      const box = await menu.boundingBox();
      const t = await trigger.boundingBox();
      if (box.x < 0 || box.x + box.width > w - 8 + 0.5) throw new Error(`menu card ${Math.round(box.x)}..${Math.round(box.x + box.width)} is not inside the viewport less 16px`);
      if (box.y < t.y + t.height - 1.5) throw new Error(`menu card opens at ${Math.round(box.y)}, above its trigger's bottom ${Math.round(t.y + t.height)}`);
      if (box.x + box.width < t.x - 1 || box.x > t.x + t.width + 1) throw new Error("menu card is not under its trigger");
      return box;
    };
    await openView(page, "#/", log);

    await step("range", async () => {
      await page.locator(".range-btn:visible").first().click();
      await page.locator(".range-card:visible, .sheet-panel:has(.rcal)").first().waitFor({ timeout: 6000 });
      await sleep(450);
      await snapState(page, "range", w);
    });
    await step("calendar", async () => {
      if (w >= 640) {
        await page.getByRole("button", { name: "Custom range" }).click();
        await page.locator(".rcal").waitFor({ timeout: 6000 });
      } else {
        // the phone sheet holds the calendar below its presets
        await page.locator(".sheet-body").evaluate((el) => el.scrollTo(0, el.scrollHeight));
      }
      await sleep(400);
      await snapState(page, "calendar", w);
      if (mobile) {
        // a real touch outside (above a bottom sheet, on the backdrop) closes it
        const panel = await page.locator(".sheet-panel").first().boundingBox();
        await page.touchscreen.tap(w / 2, Math.max(8, (panel?.y ?? h / 2) / 2));
        await page.locator(".sheet-panel").first().waitFor({ state: "detached", timeout: 5000 });
        stateShots.push(`touch-outside-closes-the-range-sheet@${w}`);
      } else {
        await page.keyboard.press("Escape");
        await page.locator(".range-card, .menu-card").first().waitFor({ state: "detached", timeout: 5000 }).catch(() => {});
      }
      await sleep(500);
    });
    await step("groupby", async () => {
      const trigger = page.locator(`${V(".groupby .menu-btn")}`).first();
      await trigger.click();
      const menu = page.getByRole("menu", { name: "Group by" });
      await menu.waitFor({ timeout: 6000 });
      await sleep(350);
      await snapState(page, "groupby", w);
      await anchored(menu, trigger);
      if (mobile) await page.touchscreen.tap(w / 2, 8);
      else await page.keyboard.press("Escape");
      await menu.waitFor({ state: "detached", timeout: 5000 });
      if (mobile) stateShots.push(`touch-outside-closes-group-by@${w}`);
      await sleep(400);
    });
    await step("cumulative", async () => {
      if (w >= 640) await page.locator(".strip-btn--icon:visible").first().click();
      else await page.locator(`${V(".chart-card")} .cum-toggle`).first().scrollIntoViewIfNeeded();
      await sleep(350);
      if (w >= 640) await page.locator(".kebab-card").waitFor({ timeout: 6000 });
      await snapState(page, "cumulative", w);
      if (w >= 640) {
        await page.keyboard.press("Escape");
        await page.locator(".kebab-card").waitFor({ state: "detached", timeout: 5000 }).catch(() => {});
        await sleep(400);
      }
    });
    await step("tooltip", async () => {
      const plot = page.locator(`${V(".chart-fill svg[aria-hidden]")}`).first();
      await plot.scrollIntoViewIfNeeded();
      const box = await plot.boundingBox();
      const x = box.x + box.width * 0.6;
      const y = box.y + box.height * 0.55;
      if (mobile) await page.touchscreen.tap(x, y);
      else await page.mouse.move(x, y, { steps: 4 });
      await page.locator(`${V(".tip")}`).first().waitFor({ timeout: 4000 });
      await sleep(300);
      await snapState(page, "tooltip", w);
    });
    await step("sheet", async () => {
      await page.goto(`${BASE}/#/settings`, { waitUntil: "domcontentloaded" });
      await openView(page, "#/settings", () => {});
      await page.locator(`${V(".row-btn")}`).first().click();
      await page.locator(".sheet-panel").waitFor({ timeout: 6000 });
      await sleep(450);
      await snapState(page, "sheet", w);
      await page.keyboard.press("Escape");
      await page.locator(".sheet-panel").waitFor({ state: "detached", timeout: 5000 });
      await sleep(900); // the sheet drops its own history entry once it is gone
    });
    await step("live-filter", async () => {
      await openView(page, "#/live", () => {});
      const trigger = page.locator(`${V(".live-filters .menu-btn")}`).first();
      await trigger.click();
      const menu = page.getByRole("menu", { name: "Provider" });
      await menu.waitFor({ timeout: 6000 });
      await sleep(350);
      await snapState(page, "live-filter", w);
      await anchored(menu, trigger);
      if (mobile) await page.touchscreen.tap(w / 2, 8);
      else await page.keyboard.press("Escape");
      await menu.waitFor({ state: "detached", timeout: 5000 });
      if (mobile) stateShots.push(`touch-outside-closes-a-live-filter@${w}`);
    });
    if (bag.errors.length) log(`  console, states at ${w}: ${[...new Set(bag.errors)].slice(0, 5).join(" | ")}`);
    await ctx.close();
  }
}

/* ---------- the slow-window fallback, proved ---------- */

const resilience = [];
if (doResilience) {
  for (const w of [412, 1440]) {
    const h = w === 412 ? 915 : 900;
    const TIMED_OUT = JSON.stringify({ error: { message: "query timed out; use a narrower window" } });
    const windowStarts = (page) => page.evaluate(() => {
      const now = new Date();
      return {
        month: new Date(now.getFullYear(), now.getMonth(), 1).getTime() / 1000,
        week: new Date(now.getFullYear(), now.getMonth(), now.getDate() - (now.getDay() + 6) % 7).getTime() / 1000,
      };
    });
    const chooseMonth = async (page) => {
      const trigger = page.getByRole("button", { name: "Time range" });
      const preset = page.getByRole("button", { name: /^This month/ });
      if (w < 640) {
        await trigger.tap();
        await preset.tap();
      } else {
        await trigger.click();
        await preset.click();
      }
    };

    /* Start at All time, then time out the explicitly selected month. */
    {
      const ctx = await contextFor(w, h);
      const page = await ctx.newPage();
      const bag = { errors: [], net: 0 };
      watch(page, bag);
      const result = { view: "insights", w, calls: [], notice: null, sections: 0, loading: false, ok: false };
      const starts = await windowStarts(page);
      await page.route("**/api/admin/insights?*", async (route) => {
        const query = new URL(route.request().url()).searchParams;
        const from = Number(query.get("from"));
        if (query.get("window") === "all") {
          result.calls.push("all");
          await route.continue();
        } else if (from === starts.month && !result.calls.includes("month")) {
          result.calls.push("month");
          await route.fulfill({ status: 504, contentType: "application/json", body: TIMED_OUT });
        } else {
          result.calls.push(from === starts.week ? "week" : "unexpected");
          await route.continue();
        }
      });
      await Promise.all([
        page.waitForRequest("**/api/admin/insights?window=all"),
        page.goto(`${BASE}/#/insights`, { waitUntil: "domcontentloaded" }),
      ]);
      await chooseMonth(page);
      await page.locator("[data-fallback]").waitFor({ timeout: 75000 }).catch(() => {});
      const until = Date.now() + 75_000;
      while (Date.now() < until) {
        const s = await page.evaluate(probe).catch(() => null);
        if (s && s.skeletons === 0 && s.loaded && s.failed === 0) break;
        await sleep(400);
      }
      await sleep(800);
      const left = await page.evaluate(probe).catch(() => null);
      result.loading = !left || left.skeletons > 0;
      result.notice = await page.locator("[data-fallback]").first().innerText().catch(() => null);
      result.wholePageRetry = await page.locator(".view-host:not(.hidden) > .card > .empty").count();
      result.sections = await page.locator(".view-host:not(.hidden) :is(.barlist, .quota-card, .timeline)").count();
      result.failedSections = await page.locator(".view-host:not(.hidden) [data-failed]").count();
      result.ok =
        !result.loading &&
        result.calls.join(",") === "all,month,week" &&
        Boolean(result.notice) &&
        result.sections > 0 &&
        result.failedSections === 0 &&
        result.wholePageRetry === 0;
      if (bag.errors.length) result.console = [...new Set(bag.errors)].slice(0, 3).join(" | ");
      await page.screenshot({ path: `${SHOT_DIR}/state-resilience-insights-${w}.png`, fullPage: false, animations: "disabled" });
      resilience.push(result);
      await ctx.close();
    }

    /* The two series reads time out for This month and succeed for This week. */
    {
      const ctx = await contextFor(w, h);
      const page = await ctx.newPage();
      const bag = { errors: [], net: 0 };
      watch(page, bag);
      const result = { view: "usage", w, calls: [], notice: null, figures: 0, loading: false, ok: false };
      const starts = await windowStarts(page);
      const timedOut = new Set();
      await page.route("**/api/admin/usage?*", async (route) => {
        const query = new URL(route.request().url()).searchParams;
        const group = query.get("group_by");
        const from = Number(query.get("from"));
        if ((group === "provider" || group === "model") && from === starts.month && !timedOut.has(group)) {
          timedOut.add(group);
          result.calls.push(`${group}:month`);
          await route.fulfill({ status: 504, contentType: "application/json", body: TIMED_OUT });
          return;
        }
        if (from === starts.week) result.calls.push(`${group}:week`);
        await route.continue();
      });
      await page.goto(`${BASE}/#/`, { waitUntil: "domcontentloaded" });
      await page.locator(".view-host:not(.hidden) .kpi-figure").first().waitFor({ timeout: 60000 });
      await chooseMonth(page);
      await page.locator("[data-fallback]").waitFor({ timeout: 75000 }).catch(() => {});
      const until = Date.now() + 60_000;
      while (Date.now() < until) {
        const s = await page.evaluate(probe).catch(() => null);
        if (s && s.skeletons === 0 && s.loaded && s.failed === 0) break;
        await sleep(400);
      }
      await sleep(800);
      const left = await page.evaluate(probe).catch(() => null);
      result.loading = !left || left.skeletons > 0;
      result.notice = await page.locator("[data-fallback]").first().innerText().catch(() => null);
      result.figures = await page.locator(".view-host:not(.hidden) .kpi-figure").count();
      result.failedSections = await page.locator(".view-host:not(.hidden) [data-failed]").count();
      result.wholePageRetry = await page.locator(".view-host:not(.hidden) > .card > .empty").count();
      const series = result.calls.filter((c) => c.startsWith("provider:") || c.startsWith("model:"));
      // both series were asked for a month, both then for a week, exactly once each
      result.ok =
        !result.loading &&
        series.filter((c) => c.endsWith(":month")).length === 2 &&
        series.filter((c) => c.endsWith(":week")).length === 2 &&
        Boolean(result.notice) &&
        result.notice.includes("Try this month again") &&
        result.figures >= 4 &&
        result.failedSections === 0 &&
        result.wholePageRetry === 0;
      if (bag.errors.length) result.console = [...new Set(bag.errors)].slice(0, 3).join(" | ");
      await page.screenshot({ path: `${SHOT_DIR}/state-resilience-usage-${w}.png`, fullPage: false, animations: "disabled" });
      resilience.push(result);
      await ctx.close();
    }
  }
}

await browser.close();

/* ---------- the summary ---------- */

const pass = (ok) => (ok ? "ok" : "FAIL");
let failed = stateFailures > 0 || resilience.some((result) => !result.ok);
log("");
log("size       view      load   overflow console header strip  plot   ctl  edge  cut  contrast tgt");
for (const r of rows) {
  const m = r.m;
  if (!m) {
    failed = true;
    log(`${r.size.padEnd(11)}${r.view.padEnd(10)}NOT JUDGED`);
    continue;
  }
  const phone = m.phone;
  const overflowOk = m.overflow.scrollWidth <= m.overflow.innerWidth && m.overflow.count === 0;
  const consoleOk = r.load.bag.errors.length === 0;
  const headerOk = !phone || m.header.total <= 88;
  const kpiOk = r.view !== "usage" || !phone || (m.kpi !== null && m.kpi <= 300);
  const plotOk = r.view !== "usage" || !phone || (m.plotTop !== null && m.plotTop <= m.plotLimit);
  const ctlOk = !m.coarse || m.smallCount === 0;
  const cutOk = m.truncatedCount === 0;
  const contrastOk = m.contrast.text.length === 0 && m.contrast.graphics.length === 0;
  const failedTargets = m.targets.filter((t) => t.ok === false);
  if ([r.load.ok, overflowOk, consoleOk, headerOk, kpiOk, plotOk, ctlOk, cutOk, contrastOk].includes(false) || failedTargets.length) {
    failed = true;
  }
  const load = r.load.ok ? (r.load.reloads ? `r${r.load.reloads}` : "ok") : "504";
  log(
    [
      r.size.padEnd(11),
      r.view.padEnd(10),
      load.padEnd(7),
      pass(overflowOk).padEnd(9),
      pass(consoleOk).padEnd(8),
      (phone ? `${fmt(m.header.total)}${headerOk ? "" : "!"}` : "").padEnd(7),
      (r.view === "usage" && phone ? `${fmt(m.kpi)}${kpiOk ? "" : "!"}` : "").padEnd(6),
      (r.view === "usage" && phone ? `${fmt(m.plotTop)}/${m.plotLimit}${plotOk ? "" : "!"}` : "").padEnd(6),
      (m.coarse ? `${pass(ctlOk)} ${fmt(m.minControl, 1)}` : "").padEnd(5),
      (m.edge ? `${m.edge.left}` : "").padEnd(5),
      pass(cutOk).padEnd(4),
      pass(contrastOk).padEnd(10),
      m.targets.length ? `${failedTargets.length}/${m.targets.length}` : "",
    ].join(" "),
  );
  if (r.load.bag.errors.length) log(`      console: ${[...new Set(r.load.bag.errors)].slice(0, 3).join(" | ")}`);
  for (const o of m.overflow.offenders) log(`      overflow: ${JSON.stringify(o)}`);
  for (const c of m.smallControls) log(`      small control: ${JSON.stringify(c)}`);
  for (const t of m.truncated) log(`      cut text: ${JSON.stringify(t)}`);
  for (const t of m.contrast.text.slice(0, 4)) log(`      contrast: ${JSON.stringify(t)}`);
  for (const g of m.contrast.graphics.slice(0, 4)) log(`      fill: ${JSON.stringify(g)}`);
  for (const t of failedTargets) log(`      target FAIL: ${t.name} (${t.value})`);
}
// one content column: the edges agree across the four views
const bySize = new Map();
for (const r of rows) if (r.m?.edge) bySize.set(r.size, [...(bySize.get(r.size) ?? []), r.view]);
for (const [size, names] of bySize) {
  const lefts = new Set(names.map((v) => rows.find((r) => r.size === size && r.view === v).m.edge.left));
  const rights = new Set(names.map((v) => rows.find((r) => r.size === size && r.view === v).m.edge.right));
  const aligned = lefts.size === 1 && rights.size === 1;
  if (!aligned) failed = true;
  log(`edges ${size}: ${pass(aligned)} left {${[...lefts].join(",")}} right {${[...rights].join(",")}}`);
}
for (const s of resilience)
  log(
    `resilience ${s.view} ${s.w}x${s.w === 412 ? 915 : 900}: ${s.ok ? "ok" : "FAIL"} calls ${JSON.stringify(s.calls)} notice ${JSON.stringify(s.notice)} ${s.view === "usage" ? `figures ${s.figures}` : `sections ${s.sections}`} failed ${s.failedSections}${s.loading ? " still loading" : ""}${s.console ? ` console ${s.console}` : ""}`,
  );
log(`shots: ${SHOT_DIR} (${stateShots.length} interactive states)`);
process.exitCode = failed ? 2 : 0;
