/**
 * Mock implementation of the admin API.
 *
 * Produces realistic fixtures with simulated latency (140-420ms) and keeps
 * a small mutable store so pause/resume/remove/create flows behave for real.
 * The live feed is a setTimeout chain standing in for the websocket.
 *
 * Everything here is typed by ./types.ts and surfaced through ./client.ts.
 */
import type {
  Account,
  ApiKey,
  CreatedKey,
  DeviceLogin,
  LoginPoll,
  Provider,
  RequestEvent,
  Routing,
  Settings,
  Summary,
  Usage,
  UsageRange,
} from "./types";

const rand = (min: number, max: number) => min + Math.random() * (max - min);
const randInt = (min: number, max: number) => Math.floor(rand(min, max + 1));
const pick = <T,>(arr: readonly T[]): T => arr[randInt(0, arr.length - 1)];
const iso = (msFromNow: number) => new Date(Date.now() + msFromNow).toISOString();
const MIN = 60_000;
const HOUR = 60 * MIN;
const wait = (ms = randInt(140, 420)) => new Promise<void>((r) => setTimeout(r, ms));
const hex = (n: number) =>
  Array.from({ length: n }, () => "0123456789abcdef"[randInt(0, 15)]).join("");

// ---------------------------------------------------------------------------
// store
// ---------------------------------------------------------------------------

const accounts: Account[] = [
  {
    id: "chatgpt-01",
    label: "chatgpt-01",
    provider: "codex",
    plan: "Plus",
    email: "ops.01@hangar.dev",
    status: "up",
    weight: 40,
    fiveHour: { usedPct: 42, resetsAt: iso(38 * MIN) },
    weekly: { usedPct: 61, resetsAt: iso(2 * 24 * HOUR + 3 * HOUR) },
    tokensToday: { in: 214_000, out: 86_400 },
    requests24h: 118,
    lastRefreshAt: iso(-22 * MIN),
    lastUsedAt: iso(-14_000),
    cooldownUntil: null,
  },
  {
    id: "chatgpt-02",
    label: "chatgpt-02",
    provider: "codex",
    plan: "Max 5x",
    email: "ops.02@hangar.dev",
    status: "up",
    weight: 35,
    fiveHour: { usedPct: 12, resetsAt: iso(2 * HOUR + 11 * MIN) },
    weekly: { usedPct: 8, resetsAt: iso(4 * 24 * HOUR + 18 * HOUR) },
    tokensToday: { in: 640_300, out: 244_100 },
    requests24h: 402,
    lastRefreshAt: iso(-3 * MIN),
    lastUsedAt: iso(-2 * MIN),
    cooldownUntil: null,
  },
  {
    id: "chatgpt-03",
    label: "chatgpt-03",
    provider: "codex",
    plan: "Plus",
    email: "ops.03@hangar.dev",
    status: "cooldown",
    weight: 0,
    fiveHour: { usedPct: 88, resetsAt: iso(1 * HOUR + 42 * MIN) },
    weekly: { usedPct: 74, resetsAt: iso(3 * 24 * HOUR + 6 * HOUR) },
    tokensToday: { in: 388_900, out: 121_500 },
    requests24h: 236,
    lastRefreshAt: iso(-5 * HOUR),
    lastUsedAt: iso(-18 * MIN),
    cooldownUntil: iso(18 * MIN),
  },
  {
    id: "chatgpt-04",
    label: "chatgpt-04",
    provider: "codex",
    plan: "Pro",
    email: "ops.04@hangar.dev",
    status: "up",
    weight: 25,
    fiveHour: { usedPct: 7, resetsAt: iso(4 * HOUR + 30 * MIN) },
    weekly: { usedPct: 3, resetsAt: iso(6 * 24 * HOUR) },
    tokensToday: { in: 92_700, out: 40_200 },
    requests24h: 61,
    lastRefreshAt: iso(-47 * MIN),
    lastUsedAt: iso(-31 * MIN),
    cooldownUntil: null,
  },
  {
    id: "claude-01",
    label: "claude-01",
    provider: "claude",
    plan: "Max",
    email: "ops.05@hangar.dev",
    status: "up",
    weight: 60,
    fiveHour: { usedPct: 35, resetsAt: iso(55 * MIN) },
    weekly: { usedPct: 44, resetsAt: iso(1 * 24 * HOUR + 20 * HOUR) },
    tokensToday: { in: 501_600, out: 189_000 },
    requests24h: 287,
    lastRefreshAt: iso(-12 * MIN),
    lastUsedAt: iso(-3 * MIN),
    cooldownUntil: null,
  },
  {
    id: "claude-02",
    label: "claude-02",
    provider: "claude",
    plan: "Pro",
    email: "ops.06@hangar.dev",
    status: "paused",
    weight: 0,
    fiveHour: { usedPct: 57, resetsAt: iso(2 * HOUR + 40 * MIN) },
    weekly: { usedPct: 39, resetsAt: iso(5 * 24 * HOUR + 2 * HOUR) },
    tokensToday: { in: 145_200, out: 60_800 },
    requests24h: 94,
    lastRefreshAt: iso(-9 * HOUR),
    lastUsedAt: iso(-2 * HOUR),
    cooldownUntil: null,
  },
];

