#!/usr/bin/env python3
"""Responsive audit of the built panel, on the night-ops markup.

This supersedes `responsive-check.mjs`, which measures the panel before the
rebuild (its tab strip, 88px KPI cards, a 40px ledger row) and reads its
session from a proxy outside this repository.

Needs no engine. `web/tests/mock_panel.py` serves `web/dist` and answers
`/api/admin/*`; this script layers a fuller fleet on its fixtures (accounts
with quota windows, keys, environments, a model catalog, a month of usage
and a live backlog) and holds the event stream open, so every section has
something to draw.

    python3 web/scripts/design-audit.py                       # four views, ten widths
    python3 web/scripts/design-audit.py --sizes 390x844,1440x900 --views usage,settings
    python3 web/scripts/design-audit.py --shots .work/design-audit   # a screenshot per page too

What it measures on every page, from computed styles:

  - overflow: nothing sticks out of the viewport unless it sits in a
    container of its own that scrolls sideways;
  - cut: no text is clipped by its box;
  - ctl: under a coarse pointer every control is 44px on each axis;
  - contrast: every text pair clears 4.5:1 (3:1 when large) and every
    lamp, provider mark, bar fill and chart stroke clears 3:1 against what
    it is drawn on. Axis rules and grid lines are scaffolding, not measured;
  - console: no errors.

The exit code is non-zero when any page fails. The table is printed, and
written with every offender to `<out>/audit.json`.
"""

import argparse
import json
import math
import pathlib
import random
import sys
import threading
import time
from datetime import datetime, timedelta, timezone
from urllib.parse import parse_qs, urlparse

WEB = pathlib.Path(__file__).resolve().parents[1]
sys.path.insert(0, str(WEB / "tests"))

import mock_panel as mp  # noqa: E402
from playwright.sync_api import sync_playwright  # noqa: E402

SECOND = timedelta(seconds=1)
H = timedelta(hours=1)
MIN = timedelta(minutes=1)
DAY = timedelta(days=1)
ANDROID = "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36"
IPAD = "Mozilla/5.0 (iPad; CPU OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1"
VIEWS = (("usage", "#/"), ("insights", "#/insights"), ("settings", "#/settings"), ("live", "#/live"))
SIZES = "320x640,360x800,390x844,844x390,768x1024,834x1194,1024x768,1280x800,1440x900,1920x1080"
NO_SKELETON = """() => ![...document.querySelectorAll('.view-host:not(.hidden) .skeleton')]
  .some(e => e.getBoundingClientRect().height > 0)"""

# ---------------------------------------------------------------- fixtures


def hold_stream():
    """The mock ends the event stream at once (Live then says "disconnected").
    Held open instead, the feed reads live, as it does in front of an engine."""
    original = mp.MockPanel._handler

    def patched(self):
        class Held(original(self)):
            def do_GET(self):
                if urlparse(self.path).path != "/api/admin/events/stream":
                    return super().do_GET()
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.send_header("Cache-Control", "no-store")
                self.end_headers()
                try:
                    self.wfile.write(b": connected\n\n")
                    self.wfile.flush()
                except OSError:
                    return
                threading.Event().wait()

        return Held

    mp.MockPanel._handler = patched


def iso(dt):
    return mp.iso(dt)


def window(key, label, used, seconds, resets_at):
    return mp.window(key, label, used, seconds, resets_at)


