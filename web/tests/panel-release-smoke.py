"""Release checks for Usage, Live and the panel's shared controls, against the built bundle.

Nothing here touches an installed server. A scripted engine (below) serves
``web/dist`` on an ephemeral loopback port, answers ``/api/admin/*`` from
fixtures and plays a scripted live stream, so every state the release gate
asks about is reached on purpose: a fake 429 with a retry and a request ID,
raw upstream error text that must never reach the DOM, two requests in one
millisecond, a reconnecting and a closed feed, a Usage page where some reads
fail and others succeed, and a sign-in button with nothing typed yet.

    HANGAR_TEST_OUTPUT="$PWD/.work/panel-release-smoke" python3 web/tests/panel-release-smoke.py

It exercises 390x844, 844x390, 768x1024 and 1440x900: phone taps and desktop
keyboard for the failure details, touch sizes, focus, sheet Back, and the
Usage failure states. Screenshots and a JSON report land in
``HANGAR_TEST_OUTPUT``. The exit code is non-zero if any check failed.
"""

import asyncio
import json
import mimetypes
import os
import pathlib
import re
import sys
import threading
import time
from collections import deque
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

from playwright.async_api import async_playwright, expect

ROOT = pathlib.Path(__file__).resolve().parents[2]
DIST = ROOT / "web" / "dist"
OUT = pathlib.Path(os.environ.get("HANGAR_TEST_OUTPUT", str(ROOT / ".work" / "panel-release-smoke")))
OUT.mkdir(parents=True, exist_ok=True)
from browser_support import CHROME

PASSWORD = "any-password-the-fake-accepts"
COOKIE = "fake_session"
# a string no panel may ever print: it stands in for an upstream's error body
SECRET = "SECRET-UPSTREAM-BODY-7f3a sk-live-DO-NOT-PRINT"
VIEWPORTS = [(390, 844), (844, 390), (768, 1024), (1440, 900)]
H = timedelta(hours=1)
MIN = timedelta(minutes=1)
# the rows in the backlog: sixteen, the legacy shapes and the same-millisecond pairs included
RECENT_ROWS = 16


