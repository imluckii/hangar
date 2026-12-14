"""A scripted stand-in for the panel's admin API, plus the built SPA.

The browser suites point at an isolated 127.0.0.1:81xx engine. This module
needs no engine: it serves web/dist and answers /api/admin/* from fixtures
shaped like the engine's replies, so a headless check can drive the panel's
read-only surfaces and reach states a live store rarely shows at once.

    python3 web/tests/mock_panel.py             # serve until interrupted
    from mock_panel import MockPanel            # in-process
    with MockPanel() as panel: ... panel.url    # 127.0.0.1:8198 unless taken

    with MockPanel(port=0) as panel: ...        # any free port

The Insights fixtures follow the section API contract (decisions-data.md,
"Insights API contract for the panel"): `GET /api/admin/insights/streams`
and `/tools` take a window, `/plan-limits` takes none, and the forecast
carries `projection_status`. Between them they hold one row of every state
the page must tell apart: a measured zero and an absent gap, a window that
is full, one a projection fills, one near its limit, a rolling window, an
unknown one, a stale reading, a low-confidence estimate, the same model
name on two providers, and a capped tool list. There is no route for the
legacy `/api/admin/insights` aggregate or for Overview: the page must never
ask for either, and a hit on either is recorded like any other.

Fixtures are built against the clock when `reset()` runs, so countdowns and
"read Nm ago" lines read the same whenever a check runs. `hits` records every
API request as "METHOD path?query".
"""

import json
import mimetypes
import pathlib
import threading
import time
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

ROOT = pathlib.Path(__file__).resolve().parents[2]
DIST = ROOT / "web" / "dist"
H = timedelta(hours=1)
MIN = timedelta(minutes=1)
DAY = timedelta(days=1)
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
    """One projection of every status the wire spells, keyed the way the
    panel joins it: by account, provider and window key together."""
    seen = iso(now - 2 * MIN)
    rows = [
        # the urgent one: filling in under twenty minutes, before its reset
        {"account_id": "zai-coding", "provider": "zai", "window_key": "5h",
         "window_label": "5-hour window", "kind": "fixed", "window_seconds": 18000, "percent_used": 96.1,
         "resets_at": iso(now + 42 * MIN), "slope_per_hour": 12.4, "hours_to_full": 0.31,
         "projected_full_at": iso(now + 18.6 * MIN), "confidence": "high",
         "samples": 58, "since_ts": iso(now - 4 * H), "last_seen_ts": seen,
         "projection_status": "projected"},
        # rising on three samples: a projection nobody should lead with
        {"account_id": "opencode-go-primary", "provider": "opencode-go", "window_key": "weekly",
         "window_label": "Weekly", "kind": "fixed", "window_seconds": 604800, "percent_used": 58.2,
         "resets_at": iso(now + 51 * H), "slope_per_hour": 0.84, "hours_to_full": 49.8,
         "projected_full_at": iso(now + 49.8 * H), "confidence": "low",
         "samples": 3, "since_ts": iso(now - 4 * H), "last_seen_ts": seen,
         "projection_status": "projected"},
        # the projection lands after the reset: it recovers first
        {"account_id": "opencode-go-primary", "provider": "opencode-go", "window_key": "monthly",
         "window_label": "Monthly", "kind": "fixed", "window_seconds": 2592000, "percent_used": 44.9,
         "resets_at": iso(now + 268 * H), "slope_per_hour": 0.31, "resets_before_full": True,
         "confidence": "high", "samples": 301, "since_ts": iso(now - 96 * H), "last_seen_ts": seen,
         "projection_status": "resets_before_full"},
        # flat: nothing to project from
        {"account_id": "zai-coding", "provider": "zai", "window_key": "weekly",
         "window_label": "Weekly", "kind": "fixed", "window_seconds": 604800, "percent_used": 12.7,
         "resets_at": iso(now + 96 * H), "slope_per_hour": 0.0, "confidence": "high",
         "samples": 412, "since_ts": iso(now - 9 * H), "last_seen_ts": seen,
         "projection_status": "insufficient"},
        # a rolling window: no depletion time, ever
        {"account_id": "opencode-go-primary", "provider": "opencode-go", "window_key": "rolling",
         "window_label": "Rolling", "kind": "rolling", "percent_used": 31.4,
         "slope_per_hour": 0.0, "confidence": "low", "samples": 289,
         "since_ts": iso(now - 90 * H), "last_seen_ts": seen, "projection_status": "rolling"},
        # a window the poller has stopped seeing: the projection is stale too
        {"account_id": "zai-spare", "provider": "zai", "window_key": "5h",
         "window_label": "5-hour window", "kind": "fixed", "window_seconds": 18000, "percent_used": 100.0,
         "resets_at": iso(now + 50 * MIN), "slope_per_hour": 0.09, "hours_to_full": 861.1,
         "confidence": "low", "samples": 5, "since_ts": iso(now - 50 * MIN),
         "last_seen_ts": iso(now - 50 * MIN), "projection_status": "stale"},
        # a removed account's window, recovering before it fills
        {"account_id": "zai-old", "provider": "zai", "window_key": "5h",
         "window_label": "5-hour window", "kind": "fixed", "window_seconds": 18000, "percent_used": 61.0,
         "resets_at": iso(now + 2 * H), "slope_per_hour": 4.4, "resets_before_full": True,
         "confidence": "high", "samples": 40, "since_ts": iso(now - 30 * H),
         "last_seen_ts": iso(now - 6 * H), "projection_status": "resets_before_full"},
    ]
    return {"from": iso(now - 48 * H), "to": iso(now), "forecast": rows}