let routing: Routing = {
  strategy: "fill-first",
  weights: {
    "chatgpt-01": 40,
    "chatgpt-02": 35,
    "chatgpt-03": 0,
    "chatgpt-04": 25,
    "claude-01": 60,
    "claude-02": 0,
  },
  failover: {
    retryOn: ["408", "429", "500", "502", "503", "504", "empty-stream"],
    maxRetries: 2,
    cooldownMinutes: 15,
    rebindOnQuota: true,
  },
  affinity: { enabled: true, ttlMinutes: 10, key: "auto" },
};

const keys: ApiKey[] = [
  {
    id: "key-01",
    name: "opencode-fleet",
    prefix: "hk_c7a2",
    createdAt: iso(-12 * 24 * HOUR),
    lastUsedAt: iso(-4 * MIN),
    limits: { rpm: 120, requestsPerDay: null },
    status: "active",
  },
  {
    id: "key-02",
    name: "t3-boxes",
    prefix: "hk_91fd",
    createdAt: iso(-30 * 24 * HOUR),
    lastUsedAt: iso(-1 * HOUR),
    limits: { rpm: 60, requestsPerDay: 5_000 },
    status: "active",
  },
  {
    id: "key-03",
    name: "scratch",
    prefix: "hk_44b0",
    createdAt: iso(-60 * 24 * HOUR),
    lastUsedAt: iso(-3 * 24 * HOUR),
    limits: { rpm: null, requestsPerDay: null },
    status: "revoked",
  },
];

let settings: Settings = {
  bind: { host: "0.0.0.0", port: 8080 },
  configYaml: `# hangar config — this file is the truth; the panel edits it
bind:
  host: 0.0.0.0
  port: 8080

auth:
  consumer_keys:
    - name: opencode-fleet
      key: hk_c7a2Qm9xT4vBnLd8sKp2Wf
      limits:
        rpm: 120
    - name: t3-boxes
      key: hk_91fdEw2rN8vHc5jMzAaQb
      limits:
        rpm: 60
        requests_per_day: 5000

routing:
  strategy: fill-first
  failover:
    retry_on: [408, 429, 500, 502, 503, 504, empty-stream]
    max_retries: 2
    cooldown: 15m
    rebind_on_quota: true
  affinity:
    enabled: true
    ttl: 10m
    key: auto

accounts:
  - id: chatgpt-01
    provider: codex
    plan: plus
    weight: 40
  - id: chatgpt-02
    provider: codex
    plan: max-5x
    weight: 35
  - id: chatgpt-03
    provider: codex
    plan: plus
    weight: 0
  - id: chatgpt-04
    provider: codex
    plan: pro
    weight: 25
  - id: claude-01
    provider: claude
    plan: max
    weight: 60
  - id: claude-02
    provider: claude
    plan: pro
    weight: 0
`,
};

let authed = false;

// ---------------------------------------------------------------------------
// events
// ---------------------------------------------------------------------------

const MODELS: Record<Provider, string[]> = {
  codex: ["gpt-5.2-codex", "gpt-5.2", "gpt-5.1-mini"],
  claude: ["claude-opus-4.5", "claude-sonnet-4.5", "claude-haiku-4.5"],
  gemini: ["gemini-3-pro"],
};
const ENDPOINTS = ["/v1/chat/completions", "/v1/responses", "/v1/messages"];
const KEYPREFIXES = ["hk_c7a2", "hk_91fd"];