def accounts(now):
    """Six accounts in the states a fleet can be in, plus a custom one waiting
    for a restart."""
    captured = iso(now - 2 * MIN)
    five, week, month = 18000, 604800, 2592000
    polled = [
        ("opencode-go-primary", "opencode-go", "OpenCode Plus", "Plus", "active", False, [
            window("rolling", "Rolling", 31.4, five, iso(now + 3 * H)),
            window("weekly", "Weekly", 58.2, week, iso(now + 51 * H)),
            window("monthly", "Monthly", 44.9, month, iso(now + 268 * H))]),
        ("zai-coding", "zai", "Coding plan", "Coding Plan", "active", False, [
            window("5h", "5-hour window", 96.1, five, iso(now + 42 * MIN)),
            window("weekly", "Weekly", 12.7, week, iso(now + 4 * DAY))]),
        ("grok-main", "grok", "Grok Heavy", "Heavy", "paused", False, [
            window("weekly", "Weekly", 100.0, week, iso(now + 31 * H))]),
        ("claude-pro", "claude", "Claude Pro", "Pro", "active", False, [
            window("5h", "5-hour window", 23.4, five, iso(now + H + 12 * MIN)),
            window("weekly", "Weekly", 61.8, week, iso(now + 2 * DAY + 9 * H))]),
        ("zai-spare", "zai", "Z.ai spare", None, "error", True, [
            window("5h", "5-hour window", 22.5, five, iso(now + 50 * MIN))]),
    ]
    rows, reporters = [], []
    for i, (aid, provider, label, plan, state, stale, windows) in enumerate(polled):
        reporters.append(mp.report(aid, provider, label, windows, stale, "usage check timed out" if stale else None, captured))
        row = {"id": aid, "provider": provider, "label": label, "state": state, "plan": plan,
               "requests_24h": 1902 - i * 310, "tokens_in_24h": 612_000_000 - i * 97_000_000,
               "tokens_out_24h": 71_000_000 - i * 12_000_000, "last_seen": iso(now - i * 9 * MIN),
               "quota": reporters[-1], "limits": {"captured_at": captured, "windows": windows}}
        if state == "error":
            row["reason"] = "quota window reported full; waiting for its reset"
        rows.append(row)
    rows.append({
        "id": "codex-main", "provider": "codex", "label": "Codex Plus", "state": "active", "plan": "Plus",
        "requests_24h": 1204, "tokens_in_24h": 812_000_000, "tokens_out_24h": 61_000_000, "last_seen": iso(now),
        "limits": {"captured_at": captured,
                   "primary": {"percent_used": 64.0, "window_seconds": five, "resets_in_seconds": 7200},
                   "secondary": {"percent_used": 41.0, "window_seconds": week, "resets_in_seconds": 300000}}})
    rows.append({
        "id": "acme-gateway", "provider": "acme", "label": "Acme Lab", "state": "active", "provider_label": "Acme Lab",
        "provider_kind": "custom", "activation": "restart_required", "base_host": "api.acme.dev",
        "quota_mode": "none", "requests_24h": 0, "tokens_in_24h": 0, "tokens_out_24h": 0})
    return {"accounts": rows, "quota_reporters": reporters}


def keys(now):
    def key(name, disabled=False, **extra):
        return {"name": name, "key_hash": random.Random(name).randbytes(16).hex() * 2, "disabled": disabled,
                "last_used": iso(now - timedelta(seconds=40_000 * len(name))), **extra}
    return {"keys": [
        key("env-nas", environment="nas"), key("env-laptop", environment="laptop"),
        key("cli-scripts", accounts=["codex-main", "claude-pro"]), key("ci-runner", last_used=None),
        key("old-phone", disabled=True)]}


def environments(now):
    def env(id_, name, system, version, requests, disabled):
        return {"id": id_, "name": name, "key_name": f"env-{name}", "mode": "t3", "last_seen_at": iso(now - id_ * MIN),
                "client_version": version, "platform": system, "created_at": iso(now - id_ * 19 * DAY),
                "requests": requests, "last_request_at": iso(now - id_ * 40_000 * SECOND), "key_disabled": disabled}
    return {"environments": [env(1, "nas", "linux", "1.4.2", 184_204, False),
                             env(2, "laptop", "darwin", "1.4.0", 31_918, False),
                             env(3, "raspberrypi", "linux", "0.9.1", 412, True)]}


MODELS = {"codex": (("gpt-6.2-sol", 0.62), ("gpt-6.1-terra", 0.38)),
          "claude": (("claude-opus-4-7", 0.55), ("claude-sonnet-4-7", 0.45)),
          "grok": (("grok-4.7", 1.0),),
          "opencode-go": (("deepseek-v4.1-flash", 0.74), ("pulse-alpha", 0.26)),
          "zai": (("glm-5.3-flash", 0.81), ("glm-5.4", 0.19))}
PROVIDERS = (("codex", "Codex", "builtin", "device", "active"), ("claude", "Claude", "builtin", "device", "active"),
             ("grok", "Grok", "builtin", "device", "active"), ("opencode-go", "OpenCode Go", "builtin", "key", "active"),
             ("zai", "Z.ai", "builtin", "key", "active"), ("acme", "Acme Lab", "custom", "key", "restart_required"))