def tool_row(name, calls, requests):
    return {"name": name, "calls": calls, "requests": requests}


TOOL_MODELS = [
    ("zai", "glm-5.3-flash", 190, 804, False, [
        tool_row("read", 412, 190), tool_row("bash", 201, 120), tool_row("edit", 118, 88),
        tool_row("grep", 73, 61)]),
    ("codex", "gpt-6.2-sol", 112, 480, False, [
        tool_row("shell", 230, 96), tool_row("read", 140, 80), tool_row("apply_patch", 110, 52)]),
    ("opencode-go", "deepseek-v4.1-flash", 64, 151, False, [
        tool_row("read", 61, 40), tool_row("bash", 44, 31), tool_row("write", 22, 18),
        tool_row("glob", 12, 12), tool_row("webfetch", 7, 6), tool_row("todowrite", 5, 5)]),
    ("grok", "grok-4.7", 21, 38, False, [
        tool_row("bash", 20, 14), tool_row("read", 18, 12)]),
    # tools were called, but no names were recorded for this model
    ("zai", "glm-5.4", 9, 11, False, []),
]


def tools_fixture(now: datetime) -> dict:
    """Five models with tools, shaped as the section reply: exact totals,
    the leaderboard summed across every model before any cut, and the
    per-model lists with their own truncation flags."""
    models = [
        {"provider": p, "model": m, "requests": r, "calls": c,
         "tools": tools, "tool_names_truncated": capped}
        for p, m, r, c, capped, tools in TOOL_MODELS
    ]
    across: dict[str, list[int]] = {}
    for _, _, _, _, _, tools in TOOL_MODELS:
        for t in tools:
            hit = across.setdefault(t["name"], [0, 0])
            hit[0] += t["calls"]
            hit[1] += t["requests"]
    top = [{"name": n, "calls": c, "requests": r} for n, (c, r) in across.items()]
    top.sort(key=lambda t: (-t["calls"], t["name"]))
    return {
        "totals": {"requests": sum(m["requests"] for m in models), "calls": sum(m["calls"] for m in models)},
        "top_tools": top[:20], "tool_names_truncated": len(top) > 20,
        "tools": models, "models_truncated": False,
    }


