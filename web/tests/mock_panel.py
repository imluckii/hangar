"""A scripted stand-in for the panel's admin API, plus the built SPA.

The browser suites point at an isolated 127.0.0.1:81xx engine. This module
needs no engine: it serves web/dist and answers /api/admin/* from fixtures
shaped like the engine's replies, so a headless check can drive the panel's
read-only surfaces and reach states a live store rarely shows at once (a
full window, a stale reading, the 20-tool cap).

    python3 web/tests/mock_panel.py             # serve until interrupted
    from mock_panel import MockPanel            # in-process
    with MockPanel() as panel: ... panel.url

Fixtures are built against the clock when `reset()` runs, so countdowns and
"seen ago" lines read the same whenever a check runs. `hits` records every
API request as "METHOD path?query".
"""

import json
import mimetypes
import pathlib
import threading
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlparse

ROOT = pathlib.Path(__file__).resolve().parents[2]
DIST = ROOT / "web" / "dist"
H = timedelta(hours=1)
MIN = timedelta(minutes=1)
COOKIE_NAME = "mock_session"


def iso(dt: datetime) -> str:
    """The engine's RFC3339 spelling, UTC."""
    return dt.astimezone(timezone.utc).isoformat(timespec="seconds").replace("+00:00", "Z")


def window(key, label, used, seconds, resets_at):
    return {"key": key, "label": label, "percent_used": used, "window_seconds": seconds,
            "resets_at": resets_at}


def report(account_id, provider, label, windows, stale=False, error=None, captured=None):
    out = {"provider": provider, "account_id": account_id, "windows": windows,
           "stale": stale, "connected": not stale}
    if label:
        out["label"] = label
    if captured:
        out["captured_at"] = captured
    if error:
        out["error"] = error
    return out


def accounts_fixture(now: datetime) -> dict:
    """Five configured accounts: three polled, one stale-polled, one (Codex)
    that only reports through response headers and so is never forecast."""
    captured = iso(now - 2 * MIN)
    polled = [
        ("opencode-go-primary", "opencode-go", "OpenCode Plus", "Plus", False, None, [
            window("rolling", "Rolling", 31.4, 18000, iso(now + 3 * H)),
            window("weekly", "Weekly", 58.2, 604800, iso(now + 2 * H * 24 + 3 * H)),
            window("monthly", "Monthly", 44.9, 2592000, iso(now + 268 * H)),
        ]),
        ("zai-coding", "zai", "Coding plan", "Coding Plan", False, None, [
            window("5h", "5-hour window", 96.1, 18000, iso(now + 42 * MIN)),
            window("weekly", "Weekly", 12.7, 604800, iso(now + 4 * H * 24)),
        ]),
        ("grok-main", "grok", "Grok Heavy", "Heavy", False, None, [
            window("weekly", "Weekly", 100.0, 604800, iso(now + 31 * H)),
        ]),
        ("zai-spare", "zai", None, None, True, "usage check timed out", [
            window("5h", "5-hour window", 22.5, 18000, iso(now + 50 * MIN)),
        ]),
    ]
    accounts, reporters = [], []
    for i, (aid, provider, label, plan, stale, error, windows) in enumerate(polled):
        rep = report(aid, provider, label, windows, stale, error, captured)
        reporters.append(rep)
        account = {"id": aid, "provider": provider, "state": "active",
                   "requests_24h": 812 - i * 190, "tokens_in_24h": 412_000_000 - i * 90_000_000,
                   "tokens_out_24h": 38_000_000 - i * 9_000_000, "last_seen": iso(now),
                   "quota": rep, "limits": {"captured_at": captured, "windows": windows}}
        if label:
            account["label"] = label
        if plan:
            account["plan"] = plan
        accounts.append(account)
    accounts.append({
        "id": "codex-main", "provider": "codex", "label": "Codex Plus", "state": "active", "plan": "Plus",
        "requests_24h": 1204, "tokens_in_24h": 812_000_000, "tokens_out_24h": 61_000_000,
        "last_seen": iso(now), "limits": {"captured_at": captured, "primary": {
            "percent_used": 64.0, "window_seconds": 18000, "resets_in_seconds": 7200},
            "secondary": {"percent_used": 41.0, "window_seconds": 604800, "resets_in_seconds": 300000}},
    })
    return {"accounts": accounts, "quota_reporters": reporters}