def catalog():
    def model(provider, model_id, visible, context):
        return {"id": model_id, "display_name": model_id, "provider": provider, "visible": visible, "context_window": context}
    rows = [model(p, m, i == 0, 200_000) for p, models in MODELS.items() for i, (m, _) in enumerate(models)]
    return {"models": rows, "unknown_hidden": ["codex/gpt-5.9-old"]}


ROUTING = {"strategy": "fill-first", "session_affinity": True, "affinity_ttl": "12h",
           "account_order": ["codex-main", "claude-pro", "opencode-go-primary"],
           "failover": {"max_attempts": 3, "cooldown": "5m0s", "transient_statuses": [429, 502, 503],
                        "hold_throttle": {"enabled": True, "max_wait": "30s"}}}
SETTINGS = {"bind": {"host": "127.0.0.1", "port": 8080}, "auth": {"auth_mode": "password", "has_secret": False},
            "first_run": False, "config_rev": "r-1042",
            "config_yaml": "# hangar config.yaml: the engine masks every credential\nlisten:\n  host: 127.0.0.1\n  port: 8080\n\n"
                           "admin:\n  auth_mode: password\n  password_hash: \"" + "*" * 24 + "\"\n\nproviders:\n  codex:\n"
                           "    enabled: true\n\nrouting:\n  strategy: fill-first\n  session_affinity: true\n"}
SUMMARY = {"requests_per_minute": 2, "active_sessions": 1, "uptime_seconds": 3 * 86400 + 4 * 3600,
           "keys": {"enabled": 5, "total": 6},
           "pool": {"strategy": "fill-first", "total_accounts": 7, "active_accounts": 4, "paused_accounts": 1,
                    "cooldown_accounts": 0, "error_accounts": 1},
           "today": {"requests": 1204, "errors": 3, "tokens_in": 812000000, "tokens_out": 61000000, "cached": 120000000}}
ACCOUNT_OF = {"codex": "codex-main", "claude": "claude-pro", "grok": "grok-main",
              "opencode-go": "opencode-go-primary", "zai": "zai-coding"}
SHARE = {"codex": 0.41, "opencode-go": 0.19, "zai": 0.22, "claude": 0.11, "grok": 0.07}
KEYS = (("env-nas", 0.58), ("env-laptop", 0.27), ("cli-scripts", 0.15))
LATENCY = {"opus": 3100, "sol": 1250, "terra": 1480, "sonnet": 1850, "grok": 1750, "deepseek": 980, "pulse": 1420,
           "glm-5.3-flash": 720, "glm-5.4": 1150}


def latency(model_id):
    return next((ms for mark, ms in LATENCY.items() if mark in model_id), 1100)


def intensity(hour, count, at):
    """A day's cycle over a month's: quiet nights, an afternoon peak, slow
    weekends, a rising trend and the odd spike."""
    weekend = 0.42 if at.weekday() >= 5 else 1.0
    day = 0.22 + 0.78 * math.exp(-((at.hour - 15) ** 2) / 26) + 0.28 * math.exp(-((at.hour - 9.5) ** 2) / 5)
    spike = 1.7 if hour % 41 == 13 else 0.35 if hour % 53 == 29 else 1.0
    return day * weekend * (0.55 + 0.75 * hour / max(1, count)) * spike * (0.7 + 0.6 * random.Random(hour * 7919).random())