def plan_limits_fixture(now: datetime) -> dict:
    """Every plan window on the wire's shape. Read in the page's urgency
    order they are: the window that is full, the one a reliable projection
    fills, the one near its limit, the rest by percent used, and last the
    reading that cannot vouch for itself."""
    seen = iso(now - 2 * MIN)
    windows = [
        {"account_id": "opencode-go-primary", "provider": "opencode-go", "window_key": "rolling",
         "window_label": "Rolling", "kind": "rolling", "window_seconds": 18000, "percent_used": 31.4,
         "resets_at": None, "since_ts": iso(now - 90 * H), "last_seen_ts": seen,
         "observations": 289, "freshness": "current"},
        {"account_id": "opencode-go-primary", "provider": "opencode-go", "window_key": "weekly",
         "window_label": "Weekly", "kind": "fixed", "window_seconds": 604800, "percent_used": 58.2,
         "resets_at": iso(now + 51 * H), "since_ts": iso(now - 4 * H), "last_seen_ts": seen,
         "observations": 3, "freshness": "current"},
        {"account_id": "opencode-go-primary", "provider": "opencode-go", "window_key": "monthly",
         "window_label": "Monthly", "kind": "fixed", "window_seconds": 2592000, "percent_used": 44.9,
         "resets_at": iso(now + 268 * H), "since_ts": iso(now - 96 * H), "last_seen_ts": seen,
         "observations": 301, "freshness": "current"},
        {"account_id": "zai-coding", "provider": "zai", "window_key": "5h",
         "window_label": "5-hour window", "kind": "fixed", "window_seconds": 18000, "percent_used": 96.1,
         "resets_at": iso(now + 42 * MIN), "since_ts": iso(now - 4 * H), "last_seen_ts": seen,
         "observations": 58, "freshness": "current"},
        {"account_id": "zai-coding", "provider": "zai", "window_key": "weekly",
         "window_label": "Weekly", "kind": "fixed", "window_seconds": 604800, "percent_used": 12.7,
         "resets_at": iso(now + 96 * H), "since_ts": iso(now - 9 * H), "last_seen_ts": seen,
         "observations": 412, "freshness": "current"},
        # full on a fresh reading
        {"account_id": "grok-main", "provider": "grok", "window_key": "weekly",
         "window_label": "Weekly", "kind": "fixed", "window_seconds": 604800, "percent_used": 100.0,
         "resets_at": iso(now + 31 * H), "since_ts": iso(now - 9 * H), "last_seen_ts": seen,
         "observations": 2, "freshness": "current"},
        # two accounts that are no longer configured. Each must still stand
        # on its own row under its provider's name, never its id.
        {"account_id": "zai-gone", "provider": "zai", "window_key": "5h",
         "window_label": "5-hour window", "kind": "fixed", "window_seconds": 18000, "percent_used": 88.0,
         "resets_at": iso(now + H), "since_ts": iso(now - 50 * H), "last_seen_ts": seen,
         "observations": 44, "freshness": "current"},
        {"account_id": "zai-old", "provider": "zai", "window_key": "5h",
         "window_label": "5-hour window", "kind": "fixed", "window_seconds": 18000, "percent_used": 61.0,
         "resets_at": iso(now + 2 * H), "since_ts": iso(now - 30 * H), "last_seen_ts": seen,
         "observations": 40, "freshness": "current"},
        {"account_id": "zai-old", "provider": "zai", "window_key": "weekly",
         "window_label": "Weekly", "kind": "fixed", "window_seconds": 604800, "percent_used": 37.0,
         "resets_at": iso(now + 2 * H), "since_ts": iso(now - 6 * H), "last_seen_ts": seen,
         "observations": 40, "freshness": "current"},
        # a window the poller stopped seeing: stale, whatever it last said
        {"account_id": "zai-spare", "provider": "zai", "window_key": "5h",
         "window_label": "5-hour window", "kind": "fixed", "window_seconds": 18000, "percent_used": 100.0,
         "resets_at": iso(now + 50 * MIN), "since_ts": iso(now - 50 * MIN),
         "last_seen_ts": iso(now - 50 * MIN), "observations": 5, "freshness": "stale"},
        # a header-snapshot window: no length, no reset instant, no forecast
        {"account_id": "codex-main", "provider": "codex", "window_key": "5h",
         "window_label": "5-hour window", "kind": "unknown", "window_seconds": 0, "percent_used": 64.0,
         "resets_at": None, "since_ts": iso(now - 2 * H), "last_seen_ts": seen,
         "observations": 1, "freshness": "current"},
        {"account_id": "codex-main", "provider": "codex", "window_key": "weekly",
         "window_label": "Weekly", "kind": "unknown", "window_seconds": 0, "percent_used": 41.0,
         "resets_at": None, "since_ts": iso(now - 2 * H), "last_seen_ts": seen,
         "observations": 1, "freshness": "current"},
    ]

    def cycle(account_id, provider, key, start, end, i, idle=False):
        return {"account_id": account_id, "provider": provider, "window_key": key,
                "start_ts": iso(start), "end_ts": iso(end),
                "peak_percent": 0 if idle else 40 + (i * 17) % 57,
                "requests": 0 if idle else 120 + (i * 37) % 400,
                "input_tokens": 0 if idle else 48_200_000 - i * 1_100_000,
                "output_tokens": 0 if idle else 9_100_000 - i * 210_000,
                "cancelled_requests": 0 if idle else i % 3,
                "cancelled_input_tokens": 0 if idle else 1_000_000 * (i % 3),
                "cancelled_output_tokens": 0 if idle else 90_000 * (i % 3)}

    cycles = []
    # six cycles with traffic, then four idle ones, newest first
    for i in range(1, 11):
        cycles.append(cycle("zai-coding", "zai", "5h", now - 5 * H * (i + 1), now - 5 * H * i, i, idle=i > 6))
    for i in range(1, 4):
        cycles.append(cycle("opencode-go-primary", "opencode-go", "rolling", now - 5 * H * (i + 1), now - 5 * H * i, i))
    cycles.append(cycle("grok-main", "grok", "weekly", now - 7 * DAY * 2, now - 7 * DAY, 1))
    cycles.sort(key=lambda c: c["start_ts"], reverse=True)
    events = [
        {"ts": iso(now - 3 * H), "account_id": "opencode-go-primary", "provider": "opencode-go",
         "window_key": "monthly", "kind": "window_added", "old_value": None, "new_value": "Monthly"},
        {"ts": iso(now - 26 * H), "account_id": "zai-coding", "provider": "zai",
         "window_key": "weekly", "kind": "label_changed", "old_value": "Weekly", "new_value": "Weekly Plus"},
        {"ts": iso(now - 2 * DAY), "account_id": "zai-old", "provider": "zai",
         "window_key": "5h", "kind": "window_removed", "old_value": "5-hour window", "new_value": None},
        {"ts": iso(now - 4 * DAY), "account_id": "opencode-go-primary", "provider": "opencode-go",
         "window_key": "rolling", "kind": "window_length_changed", "old_value": "3600", "new_value": "18000"},
        {"ts": iso(now - 6 * DAY), "account_id": "zai-coding", "provider": "zai",
         "window_key": "5h", "kind": "window_added", "old_value": None, "new_value": "5-hour window"},
        {"ts": iso(now - 9 * DAY), "account_id": "grok-main", "provider": "grok",
         "window_key": "weekly", "kind": "window_added", "old_value": None, "new_value": "Weekly"},
        {"ts": iso(now - 12 * DAY), "account_id": "zai-spare", "provider": "zai",
         "window_key": "5h", "kind": "window_added", "old_value": None, "new_value": "5-hour window"},
        {"ts": iso(now - 15 * DAY), "account_id": "opencode-go-primary", "provider": "opencode-go",
         "window_key": "weekly", "kind": "window_added", "old_value": None, "new_value": "Weekly"},
    ]
    return {"from": iso(now - 30 * DAY), "to": iso(now), "as_of": iso(now), "server_ms": 12,
            "windows": windows, "cycles": cycles, "events": events, "cycles_truncated": False}