function servingAccounts(): Account[] {
  const up = accounts.filter((a) => a.status === "up");
  return up.length ? up : accounts;
}

function makeEvent(tsOffsetMs: number): RequestEvent {
  const account = pick(servingAccounts());
  const stream = Math.random() < 0.82;
  const ok = Math.random() > 0.055;
  const status = ok ? 200 : pick([429, 500, 502]);
  const tIn = randInt(900, 96_000);
  return {
    id: `ev_${hex(8)}`,
    ts: iso(tsOffsetMs),
    accountId: account.id,
    accountLabel: account.label,
    provider: account.provider,
    model: pick(MODELS[account.provider]),
    endpoint:
      account.provider === "claude" ? pick(ENDPOINTS) : pick(ENDPOINTS.slice(0, 2)),
    tokensIn: ok ? tIn : 0,
    tokensOut: ok ? randInt(200, 9_000) : 0,
    latencyMs: status === 429 ? randInt(90, 400) : stream ? randInt(600, 3_400) : randInt(180, 2_200),
    status,
    stream,
    keyPrefix: pick(KEYPREFIXES),
  };
}

const eventHistory: RequestEvent[] = Array.from({ length: 48 }, (_, i) =>
  makeEvent(-(i + 1) * randInt(2_000, 16_000)),
).sort((a, b) => +new Date(b.ts) - +new Date(a.ts));

type EventHandler = (e: RequestEvent) => void;
const handlers = new Set<EventHandler>();

function emitLoop() {
  const e = makeEvent(0);
  eventHistory.unshift(e);
  if (eventHistory.length > 240) eventHistory.pop();
  handlers.forEach((h) => h(e));
  setTimeout(emitLoop, randInt(900, 2_600));
}
let emitting = false;

// ---------------------------------------------------------------------------
// auth
// ---------------------------------------------------------------------------

export async function login(password: string): Promise<void> {
  await wait();
  if (!password) throw new Error("Enter the admin password.");
  authed = true;
}

export async function logout(): Promise<void> {
  await wait(120);
  authed = false;
}

export function isAuthed(): boolean {
  return authed;
}

export async function changePassword(current: string, next: string): Promise<void> {
  await wait();
  if (!current) throw new Error("Enter your current password.");
  if (next.length < 8) throw new Error("New password must be at least 8 characters.");
}

// ---------------------------------------------------------------------------
// summary
// ---------------------------------------------------------------------------

/** Stable 60-minute rpm series; only the tail drifts as time passes. */
let rpmSeriesState: Array<{ t: string; rpm: number; errors: number }> | null = null;

function advanceRpmSeries() {
  if (!rpmSeriesState) {
    rpmSeriesState = Array.from({ length: 60 }, (_, i) => {
      const base = 22 + 14 * Math.sin((i / 60) * Math.PI * 2 - 1.2) + rand(-4, 5);
      return {
        t: iso(-(59 - i) * MIN),
        rpm: Math.max(4, Math.round(base)),
        errors: Math.random() < 0.16 ? randInt(1, 3) : 0,
      };
    });
    return;
  }
  const last = rpmSeriesState.at(-1)!;
  const drift = Math.max(4, Math.round(last.rpm + rand(-4, 4)));
  rpmSeriesState.push({
    t: iso(0),
    rpm: drift,
    errors: Math.random() < 0.1 ? 1 : 0,
  });
  rpmSeriesState.shift();
}

export async function summary(): Promise<Summary> {
  await wait();
  advanceRpmSeries();
  const rpmSeries = rpmSeriesState!.map((p) => ({ ...p }));
  return {
    requestsPerMinute: rpmSeries.at(-1)?.rpm ?? 30,
    requestsToday: 1_198,
    errorRatePct: 0.4,
    uptimeSeconds: 6 * 24 * 3600 + 3 * 3600 + 41 * 60,
    accounts: {
      up: accounts.filter((a) => a.status === "up").length,
      paused: accounts.filter((a) => a.status === "paused").length,
      cooldown: accounts.filter((a) => a.status === "cooldown").length,
      error: accounts.filter((a) => a.status === "error").length,
      total: accounts.length,
    },
    tokensToday: {
      in: accounts.reduce((s, a) => s + a.tokensToday.in, 0),
      out: accounts.reduce((s, a) => s + a.tokensToday.out, 0),
    },
    activeSessions: 7,
    rpmSeries,
  };
}