def iso(dt: datetime) -> str:
    return dt.astimezone(timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def req(n: int) -> str:
    return "req_" + f"{n:032x}"


# ------------------------------------------------------------------ fixtures

PROVIDERS = ["codex", "opencode-go", "zai", "grok"]
# model -> (the provider that served it, its share of all traffic)
MODELS = {
    "gpt-6.2-sol": ("codex", 0.2),
    "gpt-6.1-terra": ("codex", 0.08),
    "deepseek-v4.1-flash": ("opencode-go", 0.17),
    "pulse-alpha": ("opencode-go", 0.07),
    "acme/rocket-1": ("acme", 0.04),  # a provider of the owner's own
    "glm-5.3-flash": ("zai", 0.18),
    "glm-5.4": ("zai", 0.1),
    "grok-4.7": ("grok", 0.13),
    "mystery-model": ("", 0.03),  # in no catalog: nobody's
}
KEYS = ["env-nas", "env-desk", "env-server"]
ACCOUNTS = [("codex-plus", "codex", "Codex Plus"), ("opencode-primary", "opencode-go", None), ("zai-coding", "zai", "Coding plan")]
KINDS = {"quota": 0.6, "auth": 0.2, "transient": 0.2}


def usage_rows(q: dict) -> list:
    """Hour rows over the last 48 hours, for one grouping."""
    group_by = q.get("group_by", ["none"])[0]
    now = datetime.now(timezone.utc).replace(minute=0, second=0, microsecond=0)
    if group_by == "provider":
        groups = [(p, 1 / len(PROVIDERS)) for p in PROVIDERS] + [("", 1 / 9)]
    elif group_by == "model":
        groups = [(m, share) for m, (_, share) in MODELS.items()]
    elif group_by == "key":
        groups = [(k, 1 / len(KEYS)) for k in KEYS]
    elif group_by == "account":
        groups = [(a[0], 1 / len(ACCOUNTS)) for a in ACCOUNTS]
    elif group_by == "error_kind":
        groups = list(KINDS.items())
    else:
        groups = [("", 1.0)]
    out = []
    for hour in range(48):
        bucket = (now - hour * H).strftime("%Y-%m-%dT%H:%M")
        for group, share in groups:
            n = max(1, int(900 * share * (1 + (hour % 7) / 7)))
            streamed = int(n * 0.6)
            if group_by == "error_kind":
                out.append({
                    "bucket": bucket, "group": group, "requests": n, "errors": n, "input_tokens": 0,
                    "output_tokens": 0, "cached_tokens": 0, "latency_ms_sum": 0, "ttft_ms_sum": 0, "ttft_count": 0,
                })
                continue
            row = {
                "bucket": bucket,
                "requests": n,
                "errors": int(n * 0.04),
                "input_tokens": n * 81_000,
                "output_tokens": n * 6_100,
                "cached_tokens": int(n * 81_000 * 0.4),
                "latency_ms_sum": n * 2_050,
                "ttft_ms_sum": streamed * 412,
                "ttft_count": streamed,
            }
            if group:
                row["group"] = group
            out.append(row)
    return out


def accounts_fixture(now: datetime) -> dict:
    return {"accounts": [
        {"id": aid, "provider": provider, "label": label, "state": "active", "requests_24h": 900,
         "tokens_in_24h": 41_000_000, "tokens_out_24h": 3_800_000, "last_seen": iso(now)}
        for aid, provider, label in ACCOUNTS
    ], "quota_reporters": []}


def models_fixture() -> dict:
    """The catalog: every model a provider claims. ``mystery-model`` is in no
    catalog, so nothing and nobody can say whose it is."""
    return {"models": [
        {"id": f"{provider}/{model}", "display_name": model, "provider": provider, "visible": True}
        for model, (provider, _) in MODELS.items() if provider
    ], "unknown_hidden": []}


def event(n: int, minutes_ago: float, **over) -> dict:
    start = datetime.now(timezone.utc) - timedelta(minutes=minutes_ago)
    row = {
        "time": iso(start),
        "completed_at": iso(start + timedelta(milliseconds=1420)),
        "account_id": "zai-coding",
        "provider": "zai",
        "model": "glm-5.3-flash",
        "key_name": "env-nas",
        "face": "chat/completions",
        "stream": True,
        "status": 200,
        "latency_ms": 1420,
        "ttft_ms": 412,
        "first_token_ms": 412,
        "generation_ms": 900,
        "input_tokens": 9800,
        "output_tokens": 2500,
        "total_tokens": 12300,
        "cached_tokens": 4100,
        "request_id": req(n),
        "event_id": req(n),
        "attempt_count": 1,
        "usage_state": "reported",
        "outcome": "ok",
    }
    row.update(over)
    return row


NEW_FIELDS = ("request_id", "attempt_count", "usage_state", "outcome", "first_token_ms", "generation_ms")


def legacy(row: dict, **over) -> dict:
    """A row as an engine before request IDs and fixed codes sends it."""
    old = {k: v for k, v in row.items() if k not in NEW_FIELDS and k != "error_code"}
    old.update(over)
    return old


def recent_fixture() -> list:
    """Twelve rows, oldest first: a clean answer, every kind of failure, the
    legacy shapes, and two requests that share a millisecond."""
    same_ms = iso(datetime.now(timezone.utc) - 3 * MIN)
    return [
        # the fake 429: the upstream's quota, on the second attempt
        event(1, 0.4, status=429, error_kind="quota", error_code="upstream_rejected", attempt_count=2,
              error=SECRET, input_tokens=0, output_tokens=0, total_tokens=0, usage_state="unknown",
              outcome="error", first_token_ms=None, generation_ms=None),
        # a clean answer that took two attempts
        event(2, 0.9, account_id="opencode-primary", provider="opencode-go", model="deepseek-v4.1-flash",
              key_name="env-desk", attempt_count=2),
        # refused by Hangar before an account ran it: a key that does not resolve
        event(3, 1.6, status=401, outcome="rejected", error_kind="client", error_code="invalid_key", attempt_count=0,
              account_id="", provider="", input_tokens=0, output_tokens=0, total_tokens=0, usage_state="not_applicable",
              latency_ms=2, first_token_ms=None, generation_ms=None, error=SECRET),
        # the server drained while the request ran
        event(4, 2.2, status=503, outcome="interrupted", error_kind="shutdown", error_code="server_shutdown",
              attempt_count=1, error=SECRET, input_tokens=0, output_tokens=0, total_tokens=0, usage_state="unknown",
              first_token_ms=None, generation_ms=None),
        # a client cancel
        event(5, 2.8, status=499, outcome="cancelled", error_kind="cancel", error_code="client_cancelled",
              error=SECRET, input_tokens=1200, output_tokens=80, total_tokens=1280),
        # a WebSocket connection: a clean close, and no usage to report
        event(6, 3.4, face="responses-ws", stream=False, attempt_count=None, usage_state="unknown",
              input_tokens=0, output_tokens=0, total_tokens=0, cached_tokens=0, first_token_ms=None, generation_ms=None),
        # two requests in one millisecond, one model and one key: two rows
        event(7, 4.0, time=same_ms, completed_at=same_ms, latency_ms=800),
        event(8, 4.0, time=same_ms, completed_at=same_ms, latency_ms=900),
        # the same pair from before request IDs: told apart by what they carried
        dict(legacy(event(9, 4.0, time=same_ms, completed_at=same_ms, latency_ms=700,
                          input_tokens=500, output_tokens=100, total_tokens=600)), event_id="db_9001"),
        legacy(event(10, 4.0, time=same_ms, completed_at=same_ms, latency_ms=750, input_tokens=500, output_tokens=100,
                     total_tokens=600)),
        # a row from before fixed codes, worded from its class and status
        dict(legacy(event(11, 5.5, status=502, error_kind="transient", error=SECRET, input_tokens=0, output_tokens=0,
                          total_tokens=0, first_token_ms=None, generation_ms=None)), event_id="db_9002"),
        # a stream that broke on a 200, and a failure no category describes
        dict(legacy(event(12, 6.5, status=200, error_kind="stream", error=SECRET, input_tokens=0, output_tokens=0,
                          total_tokens=0, first_token_ms=None, generation_ms=None)), event_id="db_9003"),
        dict(legacy(event(13, 7.0, status=200, error_kind="unknown", error=SECRET)), event_id="db_9004"),
        # a clean legacy answer, a clean new one, and one with no first token to show
        dict(legacy(event(14, 8.0)), event_id="db_9005"),
        event(15, 8.5, account_id="codex-plus", provider="codex", model="gpt-6.2-sol", key_name="env-server"),
        event(16, 9.5, account_id="acme-9-gone", provider="acme", model="acme/rocket-1", key_name="env-desk",
              stream=False, first_token_ms=None),
    ][:RECENT_ROWS]


def summary_fixture() -> dict:
    return {"requests_per_minute": 14, "active_sessions": 3, "keys": {"enabled": 3, "total": 3},
            "pool": {"strategy": "fill-first", "total_accounts": 3, "active_accounts": 3, "paused_accounts": 0,
                     "cooldown_accounts": 0, "error_accounts": 0},
            "today": {"requests": 1204, "errors": 3, "tokens_in": 812000000, "tokens_out": 61000000, "cached": 120000000}}


def base_fixtures(now: datetime) -> dict:
    return {
        "GET /api/admin/accounts": accounts_fixture(now),
        "GET /api/admin/keys": {"keys": [{"name": k, "key_hash": "a" * 64, "disabled": False, "accounts": [], "last_used": iso(now)} for k in KEYS]},
        "GET /api/admin/models": models_fixture(),
        "GET /api/admin/environments": {"environments": []},
        "GET /api/admin/routing": {"strategy": "fill-first", "session_affinity": True, "affinity_ttl": "12h",
                                   "failover": {"max_attempts": 3, "cooldown": "5m", "transient_statuses": [429, 502]}},
        "GET /api/admin/settings": {"bind": {"host": "127.0.0.1", "port": 8080}, "auth": {"auth_mode": "password", "has_secret": False},
                                    "first_run": False, "config_yaml": "providers: {}\n", "config_rev": "r1"},
        "GET /api/admin/summary": summary_fixture(),
        "GET /api/admin/forecast": {"from": "", "to": "", "forecast": []},
        # the shell's release check (web/src/lib/update.ts): nothing newer here
        "GET /api/admin/update": {"current": "fake", "latest": "", "has_update": False, "check_enabled": True,
                                  "checking": False, "checked_at": iso(now - 2 * H), "can_update": False,
                                  "pending": False, "last": None},
    }


def usage_ok(q: dict) -> dict:
    return {"rows": usage_rows(q), "truncated": False,
            "data_start": int((datetime.now(timezone.utc) - 10 * 24 * H).timestamp() * 1000)}


def fail(message: str, status: int = 500):
    return lambda q: (status, {"error": {"message": message}})


# ------------------------------------------------------------------ the scripted stream


def sse(events: list, retry_ms: int = 500, close_after: float | None = 0.4):
    """A stream that sends `events`, then closes its connection (or stays
    open when `close_after` is None)."""
    def step(h):
        h.sse(events, retry_ms, close_after)
    return step


def linger(release: threading.Event, events: list, close_after: float = 0.4):
    """A connection the engine leaves pending until `release` opens, then
    answers and closes: the feed opens as soon as the panel does, so the
    first stream waits for the check that watches it."""
    def step(h):
        release.wait(30)
        h.sse(events, 500, close_after)
    return step


def hold(gate: threading.Event, events: list, close_after: float = 0.4):
    """A connection the engine does not answer until `gate` opens."""
    def step(h):
        gate.wait(30)
        h.sse(events, 500, close_after)
    return step


def reject(status: int = 503):
    def step(h):
        h.json(status, {"error": {"message": "stream unavailable"}})
    return step


class FakeEngine:
    """The panel's admin API and its live feed, scripted.

    `usage[group_by]` is a reply: a callable taking the query, a JSON body, or
    a (status, body) tuple (`fail(...)`). `streams` is the queue of what each
    next /api/admin/events/stream connection does. `hits` records every API
    request as "METHOD path?query".
    """

    def __init__(self):
        self.hits: list[str] = []
        self.recent: list = recent_fixture()
        self.usage: dict = {}
        self.streams: deque = deque()
        self.closing = threading.Event()
        self._fixtures = base_fixtures(datetime.now(timezone.utc))
        engine = self

        class Server(ThreadingHTTPServer):
            """The stand-in: a page that navigates away mid-reply is not an
            error worth a traceback."""

            def handle_error(self, request, client_address):
                pass

        server = Server(("127.0.0.1", 0), self._handler())
        server.daemon_threads = True
        server.engine = engine
        self.url = f"http://127.0.0.1:{server.server_address[1]}"
        self._server = server
        self._thread = threading.Thread(target=server.serve_forever, name="fake-engine", daemon=True)

    def __enter__(self):
        self._thread.start()
        return self

    def __exit__(self, *_exc):
        self.closing.set()
        self._server.shutdown()
        self._server.server_close()

    def count(self, method: str, path: str, contains: str | None = None, since: int = 0) -> int:
        return sum(1 for h in self.hits[since:] if h.startswith(f"{method} {path}") and (contains is None or contains in h))

    def usage_reads(self, since: int = 0) -> list[str]:
        return sorted(h.split("group_by=")[1] for h in self.hits[since:] if h.startswith("GET /api/admin/usage?"))

    def _handler(self):
        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *args):
                pass

            def json(self, status: int, payload, headers: dict | None = None) -> None:
                body = json.dumps(payload).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.send_header("Cache-Control", "no-store")
                for name, value in (headers or {}).items():
                    self.send_header(name, value)
                self.end_headers()
                self.wfile.write(body)

            def sse(self, events: list, retry_ms: int, close_after: float | None) -> None:
                self.send_response(200)
                self.send_header("Content-Type", "text/event-stream")
                self.send_header("Cache-Control", "no-cache")
                self.end_headers()
                self.wfile.write(f"retry: {retry_ms}\n: connected\n\n".encode())
                self.wfile.flush()
                for i, ev in enumerate(events, 1):
                    self.wfile.write(f"id: {i}\nevent: request\ndata: {json.dumps(ev)}\n\n".encode())
                    self.wfile.flush()
                if close_after is None:
                    while not self.server.engine.closing.wait(0.2):
                        pass
                    return
                if close_after:
                    time.sleep(close_after)
                self.close_connection = True

            def do_POST(self):
                url = urlparse(self.path)
                self.rfile.read(int(self.headers.get("Content-Length") or 0))
                if url.path == "/api/admin/login":
                    return self.json(200, {"ok": True}, {"Set-Cookie": f"{COOKIE}=1; Path=/; HttpOnly; SameSite=Lax"})
                return self.json(200, {"ok": True})

            def do_GET(self):
                url = urlparse(self.path)
                if url.path == "/api/admin/events/stream":
                    step = self.server.engine.streams.popleft() if self.server.engine.streams else None
                    # with no script the stream is simply open and quiet
                    return step(self) if step else self.sse([], 500, None)
                if url.path.startswith("/api/"):
                    return self.api(url)
                target = DIST / url.path.lstrip("/")
                if url.path == "/" or not target.is_file():
                    target = DIST / "index.html"
                if not target.is_file():
                    self.send_response(404)
                    self.send_header("Content-Length", "0")
                    self.end_headers()
                    return
                typ = mimetypes.guess_type(target.name)[0] or "application/octet-stream"
                if typ.startswith("text/") or typ.endswith("javascript"):
                    typ += "; charset=utf-8"
                body = target.read_bytes()
                self.send_response(200)
                self.send_header("Content-Type", typ)
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def api(self, url) -> None:
                engine = self.server.engine
                q = parse_qs(url.query)
                engine.hits.append(f"GET {url.path}?{url.query}" if url.query else f"GET {url.path}")
                if url.path == "/api/admin/auth/status":
                    signed = f"{COOKIE}=1" in (self.headers.get("Cookie") or "")
                    return self.json(200, {"password_set": True, "authed": signed, "auth_mode": "password", "version": "fake"})
                if url.path == "/api/admin/usage":
                    reply = engine.usage.get(q.get("group_by", ["none"])[0], usage_ok)
                    reply = reply(q) if callable(reply) else reply
                    return self.json(*(reply if isinstance(reply, tuple) else (200, reply)))
                if url.path == "/api/admin/events/recent":
                    return self.json(200, {"events": engine.recent})
                payload = engine._fixtures.get(f"GET {url.path}")
                if payload is None:
                    return self.json(404, {"error": {"message": f"no route for {url.path}"}})
                return self.json(200, payload)

        return Handler