def streams_fixture() -> list:
    """One row per provider/model series, the server's order (most streams
    first). Between them: a measured zero, an absent gap, a speed with too
    few samples, rows under the sample floor, and the same model name on
    two providers."""
    return [
        {"provider": "codex", "model": "gpt-6.2-sol", "streams": 412, "measured_streams": 396,
         "stall_requests": 9, "stalls": 14, "stall_rate_pct": 2.27, "gap_max_p95_ms": 212.3,
         "throughput_samples": 350, "output_tokens_per_sec": 41.73},
        # the same model, two transports: two rows, never one
        {"provider": "tinygrad", "model": "tinygrad/zai-org/GLM-5.3-Flash", "streams": 205,
         "measured_streams": 201, "stall_requests": 3, "stalls": 5, "stall_rate_pct": 1.49,
         "gap_max_p95_ms": 1800.0, "throughput_samples": 140, "output_tokens_per_sec": 175.2},
        {"provider": "zai", "model": "glm-5.3-flash", "streams": 238, "measured_streams": 230,
         "stall_requests": 0, "stalls": 0, "stall_rate_pct": 0.0, "gap_max_p95_ms": 310.0,
         "throughput_samples": 201, "output_tokens_per_sec": 63.4},
        {"provider": "opencode-go", "model": "deepseek-v4.1-flash", "streams": 187,
         "measured_streams": 187, "stall_requests": 21, "stalls": 38, "stall_rate_pct": 11.23,
         "gap_max_p95_ms": 1840.9, "throughput_samples": 120, "output_tokens_per_sec": 22.5},
        {"provider": "grok", "model": "grok-4.7", "streams": 96, "measured_streams": 96,
         "stall_requests": 2, "stalls": 2, "stall_rate_pct": 2.08, "gap_max_p95_ms": 402.7,
         "throughput_samples": 90, "output_tokens_per_sec": 35.1},
        {"provider": "zai", "model": "glm-5.4", "streams": 44, "measured_streams": 40,
         "stall_requests": 1, "stalls": 3, "stall_rate_pct": 2.5, "gap_max_p95_ms": 255.0,
         "throughput_samples": 39, "output_tokens_per_sec": 58.9},
        # under the sample floor, and too few speed samples for a figure
        {"provider": "codex", "model": "gpt-6.1-terra", "streams": 12, "measured_streams": 12,
         "stall_requests": 0, "stalls": 0, "stall_rate_pct": 0.0, "gap_max_p95_ms": 140.0,
         "throughput_samples": 6, "output_tokens_per_sec": None},
        # a measured zero: the gap was there and it was 0 ms
        {"provider": "opencode-go", "model": "pulse-alpha", "streams": 3, "measured_streams": 3,
         "stall_requests": 0, "stalls": 0, "stall_rate_pct": 0.0, "gap_max_p95_ms": 0,
         "throughput_samples": 2, "output_tokens_per_sec": None},
        # streamed, but nothing was there to measure: no gap, no stall rate
        {"provider": "opencode-go", "model": "pulse-beta", "streams": 5, "measured_streams": 0,
         "stall_requests": 0, "stalls": 0, "stall_rate_pct": None, "gap_max_p95_ms": None,
         "throughput_samples": 0, "output_tokens_per_sec": None},
    ]