// ---------------------------------------------------------------------------
// accounts
// ---------------------------------------------------------------------------

export async function listAccounts(): Promise<Account[]> {
  await wait();
  return accounts.map((a) => ({ ...a }));
}

export async function pauseAccount(id: string): Promise<void> {
  await wait();
  const a = accounts.find((x) => x.id === id);
  if (a) a.status = "paused";
}

export async function resumeAccount(id: string): Promise<void> {
  await wait();
  const a = accounts.find((x) => x.id === id);
  if (a) a.status = "up";
}

export async function removeAccount(id: string): Promise<void> {
  await wait();
  const i = accounts.findIndex((x) => x.id === id);
  if (i >= 0) accounts.splice(i, 1);
}

const deviceLogins = new Map<string, { start: number; account: Account }>();

export async function loginStart(provider: Provider): Promise<DeviceLogin> {
  await wait(300);
  const n = accounts.filter((a) => a.provider === provider).length + 1;
  const prefix = provider === "codex" ? "chatgpt" : provider;
  const account: Account = {
    id: `${prefix}-${String(n).padStart(2, "0")}-${hex(3)}`,
    label: `${prefix}-${String(n).padStart(2, "0")}`,
    provider,
    plan: provider === "codex" ? "Plus" : "Pro",
    email: `ops.${accounts.length + 1}@hangar.dev`,
    status: "up",
    weight: 20,
    fiveHour: { usedPct: 0, resetsAt: iso(5 * HOUR) },
    weekly: { usedPct: 0, resetsAt: iso(7 * 24 * HOUR) },
    tokensToday: { in: 0, out: 0 },
    requests24h: 0,
    lastRefreshAt: iso(0),
    lastUsedAt: null,
    cooldownUntil: null,
  };
  const deviceCode = `dev_${hex(24)}`;
  deviceLogins.set(deviceCode, { start: Date.now(), account });
  return {
    deviceCode,
    userCode: `${pick(["HNGR", "APRN", "TWYR"])}-${hex(4).toUpperCase()}`,
    verificationUrl:
      provider === "codex" ? "https://chatgpt.com/device" : "https://claude.ai/oauth/authorize",
    expiresAt: iso(15 * MIN),
    intervalSec: 2,
  };
}

export async function loginPoll(deviceCode: string): Promise<LoginPoll> {
  await wait(randInt(200, 480));
  const entry = deviceLogins.get(deviceCode);
  if (!entry) return { status: "expired" };
  const elapsed = Date.now() - entry.start;
  if (elapsed > 7_000) {
    accounts.push(entry.account);
    deviceLogins.delete(deviceCode);
    return { status: "complete", account: { ...entry.account } };
  }
  return {
    status: "pending",
    message: elapsed > 3_000 ? "Token exchange ready" : "Waiting for authorization",
  };
}

// ---------------------------------------------------------------------------
// usage
// ---------------------------------------------------------------------------

const usageCache = new Map<UsageRange, Usage>();