def forecast_fixture(now: datetime) -> dict:
    """Every verdict the engine can return, one window each."""
    seen = iso(now - 2 * MIN)
    rows = [
        # draining, high confidence: the plain case
        {"account_id": "opencode-go-primary", "provider": "opencode-go", "window_key": "rolling",
         "window_label": "Rolling", "window_seconds": 18000, "percent_used": 31.4,
         "resets_at": iso(now + 3 * H), "slope_per_hour": 3.21, "hours_to_full": 21.3,
         "projected_full_at": iso(now - 2 * MIN + timedelta(hours=21.3)), "confidence": "high",
         "samples": 289, "since_ts": iso(now - 90 * H), "last_seen_ts": seen},
        # draining on three samples: said to be a low-confidence estimate
        {"account_id": "opencode-go-primary", "provider": "opencode-go", "window_key": "weekly",
         "window_label": "Weekly", "window_seconds": 604800, "percent_used": 58.2,
         "resets_at": iso(now + 51 * H), "slope_per_hour": 0.84, "hours_to_full": 49.8,
         "projected_full_at": iso(now - 2 * MIN + timedelta(hours=49.8)), "confidence": "low",
         "samples": 3, "since_ts": iso(now - 4 * H), "last_seen_ts": seen},
        # the projection lands after the reset: no depletion time at all
        {"account_id": "opencode-go-primary", "provider": "opencode-go", "window_key": "monthly",
         "window_label": "Monthly", "window_seconds": 2592000, "percent_used": 44.9,
         "resets_at": iso(now + 268 * H), "slope_per_hour": 0.31, "resets_before_full": True,
         "confidence": "high", "samples": 301, "since_ts": iso(now - 96 * H), "last_seen_ts": seen},
        # draining fast: under twenty minutes of headroom, projected today
        {"account_id": "zai-coding", "provider": "zai", "window_key": "5h", "window_label": "5-hour window",
         "window_seconds": 18000, "percent_used": 96.1, "resets_at": iso(now + 42 * MIN),
         "slope_per_hour": 12.4, "hours_to_full": 0.31,
         "projected_full_at": iso(now - 2 * MIN + timedelta(minutes=18.6)), "confidence": "high",
         "samples": 58, "since_ts": iso(now - 4 * H), "last_seen_ts": seen},
        # a flat slope: nothing to project, and no hours_to_full key at all
        {"account_id": "zai-coding", "provider": "zai", "window_key": "weekly",
         "window_label": "Weekly", "window_seconds": 604800, "percent_used": 12.7,
         "resets_at": iso(now + 96 * H), "slope_per_hour": 0.0, "confidence": "high",
         "samples": 412, "since_ts": iso(now - 9 * H), "last_seen_ts": seen},
        # a reading three hours old: the poller has been missing
        {"account_id": "grok-main", "provider": "grok", "window_key": "weekly",
         "window_label": "Weekly", "window_seconds": 604800, "percent_used": 100.0,
         "resets_at": iso(now + 31 * H), "slope_per_hour": 128.4, "hours_to_full": 0.0,
         "projected_full_at": iso(now - 3 * H), "confidence": "low", "samples": 2,
         "since_ts": iso(now - 9 * H), "last_seen_ts": iso(now - 3 * H)},
        # draining on a stale reading
        {"account_id": "zai-spare", "provider": "zai", "window_key": "5h",
         "window_label": "5-hour window", "window_seconds": 18000, "percent_used": 22.5,
         "resets_at": iso(now + 50 * MIN), "slope_per_hour": 0.09, "hours_to_full": 861.1,
         "projected_full_at": iso(now + 35 * H * 24), "confidence": "low", "samples": 5,
         "since_ts": iso(now - 50 * MIN), "last_seen_ts": iso(now - 50 * MIN)},
        # an account that was removed inside the fit window
        {"account_id": "zai-old", "provider": "zai", "window_key": "5h",
         "window_label": "5-hour window", "window_seconds": 18000, "percent_used": 61.0,
         "resets_at": iso(now + 2 * H), "slope_per_hour": 4.4, "hours_to_full": 8.8,
         "projected_full_at": iso(now + 6 * H + 48 * MIN), "confidence": "high",
         "samples": 40, "since_ts": iso(now - 30 * H), "last_seen_ts": iso(now - 6 * H)},
    ]
    return {"from": iso(now - 48 * H), "to": iso(now), "forecast": rows}