# ------------------------------------------------------------------ driving the page

NO_ANIMATION = (
    "() => document.getAnimations().every(a => a.playState !== 'running'"
    " || a.effect.getComputedTiming().iterations === Infinity)"
)


async def settle(page):
    await page.wait_for_function(NO_ANIMATION, timeout=15_000)


async def tap(page, locator):
    """Press a control the way a person gets to one: scroll it into view, let
    the page come to rest, then press (a press mid-animation is its own
    artefact, and a pull-down menu dismisses on any scroll)."""
    await locator.scroll_into_view_if_needed()
    await page.evaluate("() => new Promise(done => requestAnimationFrame(() => requestAnimationFrame(done)))")
    await settle(page)
    await locator.click()


async def overflow(page):
    return await page.evaluate("document.documentElement.scrollWidth - innerWidth")


# every control's box, the way a finger finds it
SMALL_TARGETS = """els => els.filter(e => {
  const r = e.getBoundingClientRect();
  return r.width > 1 && r.height > 1 && (r.width < 44 || r.height < 44);
}).map(e => `${(e.getAttribute('aria-label') || e.textContent || e.className || e.tagName).trim().slice(0, 40)} `
        + `${Math.round(e.getBoundingClientRect().width)}x${Math.round(e.getBoundingClientRect().height)}`)"""

CONTROLS = ("main button:visible, nav[aria-label='Views'] button:visible, header button:visible, "
            "[role='dialog'] button:visible, .menu-card button:visible")


async def small_targets(page):
    return await page.locator(CONTROLS).evaluate_all(SMALL_TARGETS)


CONTRAST = r"""([fg, bg, behind, opacity]) => {
  const parse = (s) => { const m = s.match(/rgba?\(([^)]+)\)/); return m[1].split(/[ ,/]+/).filter(Boolean).map(Number); };
  const [r1, g1, b1, a1 = 1] = parse(fg);
  const [r2, g2, b2, a2 = 1] = parse(bg);
  const [r3, g3, b3] = parse(behind);
  const mix = (a, b, t) => t * a + (1 - t) * b;
  const over = (c, t) => [mix(c[0], r3, t), mix(c[1], g3, t), mix(c[2], b3, t)];
  const base = over([r2, g2, b2], a2);
  const ink = over([mix(r1, base[0], a1), mix(g1, base[1], a1), mix(b1, base[2], a1)], 1);
  const lum = (c) => { const f = (v) => { v /= 255; return v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; };
    return 0.2126 * f(c[0]) + 0.7152 * f(c[1]) + 0.0722 * f(c[2]); };
  const l1 = lum(over(ink, opacity)), l2 = lum(over(base, opacity));
  return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
}"""


async def contrast_of(page, locator) -> float:
    """An element's text contrast against what is drawn behind it, from
    computed styles, with translucent layers composited and the element's
    opacity (and its ancestors') applied."""
    return await locator.evaluate(
        """(el, code) => {
            const cs = getComputedStyle(el);
            let node = el.parentElement, behind = 'rgb(12, 12, 12)';
            while (node) { const c = getComputedStyle(node).backgroundColor;
              if (c !== 'rgba(0, 0, 0, 0)' && c !== 'transparent') { behind = c; break; } node = node.parentElement; }
            let opacity = 1; node = el;
            while (node) { opacity *= Number(getComputedStyle(node).opacity); node = node.parentElement; }
            return (new Function('return ' + code))()([cs.color, cs.backgroundColor, behind, opacity]);
        }""",
        CONTRAST,
    )


async def color_contrast(page, fg, bg, behind="rgb(12, 12, 12)") -> float:
    """The contrast of one drawn color against another, translucent layers
    composited the way `contrast_of` composites them."""
    return await page.evaluate(
        "([fg, bg, behind, code]) => (new Function('return ' + code))()([fg, bg, behind, 1])",
        [fg, bg, behind, CONTRAST],
    )


# the keyboard's ring on an element: its box shadow and its outline, the
# first color either one draws, and the surface it sits on
FOCUS_RING = """el => { const cs = getComputedStyle(el);
  const shadow = cs.boxShadow === 'none' ? '' : cs.boxShadow;
  const outline = cs.outlineStyle === 'none' || parseFloat(cs.outlineWidth) === 0 ? '' : `${cs.outlineColor} 0px 0px 0px ${cs.outlineWidth} ${cs.outlineStyle}`;
  return { shadow, outline, color: (shadow + ' ' + outline).match(/rgba?\\([^)]+\\)/)?.[0] ?? '',
           surface: cs.backgroundColor, label: (el.textContent || '').trim().slice(0, 40) }; }"""


def kpi(page, label):
    return page.locator(f'[data-kpi="{label}"]')


def details_button(page, row):
    """A row's details control, whatever it says: Show when closed, Hide when open."""
    return row.get_by_role("button", name=re.compile(r"^(Show|Hide) failure details$"))


# ---------- the checks ----------

USAGE_GROUPS = ("provider", "model", "key", "account", "error_kind")


PAGE_STATE = """() => { const root = document.getElementById('root');
  return { inert: root.hasAttribute('inert'), hidden: root.getAttribute('aria-hidden'),
           view: [...document.querySelectorAll('h1')].filter(h => h.getClientRects().length).map(h => h.textContent).join('/'),
           focus: document.activeElement?.getAttribute('aria-label'),
           inDialog: !!document.activeElement?.closest('[role=dialog]') }; }"""