export async function usage(range: UsageRange): Promise<Usage> {
  await wait();
  const cached = usageCache.get(range);
  if (cached) return cached;

  const spans: Record<UsageRange, { buckets: number; stepMs: number }> = {
    "24h": { buckets: 24, stepMs: HOUR },
    "7d": { buckets: 84, stepMs: 30 * MIN },
    "30d": { buckets: 30, stepMs: 24 * HOUR },
  };
  const { buckets, stepMs } = spans[range];
  const daily = range !== "24h";

  const series = Array.from({ length: buckets }, (_, i) => {
    const hourOfDay = new Date(Date.now() - (buckets - 1 - i) * stepMs).getHours();
    const shape = 0.45 + 0.55 * Math.sin(((hourOfDay - 4) / 24) * Math.PI);
    const wave = daily ? 1 : Math.max(0.25, shape);
    const requests = Math.round(randInt(60, 140) * wave);
    return {
      t: iso(-(buckets - 1 - i) * stepMs),
      requests,
      tokens: requests * randInt(3_200, 7_800),
      errors: Math.random() < 0.2 ? randInt(1, 4) : 0,
    };
  });

  const modelDefs: Array<[Provider, string, number]> = [
    ["codex", "gpt-5.2-codex", 0.34],
    ["codex", "gpt-5.2", 0.22],
    ["claude", "claude-opus-4.5", 0.18],
    ["claude", "claude-sonnet-4.5", 0.14],
    ["codex", "gpt-5.1-mini", 0.08],
    ["claude", "claude-haiku-4.5", 0.04],
  ];
  const totalReq = series.reduce((s, b) => s + b.requests, 0);
  const byModel = modelDefs
    .map(([provider, model, share]) => {
      const requests = Math.round(totalReq * share * rand(0.85, 1.15));
      return {
        model,
        requests,
        tokensIn: Math.round(requests * randInt(9_000, 48_000)),
        tokensOut: Math.round(requests * randInt(2_000, 11_000)),
        avgLatencyMs:
          (provider === "claude" ? randInt(700, 1_400) : randInt(400, 1_000)) + Number(model.includes("mini") ? -250 : 0),
        errorPct: rand(0, 1.4),
      };
    })
    .sort((a, b) => b.requests - a.requests);

  const byAccount = accounts.map((a) => ({
    accountId: a.id,
    label: a.label,
    provider: a.provider,
    requests: Math.round(totalReq * (rand(0.08, 0.3))),
    tokens: Math.round(totalReq * randInt(2_500, 6_500)),
  }));

  const out: Usage = {
    range,
    totals: {
      requests: totalReq,
      tokensIn: byModel.reduce((s, m) => s + m.tokensIn, 0),
      tokensOut: byModel.reduce((s, m) => s + m.tokensOut, 0),
      errors: series.reduce((s, b) => s + b.errors, 0),
      avgLatencyMs: Math.round(
        byModel.reduce((s, m) => s + m.avgLatencyMs * m.requests, 0) / totalReq,
      ),
    },
    series,
    byModel,
    byAccount,
    windows: accounts.map((a) => ({
      accountId: a.id,
      label: a.label,
      provider: a.provider,
      fiveHour: a.fiveHour,
      weekly: a.weekly,
    })),
  };
  usageCache.set(range, out);
  return out;
}

// ---------------------------------------------------------------------------
// events stream (websocket stand-in)
// ---------------------------------------------------------------------------

export function recentEvents(n: number): RequestEvent[] {
  return eventHistory.slice(0, n);
}

export function streamEvents(handler: EventHandler): () => void {
  handlers.add(handler);
  if (!emitting) {
    emitting = true;
    setTimeout(emitLoop, 600);
  }
  return () => {
    handlers.delete(handler);
  };
}

// ---------------------------------------------------------------------------
// routing
// ---------------------------------------------------------------------------

export async function getRouting(): Promise<Routing> {
  await wait();
  return structuredClone(routing);
}

export async function saveRouting(next: Routing): Promise<Routing> {
  await wait(360);
  routing = structuredClone(next);
  return structuredClone(routing);
}

// ---------------------------------------------------------------------------
// keys
// ---------------------------------------------------------------------------

export async function listKeys(): Promise<ApiKey[]> {
  await wait();
  return keys.map((k) => ({ ...k }));
}

export async function createKey(input: {
  name: string;
  rpm: number | null;
  requestsPerDay: number | null;
}): Promise<CreatedKey> {
  await wait(420);
  const prefix = `hk_${hex(4)}`;
  const created: CreatedKey = {
    id: `key-${hex(6)}`,
    name: input.name.trim() || "unnamed",
    prefix,
    secret: `${prefix}${hex(20)}`,
    createdAt: iso(0),
    lastUsedAt: null,
    limits: { rpm: input.rpm, requestsPerDay: input.requestsPerDay },
    status: "active",
  };
  keys.unshift(created);
  return { ...created };
}

export async function revokeKey(id: string): Promise<void> {
  await wait();
  const k = keys.find((x) => x.id === id);
  if (k) {
    k.status = "revoked";
    k.lastUsedAt = k.lastUsedAt ?? iso(0);
  }
}

// ---------------------------------------------------------------------------
// settings
// ---------------------------------------------------------------------------

export async function getSettings(): Promise<Settings> {
  await wait();
  return structuredClone(settings);
}

export async function saveSettings(next: Settings): Promise<Settings> {
  await wait(380);
  settings = structuredClone(next);
  return structuredClone(settings);
}