def tools_fixture() -> list:
    """Four models with tools. Calls exceed the requests that made them:
    one request can call a tool many times."""
    return [
        {"provider": "zai", "model": "glm-5.3-flash", "requests": 190, "calls": 804, "tools": [
            {"name": "read", "calls": 412, "requests": 190},
            {"name": "bash", "calls": 201, "requests": 120},
            {"name": "edit", "calls": 118, "requests": 88},
            {"name": "grep", "calls": 73, "requests": 61}]},
        {"provider": "codex", "model": "gpt-6.2-sol", "requests": 112, "calls": 480, "tools": [
            {"name": "shell", "calls": 230, "requests": 96},
            {"name": "read", "calls": 140, "requests": 80},
            {"name": "apply_patch", "calls": 110, "requests": 52}]},
        {"provider": "opencode-go", "model": "deepseek-v4.1-flash", "requests": 64, "calls": 151, "tools": [
            {"name": "read", "calls": 61, "requests": 40},
            {"name": "bash", "calls": 44, "requests": 31},
            {"name": "write", "calls": 22, "requests": 18},
            {"name": "glob", "calls": 12, "requests": 12},
            {"name": "webfetch", "calls": 7, "requests": 6},
            {"name": "todowrite", "calls": 5, "requests": 5}]},
        {"provider": "grok", "model": "grok-4.7", "requests": 21, "calls": 38, "tools": [
            {"name": "bash", "calls": 20, "requests": 14},
            {"name": "read", "calls": 18, "requests": 12}]},
        {"provider": "zai", "model": "glm-5.4", "requests": 9, "calls": 11, "tools": []},
    ]


