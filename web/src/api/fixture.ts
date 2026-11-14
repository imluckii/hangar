/*
  Dev-only populated look. Loaded from main.tsx when the dev server URL has
  ?fixture (and never in production builds): window.fetch is intercepted for
  /api/admin/* and answers with canned data, and EventSource is stubbed so
  the live feed shows "Connected" without a stream.

  Purpose: screenshot/audit the panel against data that exists, without
  sending anything through the proxy. Responses mirror the engine's raw
  snake_case shapes (see client.ts's Raw* interfaces).
*/

// Stick for the whole tab session, so SPA navigations keep the fixture data.
sessionStorage.setItem("fixture", "1");

const NOW = Date.now();
const min = 60_000;
const iso = (offsetMs: number) => new Date(NOW + offsetMs).toISOString();

interface Route {
  (url: URL, init?: RequestInit): unknown;
}

const rpmSeries = Array.from({ length: 60 }, (_, i) => {
  const t = iso((i - 59) * min);
  const wave = Math.sin(i / 7) * 2 + Math.sin(i / 3.1) * 1.2;
  const requests = Math.max(0, Math.round(4 + wave));
  return { t, requests, errors: i === 41 ? 1 : 0 };
});

const quotaSeries = Array.from({ length: 49 }, (_, i) => {
  const t = iso((i - 48) * 30 * min);
  const remaining = 90 - i * 0.75 + Math.sin(i / 9) * 1.2;
  return {
    ts: t,
    remaining_pct: Math.round(remaining * 10) / 10,
    total_pct: 200,
    drain_per_hour: i === 0 ? null : 1.5,
  };
});

const usageSeries = Array.from({ length: 24 }, (_, i) => {
  const d = new Date(NOW - (23 - i) * 3600_000);
  d.setMinutes(0, 0, 0);
  const base = i > 17 ? 14 : i > 9 ? 9 : 3;
  return {
    bucket: d.toISOString(),
    requests: base + ((i * 7) % 5),
    errors: i === 20 ? 1 : 0,
    input_tokens: base * 4200,
    output_tokens: base * 1650,
    cached_tokens: base * 2900,
  };
});

// Fixture model catalog: the codex ids observed live plus a slice of the
// gateway seed list, one dual-served id (gpt-5.5) for the "also on" note.
const fixtureCodex = [
  "codex-auto-review",
  "gpt-5.6-luna",
  "gpt-5.6-sol",
  "gpt-5.6-terra",
  "gpt-6.1-sol",
  "gpt-6-luna",
  "gpt-6-sol",
  "gpt-6-astra",
  "gpt-5.5",
  "gpt-reserve",
];
const fixtureGo = [
  "beam-free",
  "big-pickle",
  "claude-haiku-5-5",
  "claude-opus-5-5",
  "claude-sonnet-5-5",
  "deepseek-v4-pro",
  "deepseek-v4.1-flash",
  "flint-40b-free",
  "gemini-3.5-flash-lite",
  "gemini-3.8-flash",
  "gemini-4-argon",
  "glm-5.3",
  "glm-5.3-flash",
  "glm-5.3-flash-free",
  "gpt-5.3-codex",
  "gpt-5.3-codex-spark",
  "gpt-5.4-mini",
  "gpt-5.4-nano",
  "gpt-5.5",
  "gpt-5.5-pro",
  "grok-4.6",
  "grok-4.7",
  "kimi-k2.7-code",
  "kimi-k3",
  "minimax-m3",
  "mistral-large-4",
  "muse-spark-1.2",
  "muse-spark-1.3",
  "muse-wonder-1.0",
  "nemotron-3.5-lightning",
  "nemotron-3.5-super-vl-free",
  "pulse-alpha-free",
  "qwen3.6-plus",
  "qwen3.8-flash",
  "qwen3.8-max",
];
let fixtureHidden = new Set(["gpt-reserve", "opencode-go/rotated-away"]);

