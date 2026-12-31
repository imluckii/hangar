"""Headless checks for Settings: the custom-provider form, the provider
directory, and the readable config editor, against the built bundle.

This one needs nothing but the build. A scripted stand-in for the engine
(defined here, on 127.0.0.1 with its own port) serves web/dist and answers
/api/admin/* from fixtures shaped like the engine's replies, including the
provider directory and the custom-provider create the engine is being given
in this release. Nothing here talks to a real engine: a completion is never
sent and no real key is ever read.

Build the panel and install Playwright Chromium as described under Build from
source in README.md.

    python3 web/tests/custom_provider_smoke.py

Screenshots land in /tmp/hangar-custom-provider-smoke (or HANGAR_TEST_OUTPUT).
The exit code is non-zero on the first failed check.
"""

import asyncio
import json
import mimetypes
import pathlib
import re
import sys
import threading
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlparse

from playwright.async_api import async_playwright, expect

ROOT = pathlib.Path(__file__).resolve().parents[2]
DIST = ROOT / "web" / "dist"
OUT = pathlib.Path(
    sys.argv[1]
    if len(sys.argv) > 1
    else (__import__("os").environ.get("HANGAR_TEST_OUTPUT") or "/tmp/hangar-custom-provider-smoke")
)
OUT.mkdir(parents=True, exist_ok=True)
from browser_support import CHROME

PASSWORD = "any-password-the-mock-accepts"
# a key no real provider would issue: it must be sent once, then never be seen again
SENTINEL = "sk-p4-SENTINEL-7f3a9c2e1b8d4e60"
COOKIE = "p4_session"
H = timedelta(hours=1)
MIN = timedelta(minutes=1)


def iso(dt: datetime) -> str:
    return dt.astimezone(timezone.utc).isoformat(timespec="seconds").replace("+00:00", "Z")


def error(status: int, message: str, kind: str) -> tuple:
    return (status, {"error": {"message": message, "type": kind}})


class Engine:
    """The scripted engine. Every request is recorded as a dict with its
    method, path and body text, so a check can prove where a secret went."""

    def __init__(self) -> None:
        self.hits: list[dict] = []
        self.directory_down = False
        self.create_delay = 0.0
        self.reauth_ready = False
        now = datetime.now(timezone.utc)
        self.now = now
        self.providers = [
            {"id": "codex", "label": "Codex", "kind": "builtin", "login": "device", "faces": ["chat"], "activation": "active"},
            {"id": "claude", "label": "Claude", "kind": "builtin", "login": "device", "faces": ["chat"], "activation": "active"},
            {"id": "grok", "label": "Grok", "kind": "builtin", "login": "device", "faces": ["chat"], "activation": "active"},
            {"id": "opencode-go", "label": "OpenCode Go", "kind": "builtin", "login": "key", "faces": ["chat"], "activation": "active"},
            {"id": "zai", "label": "Z.ai", "kind": "builtin", "login": "disabled", "faces": ["chat"], "activation": "unavailable"},
            {"id": "acme", "label": "Acme Lab", "kind": "custom", "login": "key", "faces": ["chat"], "activation": "active"},
            {"id": "example-gateway", "label": "Example Gateway", "kind": "custom", "login": "key", "faces": ["chat"], "activation": "restart_required"},
            {"id": "headers-lab", "label": "Headers Lab", "kind": "custom", "login": "key", "faces": ["chat"], "activation": "active"},
        ]
        self.accounts = [
            {"id": "codex-desk", "provider": "codex", "label": "Codex-desk", "state": "active", "plan": "plus",
             "provider_label": "Codex", "provider_kind": "builtin", "activation": "active",
             "requests_24h": 34, "tokens_in_24h": 6_100_000, "tokens_out_24h": 440_000, "last_seen": iso(now - 2 * MIN),
             "limits": {"captured_at": iso(now), "primary": {"percent_used": 31.0, "window_seconds": 18000, "resets_in_seconds": 5400}}},
            {"id": "opencode-go-primary", "provider": "opencode-go", "label": "Tiny Corp LLM", "state": "active", "plan": "Plus",
             "provider_label": "OpenCode Go", "provider_kind": "builtin", "activation": "active",
             "requests_24h": 2966, "tokens_in_24h": 266_000_000, "tokens_out_24h": 9_000_000, "last_seen": iso(now - 26 * H),
             "quota": {"provider": "opencode-go", "account_id": "opencode-go-primary", "label": "Tiny Corp LLM", "stale": False,
                       "connected": True, "windows": [{"key": "rolling", "label": "Rolling", "percent_used": 31.4, "window_seconds": 18000,
                                                       "resets_at": iso(now + 3 * H)}]},
             "limits": {"captured_at": iso(now), "windows": [{"key": "rolling", "label": "Rolling", "percent_used": 31.4,
                                                              "window_seconds": 18000, "resets_at": iso(now + 3 * H)}]}},
            {"id": "acme", "provider": "acme", "label": "Acme Lab", "state": "active",
             "provider_label": "Acme Lab", "provider_kind": "custom", "activation": "active",
             "base_host": "api.acme.test", "quota_mode": "none",
             "requests_24h": 12, "tokens_in_24h": 40_000, "tokens_out_24h": 9_000, "last_seen": iso(now - 40 * MIN)},
            # header capture: the first account has a snapshot, the second is still waiting for one
            {"id": "headers-main", "provider": "headers-lab", "label": "Headers main", "state": "active",
             "provider_label": "Headers Lab", "provider_kind": "custom", "activation": "active",
             "base_host": "headers.example", "quota_mode": "openai-headers",
             "requests_24h": 3, "tokens_in_24h": 1_000, "tokens_out_24h": 500, "last_seen": iso(now - 50 * MIN),
             "limits": {"captured_at": iso(now - MIN), "primary": {"percent_used": 12.0, "window_seconds": 3600, "resets_in_seconds": 600}}},
            {"id": "headers-lab", "provider": "headers-lab", "label": "Headers Lab", "state": "active",
             "provider_label": "Headers Lab", "provider_kind": "custom", "activation": "active",
             "base_host": "headers.example", "quota_mode": "openai-headers",
             "requests_24h": 0, "tokens_in_24h": 0, "tokens_out_24h": 0},
            {"id": "example-gateway", "provider": "example-gateway", "label": "Example Gateway", "state": "error",
             "reason": "provider not registered: example-gateway",
             "provider_label": "Example Gateway", "provider_kind": "custom", "activation": "restart_required",
             "base_host": "gateway.example.com:8443", "quota_mode": "none",
             "requests_24h": 0, "tokens_in_24h": 0, "tokens_out_24h": 0},
        ]
        self.config_rev = "rev-1"
        self.config_yaml = (
            "server:\n  bind: \"127.0.0.1:8080\"\n"
            "admin:\n  auth_mode: gateway\n  gateway_secret: __HANGAR_MASKED__\n"
            "api_keys:\n  - name: grok-t3\n    key_hash: __HANGAR_MASKED__\n"
            "accounts:\n  - id: acme\n    provider: acme\n    auth_file: /var/lib/hangar/acme.json\n"
        )

    # -- what the engine answers --

    def providers_reply(self):
        """GET /api/admin/providers: built-ins in picker order, then the
        custom ids sorted lexically, as the engine lists them."""
        if self.directory_down:
            return error(404, "unknown admin endpoint", "invalid_request_error")
        builtin = [p for p in self.providers if p["kind"] == "builtin"]
        custom = sorted((p for p in self.providers if p["kind"] == "custom"), key=lambda p: p["id"])
        return (200, {"providers": builtin + custom})

    def create_provider(self, body: dict):
        """POST /api/admin/providers/custom, by the contract: 201, or 400,
        409, 422 with a sanitized reason."""
        pid = str(body.get("id", ""))
        if not re.fullmatch(r"[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?", pid):
            return error(400, "id: must be lowercase letters, digits and dashes", "invalid_request_error")
        if len(body.get("label", "")) > 80:
            return error(400, "label: must be at most 80 characters", "invalid_request_error")
        if any(p["id"] == pid for p in self.providers) or any(a["id"] == pid for a in self.accounts):
            return error(409, f'a provider or account named "{pid}" already exists', "conflict_error")
        host = urlparse(body.get("base_url", "")).hostname or ""
        if host == "down.example":
            return error(422, f"could not reach {body['base_url']}/models: connection refused", "upstream_error")
        if str(body.get("api_key", "")).startswith("bad-"):
            return error(422, "The provider rejected that key (HTTP 401)", "upstream_error")
        models = body.get("models") or ["model-one", "model-two"]
        account = {"id": pid, "provider": pid, "label": body["label"], "state": "error",
                   "reason": f"provider not registered: {pid}", "provider_label": body["label"], "provider_kind": "custom",
                   "activation": "restart_required", "base_host": host, "quota_mode": "none",
                   "requests_24h": 0, "tokens_in_24h": 0, "tokens_out_24h": 0}
        self.providers.append({"id": pid, "label": body["label"], "kind": "custom", "login": "key", "faces": ["chat"],
                               "activation": "restart_required"})
        self.accounts.append(account)
        return (201, {"id": pid, "account_id": pid, "model_count": len(models), "activation": "restart_required",
                      "restart_reasons": ["providers"]})

    def usage_reply(self, query: str):
        """GET /api/admin/usage, by group_by. Usage's boards read a
        provider's name through the same table Settings does, so a row for a
        custom provider shows its configured label there too."""
        grouping = next((part.split("=", 1)[1] for part in query.split("&") if part.startswith("group_by=")), "")
        groups = {"provider": ["opencode-go", "acme", "codex"], "account": ["opencode-go-primary", "acme"],
                  "key": ["grok-t3"], "model": ["gpt-6.2-sol"]}.get(grouping, [])
        row = {"bucket": iso(ENGINE.now - H), "requests": 42, "errors": 0, "input_tokens": 1_200_000, "output_tokens": 210_000,
               "cached_tokens": 0, "latency_ms_sum": 0, "ttft_ms_sum": 0, "ttft_count": 0}
        rows = [dict(row, group=g, requests=42 * (i + 1)) for i, g in enumerate(groups)]
        return {"window": "7d", "from": iso(ENGINE.now - 7 * 24 * H), "to": iso(ENGINE.now), "bucket": "hour",
                "group_by": grouping, "rows": rows, "truncated": False, "data_start": 0}

    def environments(self):
        now = self.now
        return {"environments": [
            {"id": 1, "name": "server", "key_name": "env-server", "mode": "direct", "last_seen_at": iso(now - 3 * MIN),
             "client_version": "codex-driver", "platform": "linux", "created_at": iso(now - 9 * 24 * H),
             "requests": 2740, "last_request_at": iso(now - 12 * MIN), "key_disabled": False},
            {"id": 2, "name": "desk", "key_name": "env-desk", "mode": "direct", "last_seen_at": iso(now - 40 * 24 * H),
             "client_version": "codex-driver", "platform": "linux", "created_at": iso(now - 30 * 24 * H),
             "requests": 0, "key_disabled": True},
            # enrolled, and last used, last year: its dates carry the year
            {"id": 3, "name": "old-laptop", "key_name": "env-old-laptop", "mode": "direct", "last_seen_at": iso(now - 400 * 24 * H),
             "client_version": "0.174.0", "platform": "darwin", "created_at": iso(now - 400 * 24 * H),
             "requests": 180, "last_request_at": iso(now - 399 * 24 * H), "key_disabled": False},
        ]}