def plan_limits_fixture(now: datetime) -> dict:
    """Windows as last polled, completed cycles (a 5-hour window holds many
    in 30 days), and one change of every kind the engine writes."""

    def cycles(account_id, provider, key, count, hours):
        rows = []
        for i in range(1, count + 1):
            start, end = now - hours * H * (i + 1), now - hours * H * i
            rows.append({"account_id": account_id, "provider": provider, "window_key": key,
                         "start_ts": iso(start), "end_ts": iso(end),
                         "peak_percent": 40 + (i * 17) % 57, "requests": 120 + (i * 37) % 400,
                         "input_tokens": 48_200_000 - i * 1_100_000, "output_tokens": 9_100_000 - i * 210_000})
        return rows

    windows = [
        {"account_id": "opencode-go-primary", "provider": "opencode-go", "window_key": "rolling",
         "window_label": "Rolling", "window_seconds": 18000, "percent_used": 31.4,
         "resets_at": iso(now + 3 * H), "since_ts": iso(now - 90 * H), "observations": 289},
        {"account_id": "opencode-go-primary", "provider": "opencode-go", "window_key": "weekly",
         "window_label": "Weekly", "window_seconds": 604800, "percent_used": 58.2,
         "resets_at": iso(now + 51 * H), "since_ts": iso(now - 4 * H), "observations": 3},
        {"account_id": "opencode-go-primary", "provider": "opencode-go", "window_key": "monthly",
         "window_label": "Monthly", "window_seconds": 2592000, "percent_used": 44.9,
         "resets_at": iso(now + 268 * H), "since_ts": iso(now - 96 * H), "observations": 301},
        {"account_id": "zai-coding", "provider": "zai", "window_key": "5h", "window_label": "5-hour window",
         "window_seconds": 18000, "percent_used": 96.1, "resets_at": iso(now + 42 * MIN),
         "since_ts": iso(now - 4 * H), "observations": 58},
        {"account_id": "zai-coding", "provider": "zai", "window_key": "weekly", "window_label": "Weekly",
         "window_seconds": 604800, "percent_used": 12.7, "resets_at": iso(now + 96 * H),
         "since_ts": iso(now - 9 * H), "observations": 412},
        # two accounts that are no longer configured: the same provider, the
        # same window key, listed so that the second cuts between the first
        # one's two windows. Each must still file under one card of its own.
        # Every unknown account shares a rank, so only its id keeps its
        # windows together; a live engine with no configured accounts showed
        # one account split across three cards.
        {"account_id": "zai-old", "provider": "zai", "window_key": "5h", "window_label": "5-hour window",
         "window_seconds": 18000, "percent_used": 61.0, "resets_at": iso(now + 2 * H),
         "since_ts": iso(now - 30 * H), "observations": 40},
        {"account_id": "zai-gone", "provider": "zai", "window_key": "5h", "window_label": "5-hour window",
         "window_seconds": 18000, "percent_used": 88.0, "resets_at": iso(now + H),
         "since_ts": iso(now - 50 * H), "observations": 44},
        {"account_id": "zai-old", "provider": "zai", "window_key": "weekly", "window_label": "Weekly",
         "window_seconds": 604800, "percent_used": 37.0, "resets_at": iso(now + 2 * H),
         "since_ts": iso(now - 6 * H), "observations": 40},
        # a window the provider reports without a reset instant
        {"account_id": "zai-spare", "provider": "zai", "window_key": "5h", "window_label": "5-hour window",
         "window_seconds": 18000, "percent_used": 22.5, "since_ts": iso(now - 50 * MIN), "observations": 5},
        # a full window on a three-hour-old reading: the forecast must say
        # "full now" on it, in the stale color
        {"account_id": "grok-main", "provider": "grok", "window_key": "weekly", "window_label": "Weekly",
         "window_seconds": 604800, "percent_used": 100.0, "resets_at": iso(now + 31 * H),
         "since_ts": iso(now - 9 * H), "observations": 2},
        # a header-snapshot window: the engine never projects it, and the
        # card must not grow a forecast line
        {"account_id": "codex-main", "provider": "codex", "window_key": "5h", "window_label": "5-hour window",
         "window_seconds": 18000, "percent_used": 64.0, "resets_at": iso(now + 2 * H),
         "since_ts": iso(now - 2 * H), "observations": 1},
    ]
    cyc = (cycles("opencode-go-primary", "opencode-go", "rolling", 30, 5)
           + cycles("opencode-go-primary", "opencode-go", "weekly", 4, 168)
           + cycles("zai-coding", "zai", "5h", 20, 5))
    cyc.sort(key=lambda c: c["start_ts"], reverse=True)
    events = [
        {"ts": iso(now - 3 * H), "account_id": "opencode-go-primary", "provider": "opencode-go",
         "window_key": "monthly", "kind": "window_added", "old_value": "", "new_value": "Monthly"},
        {"ts": iso(now - 26 * H), "account_id": "zai-coding", "provider": "zai",
         "window_key": "weekly", "kind": "label_changed", "old_value": "Weekly", "new_value": "Weekly Plus"},
        {"ts": iso(now - 2 * H * 24), "account_id": "zai-old", "provider": "zai",
         "window_key": "5h", "kind": "window_removed", "old_value": "5-hour window", "new_value": ""},
        {"ts": iso(now - 4 * H * 24), "account_id": "opencode-go-primary", "provider": "opencode-go",
         "window_key": "rolling", "kind": "window_length_changed", "old_value": "3600", "new_value": "18000"},
        {"ts": iso(now - 6 * H * 24), "account_id": "zai-coding", "provider": "zai",
         "window_key": "5h", "kind": "window_added", "old_value": "", "new_value": "5-hour window"},
        {"ts": iso(now - 9 * H * 24), "account_id": "grok-main", "provider": "grok",
         "window_key": "weekly", "kind": "window_added", "old_value": "", "new_value": "Weekly"},
        {"ts": iso(now - 12 * H * 24), "account_id": "zai-spare", "provider": "zai",
         "window_key": "5h", "kind": "window_added", "old_value": "", "new_value": "5-hour window"},
        {"ts": iso(now - 15 * H * 24), "account_id": "opencode-go-primary", "provider": "opencode-go",
         "window_key": "weekly", "kind": "window_added", "old_value": "", "new_value": "Weekly"},
    ]
    return {"windows": windows, "cycles": cyc, "events": events}