def usage(query, now):
    """Hour rows for whichever window and grouping the panel asked for: a
    month in the making, split by provider weights."""
    q = parse_qs(query)
    group = q.get("group_by", ["none"])[0]
    if "window" in q and q["window"][0] == "all":
        low, high = now - 29 * DAY, now
    elif "from" in q:
        low = datetime.fromtimestamp(int(q["from"][0]), timezone.utc).replace(minute=0, second=0, microsecond=0)
        high = datetime.fromtimestamp(int(q["to"][0]), timezone.utc)
    else:
        low, high = now - 7 * DAY, now
    count = max(1, int((high - low).total_seconds() // 3600) + 1)
    rows = []
    for i in range(count):
        at = low + timedelta(hours=i)
        if at > now:
            break
        base = intensity(i, count, at) * 9.0
        if group == "error_kind":
            for kind, share in (("client", 0.46), ("quota", 0.24), ("transient", 0.14), ("timeout", 0.1), ("auth", 0.06)):
                errors = round(base * 0.021 * share + (0.6 if (i + len(kind)) % 5 == 0 else 0))
                if errors:
                    rows.append({"bucket": iso(at), "group": kind, "requests": 0, "errors": errors, "input_tokens": 0,
                                 "output_tokens": 0, "cached_tokens": 0, "latency_ms_sum": 0, "ttft_ms_sum": 0, "ttft_count": 0})
            continue
        for provider, share in SHARE.items():
            requests = base * share
            if group == "key":
                continue
            for index, (model_id, split) in enumerate(MODELS[provider]):
                if group == "key":
                    continue
                name = {"model": model_id, "account": ACCOUNT_OF[provider], "provider": provider, "none": ""}[group]
                if group in ("account", "provider", "none") and index:
                    continue
                rows.append(aggregate(at, name, requests * split, model_id))
        if group == "key":
            for name, share in KEYS:
                rows.append(aggregate(at, name, base * share, "gpt-6.2-sol"))
    return {"rows": rows, "truncated": False, "data_start": int((now - 28 * DAY).timestamp() * 1000)}


def aggregate(at, group, requests, model_id):
    draw = random.Random(hash((at.isoformat(), group)) & 0xFFFFFFFF).random
    count = max(1, round(requests))
    tokens_in = 520_000 + 260_000 * draw()
    return {"bucket": iso(at), "group": group, "requests": count, "errors": round(count * 0.004) if count > 40 else 0,
            "input_tokens": int(count * tokens_in), "output_tokens": int(count * 38_000 * (1 + draw())),
            "cached_tokens": int(count * tokens_in * 0.47), "latency_ms_sum": int(count * latency(model_id) * (0.82 + 0.36 * draw())),
            "ttft_ms_sum": int(count * (260 + 240 * draw())), "ttft_count": int(count * 0.86)}


def events(now):
    """Two days of requests, newest first: successes, rate limits, cancels
    and upstream failures, each with an id to copy."""
    draw = random.Random(7)
    rows = []
    for k in range(72):
        at = now - timedelta(seconds=k * 47 + draw.random() * 20)
        roll = draw.random()
        status, outcome, kind, reason = ((429, "error", "quota", "Provider rate limit reached") if roll < 0.05 else
                                         (499, "cancelled", "cancel", "The client closed the request") if roll < 0.08 else
                                         (502, "error", "transient", "The upstream did not answer") if roll < 0.1 else
                                         (200, "ok", "", ""))
        provider = draw.choices(list(SHARE), weights=list(SHARE.values()))[0]
        model_id = MODELS[provider][0][0] if draw.random() < 0.7 else MODELS[provider][-1][0]
        latency_ms = int(latency(model_id) * (0.8 + 0.5 * draw.random()))
        request_id = "req_" + "".join(draw.choice("0123456789abcdef") for _ in range(32))
        rows.append({
            "time": iso(at - timedelta(milliseconds=latency_ms)), "completed_at": iso(at), "request_id": request_id,
            "event_id": request_id, "account_id": ACCOUNT_OF[provider], "provider": provider, "model": model_id,
            "key_name": draw.choices([k for k, _ in KEYS], weights=[w for _, w in KEYS])[0], "face": "chat",
            "stream": draw.random() < 0.8, "status": status, "latency_ms": latency_ms,
            "first_token_ms": int(180 + 420 * draw.random()) if draw.random() < 0.8 else None,
            "input_tokens": 9000 + int(70000 * draw.random()), "output_tokens": 900, "total_tokens": 9900, "cached_tokens": 3600,
            "attempt_count": 2 if status == 429 else 1, "outcome": outcome, "error_kind": kind or None,
            "error_code": None, "error": reason})
    return {"events": rows}


def install(panel):
    now = panel.now
    for path, reply in (("/api/admin/accounts", accounts(now)), ("/api/admin/keys", keys(now)),
                        ("/api/admin/environments", environments(now)), ("/api/admin/models", catalog()),
                        ("/api/admin/routing", ROUTING), ("/api/admin/settings", SETTINGS), ("/api/admin/summary", SUMMARY),
                        ("/api/admin/events/recent", events(now)),
                        ("/api/admin/providers", {"providers": [dict(zip(("id", "label", "kind", "login", "activation"), p), faces=["chat"])
                                                                  for p in PROVIDERS]})):
        panel.override("GET", path, reply)
    panel.override("GET", "/api/admin/usage", lambda query: usage(query, datetime.now(timezone.utc)))


# ---------------------------------------------------------------- measuring

# Runs in the page. Selector-agnostic where it can be: what a person would
# see wrong, read off computed styles.
AUDIT = """({ coarse }) => {
  const shown = (el) => {
    if (el.closest('.hidden, .sr-only, [inert], [aria-hidden="true"]')) return false;
    for (let e = el; e; e = e.parentElement) { const cs = getComputedStyle(e);
      if (cs.display === 'none' || cs.visibility === 'hidden' || cs.opacity === '0') return false; }
    const r = el.getBoundingClientRect(); return r.width > 0 && r.height > 0; };
  const tag = (el) => { const c = typeof el.className === 'string' ? el.className : (el.className?.baseVal ?? '');
    return el.tagName.toLowerCase() + (c ? '.' + c.trim().split(/\\s+/).slice(0, 3).join('.') : ''); };
  const vw = document.documentElement.clientWidth;
  const out = { skeletons: [...document.querySelectorAll('.view-host:not(.hidden) .skeleton')].filter(shown).length };
  const scrolls = (el) => { for (let p = el.parentElement; p; p = p.parentElement) {
    const o = getComputedStyle(p).overflowX; if (['auto', 'scroll', 'hidden', 'clip'].includes(o)) return true; } return false; };
  const offenders = [];
  for (const el of document.querySelectorAll('body *')) {
    if (!shown(el) || el.closest('[aria-hidden="true"]')) continue;
    if (getComputedStyle(el).position === 'fixed') continue;
    const r = el.getBoundingClientRect();
    if ((r.right > vw + 0.5 || r.left < -0.5) && !scrolls(el))
      offenders.push({ el: tag(el), left: Math.round(r.left), right: Math.round(r.right), text: (el.textContent ?? '').trim().slice(0, 32) });
  }
  out.overflow = { scrollWidth: document.documentElement.scrollWidth, innerWidth: vw, offenders: offenders.slice(0, 8), count: offenders.length };
  const CONTROL = "button, a[href], input, select, textarea, summary, [role='button'], [role='switch'], [role='menuitem'], [role='menuitemradio'], [role='menuitemcheckbox'], [role='tab'], [role='option'], [role='checkbox'], [role='radio'], label[for]";
  const small = []; let minControl = null;
  for (const el of document.querySelectorAll(CONTROL)) {
    if (!shown(el) || el.disabled || el.closest(':disabled')) continue;
    const r = el.getBoundingClientRect();
    if (minControl === null || r.height < minControl) minControl = Math.round(r.height * 10) / 10;
    if (coarse && (r.width < 44 - 0.5 || r.height < 44 - 0.5))
      small.push({ el: tag(el), w: Math.round(r.width), h: Math.round(r.height), text: (el.getAttribute('aria-label') ?? el.textContent ?? '').trim().slice(0, 28) });
  }
  out.minControl = minControl; out.smallControls = small.slice(0, 12); out.smallCount = small.length;
  const cut = [];
  for (const el of document.querySelectorAll('body *')) {
    if (!shown(el)) continue;
    const cs = getComputedStyle(el);
    const clips = ['hidden', 'clip'].includes(cs.overflowX) || (cs.overflowY === 'hidden' && el.scrollWidth > el.clientWidth);
    if (!clips && cs.textOverflow !== 'ellipsis') continue;
    if (el.scrollWidth <= el.clientWidth + 1 && !(cs.textOverflow === 'ellipsis' && el.scrollWidth > el.clientWidth)) continue;
    if (![el, ...el.querySelectorAll('*')].some((n) => [...n.childNodes].some((c) => c.nodeType === 3 && c.textContent.trim()))) continue;
    cut.push({ el: tag(el), text: (el.textContent ?? '').trim().slice(0, 36), over: el.scrollWidth - el.clientWidth });
  }
  out.truncated = cut.slice(0, 8); out.truncatedCount = cut.length;
  const parse = (c) => { const m = (c ?? '').match(/[\\d.]+/g)?.map(Number) ?? [0, 0, 0, 0]; return { r: m[0], g: m[1], b: m[2], a: m.length > 3 ? m[3] : 1 }; };
  const lum = ({ r, g, b }) => { const f = (v) => { v /= 255; return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; };
    return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b); };
  const over = (top, base) => { const a = top.a + base.a * (1 - top.a);
    const mix = (k) => a === 0 ? 0 : (top[k] * top.a + base[k] * base.a * (1 - top.a)) / a; return { r: mix('r'), g: mix('g'), b: mix('b'), a }; };
  const ratio = (a, b) => { const [x, y] = [lum(a), lum(b)]; return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05); };
  const hex = (c) => '#' + [c.r, c.g, c.b].map((v) => Math.round(v).toString(16).padStart(2, '0')).join('');
  const chain = (el) => { const o = []; for (let e = el; e; e = e.parentElement) o.unshift(e); return o; };
  const surface = (el) => { let bg = { r: 9, g: 10, b: 12, a: 1 }, op = 1;
    for (const e of chain(el)) { const cs = getComputedStyle(e); const c = parse(cs.backgroundColor); if (c.a > 0) bg = over(c, bg); op *= parseFloat(cs.opacity || '1'); }
    return { bg, op }; };
  const text = []; const seen = new Set();
  for (const el of document.querySelectorAll('body *')) {
    if (![...el.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim())) continue;
    if (!shown(el) || el.closest(':disabled') || el.closest("[aria-disabled='true']")) continue;
    const cs = getComputedStyle(el); const { bg, op } = surface(el); if (op < 0.98) continue;
    const r = ratio(over(parse(cs.color), bg), bg);
    const size = parseFloat(cs.fontSize); const weight = parseInt(cs.fontWeight, 10) || 400;
    const large = size >= 24 || (size >= 18.66 && weight >= 700);
    const key = cs.color + '|' + hex(bg) + '|' + size;
    if (r < (large ? 3 : 4.5) && !seen.has(key)) { seen.add(key);
      text.push({ el: tag(el), sample: (el.textContent ?? '').trim().replace(/\\s+/g, ' ').slice(0, 32), fg: cs.color, bg: hex(bg), size, ratio: Math.round(r * 100) / 100 }); }
  }
  const graphics = []; const gseen = new Set();
  const graphic = (el, color, opacity, what) => {
    if (!shown(el)) return;
    const { bg } = surface(el.parentElement ?? el);
    const r = ratio(over({ ...parse(color), a: parse(color).a * opacity }, bg), bg);
    const key = what + '|' + color + '|' + hex(bg);
    if (r < 3 && !gseen.has(key)) { gseen.add(key);
      graphics.push({ el: tag(el), what, color, bg: hex(bg), ratio: Math.round(r * 100) / 100 }); }
  };
  for (const el of document.querySelectorAll('.dot')) graphic(el, getComputedStyle(el).backgroundColor, 1, 'lamp');
  for (const el of document.querySelectorAll('.mark')) graphic(el, getComputedStyle(el).backgroundColor, 1, 'provider mark');
  for (const el of document.querySelectorAll('.pctbar > i, .rk-track > i')) graphic(el, getComputedStyle(el).backgroundColor, 1, 'bar fill');
  for (const el of document.querySelectorAll('.chart-fill path[fill]:not([fill="none"]), .chart-fill circle')) {
    const fill = el.getAttribute('fill'); if (fill.startsWith('url(')) continue;  // a gradient: its stops are the series color at a wash
    graphic(el, fill, parseFloat(el.getAttribute('opacity') ?? '1'), 'chart fill'); }
  for (const el of document.querySelectorAll('.chart-fill path[stroke]')) graphic(el, el.getAttribute('stroke'), parseFloat(el.getAttribute('opacity') ?? '1'), 'chart stroke');
  for (const el of document.querySelectorAll('.kpi-spark rect')) graphic(el, el.getAttribute('fill'), parseFloat(el.getAttribute('opacity') ?? '1'), 'micro-bar');
  out.contrast = { text: text.slice(0, 12), graphics: graphics.slice(0, 12) };
  out.page = { w: document.documentElement.scrollWidth, h: document.documentElement.scrollHeight };
  return out;
} """


def wait_loaded(page, timeout_s=40):
    """Nothing loading, and still nothing loading half a second later: a view
    that has just swapped one loading state for the next is not loaded."""
    deadline = time.time() + timeout_s
    while True:
        page.wait_for_function(NO_SKELETON, timeout=timeout_s * 1000)
        page.wait_for_timeout(600)
        if page.evaluate(NO_SKELETON) or time.time() > deadline:
            return


def context_for(browser, w, h):
    phone, tablet = w < 768, 768 <= w < 1100
    return browser.new_context(viewport={"width": w, "height": h}, device_scale_factor=1 if w >= 1400 else 2,
                               has_touch=phone or tablet, is_mobile=phone,
                               user_agent=ANDROID if phone else IPAD if tablet else None)


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--sizes", default=SIZES, help="viewport sizes, WIDTHxHEIGHT, comma separated")
    parser.add_argument("--views", default="usage,insights,settings,live")
    parser.add_argument("--out", default=str(WEB.parent / ".work" / "design-audit"))
    parser.add_argument("--shots", action="store_true", help="write a screenshot of every page into --out")
    args = parser.parse_args()
    out = pathlib.Path(args.out)
    out.mkdir(parents=True, exist_ok=True)

    hold_stream()
    panel = mp.MockPanel(port=0)
    getattr(panel, "_" + "_enter_" + "_")()
    install(panel)
    results = []
    try:
        with sync_playwright() as p:
            browser = p.chromium.launch()
            for size in args.sizes.split(","):
                w, h = (int(n) for n in size.split("x"))
                ctx = context_for(browser, w, h)
                ctx.add_cookies([{"name": mp.COOKIE_NAME, "value": "1", "url": panel.url}])
                coarse = w < 1100
                for name, hash_ in VIEWS:
                    if name not in args.views.split(","):
                        continue
                    page = ctx.new_page()
                    console = []
                    page.on("console", lambda m: console.append(m.text[:200]) if m.type == "error" else None)
                    page.on("pageerror", lambda e: console.append("pageerror: " + str(e)[:200]))
                    page.goto(panel.url + "/" + hash_, wait_until="domcontentloaded")
                    page.evaluate("document.fonts.ready")
                    wait_loaded(page)
                    page.wait_for_timeout(900)
                    measured = page.evaluate(AUDIT, {"coarse": coarse})
                    if args.shots:
                        # the whole page in one frame: the viewport grows to the page's height, then goes back
                        tall = page.evaluate("Math.ceil(Math.max(document.documentElement.scrollHeight, document.body.scrollHeight))")
                        page.set_viewport_size({"width": w, "height": min(tall + 8, 5200)})
                        page.wait_for_timeout(500)
                        page.screenshot(path=str(out / f"{name}-{w}x{h}.png"), animations="disabled")
                    results.append({"size": size, "view": name, "console": console, **measured})
                    page.close()
                ctx.close()
            browser.close()
    finally:
        getattr(panel, "_" + "_exit_" + "_")(None, None, None)

    failed = 0
    print(f"{'size':>10}  {'view':<10} {'page':>10}  result")
    for r in results:
        a = r
        flags = []
        if a["overflow"]["scrollWidth"] > a["overflow"]["innerWidth"] or a["overflow"]["count"]:
            flags.append(f"overflow {a['overflow']['count']}")
        if a["truncatedCount"]:
            flags.append(f"cut {a['truncatedCount']}")
        if a["smallCount"]:
            flags.append(f"small {a['smallCount']}")
        if a["contrast"]["text"] or a["contrast"]["graphics"]:
            flags.append(f"contrast {len(a['contrast']['text']) + len(a['contrast']['graphics'])}")
        if a["skeletons"]:
            flags.append(f"still loading {a['skeletons']}")
        if a["console"]:
            flags.append("console errors")
        failed += bool(flags)
        print(f"{r['size']:>10}  {r['view']:<10} {a['page']['w']}x{a['page']['h']:>6}  {', '.join(flags) if flags else 'ok'}")
        for o in a["overflow"]["offenders"]:
            print("      overflow:", json.dumps(o))
        for c in a["truncated"]:
            print("      cut:", json.dumps(c))
        for c in a["smallControls"]:
            print("      small:", json.dumps(c))
        for c in a["contrast"]["text"]:
            print("      contrast:", json.dumps(c))
        for c in a["contrast"]["graphics"]:
            print("      fill:", json.dumps(c))
        for c in a["console"][:3]:
            print("      console:", c)
    (out / "audit.json").write_text(json.dumps(results, indent=1))
    print(f"{len(results) - failed} of {len(results)} pages clean; {out / 'audit.json'}")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