PRESETS = {"24h": timedelta(hours=24), "7d": timedelta(days=7), "30d": timedelta(days=30)}


def window_meta(query: str, now: datetime) -> dict:
    """The bounds the engine applies, resolved the way it resolves them: a
    preset at the UTC minute boundary, a custom span as it was sent."""
    q = parse_qs(query)
    if "window" in q:
        name = q["window"][0]
        if name not in PRESETS:
            raise ValueError(f"unknown window {name!r}")
        end = now.replace(second=0, microsecond=0)
        return {"window": name, "from": iso(end - PRESETS[name]), "to": iso(end), "as_of": iso(end)}
    if "from" in q and "to" in q:
        start = datetime.fromtimestamp(int(q["from"][0]), timezone.utc)
        end = datetime.fromtimestamp(int(q["to"][0]), timezone.utc)
        return {"window": "custom", "from": iso(start), "to": iso(end), "as_of": iso(now)}
    raise ValueError("a windowed section takes window= or both from and to")


def section_reply(body: dict, query: str, now: datetime) -> dict:
    return {**window_meta(query, now), **body,
            "data_start": int((now - 29 * DAY).timestamp() * 1000), "server_ms": 8}


def update_fixture(**over) -> dict:
    """The engine's update answer as the mock gives it: no newer release, and
    nothing to update from a mock. `over` replaces fields (update_smoke.py)."""
    out = {"current": "mock", "latest": "", "has_update": False, "check_enabled": True,
           "checking": False, "checked_at": iso(datetime.now(timezone.utc) - 2 * H),
           "can_update": False,
           "cant_update": "Hangar isn't running as a systemd service here, so it can't update itself. "
                          "Run `hangar update` in a terminal instead.",
           "pending": False, "last": None}
    out.update(over)
    return out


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
        "GET /api/admin/update": update_fixture(),
        "GET /api/admin/forecast": forecast_fixture(now),
        "GET /api/admin/insights/plan-limits": plan_limits_fixture(now),
    }