def streams_fixture() -> list:
    """Seven models, the server's order (most streams first)."""
    return [
        {"provider": "codex", "model": "gpt-6.2-sol", "streams": 412, "stall_requests": 9, "stalls": 14,
         "gap_p50_ms": 48.5, "gap_p95_ms": 212.3, "tps_p50": 41.73},
        {"provider": "zai", "model": "glm-5.3-flash", "streams": 238, "stall_requests": 0, "stalls": 0,
         "gap_p50_ms": 95.2, "gap_p95_ms": 310.0, "tps_p50": 63.4},
        {"provider": "opencode-go", "model": "deepseek-v4.1-flash", "streams": 187, "stall_requests": 21,
         "stalls": 38, "gap_p50_ms": 142.1, "gap_p95_ms": 1840.9, "tps_p50": 22.5},
        {"provider": "grok", "model": "grok-4.7", "streams": 96, "stall_requests": 2, "stalls": 2,
         "gap_p50_ms": 61.0, "gap_p95_ms": 402.7, "tps_p50": 35.1},
        {"provider": "zai", "model": "glm-5.4", "streams": 44, "stall_requests": 1, "stalls": 3,
         "gap_p50_ms": 70.4, "gap_p95_ms": 255.0, "tps_p50": 58.9},
        {"provider": "codex", "model": "gpt-6.1-terra", "streams": 12, "stall_requests": 0, "stalls": 0,
         "gap_p50_ms": 52.0, "gap_p95_ms": 140.0, "tps_p50": 30.2},
        # one measured gap: p50 and p95 are the same instant
        {"provider": "opencode-go", "model": "pulse-alpha", "streams": 3, "stall_requests": 0, "stalls": 0,
         "gap_p50_ms": 120.0, "gap_p95_ms": 120.0, "tps_p50": 18.0},
    ]


def insights_fixture(now: datetime, window_name: str) -> dict:
    return {
        "window": window_name, "from": "" if window_name == "all" else iso(now - timedelta(hours=24)),
        "to": iso(now), "data_start": int((now - 29 * H * 24).timestamp() * 1000),
        "models": [], "sessions": [], "session_count": 0, "environments": [], "clients": [],
        "streams": streams_fixture(), "tools": tools_fixture(),
        "plan_limits": plan_limits_fixture(now),
    }


def fixtures(now: datetime) -> dict:
    """Every read the panel performs, keyed "METHOD path" (no query)."""
    return {
        "GET /api/admin/accounts": accounts_fixture(now),
        "GET /api/admin/keys": {"keys": [{"name": "env-nas", "key_hash": "a" * 64, "disabled": False,
                                          "accounts": [], "last_used": iso(now)}]},
        "GET /api/admin/models": {"models": [], "unknown_hidden": []},
        "GET /api/admin/environments": {"environments": []},
        "GET /api/admin/routing": {"strategy": "fill-first", "session_affinity": True, "affinity_ttl": "12h",
                                   "failover": {"max_attempts": 3, "cooldown": "5m", "transient_statuses": [429, 502]},
                                   "model_providers": {}},
        "GET /api/admin/settings": {"bind": {"host": "127.0.0.1", "port": 8080},
                                    "auth": {"auth_mode": "password", "has_secret": False},
                                    "first_run": False, "config_yaml": "providers: {}\n"},
        "GET /api/admin/summary": {"requests_per_minute": 2, "active_sessions": 1,
                                   "keys": {"enabled": 1, "total": 1},
                                   "pool": {"strategy": "fill-first", "total_accounts": 5, "active_accounts": 5,
                                            "paused_accounts": 0, "cooldown_accounts": 0, "error_accounts": 0},
                                   "today": {"requests": 1204, "errors": 3, "tokens_in": 812000000,
                                             "tokens_out": 61000000, "cached": 120000000}},
        "GET /api/admin/usage": {"rows": [], "truncated": False, "data_start": 0},
        "GET /api/admin/events/recent": {"events": []},
        "GET /api/admin/forecast": forecast_fixture(now),
    }