const ROUTES: Record<string, Route> = {
  // Gateway-fronted, like the production panel (login disabled, trust secret
  // set) — so Settings audits the secret box and the topbar hides logout.
  "/api/admin/auth/status": () => ({
    password_set: true,
    auth_mode: "gateway",
    authed: true,
    version: "0.9.4",
  }),

  "/api/admin/summary": () => ({
    pool: {
      strategy: "fill-first",
      total_accounts: 3,
      active_accounts: 2,
      paused_accounts: 0,
      cooldown_accounts: 1,
      error_accounts: 0,
      active_affinities: 2,
    },
    keys: { total: 2, enabled: 2 },
    requests_per_minute: 4.2,
    window_5m: { requests: 12, errors: 0, error_rate: 0 },
    rpm_series: rpmSeries,
    today: {
      requests: 184,
      errors: 2,
      tokens_in: 1_240_000,
      tokens_out: 388_000,
      cached: 640_000,
    },
    uptime_seconds: 3 * 3600 + 12 * 60,
    active_sessions: 2,
  }),

  "/api/admin/accounts": () => ({
    accounts: [
      {
        id: "acc-codex-1",
        provider: "codex",
        label: "work-laptop",
        state: "active",
        email: "dev@example.com",
        plan: "pro",
        auth_file: "~/.hangar/auth/codex-work.json",
        requests_24h: 121,
        tokens_in_24h: 840_000,
        tokens_out_24h: 262_000,
        last_refresh: iso(-42 * min),
        last_seen: iso(-2 * min),
        limits: {
          primary: {
            percent_used: 62,
            window_seconds: 18_000,
            resets_in_seconds: 6_420,
          },
          secondary: {
            percent_used: 31,
            window_seconds: 604_800,
            resets_in_seconds: 210_000,
          },
          captured_at: iso(-2 * min),
        },
      },
      {
        id: "acc-claude-1",
        provider: "claude",
        label: "personal-max",
        state: "active",
        email: "dev@example.com",
        plan: "max",
        auth_file: "~/.hangar/auth/claude-personal.json",
        requests_24h: 61,
        tokens_in_24h: 380_000,
        tokens_out_24h: 124_000,
        last_refresh: iso(-88 * min),
        last_seen: iso(-6 * min),
        limits: {
          primary: {
            percent_used: 84,
            window_seconds: 18_000,
            resets_in_seconds: 2_140,
          },
          secondary: {
            percent_used: 12,
            window_seconds: 604_800,
            resets_in_seconds: 260_000,
          },
          captured_at: iso(-6 * min),
        },
      },
      {
        id: "acc-codex-2",
        provider: "codex",
        label: "backup",
        state: "cooldown",
        reason: "429 quota from upstream",
        cooldown_until: iso(8 * min),
        auth_file: "~/.hangar/auth/codex-backup.json",
        requests_24h: 2,
        tokens_in_24h: 20_000,
        tokens_out_24h: 2_000,
        last_refresh: iso(-5 * 60 * min),
        last_seen: iso(-31 * min),
        limits: {
          primary: {
            percent_used: 100,
            window_seconds: 18_000,
            resets_in_seconds: 480,
          },
          captured_at: iso(-31 * min),
        },
      },
    ],
  }),

  "/api/admin/quota-history": (url) => ({
    window: url.searchParams.get("window") ?? "24h",
    series: quotaSeries,
    accounts: [
      {
        account_id: "acc-codex-1",
        ts: iso(-2 * min),
        primary_used: 62,
        primary_resets_s: 6_420,
        secondary_used: 31,
        secondary_resets_s: 210_000,
      },
      {
        account_id: "acc-claude-1",
        ts: iso(-6 * min),
        primary_used: 84,
        primary_resets_s: 2_140,
        secondary_used: 12,
        secondary_resets_s: 260_000,
      },
    ],
    pooled: {
      remaining_pct: 54,
      total_pct: 200,
      accounts: 2,
      drain_per_hour: 1.5,
    },
    pooled_weekly: {
      remaining_pct: 157,
      total_pct: 200,
      accounts: 2,
      drain_per_hour: 0,
    },
  }),

  "/api/admin/events/recent": () => ({
    events: [
      [
        "gpt-5.2",
        "chat/completions",
        200,
        12_400,
        4_120,
        0.9,
        "acc-codex-1",
        "codex",
        "opencode-fleet",
        2,
      ],
      [
        "claude-sonnet-4-5",
        "messages",
        200,
        9_800,
        2_310,
        1.4,
        "acc-claude-1",
        "claude",
        "t3-agent",
        5,
      ],
      [
        "gpt-5-mini",
        "chat/completions",
        429,
        0,
        0,
        0.3,
        "acc-codex-2",
        "codex",
        "opencode-fleet",
        8,
        "rate_limited",
      ],
      [
        "gpt-5.2",
        "responses",
        200,
        31_500,
        8_900,
        11.8,
        "acc-codex-1",
        "codex",
        "opencode-fleet",
        11,
      ],
      [
        "claude-sonnet-4-5",
        "messages",
        200,
        6_200,
        1_050,
        0.8,
        "acc-claude-1",
        "claude",
        "t3-agent",
        14,
      ],
      [
        "gpt-5.2",
        "chat/completions",
        502,
        0,
        0,
        24.6,
        "acc-codex-1",
        "codex",
        "opencode-fleet",
        17,
        "upstream_error",
      ],
      [
        "claude-haiku-4-5",
        "messages",
        200,
        1_400,
        310,
        0.4,
        "acc-claude-1",
        "claude",
        "t3-agent",
        21,
      ],
      [
        "gpt-5-mini",
        "chat/completions",
        200,
        2_900,
        640,
        0.5,
        "acc-codex-1",
        "codex",
        "opencode-fleet",
        26,
      ],
    ].map(
      ([
        model,
        face,
        status,
        tin,
        tout,
        lat,
        acc,
        provider,
        key,
        minsAgo,
        err,
      ]) => ({
        time: iso(-((minsAgo as number) * min)),
        account_id: acc,
        provider,
        model,
        key_name: key,
        face,
        stream: true,
        status,
        latency_ms: Math.round((lat as number) * 1000),
        input_tokens: tin,
        output_tokens: tout,
        error_kind: err,
      }),
    ),
  }),

  "/api/admin/usage": (url) => {
    const groupBy = url.searchParams.get("group_by");
    if (groupBy === "model") {
      return {
        rows: [
          {
            bucket: iso(-3600_000),
            group: "gpt-5.2",
            requests: 96,
            errors: 1,
            input_tokens: 620_000,
            output_tokens: 205_000,
            cached_tokens: 310_000,
          },
          {
            bucket: iso(-3600_000),
            group: "claude-sonnet-4-5",
            requests: 58,
            errors: 0,
            input_tokens: 390_000,
            output_tokens: 131_000,
            cached_tokens: 220_000,
          },
          {
            bucket: iso(-3600_000),
            group: "gpt-5-mini",
            requests: 30,
            errors: 1,
            input_tokens: 230_000,
            output_tokens: 52_000,
            cached_tokens: 110_000,
          },
        ],
      };
    }
    if (groupBy === "account") {
      return {
        rows: [
          {
            bucket: iso(-3600_000),
            group: "acc-codex-1",
            requests: 121,
            errors: 1,
            input_tokens: 840_000,
            output_tokens: 262_000,
            cached_tokens: 420_000,
          },
          {
            bucket: iso(-3600_000),
            group: "acc-claude-1",
            requests: 61,
            errors: 1,
            input_tokens: 390_000,
            output_tokens: 126_000,
            cached_tokens: 220_000,
          },
        ],
      };
    }
    return { rows: usageSeries };
  },

  "/api/admin/environments": () => ({
    environments: [
      {
        id: 1,
        name: "server",
        key_name: "server-box",
        mode: "codex",
        last_seen_at: iso(-2 * min),
        client_version: "0.9.2",
        platform: "darwin",
        created_at: iso(-6 * 24 * 60 * min),
        requests: 412,
        last_request_at: iso(-2 * min),
        key_disabled: false,
      },
      {
        id: 2,
        name: "nas",
        key_name: "nas-agent",
        mode: "codex",
        last_seen_at: iso(-46 * 60 * min),
        client_version: "0.8.7",
        platform: "linux",
        created_at: iso(-20 * 24 * 60 * min),
        requests: 2689,
        last_request_at: iso(-46 * 60 * min),
        key_disabled: false,
      },
    ],
  }),

  "/api/admin/keys": () => ({
    keys: [
      {
        name: "opencode-fleet",
        key_hash: "9f2b8c4e1a7d3f6b0c5e8a2d4f7b9c1e",
        disabled: false,
        rpm: 60,
        accounts: [],
        last_used: iso(-2 * min),
        created: iso(-9 * 86400_000),
      },
      {
        name: "t3-agent",
        key_hash: "3a7d91e5c2b84f06a1d3e7c9b5f2048a",
        disabled: false,
        rpm: 0,
        accounts: [],
        last_used: iso(-5 * min),
        created: iso(-3 * 86400_000),
      },
    ],
  }),

  "/api/admin/routing": () => ({
    strategy: "fill-first",
    session_affinity: true,
    affinity_ttl: "30m0s",
    failover: {
      max_attempts: 3,
      cooldown: "15m0s",
      transient_statuses: [408, 500, 502, 503],
    },
  }),

  // Models page: catalog grouped codex + opencode-go (fixture rides on the
  // real seed ids so the audit sees production-like rows), with the PUT
  // applied in memory so fixture-mode toggles actually stage and save.
  "/api/admin/models": (_url, init) => {
    if (init?.method === "PUT" && typeof init.body === "string") {
      const body = JSON.parse(init.body) as { hidden: string[] };
      fixtureHidden = new Set(body.hidden ?? []);
    }
    const catalog = [
      ...fixtureCodex.map((id) => ({ provider: "codex", id })),
      ...fixtureGo.map((id) => ({ provider: "opencode-go", id })),
    ];
    return {
      models: catalog.map((m) => ({
        ...m,
        visible: !fixtureHidden.has(`${m.provider}/${m.id}`),
      })),
      unknown_hidden: [...fixtureHidden].filter(
        (e) => !catalog.some((m) => e === `${m.provider}/${m.id}`),
      ),
    };
  },

  "/api/admin/settings": () => ({
    bind: { host: "127.0.0.1", port: 8080 },
    auth: {
      auth_mode: "gateway",
      gateway_secret:
        "9f2c7a41d8b34e06c5a19f80d2e7b463a58c0192d7e4f8b3a6c1d0e2f4a5b6c7d",
    },
    config_yaml: `# hangar config (fixture)
pool:
  accounts:
    - provider: codex
      auth-file: ~/.hangar/auth/codex-work.json
    - provider: claude
      auth-file: ~/.hangar/auth/claude-personal.json
  routing:
    strategy: fill-first
    session-affinity: true
    affinity-ttl: 30m
  failover:
    max-attempts: 3
    cooldown: 15m
server:
  bind: 127.0.0.1:8080
`,
    first_run: false,
  }),
};

const originalFetch = window.fetch.bind(window);

window.fetch = async (input, init) => {
  const url = new URL(
    typeof input === "string"
      ? input
      : input instanceof URL
        ? input.href
        : input.url,
    location.href,
  );
  const route = url.pathname.startsWith("/api/admin/")
    ? ROUTES[url.pathname]
    : undefined;
  if (!route) return originalFetch(input, init);
  await new Promise((r) => setTimeout(r, 60)); // let loading states show
  return new Response(JSON.stringify(route(url, init)), {
    headers: { "Content-Type": "application/json" },
  });
};

/** Never-open stub: fires onopen so the feed shows "Connected". */
class FixtureEventSource {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSED = 2;
  readyState = 1;
  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;
  onmessage: ((msg: MessageEvent) => void) | null = null;
  constructor() {
    queueMicrotask(() => this.onopen?.());
  }
  close() {
    this.readyState = 2;
  }
}
window.EventSource = FixtureEventSource as unknown as typeof EventSource;