ENGINE = Engine()


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def _send(self, status: int, body: bytes, content_type: str, headers: dict | None = None) -> None:
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        for name, value in (headers or {}).items():
            self.send_header(name, value)
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def _json(self, reply) -> None:
        status, payload = reply if isinstance(reply, tuple) else (200, reply)
        headers = {}
        if self.path == "/api/admin/login":
            headers["Set-Cookie"] = f"{COOKIE}=1; Path=/; HttpOnly; SameSite=Lax"
        if self.path == "/api/admin/logout":
            headers["Set-Cookie"] = f"{COOKIE}=; Path=/; HttpOnly; Max-Age=0"
        self._send(status, json.dumps(payload).encode(), "application/json", headers)

    def do_HEAD(self):
        self.do_GET()

    def do_GET(self):
        url = urlparse(self.path)
        if url.path.startswith("/api/"):
            return self._api("GET", url)
        target = DIST / url.path.lstrip("/")
        if url.path == "/" or not target.is_file():
            target = DIST / "index.html"
        if not target.is_file():
            return self._send(404, b"panel not built: run npm run build in web/", "text/plain")
        typ = mimetypes.guess_type(target.name)[0] or "application/octet-stream"
        if typ.startswith("text/") or typ.endswith("javascript"):
            typ += "; charset=utf-8"
        self._send(200, target.read_bytes(), typ)

    def do_POST(self):
        return self._api("POST", urlparse(self.path))

    def do_PUT(self):
        return self._api("PUT", urlparse(self.path))

    def _api(self, method: str, url) -> None:
        length = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(length).decode() if length else ""
        ENGINE.hits.append({"method": method, "path": url.path, "query": url.query, "body": body})
        signed_in = f"{COOKIE}=1" in (self.headers.get("Cookie") or "")
        key = f"{method} {url.path}"
        e = ENGINE
        if key == "GET /api/admin/events/stream":
            # 204 ends an EventSource for good: Live says "disconnected"
            self.send_response(204)
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        if key == "POST /api/admin/login":
            return self._json((200, {"ok": True}))
        if key == "POST /api/admin/logout":
            return self._json((200, {"ok": True}))
        # The status probe is public, as on the engine: it says whether this
        # browser is signed in. Its mode is what the sign-in gate shows (a
        # password form); the Access section's row reads the settings, which
        # say gateway.
        if key == "GET /api/admin/auth/status":
            return self._json({"password_set": True, "authed": signed_in, "auth_mode": "password", "version": "v1.1.0-test"})
        if not signed_in:
            return self._json(error(401, "unauthenticated", "authentication_error"))
        if key == "GET /api/admin/providers":
            return self._json(e.providers_reply())
        if key == "POST /api/admin/providers/custom":
            if e.create_delay:
                threading.Event().wait(e.create_delay)
            return self._json(e.create_provider(json.loads(body or "{}")))
        if key == "GET /api/admin/accounts":
            return self._json({"accounts": e.accounts, "quota_reporters": []})
        if key == "POST /api/admin/accounts/key":
            return self._json({"status": "complete", "message": "Account added", "error": "",
                               "account": {"id": "zai-test", "provider": "zai", "label": "", "state": "active"}})
        if key == "POST /api/admin/accounts/login/start":
            return self._json({"device_code": "p4-device", "user_code": "P4-CODE",
                               "verification_url": "https://example.invalid/device", "expires_at": iso(e.now + 14 * MIN),
                               "interval_sec": 10})
        if key == "POST /api/admin/accounts/login/cancel":
            return self._json({"ok": True})
        if key == "POST /api/admin/accounts/login/poll":
            payload = json.loads(body or "{}")
            if payload.get("device_code") == "reauth-device" and e.reauth_ready:
                acct = next((a for a in e.accounts if a["id"] == "codex-desk"), None)
                if acct is not None:
                    acct["state"] = "active"
                    acct.pop("cooldown_class", None)
                    acct.pop("reason", None)
                return self._json({"status": "complete", "message": "account re-authenticated", "reauthenticated": True,
                                   "error": "", "account": {"id": "codex-desk", "provider": "codex", "label": "Codex-desk", "state": "active"}})
            return self._json({"status": "pending", "message": "Waiting for the sign-in", "error": ""})
        m_reauth_start = re.fullmatch(r"POST /api/admin/accounts/([^/]+)/reauth/start", key)
        if m_reauth_start:
            return self._json({"device_code": "reauth-device", "user_code": "REAUTH-77",
                               "verification_url": "https://auth.openai.com/codex/device", "expires_at": iso(e.now + 14 * MIN),
                               "interval_sec": 1})
        m_reauth_key = re.fullmatch(r"POST /api/admin/accounts/([^/]+)/reauth/key", key)
        if m_reauth_key:
            aid = m_reauth_key.group(1)
            payload = json.loads(body or "{}")
            k = str(payload.get("key", ""))
            if k.startswith("bad-"):
                return self._json(error(400, "The provider rejected that key (HTTP 401)", "upstream_error"))
            acct = next((a for a in e.accounts if a["id"] == aid), None)
            if acct is None:
                return self._json(error(404, f'unknown account "{aid}"', "invalid_request_error"))
            acct["state"] = "active"
            acct.pop("cooldown_class", None)
            acct.pop("reason", None)
            return self._json({"status": "complete", "message": "account re-authenticated", "reauthenticated": True,
                               "error": "", "account": {"id": acct["id"], "provider": acct["provider"], "label": acct["label"], "state": "active"}})
        if key == "GET /api/admin/keys":
            return self._json({"keys": [
                {"name": "grok-t3", "key_hash": "a" * 64, "disabled": False, "last_used": iso(e.now - 6 * 24 * H - 3 * H)},
                {"name": "env-server", "key_hash": "b" * 64, "disabled": False, "environment": "server", "last_used": iso(e.now)},
            ]})
        if key == "GET /api/admin/environments":
            return self._json(e.environments())
        if key == "GET /api/admin/models":
            return self._json({"models": [
                {"id": "gpt-6.2-sol", "display_name": "gpt-6.2-sol", "provider": "codex", "provider_label": "Codex", "visible": True},
                {"id": "pulse-alpha", "display_name": "pulse-alpha", "provider": "opencode-go", "provider_label": "OpenCode Go", "visible": True},
                {"id": "model-one", "display_name": "model-one", "provider": "acme", "provider_label": "Acme Lab",
                 "provider_kind": "custom", "visible": True},
            ], "unknown_hidden": []})
        if key == "GET /api/admin/routing":
            return self._json({"strategy": "fill-first", "session_affinity": True, "affinity_ttl": "12h", "account_order": [],
                               "failover": {"max_attempts": 2, "cooldown": "5m0s", "transient_statuses": [429, 502],
                                            "hold_throttle": {"enabled": True, "max_wait": "30s"}}})
        if key == "GET /api/admin/settings":
            return self._json({"bind": {"host": "127.0.0.1", "port": 8080}, "auth": {"auth_mode": "gateway", "has_secret": True},
                               "first_run": False, "config_yaml": e.config_yaml, "config_rev": e.config_rev})
        if key == "PUT /api/admin/settings":
            draft = json.loads(body)
            if draft.get("config_rev") != e.config_rev:
                return self._json(error(409, "config.yaml changed since it was loaded (an account or key was added, or another save "
                                          "landed). The live file is shown; apply the change to it.", "conflict_error"))
            e.config_yaml = draft["config_yaml"]
            e.config_rev = f"rev-{len(e.hits)}"
            restart = "custom_providers" in e.config_yaml
            return self._json({"bind": {"host": "127.0.0.1", "port": 8080}, "auth": {"auth_mode": "gateway", "has_secret": True},
                               "first_run": False, "config_yaml": e.config_yaml, "config_rev": e.config_rev,
                               "restart_required": restart, "restart_reasons": ["providers"] if restart else []})
        if key == "GET /api/admin/summary":
            return self._json({"requests_per_minute": 0, "active_sessions": 0, "keys": {"enabled": 2, "total": 2},
                               "pool": {"strategy": "fill-first", "total_accounts": 4, "active_accounts": 3, "paused_accounts": 0,
                                        "cooldown_accounts": 0, "error_accounts": 1}, "uptime_seconds": 75_780})
        if key == "GET /api/admin/usage":
            return self._json(e.usage_reply(url.query))
        if key == "GET /api/admin/events/recent":
            return self._json({"events": []})
        if key == "GET /api/admin/update":
            # the shell's release check: nothing newer on a scripted engine
            return self._json({"current": "fake", "latest": "", "has_update": False, "check_enabled": True,
                               "checking": False, "checked_at": iso(datetime.now(timezone.utc) - 2 * H), "can_update": False,
                               "pending": False, "last": None})
        # anything the script does not know is refused: never applied
        return self._json(error(404, f"no route for {key}", "invalid_request_error"))