class MockPanel:
    """The scripted panel. `override(method, path, reply)` replaces one
    read's reply: `reply` is a JSON body, a `(status, body)` tuple, or a
    callable taking the query string and returning either — or None, which
    hands that request back to the fixtures. `remove(path)` drops an
    override; `fail(path)` answers 503 in the engine's error shape."""

    def __init__(self, port: int = 8198):
        self.url = f"http://127.0.0.1:{port}"
        self.hits: list[str] = []
        self._overrides: dict[str, object] = {}
        self._lock = threading.Lock()
        self._fixtures = fixtures(datetime.now(timezone.utc))
        handler = self._handler()
        self._server = ThreadingHTTPServer(("127.0.0.1", port), handler)
        self._server.daemon_threads = True
        self._thread = threading.Thread(target=self._server.serve_forever, name="mock-panel", daemon=True)

    # -- lifecycle --
    def __enter__(self) -> "MockPanel":
        self._thread.start()
        return self

    def __exit__(self, *_exc) -> None:
        self._server.shutdown()
        self._server.server_close()

    def reset(self) -> None:
        """Rebuild the fixtures against the clock and forget every request."""
        with self._lock:
            self._fixtures = fixtures(datetime.now(timezone.utc))
            self.hits.clear()

    # -- scripting --
    def override(self, method: str, path: str, reply) -> None:
        with self._lock:
            self._overrides[f"{method} {path}"] = reply

    def remove(self, method: str, path: str) -> None:
        with self._lock:
            self._overrides.pop(f"{method} {path}", None)

    def fail(self, method: str, path: str, message: str = "Couldn’t read that; retry.") -> None:
        self.override(method, path, (503, {"error": {"message": message}}))

    def hit_count(self, method: str, path: str, contains: str | None = None) -> int:
        return sum(1 for h in self.hits if h.startswith(f"{method} {path}") and (contains is None or contains in h))

    # -- plumbing --
    def _handler(self):
        panel = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *args):  # the check reports; the server stays quiet
                pass

            def _send(self, status: int, body: bytes, content_type: str) -> None:
                self.send_response(status)
                self.send_header("Content-Type", content_type)
                self.send_header("Content-Length", str(len(body)))
                self.send_header("Cache-Control", "no-store")
                self.end_headers()
                if self.command != "HEAD":
                    self.wfile.write(body)

            def _json(self, status: int, payload, headers: dict | None = None) -> None:
                body = json.dumps(payload).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.send_header("Cache-Control", "no-store")
                for name, value in (headers or {}).items():
                    self.send_header(name, value)
                self.end_headers()
                if self.command != "HEAD":
                    self.wfile.write(body)

            def do_HEAD(self):
                self.do_GET()

            def do_GET(self):
                url = urlparse(self.path)
                if url.path == "/api/admin/events/stream":
                    # 204 ends an EventSource for good: the Live view says
                    # "disconnected" instead of reconnecting forever.
                    self.send_response(204)
                    self.send_header("Content-Length", "0")
                    self.end_headers()
                    return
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

            def _api(self, method: str, url) -> None:
                key = f"{method} {url.path}"
                query = url.query
                with panel._lock:
                    panel.hits.append(f"{key}?{query}" if query else key)
                    scripted = panel._overrides.get(key)
                if scripted is not None:
                    reply = scripted(query) if callable(scripted) else scripted
                    # None hands the request back to the fixtures
                    if reply is not None:
                        if isinstance(reply, tuple):
                            return self._json(reply[0], reply[1])
                        return self._json(200, reply)
                # The session is a real cookie, as on the engine: a second
                # browser context starts signed out.
                signed_in = f"{COOKIE_NAME}=1" in (self.headers.get("Cookie") or "")
                if key == "POST /api/admin/login":
                    return self._json(200, {"ok": True}, {
                        "Set-Cookie": f"{COOKIE_NAME}=1; Path=/; HttpOnly; SameSite=Lax"})
                if key == "POST /api/admin/logout":
                    return self._json(200, {"ok": True}, {
                        "Set-Cookie": f"{COOKIE_NAME}=; Path=/; HttpOnly; Max-Age=0"})
                if key == "GET /api/admin/auth/status":
                    return self._json(200, {"password_set": True, "authed": signed_in,
                                            "auth_mode": "password", "version": "mock"})
                if key == "GET /api/admin/insights":
                    with panel._lock:
                        return self._json(200, insights_fixture(datetime.now(timezone.utc),
                                                                query.removeprefix("window=") or "24h"))
                with panel._lock:
                    payload = panel._fixtures.get(key)
                if payload is None:
                    return self._json(404, {"error": {"message": f"no route for {key}"}})
                return self._json(200, payload)

        return Handler


if __name__ == "__main__":
    with MockPanel() as panel:
        print(f"mock panel on {panel.url} — Ctrl-C to stop", flush=True)
        threading.Event().wait()