class MockPanel:
    """The scripted panel. `override(method, path, reply)` replaces one
    read's reply: `reply` is a JSON body, a `(status, body)` tuple, or a
    callable taking the query string and returning either. None from a
    callable hands that request back to the fixtures. `remove(path)` drops
    an override; `fail(path)` answers an error in the engine's shape;
    `slow(path, seconds)` answers with the fixtures after a delay;
    `stall(path)` holds the request open past any client deadline. POST and
    PUT go through the same overrides (a `(status, body)` tuple answers
    with that status), and their bodies are kept in `bodies`.
    """

    def __init__(self, port: int = 8198):
        self.hits: list[str] = []
        # every POST and PUT body, as "METHOD path" and its text
        self.bodies: list[tuple[str, str]] = []
        self._overrides: dict[str, object] = {}
        self._lock = threading.Lock()
        # the instant the fixtures were built at: a check computes the
        # countdowns and clock times it expects from this, not from its own
        self.now = datetime.now(timezone.utc)
        self._fixtures = fixtures(self.now)
        handler = self._handler()
        try:
            self._server = ThreadingHTTPServer(("127.0.0.1", port), handler)
        except OSError:
            # the default is taken: another suite's mock is running on this
            # box (workers share it). Any free loopback port serves as well.
            if port == 0:
                raise
            self._server = ThreadingHTTPServer(("127.0.0.1", 0), handler)
        self.url = f"http://127.0.0.1:{self._server.server_address[1]}"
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
            self.now = datetime.now(timezone.utc)
            self._fixtures = fixtures(self.now)
            self.hits.clear()
            self.bodies.clear()

    # -- scripting --
    def override(self, method: str, path: str, reply) -> None:
        with self._lock:
            self._overrides[f"{method} {path}"] = reply

    def remove(self, method: str, path: str) -> None:
        with self._lock:
            self._overrides.pop(f"{method} {path}", None)

    def fail(self, method: str, path: str, message: str = "Couldn’t read that; retry.", status: int = 503) -> None:
        self.override(method, path, (status, {"error": {"message": message, "type": "server_error"}}))

    def slow(self, method: str, path: str, seconds: float) -> None:
        """Answer with the fixtures, but only after `seconds`."""
        def _slow(query):
            time.sleep(seconds)
            return None
        self.override(method, path, _slow)

    def stall(self, method: str, path: str, seconds: float = 8.0) -> None:
        """Hold the request open past the moment a check moves on. (Not past
        a client deadline: a held request keeps one of the browser's six
        connections per host, and a page reloaded behind three of them
        loads slowly for reasons of its own.)"""
        def _stall(query):
            time.sleep(seconds)
            return (504, {"error": {"message": "too late", "type": "server_error"}})
        self.override(method, path, _stall)

    def hit_count(self, method: str, path: str, contains: str | None = None) -> int:
        return sum(1 for h in self.hits if h.startswith(f"{method} {path}") and (contains is None or contains in h))

    def last_hit(self, method: str, path: str) -> str | None:
        found = [h for h in self.hits if h.startswith(f"{method} {path}")]
        return found[-1] if found else None

    # -- plumbing --
    def _handler(self):
        panel = self

        class Handler(BaseHTTPRequestHandler):
            protocol_version = "HTTP/1.1"

            def log_message(self, *args):  # the check reports; the server stays quiet
                pass

            def _send(self, status: int, body: bytes, content_type: str) -> None:
                try:
                    self.send_response(status)
                    self.send_header("Content-Type", content_type)
                    self.send_header("Content-Length", str(len(body)))
                    self.send_header("Cache-Control", "no-store")
                    self.end_headers()
                    if self.command != "HEAD":
                        self.wfile.write(body)
                except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError):
                    pass  # the client went away first: its call, not a failure

            def _json(self, status: int, payload, headers: dict | None = None) -> None:
                # a scripted read that outlived the client's deadline finds
                # the socket closed: that is the cancellation under test
                body = json.dumps(payload).encode()
                try:
                    self.send_response(status)
                    self.send_header("Content-Type", "application/json")
                    self.send_header("Content-Length", str(len(body)))
                    self.send_header("Cache-Control", "no-store")
                    for name, value in (headers or {}).items():
                        self.send_header(name, value)
                    self.end_headers()
                    if self.command != "HEAD":
                        self.wfile.write(body)
                except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError):
                    pass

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

            def _body(self) -> str:
                # the body is drained before the reply: on a keep-alive
                # connection bytes left unread would be parsed as the start
                # of the next request on it
                length = int(self.headers.get("Content-Length") or 0)
                data = bytearray()
                while length > 0:
                    chunk = self.rfile.read(min(length, 65536))
                    if not chunk:
                        break
                    length -= len(chunk)
                    data.extend(chunk)
                return data.decode("utf-8", "replace")

            def do_POST(self):
                body = self._body()
                with panel._lock:
                    panel.bodies.append(("POST " + urlparse(self.path).path, body))
                return self._api("POST", urlparse(self.path))

            def do_PUT(self):
                body = self._body()
                with panel._lock:
                    panel.bodies.append(("PUT " + urlparse(self.path).path, body))
                return self._api("PUT", urlparse(self.path))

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
                # The windowed sections take the window they are asked for;
                # a bad query is the engine's own 400.
                if key in ("GET /api/admin/insights/streams", "GET /api/admin/insights/tools"):
                    now = datetime.now(timezone.utc)
                    try:
                        meta = window_meta(query, now)
                    except ValueError as err:
                        return self._json(400, {"error": {"message": str(err), "type": "invalid_request_error"}})
                    # streams: rows under `streams` plus the model cap flag;
                    # tools: the board itself (totals, leaderboard, models)
                    body = ({"streams": streams_fixture(), "models_truncated": False} if key.endswith("streams")
                            else tools_fixture(now))
                    return self._json(200, section_reply(body, query, now))
                with panel._lock:
                    payload = panel._fixtures.get(key)
                if payload is None:
                    return self._json(404, {"error": {"message": f"no route for {key}",
                                                      "type": "invalid_request_error"}})
                return self._json(200, payload)

        return Handler


if __name__ == "__main__":
    with MockPanel() as panel:
        print(f"mock panel on {panel.url} — Ctrl-C to stop", flush=True)
        threading.Event().wait()