class Mock:
    """Serves the built panel and the scripted engine on a port of its own."""

    def __enter__(self):
        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.server.daemon_threads = True
        self.thread = threading.Thread(target=self.server.serve_forever, name="p4-mock", daemon=True)
        self.thread.start()
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}"
        return self

    def __exit__(self, *_exc):
        self.server.shutdown()
        self.server.server_close()


# ---------- reading the page ----------

NO_ANIMATION = (
    "() => document.getAnimations().every(a => a.playState !== 'running'"
    " || (a.effect && a.effect.getComputedTiming().iterations === Infinity))"
)


async def settle(page):
    """Wait for every finite animation and transition on the page to finish
    (a sheet's arrival is one), so the next press lands on a control at rest."""
    try:
        await page.wait_for_function(NO_ANIMATION, timeout=8_000)
    except Exception:
        pass
    await page.wait_for_timeout(60)


async def press(page, locator):
    """Scroll a control into view, let the page come to rest, then press it."""
    await locator.scroll_into_view_if_needed()
    await settle(page)
    await locator.click()


async def shot(page, name):
    await settle(page)
    await page.screenshot(path=str(OUT / f"{name}-{page.viewport_size['width']}.png"))


def section(page, title):
    return page.locator("main section").filter(has=page.get_by_role("heading", name=title, exact=True))


def dialog(page):
    return page.locator(".sheet-panel:not([data-leaving])").last


async def open_picker(page):
    await press(page, page.get_by_role("button", name="Add account", exact=True))
    await expect(dialog(page)).to_be_visible()
    await settle(page)


def picker_names(page):
    return dialog(page).locator(".sheet-body .row-btn .row-title").all_inner_texts()


# a11y measurements, read off computed styles
CONTRAST = """
(el, floor) => {
  const parse = (c) => { const m = (c.match(/[\\d.]+/g) || [0, 0, 0, 0]).map(Number); return [m[0], m[1], m[2], m.length > 3 ? m[3] : 1]; };
  const lum = ([r, g, b]) => { const f = (v) => { v /= 255; return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; };
    return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b); };
  const over = (top, bottom) => [0, 1, 2].map((i) => top[i] * top[3] + bottom[i] * (1 - top[3]));
  const background = (node) => {
    const chain = [];
    for (let e = node; e; e = e.parentElement) {
      const c = parse(getComputedStyle(e).backgroundColor);
      if (c[3] > 0) { chain.push(c); if (c[3] === 1) break; }
    }
    let bg = [12, 12, 12];
    for (const c of chain.reverse()) bg = over(c, bg);
    return bg;
  };
  const out = [];
  const seen = new Set();
  const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    if (!node.textContent.trim()) continue;
    const item = node.parentElement;
    if (!item || seen.has(item)) continue;
    seen.add(item);
    const cs = getComputedStyle(item);
    if (cs.visibility === 'hidden' || cs.display === 'none') continue;
    if (item.closest('[disabled], [aria-disabled="true"], [aria-hidden="true"], [inert]')) continue;
    const rect = item.getBoundingClientRect();
    if (!rect.width || !rect.height) continue;
    // hidden by an ancestor's opacity (a disabled control's faded label)
    let faded = false;
    for (let a = item; a; a = a.parentElement) if (parseFloat(getComputedStyle(a).opacity) < 0.99) faded = true;
    if (faded) continue;
    const bg = background(item);
    const fg = over(parse(cs.color), bg);
    const l1 = lum(fg), l2 = lum(bg);
    const ratio = (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
    const size = parseFloat(cs.fontSize);
    out.push({ text: node.textContent.trim().slice(0, 40), ratio: Math.round(ratio * 100) / 100, size,
               weight: Number(cs.fontWeight) });
  }
  return out.filter((t) => {
    const big = t.size >= 24 || (t.size >= 18.66 && t.weight >= 700);
    return t.ratio < (big ? 3 : floor);
  });
}
"""