async def main():
    passed, failed, errors = [], [], []
    report = {"passed": passed, "failed": failed, "page_errors": errors}

    def check(condition, message):
        if not condition:
            raise AssertionError(message)

    async def run(steps):
        """Every step sets its own state up, so one failure never hides the next."""
        for message, fn in steps:
            only = os.environ.get("HANGAR_TEST_ONLY")
            if only and not any(word in message.lower() for word in only.lower().split(",")):
                continue
            try:
                engine.usage = {}
                engine.streams.clear()
                await fn()
                passed.append(message)
                print("ok   " + message, flush=True)
            except Exception as exc:  # noqa: BLE001 - the run goes on to the next step
                lines = [line.strip() for line in str(exc).splitlines() if line.strip()]
                first = " | ".join(line[:170] for line in lines[:6]) if lines else type(exc).__name__
                failed.append({"check": message, "error": f"{type(exc).__name__}: {first}"})
                print("FAIL " + message + " -- " + first, flush=True)

    if not (DIST / "index.html").is_file():
        raise SystemExit("panel not built: run `npm --prefix web run build` first")

    async with async_playwright() as pw:
        browser = await pw.chromium.launch(executable_path=CHROME, headless=True, args=["--no-sandbox", "--disable-dev-shm-usage"])
        with FakeEngine() as engine:
            url = engine.url
            opened = []

            async def context(width, height, touch):
                """A fresh browser: no cookie, no state from an earlier step."""
                ctx = await browser.new_context(viewport={"width": width, "height": height}, has_touch=touch)
                await ctx.grant_permissions(["clipboard-read", "clipboard-write"], origin=url)
                page = await ctx.new_page()
                page.on("pageerror", lambda e: errors.append(str(e)))
                # what this page asks for, counted on this page alone: another
                # step's page may still be open behind it, refreshing on its
                # own minute
                await page.add_init_script("""(() => {
                  window.__fetches = [];
                  const real = window.fetch.bind(window);
                  window.fetch = (input, init) => {
                    try { window.__fetches.push(typeof input === 'string' ? input : input.url); } catch (e) { /* never break a request */ }
                    return real(input, init);
                  };
                })();""")
                opened.append(ctx)
                return page

            async def sign_in_if_asked(page):
                if await page.get_by_label("Admin password", exact=True).count():
                    await page.get_by_label("Admin password", exact=True).fill(PASSWORD)
                    await page.get_by_role("button", name="Sign in", exact=True).click()

            async def goto_view(page, hash_, title, ready):
                """A fresh document on one view, signed in and settled: no state
                from an earlier check survives, so a scripted failure is a
                first load and never a refresh. `ready` is a selector for what
                the view shows once its own reads have landed."""
                await page.goto(url + "/" + hash_)
                await page.reload()
                # the gate answers first: the sign-in form, or the panel itself
                await page.wait_for_selector("input[type=password], h1", state="attached", timeout=30_000)
                await sign_in_if_asked(page)
                await expect(page.locator("h1:visible")).to_have_text(title)
                await expect(page.locator(ready).first).to_be_visible(timeout=45_000)
                await page.wait_for_timeout(2500)
                await settle(page)

            async def tab_until(page, there, presses=60):
                """Press Tab until `there` (JS on the page) holds."""
                for _ in range(presses):
                    if await page.evaluate(there):
                        return
                    await page.keyboard.press("Tab")
                raise AssertionError("Tab never reached the control")

            async def fetch_log(page):
                """Every URL this page has asked for."""
                return await page.evaluate("window.__fetches || []")

            async def auth_probes(page):
                """How many times this page read its session: the shell's own
                gate checks and the feed's one probe are the same request."""
                return sum(1 for u in await fetch_log(page) if "/api/admin/auth/status" in u)

            async def reads_like(page, mark, again):
                """True when the usage reads this page made since `mark` are
                the groups in `again` once more than every other group: a
                retry reads what failed and nothing else (the minute refresh
                may re-read every group once beneath it)."""
                counts = {g: 0 for g in USAGE_GROUPS}
                for u in (await fetch_log(page))[mark:]:
                    found = re.search(r"/api/admin/usage\?.*?group_by=(\w+)", u)
                    if found:
                        counts[found.group(1)] += 1
                if set(again) == set(USAGE_GROUPS):
                    wanted = {g: min(counts.values()) for g in USAGE_GROUPS}
                    return len(set(counts.values())) == 1 and min(counts.values()) >= 1, f"the reads were {counts}, wanted every query the same number of times, at least once"
                base = min(counts[g] for g in USAGE_GROUPS if g not in again)
                wanted = {g: base + (1 if g in again else 0) for g in USAGE_GROUPS}
                return counts == wanted, f"the reads were {counts}, wanted {wanted}"

            # ======================= sign-in: the only action, with nothing typed
            async def sign_in_readable(width, height, touch):
                page = await context(width, height, touch)
                await page.goto(url + "/")
                await page.wait_for_timeout(600)
                button = page.get_by_role("button", name="Sign in", exact=True)
                await expect(button).to_be_disabled()
                style = await button.evaluate("el => ({ opacity: getComputedStyle(el).opacity, label: el.textContent.trim() })")
                check(style["label"] == "Sign in", f"the label reads {style['label']!r}")
                check(float(style["opacity"]) == 1, f"the disabled button is faded to opacity {style['opacity']}")
                ratio = await contrast_of(page, button)
                check(ratio >= 4.5, f"the disabled label's contrast is {ratio:.2f}:1")
                box = await button.bounding_box()
                check(box and box["height"] >= (44 if touch else 32), f"the button is {box} high")
                if touch:
                    check(not await small_targets(page), f"controls under 44px: {await small_targets(page)}")
                await page.screenshot(path=str(OUT / f"signin-{width}x{height}.png"))
                await page.get_by_label("Admin password", exact=True).fill(PASSWORD)
                await expect(button).to_be_enabled()
                ratio = await contrast_of(page, button)
                check(ratio >= 4.5, f"the enabled label's contrast is {ratio:.2f}:1")
            await run([
                ("the disabled Sign in keeps its label readable on a phone: full opacity, at least 4.5:1, a 44px target (390x844)", (lambda: sign_in_readable(390, 844, True))),
                ("the disabled Sign in keeps its label readable on a desk (1440x900)", (lambda: sign_in_readable(1440, 900, False))),
            ])

            # ======================= Usage, healthy, at every viewport
            async def usage_healthy(width, height):
                touch = width < 700 or height < 700
                page = await context(width, height, touch)
                await goto_view(page, "", "Usage", '[data-kpi="Tokens"] .kpi-figure.tnum')
                await page.wait_for_timeout(2500)
                await settle(page)
                toggle = page.get_by_role("button", name="Show details", exact=True)
                await expect(toggle).to_have_attribute("aria-pressed", "false")
                await tap(page, toggle)
                await expect(page.locator(".kpi-spark")).to_have_count(5)
                labels = await page.locator(".kpi-grid .kpi-label").all_inner_texts()
                check(labels == ["Tokens", "Requests", "Response time", "Models used", "Failures"], f"KPI labels read {labels}")
                text = await kpi(page, "Response time").text_content()
                check("Time to first token" in text and "Output speed (tok/s)" in text, f"the response-time caption reads {text!r}")
                check("TTFT" not in text and "Speed " not in text, f"the old vocabulary is still there: {text!r}")
                tip = await kpi(page, "Response time").get_attribute("title")
                check(tip and tip.startswith("Response time: Average time per request, over"), f"the card's tooltip reads {tip!r}")
                requests = await kpi(page, "Requests").text_content()
                check("Excludes cancelled requests" in requests, f"the requests caption does not say what it leaves out: {requests!r}")
                models = await kpi(page, "Models used").text_content()
                check("with traffic" in models and "enabled" not in models, f"the models caption reads {models!r}")
                check(await page.get_by_role("button", name=re.compile("Retry")).count() == 0, "a healthy page offers a Retry")
                await tap(page, page.get_by_role("button", name="Hide details"))
                await expect(page.locator(".kpi-spark, .kpi-cap")).to_have_count(0)
                # A table can exceed CSS height constraints. Its accessible data must
                # not create hundreds of blank pixels after the last visible card.
                await expect(page.locator(".chart-fill table")).to_have_count(2)
                extra = await page.evaluate("""() => document.documentElement.scrollHeight -
                    Math.max(innerHeight, document.querySelector('.view-host:not(.hidden) .view').getBoundingClientRect().bottom + scrollY)""")
                check(extra < 2, f"hidden chart data adds {extra}px after the view")
                # the three measurements under one name each, on the chart, with how each is taken
                card = page.locator("section", has_text="Reliability").locator(".chart-card").first
                segment = card.locator('nav[aria-label="Speed metric"]')
                await expect(segment.locator("button")).to_have_text(["Response time", "Time to first token", "Output speed (tok/s)"])
                definition = card.locator("[data-metric-definition]")
                await expect(definition).to_contain_text("Average time per request, over")
                if touch:
                    heights = await segment.locator("button").evaluate_all("els => els.map(e => Math.round(e.getBoundingClientRect().height))")
                    check(min(heights) >= 44, f"the chart's options are under 44px: {heights}")
                names = await card.locator(".legend-name").all_inner_texts()
                check("glm-5.3-flash" in names and "deepseek-v4.1-flash" in names, f"the legends lose a model id: {names}")
                provs = await card.locator(".legend-prov").all_inner_texts()
                check(len(provs) == len(names) and all(provs), f"a legend entry has no provider context: {names} / {provs}")
                await tap(page, segment.get_by_role("button", name="Output speed (tok/s)", exact=True))
                await expect(definition).to_contain_text("Output tokens per second")
                values = await card.locator(".legend-value").all_inner_texts()
                check(values and all(v.endswith("tok/s") for v in values), f"the speed figures carry no unit: {values}")
                # a key's last use is a time in words, named as such (BOTH-11)
                await tap(page, page.get_by_role("group", name="Rankings").get_by_role("button", name="Keys"))
                keys = page.locator(".barlist", has_text="Top keys").locator(".rank-row").first
                key_line = (await keys.inner_text()).replace("\n", " ")
                check("Last used" in key_line and re.search(r"Last used \w{3} \d+ \d\d:\d\d", key_line), f"a key's row reads {key_line!r}")
                # the main chart grouped by model: the family in the key, the provider after it
                await tap(page, page.get_by_role("button", name="Group by", exact=True))
                await page.wait_for_timeout(500)
                await tap(page, page.get_by_role("menuitemradio", name="Model", exact=True))
                await page.wait_for_timeout(1500)
                await settle(page)
                # the hue as it is drawn: the mark's computed fill, not the
                # token it was handed
                chips = await page.locator("[data-main-chart] .legend > span").evaluate_all(
                    "els => els.map(e => ({ name: e.querySelector('.legend-name')?.textContent, prov: e.querySelector('.legend-prov')?.textContent ?? null, color: e.querySelector('.mark') && getComputedStyle(e.querySelector('.mark')).backgroundColor }))")
                by_name = {c["name"]: c for c in chips}
                check("glm-5.3-flash" in by_name and by_name["glm-5.3-flash"]["prov"], f"the key drops a model id or its provider: {chips}")
                # a model no catalog lists is nobody's: no provider word, the neutral hue
                mystery = by_name.get("mystery-model")
                check(mystery and mystery["prov"] is None and mystery["color"] == "rgb(125, 148, 166)", f"an uncatalogued model is not neutral: {mystery}")
                # a custom provider's model is that provider's, in its own name and the neutral hue
                rocket = by_name.get("acme/rocket-1")
                check(rocket and rocket["prov"] == "acme" and rocket["color"] == "rgb(125, 148, 166)", f"a custom provider's model: {rocket}")
                check("Other" not in [c["prov"] for c in chips], f"the key names a provider Other: {chips}")
                # what the store holds, from the reply's own timestamp
                coverage = await page.locator(".coverage").all_inner_texts()
                check(len(coverage) == 1 and coverage[0].startswith("Data starts"), f"the coverage line reads {coverage!r}")
                check("30 days" not in await page.locator("main").inner_text(), "the page claims a hard-coded retention")
                over = await overflow(page)
                check(over <= 0, f"Usage overflows by {over}px at {width}x{height}")
                if touch:
                    small = await small_targets(page)
                    check(not small, f"controls under 44px at {width}x{height}: {small}")
                    tabs = await page.locator("nav[aria-label='Views'] button:visible").evaluate_all("els => els.map(e => Math.round(e.getBoundingClientRect().height))")
                    check(min(tabs) >= 44, f"a navigation item is under 44px: {tabs}")
                await page.screenshot(path=str(OUT / f"usage-{width}x{height}.png"), full_page=True)
            await run([
                (f"Usage at {w}x{h}: one name per measurement with its unit and definition, legends with the model id and its provider, an uncatalogued model neutral, coverage from the store, no overflow"
                 + (", 44px targets" if (w < 700 or h < 700) else ""),
                 (lambda w=w, h=h: usage_healthy(w, h)))
                for w, h in VIEWPORTS
            ])

            # ======================= Usage: one Retry per failed read
            async def usage_one_read(width, height):
                page = await context(width, height, width < 700)
                engine.usage = {"provider": fail("store busy")}
                await goto_view(page, "", "Usage", ".notice-line--strip")
                await expect(page.locator(".notice-line--strip")).to_have_count(1)
                await settle(page)
                retries = page.get_by_role("button", name=re.compile("Retry"))
                check(await retries.count() == 1, f"{await retries.count()} retry buttons for one failed read")
                for label in ("Tokens", "Requests", "Response time", "Failures"):
                    text = await kpi(page, label).text_content()
                    check(label in text and "Unavailable" in text, f"the {label} card does not keep its label and say Unavailable: {text!r}")
                    check((await kpi(page, label).locator(".kpi-figure").inner_text()).strip() == "—", f"the {label} figure is not a dash")
                check((await kpi(page, "Models used").locator(".kpi-figure").inner_text()).strip().isdigit(), "a good read's figure did not stay")
                note = await page.locator(".notice-line--strip").inner_text()
                check("Figures didn’t load: store busy" in note, f"the failed read's line reads {note!r}")
                check(await page.locator("section", has_text="Reliability").locator(".chart-card").count() == 1, "the good Reliability chart did not stay")
                await expect(page.get_by_text("Errors by kind", exact=True)).to_be_visible()
                rankings = page.get_by_role("group", name="Rankings")
                for title in ("Top models", "Top keys", "Top accounts", "Top providers"):
                    await tap(page, rankings.get_by_role("button", name=re.compile(title.split()[1], re.I)))
                    if title == "Top providers":
                        break
                    check(await page.get_by_text(title, exact=True).count() == 1, f"the good {title} panel did not stay")
                check(await page.get_by_text("Top providers didn’t load", exact=False).count() == 1, "the providers board does not say what did not load")
                check(await page.get_by_text("This chart didn’t load", exact=False).count() == 1, "the chart does not say it did not load")
                check(await page.locator(".fail button").count() == 0, "a section carries a second Retry for the same read")
                await page.screenshot(path=str(OUT / f"usage-one-read-failed-{width}x{height}.png"), full_page=True)
                await settle(page)
                engine.usage = {}
                mark = len(await fetch_log(page))
                await tap(page, page.get_by_role("button", name="Retry", exact=True))
                await expect(page.get_by_role("button", name=re.compile("Retry"))).to_have_count(0)
                await expect(kpi(page, "Tokens").locator(".kpi-figure.tnum")).to_be_visible()
                await page.wait_for_timeout(1500)
                ok, why = await reads_like(page, mark, {"provider"})
                check(ok, why)
            await run([
                ("a failed provider read at 390x844: four figures keep their labels over a dash and say Unavailable, the good panels stay, one line and one Retry, and the retry reads that query alone", (lambda: usage_one_read(390, 844))),
                ("the same at 1440x900", (lambda: usage_one_read(1440, 900))),
            ])

            async def usage_two_reads():
                page = await context(1440, 900, False)
                engine.usage = {"provider": fail("store busy"), "model": fail("store busy", 503)}
                await goto_view(page, "", "Usage", ".notice-line--strip")
                await expect(page.locator(".notice-line--strip")).to_have_count(2)
                await settle(page)
                check(await page.get_by_role("button", name=re.compile("Retry")).count() == 2, "two failed reads do not have two Retries, one each")
                notes = await page.locator(".notice-line--strip").all_inner_texts()
                check(any("Models didn’t load" in n for n in notes), f"the two reads' lines read {notes!r}")
                check(await kpi(page, "Models used").get_by_text("Unavailable").count() == 1, "the Models card does not say Unavailable")
                reliability = page.locator("section", has_text="Reliability")
                check(await reliability.get_by_text("Model timings didn’t load", exact=False).count() == 1, "the Reliability card does not say what did not load")
                check(await reliability.get_by_role("button", name=re.compile("Retry")).count() == 0, "the model read has a second Retry")
                await page.screenshot(path=str(OUT / "usage-two-reads-failed-1440x900.png"), full_page=True)
                engine.usage = {}
            await run([
                ("two failed reads behind the figures at 1440x900: two lines, two Retries, one each, and none on the sections below", usage_two_reads),
            ])

            async def usage_outage():
                page = await context(390, 844, True)
                engine.usage = {g: fail("store busy", 503) for g in USAGE_GROUPS}
                await goto_view(page, "", "Usage", 'button:has-text("Retry failed data")')
                await expect(page.get_by_role("button", name="Retry failed data", exact=True)).to_be_visible()
                await settle(page)
                check(await page.get_by_role("button", name=re.compile("Retry")).count() == 1, "an outage shows more than one retry button")
                for label in ("Tokens", "Requests", "Response time", "Models used", "Failures"):
                    text = await kpi(page, label).text_content()
                    check(label in text and "Unavailable" in text, f"the {label} card reads {text!r}")
                check(await page.locator(".notice-line--strip").count() == 0, "an outage still shows a line per read")
                check("store busy" in await page.locator(".notice-line").first.inner_text(), "the outage line does not give the engine's reason")
                check(not await small_targets(page), f"controls under 44px on the outage page: {await small_targets(page)}")
                check(await overflow(page) <= 0, "the outage page overflows")
                await page.screenshot(path=str(OUT / "usage-outage-390x844.png"), full_page=True)
                await settle(page)
                engine.usage = {}
                mark = len(await fetch_log(page))
                await tap(page, page.get_by_role("button", name="Retry failed data", exact=True))
                await expect(page.get_by_role("button", name=re.compile("Retry"))).to_have_count(0)
                await expect(kpi(page, "Tokens").locator(".kpi-figure.tnum")).to_be_visible()
                await page.wait_for_timeout(1500)
                ok, why = await reads_like(page, mark, set(USAGE_GROUPS))
                check(ok, why)
            await run([
                ("every Usage read fails at 390x844: one line with one Retry failed data, every figure labelled and Unavailable, and the retry reads each query once", usage_outage),
            ])

            async def usage_stale():
                page = await context(390, 844, True)
                await goto_view(page, "", "Usage", '[data-kpi="Tokens"] .kpi-figure.tnum')
                engine.usage = {"provider": fail("engine did not answer in 5s", 504), "key": fail("store busy")}
                await page.evaluate("window.dispatchEvent(new Event('focus'))")
                notice = page.locator(".notice-line", has_text="Some figures couldn’t be refreshed")
                await expect(notice).to_be_visible()
                await settle(page)
                text = await notice.inner_text()
                check("showing the last reading" in text, f"the refresh notice reads {text!r}")
                check(await page.get_by_role("button", name=re.compile("Retry")).count() == 1, "a failed refresh has more than one Retry")
                check(await kpi(page, "Tokens").locator(".kpi-figure.tnum").count() == 1 and await page.get_by_text("Top models", exact=True).count() == 1,
                      "a failed refresh blanked a good panel")
                check(await page.locator("[data-kpi]").get_by_text("Unavailable").count() == 0, "a failed refresh turned a good figure into an unavailable one")
                await page.screenshot(path=str(OUT / "usage-refresh-failed-390x844.png"), full_page=True)
                await settle(page)
                engine.usage = {}
                mark = len(await fetch_log(page))
                await tap(page, page.get_by_role("button", name="Retry", exact=True))
                await expect(notice).to_have_count(0)
                await page.wait_for_timeout(1500)
                ok, why = await reads_like(page, mark, {"key", "provider"})
                check(ok, why)
            await run([
                ("a failed refresh at 390x844 keeps the last reading on screen, says so once with one Retry, and the retry reads only the queries that failed", usage_stale),
            ])

            # ======================= a sheet: the page behind it, and Back
            async def sheet_back():
                page = await context(390, 844, True)
                await goto_view(page, "", "Usage", '[data-kpi="Tokens"] .kpi-figure.tnum')
                trigger = page.get_by_role("button", name="Time range", exact=True)
                await tap(page, trigger)
                # the dialog wrapper is a box-less div around fixed children: its panel is what shows
                dialog = page.locator('[role="dialog"][aria-label="Time range"]')
                await expect(dialog.locator(".sheet-panel")).to_be_visible()
                check(await dialog.get_attribute("aria-modal") == "true", "the sheet is not marked modal")
                await page.wait_for_timeout(600)
                await settle(page)
                behind = await page.evaluate(PAGE_STATE)
                check(behind["inert"] and behind["hidden"] == "true", f"the page behind the sheet is live: {behind}")
                check(behind["inDialog"], "the focus is not inside the sheet")
                # nothing behind the sheet is in the tab order any more
                for _ in range(4):
                    await page.keyboard.press("Shift+Tab")
                check(await page.evaluate("!!document.activeElement?.closest('[role=dialog]')"), "Shift+Tab reached the page behind the sheet")
                small = await page.locator("[role='dialog'] button:visible").evaluate_all(SMALL_TARGETS)
                check(not small, f"sheet controls under 44px: {small}")
                await page.screenshot(path=str(OUT / "sheet-time-range-390x844.png"))
                await page.go_back()
                await expect(dialog).to_have_count(0)
                await page.wait_for_timeout(300)
                after = await page.evaluate(PAGE_STATE)
                check(not after["inert"] and after["hidden"] is None, f"the page stayed inert after Back: {after}")
                check(after["view"] == "Usage", f"Back changed the view: {after}")
                check(after["focus"] == "Time range", f"the focus did not come back to the trigger: {after}")
                # an ordinary menu is not modal: the page stays live under it
                await tap(page, page.get_by_role("button", name="Group by", exact=True))
                await expect(page.get_by_role("menu")).to_be_visible()
                check(not (await page.evaluate(PAGE_STATE))["inert"], "an ordinary menu made the page inert")
                await page.keyboard.press("Escape")
                await expect(page.get_by_role("menu")).to_have_count(0)
            await run([
                ("a sheet at 390x844 makes the page behind it inert and keeps the focus; Back closes it, gives the page back and returns the focus to its trigger; an ordinary menu stays non-modal", sheet_back),
            ])

            # ======================= the menu, from the keyboard
            async def menu_keyboard():
                page = await context(1440, 900, False)
                await goto_view(page, "", "Usage", '[data-kpi="Tokens"] .kpi-figure.tnum')
                trigger = page.get_by_role("button", name="Group by", exact=True)
                # a reader arrives by Tab, as always
                await page.evaluate("document.activeElement && document.activeElement.blur()")
                await tab_until(page, "document.activeElement?.getAttribute('aria-label') === 'Group by'")
                await page.keyboard.press("Enter")
                menu = page.get_by_role("menu", name="Group by", exact=True)
                entry = lambda text: page.get_by_role("menuitemradio", name=text, exact=True)  # noqa: E731
                await expect(menu).to_be_visible()
                await page.wait_for_timeout(400)
                active = await page.evaluate("document.activeElement?.outerHTML?.slice(0, 160) || ''")
                check('role="menuitemradio"' in active and 'aria-checked="true"' in active, f"opening from the keyboard leaves the focus on {active!r}")
                # the ring is measured, not assumed: the focused item draws a
                # line of its own (a shadow or an outline), that line clears
                # 3:1 against the item's surface, and a merely hovered item
                # wears none (the keyboard's place is not the pointer's)
                ring = await page.locator(":focus").evaluate(FOCUS_RING)
                check(ring and ring["color"], f"the focused menu item has no ring of its own: {ring}")
                card = await menu.evaluate("el => getComputedStyle(el).backgroundColor")
                ratio = await color_contrast(page, ring["color"], ring["surface"], card)
                check(ratio >= 3, f"the focused menu item's ring is {ratio:.2f}:1 against its surface: {ring}")
                elsewhere = menu.get_by_role("menuitemradio", name="Key", exact=True)
                await elsewhere.hover()
                hovered = await elsewhere.evaluate(FOCUS_RING)
                await page.mouse.move(0, 0)
                check(not hovered["color"], f"a hovered item wears the focus ring too: {hovered}")
                check(await page.evaluate("document.activeElement?.textContent?.trim()") == "Provider", "the pointer moved the focus")
                for key, item in (("ArrowDown", "Model"), ("ArrowDown", "Key"), ("ArrowDown", "Account"), ("ArrowDown", "Provider"),
                                  ("ArrowUp", "Account"), ("ArrowUp", "Key"), ("ArrowUp", "Model"), ("ArrowUp", "Provider")):
                    await page.keyboard.press(key)
                    await page.wait_for_timeout(120)
                    went = await page.evaluate("document.activeElement?.textContent?.trim()")
                    check(went == item, f"{key} went to {went!r}, wanted {item!r}")
                await page.screenshot(path=str(OUT / "menu-from-keyboard-1440x900.png"))
                await page.keyboard.press("Escape")
                await expect(page.locator(".menu-card")).to_have_count(0)
                await expect(trigger).to_be_focused()
                # Tab closes the menu at once and goes on from the trigger
                await page.keyboard.press("Enter")
                await expect(menu).to_be_visible()
                await expect(entry("Provider")).to_be_focused()
                await page.keyboard.press("Tab")
                await expect(page.locator(".menu-card")).to_have_count(0)
                check(await trigger.evaluate("el => el === document.activeElement") is False, "Tab left the focus on the trigger")
                landed = await page.evaluate("document.activeElement?.textContent?.trim()")
                check(landed == "Tokens", f"Tab landed on {landed!r}, wanted the metric control after the trigger")
                # Shift+Tab closes it and goes back
                await trigger.focus()
                await page.keyboard.press("Enter")
                await expect(menu).to_be_visible()
                await expect(page.get_by_role("menuitemradio", name="Provider", exact=True)).to_be_focused()
                await page.keyboard.press("Shift+Tab")
                await expect(page.locator(".menu-card")).to_have_count(0)
                state = await page.evaluate("({ inMenu: !!document.activeElement?.closest('.menu-card'), body: document.activeElement === document.body })")
                check(not state["inMenu"] and not state["body"], f"Shift+Tab left the focus in the closed menu or nowhere: {state}")
                # Enter on an item picks it, and the trigger keeps the focus
                await trigger.focus()
                await page.keyboard.press("Enter")
                await page.keyboard.press("ArrowDown")
                await page.keyboard.press("Enter")
                await expect(page.locator(".menu-card")).to_have_count(0)
                await expect(trigger).to_be_focused()
                await expect(trigger).to_contain_text("Model")
                # Model is the selection now, so that is where the keyboard lands
                # Escape, then Enter before the card has left: it turns around where it
                # stands, and the focus goes back in with it
                await page.keyboard.press("Enter")
                await expect(menu).to_be_visible()
                await expect(entry("Model")).to_be_focused()
                await page.keyboard.press("Escape")
                await page.keyboard.press("Enter")
                await expect(menu).to_be_visible()
                await expect(entry("Model")).to_be_focused()
                await page.keyboard.press("Escape")
                await expect(page.locator(".menu-card")).to_have_count(0)
                await expect(trigger).to_be_focused()
            await run([
                ("the Group by menu from the keyboard at 1440x900: Enter opens it on the selected item with a visible ring, arrows walk and wrap, Escape closes and restores the trigger, Tab and Shift+Tab close it at once and go on in document order, Enter picks", menu_keyboard),
            ])

            # ======================= Live: the rows
            pages = {}

            async def live_rows(width, height):
                touch = width < 1000
                page = await context(width, height, touch)
                engine.streams = deque([sse([event(30, 0.1, model="gpt-6.1-terra", key_name="env-server")], close_after=None)])
                await goto_view(page, "#/live", "Live", ".ledger-row")
                rows = page.locator(".ledger-row")
                await expect(rows.filter(has_text="gpt-6.1-terra")).to_have_count(1)
                await expect(page.locator("[data-feed-status]")).to_have_text("Live feed connected.")
                await page.wait_for_timeout(1500)
                await settle(page)
                check(await rows.count() == RECENT_ROWS + 1, f"{await rows.count()} rows for {RECENT_ROWS + 1} requests: same-millisecond requests collapsed")
                markup = await page.evaluate("document.documentElement.outerHTML")
                check("SECRET" not in markup and "sk-live-DO-NOT-PRINT" not in markup, "an upstream error body reached the DOM")
                check(await page.locator(".ledger[aria-live], .ledger [aria-live]").count() == 0, "the ledger is still a live region")
                check(await page.evaluate("document.querySelectorAll('main [aria-live], main [role=status]').length") <= 2,
                      "the Live view has more live regions than its one status line")
                line = await page.locator("[data-feed-counts]").first.inner_text()
                check(f"{RECENT_ROWS + 1} requests" in line and "error" in line and "cancelled" in line, f"the counters' label reads {line!r}")
                # the fake 429: its account, its environment, and how many attempts it took
                bad = rows.filter(has_text="429 Rate limited").first
                text = await bad.text_content()
                for piece in ("Coding plan", "env-nas", "×2"):
                    check(piece in text, f"the 429 row does not show {piece!r}: {text!r}")
                check(await bad.get_by_role("button", name="Show failure details", exact=True).count() >= 1, "the failure has no details button")
                ledger = await page.locator(".ledger").text_content()
                for word in ("401 Rejected", "499 Cancelled", "503 Interrupted"):
                    check(word in ledger, f"no row reads {word!r}")
                check(re.search(r"[Nn]ot reported", ledger), "a success with no usage reported shows a figure")
                check("acme-9-gone" not in ledger, "an internal account id reached a row")
                if width < 1000:
                    # the model once, by its id
                    model = await bad.locator(".feed-compact .feed-model").inner_text()
                    check(model.split("\n")[0].strip() == "glm-5.3-flash", f"the row's model reads {model!r}")
                    check(await bad.locator(".feed-compact .tail").count() == 0, "the narrow row still prints a second model name")
                else:
                    headers = await page.locator(".ledger-head").inner_text()
                    check("Time to first token" in headers and "Response time" in headers, f"the ledger headers read {headers!r}")
                    check("TTFT" not in headers and "Latency" not in headers, f"the ledger headers keep the old names: {headers!r}")
                over = await overflow(page)
                check(over <= 0, f"Live overflows by {over}px at {width}x{height}")
                if touch:
                    small = await small_targets(page)
                    check(not small, f"Live controls under 44px at {width}x{height}: {small}")
                check(await page.get_by_role("button", name="Filter", exact=True).count() == 1, "the feed has no filter")
                await page.screenshot(path=str(OUT / f"live-{width}x{height}.png"), full_page=True)
                await settle(page)
                pages[(width, height)] = page
            await run([
                (f"Live at {w}x{h}: {RECENT_ROWS + 1} rows for {RECENT_ROWS + 1} requests, the 429 with its account, environment and attempts, Rejected, Cancelled and Interrupted in words, one status region and no live ledger, no upstream error text in the DOM, no overflow"
                 + (", one model name on a narrow row and 44px targets" if w < 1000 else " and the measurements' names in its header"),
                 (lambda w=w, h=h: live_rows(w, h)))
                for w, h in VIEWPORTS
            ])

            # ======================= the failure details: by tap and by keyboard
            async def details_by_tap():
                page = pages[(390, 844)]
                rows = page.locator(".ledger-row")
                bad = rows.filter(has_text="429 Rate limited").first
                button = bad.get_by_role("button", name="Show failure details", exact=True)
                box = await button.bounding_box()
                check(box and box["height"] >= 44 and box["width"] >= 44, f"the details button is {box}")
                await tap(page, button)
                detail = bad.locator(".ledger-detail")
                await expect(detail).to_be_visible()
                text = await detail.inner_text()
                for piece in ("Upstream rejected the request", "429, rate limited", "Coding plan", "env-nas", req(1)):
                    check(piece in text, f"the details do not say {piece!r}: {text!r}")
                attempts = detail.locator("dt", has_text=re.compile(r"^Attempts$")).locator("xpath=following-sibling::dd[1]")
                await expect(attempts).to_have_text("2")
                await expect(detail.get_by_text(req(1), exact=True)).to_have_count(1)
                check("SECRET" not in text, "the details print the upstream's own text")
                # open, the button names what it now does: Hide
                opened = details_button(page, bad)
                await expect(opened).to_have_attribute("aria-expanded", "true")
                await expect(opened).to_have_accessible_name("Hide failure details")
                target = await opened.get_attribute("aria-controls")
                check(target and await page.locator(f'[id="{target}"]').count() == 1, "the button does not control the details")
                copy = detail.get_by_role("button", name="Copy request ID", exact=True)
                box = await copy.bounding_box()
                check(box and box["height"] >= 44, f"the copy button is {box}")
                await tap(page, copy)
                await expect(copy).to_have_text("Copied")
                clip = await page.evaluate("navigator.clipboard.readText()")
                check(clip == req(1), f"the clipboard holds {clip!r}")
                await page.screenshot(path=str(OUT / "live-failure-details-390x844.png"))
                await tap(page, bad.get_by_role("button", name="Hide failure details", exact=True))
                await expect(detail).to_have_count(0)
                # rows from before fixed codes: worded from their class and status
                for pill, reason in (("502 Upstream error", "A temporary upstream fault (502)"), ("200 Stream error", "The upstream stream broke (200)")):
                    row = rows.filter(has_text=pill).first
                    await tap(page, row.get_by_role("button", name="Show failure details", exact=True))
                    text = await row.locator(".ledger-detail").inner_text()
                    check(reason in text, f"the row reads {text!r}, wanted {reason!r}")
                    await tap(page, row.get_by_role("button", name="Hide failure details", exact=True))
                # a failure no category describes says so
                row = rows.filter(has_text="200 Failed").first
                await tap(page, row.get_by_role("button", name="Show failure details", exact=True))
                check("Failure details unavailable" in await row.locator(".ledger-detail").inner_text(), "a failure with no category does not say so")
                await page.screenshot(path=str(OUT / "live-details-unavailable-390x844.png"))
                check("SECRET" not in await page.evaluate("document.documentElement.outerHTML"), "the upstream's own error text reached the page")
                # a refused request and a cancel
                for pill, piece in (("401 Rejected", "Invalid or missing API key"), ("499 Cancelled", "Client cancelled"), ("503 Interrupted", "Server stopped during request")):
                    row = rows.filter(has_text=pill).first
                    await tap(page, row.get_by_role("button", name="Show failure details", exact=True))
                    check(piece in await row.locator(".ledger-detail").inner_text(), f"the {pill} row's details do not say {piece!r}")
                    await tap(page, row.get_by_role("button", name="Hide failure details", exact=True))
            await run([
                ("a failure's details by tap at 390x844: the fixed reason, class, attempts, account, environment and a request ID that copies to the clipboard, from 44px buttons; legacy rows worded from class and status; a failure with no category says so; never the upstream's text", details_by_tap),
            ])

            async def details_by_keyboard():
                page = pages[(1440, 900)]
                bad = page.locator(".ledger-row").filter(has_text="429 Rate limited").first
                button = bad.locator(".ledger-more--icon")
                await page.locator(".live-search input").click()
                await tab_until(page, "document.activeElement?.classList.contains('ledger-more--icon')")
                check(await button.evaluate("el => el === document.activeElement"), "Tab landed on another row's button")
                ring = await button.evaluate("el => { const cs = getComputedStyle(el); return cs.outlineStyle + ' ' + cs.outlineWidth + ' ' + cs.outlineColor; }")
                check(not ring.startswith("none") and " 0px" not in ring, f"the details button has no visible focus ring: {ring}")
                await page.keyboard.press("Enter")
                detail = bad.locator(".ledger-detail")
                await expect(detail).to_be_visible()
                check(req(1) in await detail.inner_text(), "the details opened from the keyboard do not carry the request ID")
                await page.screenshot(path=str(OUT / "live-failure-details-1440x900.png"))
                await page.keyboard.press("Escape")
                await expect(detail).to_have_count(0)
                check(await button.evaluate("el => el === document.activeElement"), "Escape did not leave the focus on the button")
                heights = await page.locator(".live-controls button").evaluate_all("els => els.map(e => Math.round(e.getBoundingClientRect().height))")
                check(heights and all(h == 32 for h in heights), f"the desk's controls changed: {heights}")
            await run([
                ("a failure's details from the keyboard at 1440x900: Tab reaches the button with a visible focus ring, Enter opens them, Escape closes them and keeps the focus; a fine pointer keeps the desk's control sizes", details_by_keyboard),
            ])

            # ======================= the account filter, and Escape on a phone
            async def account_filter():
                page = pages[(390, 844)]
                await tap(page, page.get_by_role("button", name="Filter", exact=True))
                dialog = page.get_by_role("dialog", name="Filter requests")
                await expect(dialog.get_by_role("combobox")).to_have_count(4)
                await dialog.get_by_label("Account", exact=True).select_option("zai-coding")
                await tap(page, dialog.get_by_role("button", name="Apply", exact=True))
                await expect(dialog).to_have_count(0)
                rows = page.locator(".ledger-row")
                n = await rows.count()
                check(n >= 1, "the account filter emptied the feed")
                for i in range(n):
                    check("Coding plan" in await rows.nth(i).inner_text(), f"row {i} of the filtered feed does not name the account: {await rows.nth(i).inner_text()!r}")
                await page.screenshot(path=str(OUT / "live-account-filter-390x844.png"))
            await run([
                ("the feed filters by the account that served a request (390x844)", account_filter),
            ])

            # ======================= the connection: a blip, a reconnect, a close
            async def connection():
                page = await context(390, 844, True)
                gate = threading.Event()
                idle = threading.Event()
                # 1. the feed opens with the panel and stands until this check watches
                # 2. the engine closes it; the browser's own retry is held
                # 3. the retry after that is refused for good
                # 4. Reconnect opens a stream that stays
                streamed = dict(model="gpt-6.1-terra", key_name="env-server")
                engine.streams = deque([linger(idle, [event(40, 0.1, **streamed)]), hold(gate, [event(41, 0.1, **streamed)]),
                                        reject(503), sse([event(42, 0.1, **streamed)], close_after=None)])
                await goto_view(page, "#/live", "Live", ".ledger-row")
                rows = page.locator(".ledger-row")
                await expect(rows).to_have_count(RECENT_ROWS)
                probes = await auth_probes(page)
                idle.set()
                await expect(rows).to_have_count(RECENT_ROWS + 1)
                await expect(page.locator("[data-feed-status]")).to_have_text("Live feed connected.")
                # the stream ends 0.4s later and the browser retries half a second
                # on: that connection is held, so the feed is reconnecting, but
                # within its grace it is not news yet
                await page.wait_for_timeout(700)
                await expect(page.get_by_text("Reconnecting", exact=True)).to_have_count(0)
                await expect(page.locator(".live-lamp")).to_have_text(re.compile(r"\s*connected\s*"))
                # ...and news once it has lasted two seconds
                await expect(page.get_by_text("Reconnecting", exact=True)).to_be_visible(timeout=6000)
                await expect(page.locator(".live-lamp")).to_have_text(re.compile(r"\s*connecting\s*"))
                await expect(page.locator("[data-feed-status]")).to_have_text("Live feed reconnecting.")
                check(await auth_probes(page) == probes, "a reconnecting stream was probed for the session")
                await page.screenshot(path=str(OUT / "live-reconnecting-390x844.png"))
                gate.set()
                await expect(rows).to_have_count(RECENT_ROWS + 2, timeout=8000)
                await expect(page.get_by_text("Reconnecting", exact=True)).to_have_count(0, timeout=8000)
                await expect(page.locator(".live-lamp")).to_have_text(re.compile(r"\s*connected\s*"))
                # the engine closes that stream too, and the next connection is refused for good
                await expect(page.get_by_text("Feed disconnected", exact=True)).to_be_visible(timeout=8000)
                await expect(page.locator("[data-feed-status]")).to_have_text("Live feed disconnected.")
                for _ in range(40):
                    if await auth_probes(page) > probes:
                        break
                    await page.wait_for_timeout(100)
                await page.wait_for_timeout(1500)
                got = await auth_probes(page) - probes
                check(got == 1, f"a closed stream probed the session {got} times, want once")
                await page.screenshot(path=str(OUT / "live-disconnected-390x844.png"))
                await tap(page, page.get_by_role("button", name="Reconnect", exact=True))
                await expect(page.get_by_text("Feed disconnected", exact=True)).to_have_count(0, timeout=8000)
                await expect(page.locator("[data-feed-status]")).to_have_text("Live feed connected.")
                await expect(rows).to_have_count(RECENT_ROWS + 3, timeout=8000)
            await run([
                ("the connection at 390x844: a stream that closes is a blip for two seconds, then says Reconnecting with no session probe; recovery clears it; a refused connection says disconnected and probes the session exactly once; Reconnect is live again and no row was lost", connection),
            ])

            for ctx in opened:
                await ctx.close()
        await browser.close()

    if errors:
        failed.append({"check": "no page errors", "error": "; ".join(errors[:5])})
        print("FAIL no page errors -- " + "; ".join(errors[:5]), flush=True)
    else:
        passed.append("no page errors across the run")
    (OUT / "panel-release-results.json").write_text(json.dumps(report, indent=2))
    print(json.dumps({"passed": len(passed), "failed": len(failed), "page_errors": errors}))
    return not failed


if __name__ == "__main__":
    ok = False
    try:
        ok = asyncio.run(main())
    except Exception as exc:  # noqa: BLE001
        print(f"\npanel-release-smoke: FAILED -- {type(exc).__name__}: {str(exc).splitlines()[0][:400]}", file=sys.stderr)
    sys.exit(0 if ok else 1)