# every visible control in a root, under 44px on an axis. The shared
# segment (.seg: the Authentication choice) is left out here: its 40px
# coarse-pointer size is the house control's, not this form's, and LIVE-01
# raises it in web/src/index.css.
SMALL_TARGETS = """
(root) => [...root.querySelectorAll('button, a, input, textarea, select, [role="switch"], [role="tab"]')]
  .filter((e) => !e.closest('.seg'))
  .filter((e) => e.offsetParent !== null)
  .map((e) => ({ name: (e.getAttribute('aria-label') || e.textContent || e.getAttribute('name') || e.tagName).trim().slice(0, 40),
                 w: Math.round(e.getBoundingClientRect().width), h: Math.round(e.getBoundingClientRect().height) }))
  .filter((t) => t.w > 1 && t.h > 1 && (t.w < 44 || t.h < 44))
"""

FONT_SIZES = """
(root) => { const out = new Set(); const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  for (let n = walker.nextNode(); n; n = walker.nextNode()) { if (!n.textContent.trim() || !n.parentElement) continue;
    const r = n.parentElement.getBoundingClientRect(); if (!r.width || !r.height) continue;
    out.add(parseFloat(getComputedStyle(n.parentElement).fontSize)); }
  return [...out]; }
"""

# where a secret is in the page: everywhere but the masked field's own value
SECRET_ELSEWHERE = """
(s) => {
  const hits = [];
  for (const el of document.querySelectorAll("*")) {
    const own = el.tagName === "INPUT" && el.type === "password";
    for (const a of el.attributes) if (a.value.includes(s) && !(own && a.name === "value")) hits.push(el.tagName + "[" + a.name + "]");
  }
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  for (let n = walker.nextNode(); n; n = walker.nextNode()) if (n.textContent.includes(s)) hits.push("#text");
  for (const el of document.querySelectorAll("input, textarea")) {
    if (el.tagName === "INPUT" && el.type === "password") continue;
    if (el.value.includes(s)) hits.push(el.tagName + ".value");
  }
  return hits;
}
"""

# the sections this package changed: every visible button in them, under 44px on an axis
SECTION_TARGETS = """
(els) => els
  .filter((e) => /^(Accounts|API keys|Access|Config file|Environments)$/.test((e.querySelector('h2')?.textContent || '').trim()))
  .flatMap((e) => [...e.querySelectorAll('button, a')])
  .filter((e) => e.offsetParent !== null)
  .map((e) => ({ name: (e.getAttribute('aria-label') || e.textContent || '').trim().slice(0, 40),
                 w: Math.round(e.getBoundingClientRect().width), h: Math.round(e.getBoundingClientRect().height) }))
  .filter((t) => t.w > 1 && t.h > 1 && (t.w < 44 || t.h < 44))
"""


async def overflow(page):
    return await page.evaluate("document.documentElement.scrollWidth - innerWidth")


def sentinel_hits():
    """Every request that carried the sentinel key, and where."""
    return [f"{h['method']} {h['path']}" for h in ENGINE.hits if SENTINEL in h["body"] or SENTINEL in h["path"] or SENTINEL in h["query"]]




async def main():
    passed, failures = [], []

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
        except Exception as exc:  # the run stops at the first failed check
            failures.append({"check": message, "error": f"{type(exc).__name__}: {str(exc).splitlines()[0][:400]}"})
            print("FAIL " + message, flush=True)
            raise

    async with async_playwright() as pw:
        browser = await pw.chromium.launch(executable_path=CHROME, headless=True,
                                           args=["--no-sandbox", "--disable-dev-shm-usage"])
        with Mock() as mock:
            url = mock.url
            errors = []
            phone = await browser.new_context(viewport={"width": 390, "height": 844}, has_touch=True)
            page = await phone.new_page()
            page.on("pageerror", lambda e: errors.append(str(e)))

            async def sign_in(p, base=url):
                await p.goto(base + "/#/settings")
                await p.get_by_label("Admin password", exact=True).fill(PASSWORD)
                await p.get_by_role("button", name="Sign in", exact=True).click()
                # the view is loaded on demand; its first section heading is
                # the sign that it is on screen
                await expect(p.get_by_role("heading", name="Accounts", exact=True)).to_be_visible(timeout=15_000)
                await p.wait_for_timeout(4_000)  # the entrance settles and the first reads land
                await settle(p)

            async def open_settings(p, fresh=False):
                await p.goto(url + "/#/settings")
                if fresh:
                    # a hash navigation keeps the document (and the panel's
                    # memory of the directory); a reload does not
                    await p.reload()
                await expect(p.get_by_role("heading", name="Accounts", exact=True)).to_be_visible(timeout=15_000)
                await p.wait_for_timeout(1_500)
                await settle(p)

            def field_error(name):
                return dialog(page).locator(f"[id$='-{name}-error']")

            async def picker_has(names):
                await expect(dialog(page).locator(".sheet-body .row-btn .row-title")).to_have_text(names)

            async def open_custom():
                await open_picker(page)
                await press(page, dialog(page).get_by_role("button", name=re.compile("^Custom provider…")))
                await expect(dialog(page).locator(".sheet-title")).to_have_text("Custom provider")
                await settle(page)

            async def fill_custom(name, base, key):
                d = dialog(page)
                if name is not None:
                    await d.get_by_label("Name", exact=True).fill(name)
                if base is not None:
                    await d.get_by_label("Base URL", exact=True).fill(base)
                if key is not None:
                    await d.get_by_label("API key", exact=True).fill(key)

            async def add_provider():
                await press(page, dialog(page).get_by_role("button", name="Add provider", exact=True))

            async def close_sheet():
                await press(page, dialog(page).get_by_role("button", name="Cancel", exact=True))
                await expect(page.locator(".sheet-panel")).to_have_count(0)

            async def choose(name):
                button = page.get_by_role("group", name="Settings sections").get_by_role("button", name=name, exact=True)
                await press(page, button)
                await expect(button).to_have_attribute("aria-pressed", "true")

            def account_row(name):
                return section(page, "Accounts").get_by_role("button", name=f"Account {name}", exact=True)

            async def a11y(scope, label):
                low = await scope.evaluate(CONTRAST, 4.5)
                check(not low, f"{label}: text under 4.5:1: {low}")
                sizes = await scope.evaluate(FONT_SIZES)
                check(min(sizes) >= 12, f"{label}: text under 12px: {sorted(sizes)}")

            # ---------- the page as it arrives on a phone ----------
            async def arrives():
                await sign_in(page)
                text = await section(page, "Accounts").inner_text()
                check(not re.search(r"\b\d+ (req|tok)\b", text), f"account figures still read as bare units: {text!r}")
                row = account_row("Codex-desk")
                body = await row.inner_text()
                check("Codex-desk" in body.splitlines()[0] and "Codex · plus" in body, f"the operator's label or the provider line is off: {body!r}")
                check("requests" not in body, f"the list repeats the account details: {body!r}")
                body = await (account_row("Tiny Corp LLM")).inner_text()
                check("OpenCode Go" in body and "OpenCode\n" not in body, f"the provider is not named OpenCode Go: {body!r}")
                check("Tiny Corp LLM" in body.splitlines()[0], "an operator's label was overwritten by the provider's")
                body = await (account_row("Acme Lab")).inner_text()
                for piece in ("Custom", "api.acme.test"):
                    check(piece in body, f"a custom account does not say {piece!r}: {body!r}")
                body = await (account_row("Example Gateway")).inner_text()
                check("Restart required" in body and "not registered" not in body, f"a pending provider does not read Restart required: {body!r}")
                body = await (account_row("Headers Lab")).inner_text()
                check("Custom · headers.example" in body and "Waiting for quota headers" not in body,
                      f"unexpected custom account summary: {body!r}")
                body = await (account_row("Headers main")).inner_text()
                check("Waiting for quota headers" not in body and "No quota reported" not in body,
                      f"a custom account with a header snapshot still says it is waiting: {body!r}")
                banner = section(page, "Accounts").locator(".banner")
                await press(page, banner.locator("summary"))
                check("Restart required" in await banner.inner_text() and "sudo systemctl restart hangar" in await banner.inner_text(),
                      "the restart banner does not say what to do")
                check("Tinygrad" not in text, "Tinygrad is still a picker entry or a label")
            await step("Settings keeps the account name and provider visible, with restart instructions available on demand",
                       arrives)

            async def settings_usage_agree():
                # one provider table: the same name in Settings and in Usage
                await page.goto(url + "/#/")
                await expect(page.get_by_text("Tiny Corp LLM", exact=False).first).to_be_visible(timeout=15_000)
                await expect(page.get_by_text("OpenCode Go", exact=True).first).to_be_visible(timeout=15_000)
                await page.wait_for_timeout(1_500)
                await settle(page)
                text = await page.locator("main").inner_text()
                check("Acme Lab" in text and "acme\n" not in text, "Usage does not show a custom provider's configured label")
                await shot(page, "usage-labels")
                await open_settings(page)
            await step("the same provider names (OpenCode Go, a custom provider's own label) appear in Settings and Usage, and the "
                       "editable account label survives in both", settings_usage_agree)

            # ---------- Access, Config file, Environments ----------
            async def access():
                await choose("System")
                await expect(section(page, "Access")).to_contain_text("Gateway")
                text = await section(page, "Access").inner_text()
                check("Sign-in" in text and re.search(r"Sign-in\s*\n?\s*Gateway", text), f"Access does not read Sign-in / Gateway: {text!r}")
                check("Gateway trust" not in text, "the gateway row still repeats its label")
            await step("Access says Sign-in and Gateway, not Gateway trust twice", access)

            async def config_legible():
                sec = section(page, "Config file")
                box = sec.get_by_label("config.yaml")
                style = await box.evaluate("e => { const s = getComputedStyle(e); return { filter: s.filter, select: s.userSelect, pointer: s.pointerEvents, size: parseFloat(s.fontSize) }; }")
                check(style["filter"] == "none" and style["select"] != "none" and style["pointer"] != "none", f"the editor is still masked: {style}")
                check(style["size"] >= 12, f"the editor's type is {style['size']}px")
                check(await page.locator(".config-eye, .config-card--masked").count() == 0, "the config still has a reveal control or a mask")
                check(await sec.get_by_role("button").count() == 1, "the Config file section has more than its Save button")
                check("__HANGAR_MASKED__" in await box.input_value(), "the editor does not show the engine's masked file")
                note = sec.get_by_text("Saving preserves masked credentials", exact=True)
                check(await note.count() == 1 and await note.is_visible(), "the credentials note is missing")
                await sec.get_by_label("config.yaml").scroll_into_view_if_needed()
                await shot(page, "config-file")
            await step("the Config file is legible the moment it arrives: no blur, no reveal control, masks kept, and the credentials note", config_legible)

            async def stale_edit():
                sec = section(page, "Config file")
                box = sec.get_by_label("config.yaml")
                await box.scroll_into_view_if_needed()
                await box.click()
                await page.keyboard.press("Control+End")
                await page.keyboard.type("\n# typed over a stale revision\n")
                ENGINE.config_rev = "rev-2"  # something else saved first
                ENGINE.hits.clear()
                await press(page, sec.get_by_role("button", name="Save", exact=True))
                alert = sec.get_by_role("alert")
                await expect(alert).to_contain_text("Config changed elsewhere")
                check("# typed over a stale revision" in await box.input_value(), "a refused edit lost the draft")
                await choose("Accounts")
                await choose("System")
                check("# typed over a stale revision" in await box.input_value(), "switching sections lost the draft")
                await expect(sec.get_by_role("button", name="Save", exact=True)).to_be_disabled()
                puts = [h for h in ENGINE.hits if h["method"] == "PUT"]
                check(len(puts) == 1 and json.loads(puts[0]["body"])["config_rev"] == "rev-1", f"the stale save did not send its revision: {puts}")
                check("__HANGAR_MASKED__" in json.loads(puts[0]["body"])["config_yaml"], "the mask did not travel back on save")
                await shot(page, "config-stale")
                await press(page, sec.get_by_role("button", name="Discard and reload"))
                await expect(box).to_have_value(ENGINE.config_yaml)
                # and a save that lands
                await box.click()
                await page.keyboard.press("Control+End")
                await page.keyboard.type("custom_providers: {}\n")
                await press(page, sec.get_by_role("button", name="Save", exact=True))
                await expect(sec.get_by_role("status")).to_contain_text("Saved. Restart hangar to apply providers")
            await step("a revision conflict keeps the draft until explicitly discarded; a fresh one saves and says a restart is needed",
                       stale_edit)

            async def environments():
                await choose("Keys & devices")
                await expect(section(page, "Environments")).to_contain_text("server")
                text = await section(page, "Environments").inner_text()
                check("2,740 requests in total" in text, f"a machine's total does not say its own scope: {text!r}")
                check("env-server" not in text and "env-desk" not in text, "an environment's key id is still in the list")
                row = section(page, "Environments").get_by_role("button", name="Environment server", exact=True)
                await press(page, row)
                d = dialog(page)
                check(await d.locator(".sheet-sub").inner_text() == "Enrolled", "an environment does not read Enrolled")
                last = await d.locator(".row").filter(has_text="Last request").inner_text()
                check(re.search(r"(Today|Yesterday) \d\d:\d\d", last), f"Last request is not a human date: {last!r}")
                enrolled = await d.locator(".row").filter(has_text="Enrolled").last.inner_text()
                check(re.search(r"\n[A-Z][a-z]{2} \d+ \d\d:\d\d$", enrolled), f"the enrollment date is not a human date: {enrolled!r}")
                await shot(page, "environment")
                await press(page, d.get_by_role("button", name="Done", exact=True))
                await expect(page.locator(".sheet-panel")).to_have_count(0)
                # a date from another year says which year
                old = section(page, "Environments").get_by_role("button", name="Environment old-laptop", exact=True)
                await press(page, old)
                d = dialog(page)
                text = await d.inner_text()
                check(re.search(r"Last request\n[A-Z][a-z]{2} \d+ \d{4}, \d\d:\d\d", text), f"a date from last year lost its year: {text!r}")
                await press(page, d.get_by_role("button", name="Done", exact=True))
                await expect(page.locator(".sheet-panel")).to_have_count(0)
                row = section(page, "Environments").get_by_role("button", name="Environment desk", exact=True)
                await press(page, row)
                d = dialog(page)
                check(await d.locator(".sheet-sub").inner_text() == "Key disabled", "a disabled machine does not read Key disabled")
                check("No requests yet" in await d.inner_text(), "a machine that never made a request does not say so")
                await press(page, d.get_by_role("button", name="Done", exact=True))
                await expect(page.locator(".sheet-panel")).to_have_count(0)
            await step("Environments say Enrolled or Key disabled, show Last request as a human date or No requests yet, and keep "
                       "their key out of the list with the total in its own scope", environments)

            async def key_dates():
                row = section(page, "API keys").get_by_role("button", name="API key grok-t3", exact=True)
                check("last used" in await row.inner_text(), "a key's row does not say when it was last used")
                await press(page, row)
                d = dialog(page)
                used = await d.locator(".row").filter(has_text="Last used").inner_text()
                value = used.split("Last used", 1)[1].strip()
                check(not re.match(r"^\d\d-\d\d \d\d:\d\d$", value) and value != "Never", f"Last used is not a human date: {value!r}")
                check("42" in await d.locator(".row").filter(has_text="Requests, last 7 days").inner_text(), "the key's request count or period is off")
                await press(page, d.get_by_role("button", name="Cancel", exact=True))
                await expect(page.locator(".sheet-panel")).to_have_count(0)
            await step("an API key's Last used is a human date, and its request count names its period", key_dates)

            async def account_sheet():
                await choose("Accounts")
                await press(page, account_row("Example Gateway"))
                d = dialog(page)
                check(await d.locator(".sheet-sub").inner_text() == "Restart required", "a pending account does not read Restart required")
                text = await d.inner_text()
                check(await d.locator(".sheet-title").inner_text() == "Example Gateway", "the sheet lost the operator's label as its title")
                check("Provider ID" in text and "example-gateway" in text, text)
                check("Custom" in text and "gateway.example.com:8443" in text, f"the custom account's kind or address is missing: {text!r}")
                check("No quota reported" in text and "not registered" not in text, f"a registry error shows instead of the pending state: {text!r}")
                check("sudo systemctl restart hangar" in text, "the account sheet does not say how to restart")
                await shot(page, "account-pending")
                await close_sheet()
                await press(page, account_row("Codex-desk"))
                d = dialog(page)
                text = await d.inner_text()
                check(re.search(r"Last request\n(Today|Yesterday) \d\d:\d\d", text), f"the account has no human Last request: {text!r}")
                check("Requests, last 24 hours" in text and "Tokens, last 24 hours" in text, "the account's figures do not name their period")
                await close_sheet()
                await press(page, account_row("Headers Lab"))
                text = await dialog(page).inner_text()
                check(re.search(r"Quota\nWaiting for quota headers", text), f"header capture without a snapshot is not explained: {text!r}")
                await close_sheet()
                await press(page, account_row("Headers main"))
                check(await dialog(page).locator(".quota-row").count() == 1, "a captured header snapshot did not draw its meter")
                check("Waiting for quota headers" not in await dialog(page).inner_text(), "a meter and the waiting note are both shown")
                await close_sheet()
            await step("an account sheet separates the provider's name from its stable ID, shows Custom, the host, the restart state in place "
                       "of a registry error, Last request and the 24-hour figures by name", account_sheet)

            async def page_a11y():
                for tab, titles in [("Keys & devices", ("API keys", "Environments")), ("System", ("Access", "Config file")), ("Accounts", ("Accounts", "Routing"))]:
                    await choose(tab)
                    for title in titles:
                        await a11y(section(page, title), title)
                    small = await page.locator("main section:visible").evaluate_all(SECTION_TARGETS)
                    check(not small, f"touch targets under 44px in {tab}: {small}")
                    check(await overflow(page) == 0, f"{tab} overflows sideways on a 390px phone")
            await step("Settings on a phone: text at least 12px and 4.5:1, touch targets at least 44px, no sideways overflow", page_a11y)

            # ---------- the picker is the engine's directory ----------
            async def picker():
                await open_picker(page)
                await picker_has(["Codex", "Claude", "Grok", "OpenCode Go", "Z.ai", "Acme Lab", "Example Gateway", "Headers Lab", "Custom provider…"])
                rows = dialog(page).locator(".sheet-body .row-btn")
                check(await rows.nth(1).locator(".row-sub").inner_text() == "Browser sign-in", "Claude is not listed with its login kind")
                check(await rows.nth(3).locator(".row-sub").inner_text() == "API key", "OpenCode Go is not listed as a key provider")
                zai = rows.nth(4)
                check(await zai.is_disabled() and "Unavailable in this configuration" in await zai.inner_text(), "an unavailable provider can start a login")
                # it is still in the page to be read and reached: pressing it starts nothing
                ENGINE.hits.clear()
                await settle(page)
                await zai.click(force=True)  # an aria-disabled control is not "enabled" to Playwright; a finger can still land on it
                await expect(dialog(page).locator(".sheet-title")).to_have_text("Add account")
                check(not [h for h in ENGINE.hits if "/login/" in h["path"]], "an unavailable provider started a login")
                check("API key · Custom · Restart required" == await rows.nth(6).locator(".row-sub").inner_text(), "a custom provider's line is off")
                await shot(page, "picker")
                await close_sheet()
            await step("Add account lists exactly what the directory returns, in its order, each with the login kind the engine reports: "
                       "Claude included, Z.ai listed but unavailable, custom providers marked, Custom provider… last", picker)

            async def builtin_flows():
                await open_picker(page)
                ENGINE.hits.clear()
                await press(page, dialog(page).get_by_role("button", name=re.compile("^Claude")))
                await expect(dialog(page).get_by_label("Sign-in code")).to_have_text("P4-CODE")
                await expect(dialog(page).get_by_role("link", name=re.compile("^Open example.invalid"))).to_be_visible()
                await shot(page, "device-signin")
                await press(page, dialog(page).get_by_role("button", name="Start over", exact=True))
                await expect(dialog(page).locator(".sheet-title")).to_have_text("Add account")
                check(any(h["path"] == "/api/admin/accounts/login/cancel" for h in ENGINE.hits), "leaving a sign-in did not cancel it")
                await picker_has(["Codex", "Claude", "Grok", "OpenCode Go", "Z.ai", "Acme Lab", "Example Gateway", "Headers Lab", "Custom provider…"])
                await press(page, dialog(page).get_by_role("button", name=re.compile("^OpenCode Go")))
                key = dialog(page).get_by_label("API key", exact=True)
                await expect(key).to_be_focused()
                await key.fill("sk-opencode-test")
                await press(page, dialog(page).get_by_role("button", name="Connect", exact=True))
                await expect(page.locator(".sheet-panel")).to_have_count(0)
                await expect(page.get_by_text("Account added", exact=True)).to_be_visible()
            await step("the built-in flows still work from the directory: a browser sign-in shows its code and is cancelled on Start over, "
                       "a key provider opens on its field and adds the account", builtin_flows)

            # ---------- the custom-provider form on a phone ----------
            async def custom_empty():
                await open_custom()
                await expect(dialog(page).get_by_label("Name", exact=True)).to_be_focused()
                await add_provider()
                await expect(dialog(page).locator(f"[id$='-label-error']")).to_have_text("Enter a name")
                await expect(dialog(page).get_by_label("Name", exact=True)).to_be_focused()
                name = dialog(page).get_by_label("Name", exact=True)
                check(await name.get_attribute("aria-invalid") == "true", "an invalid field does not say so")
                check(await name.get_attribute("aria-describedby") == await field_error("label").get_attribute("id"), "the field is not tied to its error")
                for piece in ("Enter a provider ID", "Enter the provider's base URL", "Paste the provider's API key"):
                    check(await dialog(page).get_by_text(piece, exact=True).count() == 1, f"{piece!r} is missing")
                check(not [h for h in ENGINE.hits if h["path"] == "/api/admin/providers/custom"], "an empty form reached the engine")
                await shot(page, "custom-empty")
            await step("Custom provider… opens on the Name field; Add provider with nothing typed puts each field's error beside it and "
                       "focuses the first", custom_empty)

            async def custom_validation():
                d = dialog(page)
                await fill_custom("Example Gateway 2", "http://one.example/v1", None)
                check(await d.get_by_label("Provider ID").input_value() == "example-gateway-2", "the ID is not suggested from the name")
                await add_provider()
                await expect(field_error("url")).to_have_text("Use an https:// address")
                await expect(d.get_by_label("Base URL", exact=True)).to_be_focused()
                await d.get_by_label("Base URL", exact=True).fill("https://127.0.0.1:8443/v1")
                await add_provider()
                await expect(field_error("url")).to_contain_text("public internet")
                await d.get_by_label("Base URL", exact=True).fill("https://one.example/v1?x=1")
                await add_provider()
                await expect(field_error("url")).to_contain_text("?")
                check(not [h for h in ENGINE.hits if h["path"] == "/api/admin/providers/custom"], "an invalid address reached the engine")
                await d.get_by_label("Base URL", exact=True).fill("https://one.example/v1/")
                # typed uppercase is folded as it is typed; a dash left at an end is the format error
                await d.get_by_label("Provider ID").fill("CoDeX-")
                check(await d.get_by_label("Provider ID").input_value() == "codex-", "the ID field did not fold what was typed")
                await add_provider()
                await expect(field_error("id")).to_contain_text("lowercase letters, numbers and dashes")
                await d.get_by_label("Provider ID").fill("codex")
                await add_provider()
                await expect(field_error("id")).to_have_text('"codex" is reserved. Choose another ID')
                await d.get_by_label("Provider ID").fill("acme")
                await add_provider()
                await expect(field_error("id")).to_have_text("A provider with this ID already exists. Choose another")
                await d.get_by_label("Provider ID").fill("codex-desk")
                await d.get_by_label("API key", exact=True).fill("k")
                await add_provider()
                await expect(field_error("id")).to_contain_text("already exists")  # the engine's 409, on the ID field
                await expect(d.get_by_label("Provider ID")).to_be_focused()
                await shot(page, "custom-field-errors")
                await d.get_by_label("Provider ID").fill("example-gateway-2")
                await d.get_by_label("API key", exact=True).fill("")
            await step("the form refuses what the engine would refuse, each on its own field: http, a private address, a query, a bad or "
                       "reserved ID, a taken ID (here, then by the engine's 409)", custom_validation)

            async def custom_rejected():
                d = dialog(page)
                await fill_custom(None, "https://api.rejected.test/v1", "bad-" + SENTINEL)
                await add_provider()
                alert = d.get_by_role("alert")
                await expect(alert).to_have_text("The provider rejected that key (HTTP 401)")
                await expect(alert).to_be_focused()
                key = d.get_by_label("API key", exact=True)
                check(await key.get_attribute("type") == "password", "the key field is not masked")
                check(await key.input_value() == "bad-" + SENTINEL, "a refused key did not stay for a retry")
                # while the form is open the key is in one place only: the
                # masked field. Nothing shows it, nothing else holds it.
                check(SENTINEL not in await page.locator("body").inner_text(), "the key is shown as text")
                elsewhere = await page.evaluate(SECRET_ELSEWHERE, SENTINEL)
                check(not elsewhere, f"the key is held somewhere besides the masked field: {elsewhere}")
                await shot(page, "custom-rejected")
                await d.get_by_label("Base URL", exact=True).fill("https://down.example/v1")
                await add_provider()
                await expect(alert).to_contain_text("could not reach https://down.example/v1/models")
                # the advanced fields
                await press(page, d.get_by_role("button", name="Authentication and models", exact=True))
                await press(page, d.get_by_role("button", name="X-API-Key", exact=True))
                await d.get_by_label("Model IDs").fill("model-one\nmodel-two, model-one\n")
                await shot(page, "custom-advanced")
                await d.get_by_label("Base URL", exact=True).fill("https://api.rejected.test/v1")
                await d.get_by_label("API key", exact=True).fill("good-" + SENTINEL)
                ENGINE.create_delay = 0.8
                await add_provider()
                await expect(d.get_by_role("button", name="Adding…", exact=True)).to_be_disabled()
                await page.keyboard.press("Escape")
                await expect(d).to_be_visible()  # busy: the sheet stays put
                await expect(page.locator(".sheet-panel")).to_have_count(0, timeout=8_000)
                ENGINE.create_delay = 0.0
                sent = [json.loads(h["body"]) for h in ENGINE.hits if h["path"] == "/api/admin/providers/custom"][-1]
                check(sent == {"id": "example-gateway-2", "label": "Example Gateway 2", "base_url": "https://api.rejected.test/v1",
                               "api_key": "good-" + SENTINEL, "auth": "x-api-key", "models": ["model-one", "model-two"]},
                      f"the create body is not the contract: {sent}")
                await expect(page.get_by_text("Example Gateway 2 added. Restart required", exact=True)).to_be_visible()
            await step("a rejected credential keeps the form open with the engine's reason, focused, the key still masked; an unreachable "
                       "provider too; the advanced fields travel as the contract says; a save in flight holds the sheet", custom_rejected)

            async def custom_added():
                row = account_row("Example Gateway 2")
                await expect(row).to_be_visible()
                body = await row.inner_text()
                for piece in ("Custom", "api.rejected.test", "Restart required"):
                    check(piece in body, f"the new provider's row does not say {piece!r}: {body!r}")
                banner = await section(page, "Accounts").locator(".banner").inner_text()
                check("Example Gateway 2" in banner and "Example Gateway is" not in banner, f"the restart banner does not name the new provider: {banner!r}")
                check(SENTINEL not in await page.content(), "the key reached the page after the save")
                where = sentinel_hits()
                check(where and all(w == "POST /api/admin/providers/custom" for w in where), f"the key went somewhere other than the create: {where}")
                settings_reads = [h for h in ENGINE.hits if h["path"] == "/api/admin/settings"]
                check(all(SENTINEL not in h["body"] for h in settings_reads), "the key reached the settings data")
                await page.evaluate("window.scrollTo(0, 0)")
                await shot(page, "custom-added")
            await step("a saved provider shows at once as a Custom row with its host and Restart required, under a "
                       "restart banner; its key is never seen again: not in the page, not in the settings data, only in the one create",
                       custom_added)

            async def key_cleared():
                await open_picker(page)
                await picker_has(["Codex", "Claude", "Grok", "OpenCode Go", "Z.ai", "Acme Lab", "Example Gateway", "Example Gateway 2", "Headers Lab", "Custom provider…"])
                await press(page, dialog(page).get_by_role("button", name=re.compile("^Custom provider…")))
                d = dialog(page)
                check(await d.get_by_label("Name", exact=True).input_value() == "", "a reopened form kept its name")
                check(await d.get_by_label("API key", exact=True).input_value() == "", "a reopened form kept its key")
                await d.get_by_label("API key", exact=True).fill("typed-then-left")
                await press(page, d.get_by_role("button", name="Back", exact=True))
                await expect(dialog(page).locator(".sheet-title")).to_have_text("Add account")
                await press(page, dialog(page).get_by_role("button", name=re.compile("^Custom provider…")))
                check(await dialog(page).get_by_label("API key", exact=True).input_value() == "", "a key typed then left behind was not dropped")
                await close_sheet()
            await step("the key is dropped on close: Back to the picker and a reopened form start empty, and the new provider is in the picker",
                       key_cleared)

            # ---------- narrow layouts and reduced motion ----------
            async def narrow():
                for width, height in ((360, 800), (320, 568)):
                    await page.set_viewport_size({"width": width, "height": height})
                    await open_custom()
                    d = dialog(page)
                    await press(page, d.get_by_role("button", name="Authentication and models", exact=True))
                    await d.get_by_label("Name", exact=True).fill("A rather long provider name that has to wrap somewhere")
                    check(await overflow(page) == 0, f"the form overflows sideways at {width}px")
                    check(await d.evaluate("e => e.scrollWidth - e.clientWidth") <= 0, f"the sheet scrolls sideways at {width}px")
                    small = await d.evaluate(SMALL_TARGETS)
                    check(not small, f"targets under 44px in the form at {width}px: {small}")
                    await a11y(d, f"the form at {width}px")
                    await shot(page, f"custom-form-{width}")
                    await close_sheet()
                await page.set_viewport_size({"width": 390, "height": 844})
            await step("at 360px and 320px the form with its advanced fields open fits without sideways scroll, with 44px targets and "
                       "readable text", narrow)

            # ---------- an engine without the directory ----------
            async def directory_down():
                ENGINE.directory_down = True
                await open_settings(page, fresh=True)
                await open_picker(page)
                await picker_has(["Codex", "Claude", "Grok", "OpenCode Go", "Z.ai", "Custom provider…"])
                check("Tinygrad" not in await dialog(page).inner_text(), "Tinygrad is a fallback picker entry")
                note = dialog(page).get_by_text("did not list its providers", exact=False)
                check(await note.is_visible(), "the picker does not say the list is the built-ins")
                await shot(page, "picker-fallback")
                ENGINE.directory_down = False
                await press(page, dialog(page).get_by_role("button", name="Try again", exact=True))
                await expect(dialog(page).get_by_text("Acme Lab", exact=True)).to_be_visible()
                await expect(note).to_have_count(0)
                await close_sheet()
            await step("when the engine does not list its providers the picker shows the built-ins, says so, and Try again reads the "
                       "directory", directory_down)

            # ---------- account re-authentication (device + API key) ----------
            async def reauth_flows():
                codex_acct = next(a for a in ENGINE.accounts if a["id"] == "codex-desk")
                codex_acct["state"] = "cooldown"
                codex_acct["cooldown_class"] = "auth"
                codex_acct["reason"] = "authentication failed (401), retry after 5m0s"
                ENGINE.reauth_ready = False

                await open_settings(page, fresh=True)
                stale_banner = section(page, "Accounts").locator(".banner--bad")
                await expect(stale_banner).to_be_visible()
                check("Codex-desk needs re-authentication" in await stale_banner.inner_text(),
                      f"stale banner missing account name: {await stale_banner.inner_text()!r}")
                row = account_row("Codex-desk")
                check("Authentication expired · re-authenticate" in await row.inner_text(),
                      f"stale row hint missing: {await row.inner_text()!r}")
                await a11y(section(page, "Accounts"), "Accounts (stale auth)")
                small = await page.locator("main section").evaluate_all(SECTION_TARGETS)
                check(not small, f"targets under 44px with stale banner: {small}")
                check(await overflow(page) == 0, "Accounts overflows sideways with stale banner")

                # Open account sheet -> verify stale banner & Re-authenticate action -> complete device re-auth.
                await press(page, row)
                d = dialog(page)
                check(await d.locator(".sheet-sub").inner_text() == "Auth expired",
                      f"stale account sheet sub = {await d.locator('.sheet-sub').inner_text()!r}")
                check("authentication failed (401)" in await d.inner_text(), "stale account sheet missing auth reason")
                await a11y(d, "AccountSheet (stale auth)")
                await press(page, d.get_by_role("button", name="Re-authenticate Codex-desk", exact=True))
                rd = dialog(page)
                await expect(rd.locator(".sheet-title")).to_have_text("Re-authenticate")
                await expect(rd.get_by_label("Sign-in code")).to_have_text("REAUTH-77")
                await expect(rd.get_by_role("link", name="Open auth.openai.com/codex/device", exact=True)).to_be_visible()
                await a11y(rd, "ReauthAccountSheet (device)")
                check(not await rd.evaluate(SMALL_TARGETS), f"device reauth targets under 44px: {await rd.evaluate(SMALL_TARGETS)}")
                ENGINE.reauth_ready = True
                await expect(page.get_by_text("Account re-authenticated", exact=True)).to_be_visible(timeout=8_000)
                await expect(page.locator(".sheet-panel")).to_have_count(1, timeout=8_000)
                await expect(dialog(page).locator(".sheet-sub")).to_have_text("Active", timeout=8_000)
                await close_sheet()
                await expect(section(page, "Accounts").locator(".banner--bad")).to_have_count(0)

                # Key-based re-auth on a renamed account: rejects bad key, updates in place on good key, never leaks secret.
                await press(page, account_row("Tiny Corp LLM"))
                await press(page, dialog(page).get_by_role("button", name="Update API key Tiny Corp LLM", exact=True))
                kd = dialog(page)
                await expect(kd.locator(".sheet-title")).to_have_text("Update API key")
                key_input = kd.get_by_label("API key", exact=True)
                await expect(key_input).to_be_focused()
                await key_input.fill("bad-" + SENTINEL)
                await press(page, kd.get_by_role("button", name="Update key", exact=True))
                await expect(kd.get_by_role("alert")).to_have_text("The provider rejected that key (HTTP 401)")
                check(not await page.evaluate(SECRET_ELSEWHERE, SENTINEL), "rejected reauth key leaked outside masked input")
                await key_input.fill("good-" + SENTINEL)
                ENGINE.hits.clear()
                await press(page, kd.get_by_role("button", name="Update key", exact=True))
                await expect(page.locator(".sheet-panel")).to_have_count(1, timeout=8_000)
                reauth_posts = [h for h in ENGINE.hits if h["path"] == "/api/admin/accounts/opencode-go-primary/reauth/key"]
                check(len(reauth_posts) == 1, f"expected one reauth key POST, got {reauth_posts}")
                check(SENTINEL not in await page.content(), "reauth key stayed in page DOM after update")
                await close_sheet()

                # Pending custom account must not offer re-authentication before restart.
                await press(page, account_row("Example Gateway"))
                check(await dialog(page).get_by_role("button", name=re.compile("^(Re-authenticate|Update API key)")).count() == 0,
                      "pending account offered re-authentication before restart")
                await close_sheet()
            await step("stale accounts show a banner and row hint, re-authenticate in place via browser code or masked API key without "
                       "leaking secrets, and pending accounts do not offer re-auth before restart", reauth_flows)

            check(not errors, f"page errors: {errors}")
            await phone.close()

            # ---------- keyboard, on a desktop ----------
            desk = await browser.new_context(viewport={"width": 1440, "height": 900})
            page = await desk.new_page()
            page.on("pageerror", lambda e: errors.append(str(e)))

            async def keyboard():
                await sign_in(page)
                await open_picker(page)
                d = dialog(page)
                await shot(page, "picker-desktop")
                # the sheet takes the focus on open; the first Tab is its
                # Cancel, and Shift+Tab from there wraps to the last row
                await page.keyboard.press("Tab")
                await expect(d.get_by_role("button", name="Cancel", exact=True)).to_be_focused()
                await page.keyboard.press("Shift+Tab")
                await expect(d.get_by_role("button", name=re.compile("^Custom provider…"))).to_be_focused()
                await page.keyboard.press("Enter")
                await expect(d.locator(".sheet-title")).to_have_text("Custom provider")
                name = d.get_by_label("Name", exact=True)
                await expect(name).to_be_focused()
                pid = d.get_by_label("Provider ID", exact=True)
                url = d.get_by_label("Base URL", exact=True)
                key = d.get_by_label("API key", exact=True)
                for field in (pid, url, key, d.get_by_role("button", name="Authentication and models", exact=True),
                              d.get_by_role("button", name="Add provider", exact=True), d.get_by_role("button", name="Cancel", exact=True)):
                    await page.keyboard.press("Tab")
                    await expect(field).to_be_focused()
                await page.keyboard.press("Tab")
                await expect(d.get_by_role("button", name="Back", exact=True)).to_be_focused()
                await page.keyboard.press("Tab")
                await expect(name).to_be_focused()
                await shot(page, "custom-form-desktop")
                await name.type("Keyboard Lab")
                await page.keyboard.press("Tab")
                await page.keyboard.press("Tab")
                await page.keyboard.type("https://keyboard.example/v1")
                await page.keyboard.press("Tab")
                await page.keyboard.type("sk-desktop-test")
                await page.keyboard.press("Enter")  # the field's own Enter submits
                await expect(page.locator(".sheet-panel")).to_have_count(0)
                row = account_row("Keyboard Lab")
                await expect(row).to_contain_text("Restart required")
                check(SENTINEL not in await page.content(), "the sentinel reached the desktop page")
            await step("on a desktop the picker is keyboard-walkable to Custom provider…, the form's Tab order runs Name, Provider ID, "
                       "Base URL, API key, the advanced toggle, Add provider and stays inside the sheet, and Enter in a field saves", keyboard)

            async def desktop_shots():
                await page.evaluate("window.scrollTo(0, 0)")
                await settle(page)
                await shot(page, "settings")
                await a11y(page.locator("main section").filter(has=page.get_by_role("heading", name="Accounts", exact=True)), "Accounts (desktop)")
            await step("the desktop Settings page with the restart banner", desktop_shots)
            await desk.close()

            # ---------- reduced motion ----------
            calm = await browser.new_context(viewport={"width": 390, "height": 844}, has_touch=True, reduced_motion="reduce")
            page = await calm.new_page()
            page.on("pageerror", lambda e: errors.append(str(e)))

            async def reduced():
                await sign_in(page)
                await open_custom()
                await fill_custom("Calm Lab", "https://calm.example/v1", "sk-calm-test")
                await add_provider()
                await expect(page.locator(".sheet-panel")).to_have_count(0)
                await expect(account_row("Calm Lab")).to_contain_text("Restart required")
            await step("with reduced motion the form opens, saves and closes the same way", reduced)
            check(not errors, f"page errors: {errors}")
            await calm.close()
        await browser.close()

    print(f"\n{len(passed)} checks passed, {len(failures)} failed. Screenshots in {OUT}")
    return 1 if failures else 0


sys.exit(asyncio.run(main()))
