/**
 * The panel's API client — real fetch calls against the engine's admin API
 * (same origin, session cookie). Every page flows through this file only.
 *
 * Conventions:
 * - errors carry the backend's message ({"error":{"message":...}} shape)
 * - a 401 anywhere dispatches `hangar:unauthed` so the app routes to /login
 * - the live feed is SSE (the engine streams text/event-stream)
 */
import type {
  Account,
  AccountState,
  ApiKey,
  AuthStatus,
  DeviceLogin,
  Environment,
  LimitWindow,
  LoginPoll,
  MintedEnrollToken,
  ModelsState,
  Provider,
  QuotaHistory,
  QuotaRange,
  RateLimits,
  RequestEvent,
  Routing,
  Settings,
  Summary,
  Usage,
  UsageRange,
} from "./types";

/** Thrown for any non-2xx reply; `status` lets callers special-case 401. */
export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

const unauthedEvent = "hangar:unauthed";

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 20_000);
  try {
    const res = await fetch(path, {
      signal: controller.signal,
      ...init,
      credentials: "include",
      headers: {
        ...(init?.body ? { "Content-Type": "application/json" } : {}),
        ...init?.headers,
      },
    });
    if (!res.ok) {
      let message = `The request failed (${res.status}). Try again.`;
      try {
        const body = (await res.json()) as { error?: { message?: string } };
        if (body?.error?.message) message = body.error.message;
      } catch {
        /* non-JSON error body: keep the status */
      }
      // Password verification is a form error; the admin session is still valid.
      if (
        res.status === 401 &&
        !(
          path === "/api/admin/password" &&
          message === "current password is wrong"
        )
      ) {
        window.dispatchEvent(new Event(unauthedEvent));
      }
      throw new ApiError(res.status, message);
    }
    if (res.status === 204) return undefined as T;
    const ct = res.headers.get("Content-Type") ?? "";
    if (!ct.includes("application/json"))
      throw new ApiError(
        res.status,
        "The server returned an unexpected response. Retry the request.",
      );
    return (await res.json()) as T;
  } catch (error) {
    if (error instanceof ApiError) throw error;
    throw new ApiError(
      0,
      controller.signal.aborted
        ? "The request timed out. Check the connection and try again."
        : "Couldn’t reach the panel API. Check the connection and try again.",
    );
  } finally {
    clearTimeout(timer);
  }
}

const get = <T>(path: string): Promise<T> => req<T>(path);
const post = <T>(path: string, body?: unknown): Promise<T> =>
  req<T>(path, {
    method: "POST",
    body: body === undefined ? undefined : JSON.stringify(body),
  });
const put = <T>(path: string, body: unknown): Promise<T> =>
  req<T>(path, { method: "PUT", body: JSON.stringify(body) });
const patch = <T>(path: string, body: unknown): Promise<T> =>
  req<T>(path, { method: "PATCH", body: JSON.stringify(body) });
const del = <T>(path: string): Promise<T> => req<T>(path, { method: "DELETE" });

/** True for the zero timestamps Go's omitempty cannot hide. */
const isZeroTs = (ts: string | undefined | null): boolean =>
  typeof ts !== "string" || !ts || ts.startsWith("0001-");

// ---------------------------------------------------------------------------
// raw backend shapes (snake_case) + mappers to ./types.ts
// ---------------------------------------------------------------------------

interface RawLimitWindow {
  percent_used: number;
  window_seconds: number;
  resets_in_seconds: number;
}

interface RawRateLimits {
  primary?: RawLimitWindow;
  secondary?: RawLimitWindow;
  captured_at: string;
}

function mapLimits(raw: RawRateLimits | undefined): RateLimits | null {
  if (!raw) return null;
  const win = (w?: RawLimitWindow): LimitWindow | null =>
    w
      ? {
          percentUsed: w.percent_used,
          windowSeconds: w.window_seconds,
          resetsInSeconds: w.resets_in_seconds,
        }
      : null;
  const primary = win(raw.primary);
  const secondary = win(raw.secondary);
  if (!primary && !secondary) return null;
  return { primary, secondary, capturedAt: raw.captured_at };
}

interface RawAccount {
  id: string;
  provider: Provider;
  label: string;
  state: AccountState;
  reason?: string;
  cooldown_until?: string;
  email?: string;
  plan?: string;
  auth_file: string;
  requests_24h: number;
  tokens_in_24h: number;
  tokens_out_24h: number;
  last_refresh?: string;
  last_seen?: string;
  limits?: RawRateLimits;
}

function mapAccount(a: RawAccount): Account {
  return {
    id: a.id,
    provider: a.provider,
    label: a.label,
    state: a.state,
    reason: a.reason,
    cooldownUntil: isZeroTs(a.cooldown_until) ? null : a.cooldown_until!,
    email: a.email,
    plan: a.plan,
    authFile: a.auth_file,
    requests24h: a.requests_24h,
    tokensIn24h: a.tokens_in_24h,
    tokensOut24h: a.tokens_out_24h,
    lastRefreshAt: isZeroTs(a.last_refresh) ? null : a.last_refresh!,
    lastSeenAt: isZeroTs(a.last_seen) ? null : a.last_seen!,
    limits: mapLimits(a.limits),
  };
}

interface RawEvent {
  time: string;
  account_id: string;
  provider: Provider;
  model: string;
  key_name?: string;
  face: string;
  stream: boolean;
  status: number;
  latency_ms: number;
  input_tokens: number;
  output_tokens: number;
  error_kind?: string;
}

function mapEvent(e: RawEvent): RequestEvent {
  return {
    id: JSON.stringify(e),
    ts: e.time,
    accountId: e.account_id,
    provider: e.provider,
    model: e.model,
    endpoint: `/v1/${e.face}`,
    keyName: e.key_name || null,
    tokensIn: e.input_tokens,
    tokensOut: e.output_tokens,
    latencyMs: e.latency_ms,
    status: e.status,
    stream: e.stream,
    errorKind: e.error_kind,
  };
}

/** Go duration string ("1h30m0s") -> whole minutes. */
function durToMin(d: string): number {
  const h = /(\d+)h/.exec(d);
  const m = /(\d+)m/.exec(d);
  const s = /(\d+)s/.exec(d);
  return (
    (h ? Number(h[1]) * 60 : 0) +
    (m ? Number(m[1]) : 0) +
    (s ? Number(s[1]) / 60 : 0)
  );
}

/** Whole minutes -> a Go-parseable duration string. */
function minToDur(min: number): string {
  const h = Math.floor(min / 60);
  const m = min % 60;
  if (h === 0) return `${m}m`;
  return m === 0 ? `${h}h` : `${h}h${m}m`;
}

interface RawRouting {
  strategy: string;
  session_affinity: boolean;
  affinity_ttl: string;
  model_providers?: Record<string, string>;
  failover: {
    max_attempts: number;
    cooldown: string;
    transient_statuses: number[];
  };
}

function mapRouting(r: RawRouting): Routing {
  return {
    strategy: r.strategy === "round-robin" ? "round-robin" : "fill-first",
    sessionAffinity: r.session_affinity,
    affinityTtlMin: durToMin(r.affinity_ttl),
    affinityTtlRaw: r.affinity_ttl,
    modelProviders: r.model_providers ?? {},
    failover: {
      maxAttempts: Math.max(1, r.failover.max_attempts),
      cooldownMin: durToMin(r.failover.cooldown),
      cooldownRaw: r.failover.cooldown,
      transientStatuses: r.failover.transient_statuses ?? [],
    },
  };
}

interface RawKey {
  name: string;
  key_hash: string;
  disabled: boolean;
  rpm?: number;
  accounts?: string[];
  last_used?: string;
  created?: string;
}

function mapKey(k: RawKey): ApiKey {
  return {
    name: k.name,
    keyHash: k.key_hash,
    disabled: k.disabled,
    rpm: k.rpm ?? 0,
    accounts: k.accounts ?? [],
    lastUsedAt: isZeroTs(k.last_used) ? null : k.last_used!,
    createdAt: isZeroTs(k.created) ? null : k.created!,
  };
}

interface RawAggRow {
  bucket: string;
  group?: string;
  requests: number;
  errors: number;
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
}

const RANGE_CFG: Record<UsageRange, { window: string; bucket: string }> = {
  "24h": { window: "24h", bucket: "hour" },
  "7d": { window: "168h", bucket: "hour" },
  "30d": { window: "720h", bucket: "day" },
};

// ---------------------------------------------------------------------------
// the client
// ---------------------------------------------------------------------------

/** Raw backend shape of the admin-auth settings section. */
interface RawAuthSettings {
  auth_mode: "password" | "gateway";
  gateway_secret?: string;
  has_secret?: boolean;
}

function mapAuthSettings(a: RawAuthSettings): Settings["auth"] {
  return {
    authMode: a.auth_mode === "gateway" ? "gateway" : "password",
    gatewaySecret: a.gateway_secret ?? "",
    hasSecret: a.has_secret ?? false,
  };
}

interface RawModelsState {
  models: Array<{
    provider: string;
    id: string;
    visible: boolean;
    display_name?: string;
    context_window?: number;
    reasoning_levels?: string[];
  }>;
  unknown_hidden?: string[];
}

function mapModels(r: RawModelsState): ModelsState {
  return {
    models: (r.models ?? []).map((m) => ({
      provider: m.provider,
      id: m.id,
      visible: m.visible,
      displayName: m.display_name,
      contextWindow: m.context_window,
      reasoningLevels: m.reasoning_levels,
    })),
    unknownHidden: r.unknown_hidden ?? [],
  };
}

export const api = {
  auth: {
    /** GET /api/admin/auth/status — the panel's very first call. */
    status: (): Promise<AuthStatus> =>
      get<{
        password_set: boolean;
        auth_mode?: "password" | "gateway";
        authed: boolean;
        version: string;
      }>("/api/admin/auth/status").then((s) => ({
        passwordSet: s.password_set,
        authMode: s.auth_mode === "gateway" ? "gateway" : "password",
        authed: s.authed,
        version: s.version,
      })),
    /** POST /api/admin/login {password} — sets the session cookie. */
    login: (password: string): Promise<void> =>
      post("/api/admin/login", { password }),
    /** POST /api/admin/logout. */
    logout: (): Promise<void> => post("/api/admin/logout"),
    /** POST /api/admin/password {password} — first-run bootstrap only. */
    setPassword: (password: string): Promise<void> =>
      post("/api/admin/password", { password }),
    /** POST /api/admin/password {current, next} — rotation (authed). */
    changePassword: (current: string, next: string): Promise<void> =>
      post("/api/admin/password", { current, next }),
  },

  /** GET /api/admin/summary */
  summary: (): Promise<Summary> =>
    get<{
      pool: {
        strategy: string;
        total_accounts: number;
        active_accounts: number;
        paused_accounts: number;
        cooldown_accounts: number;
        error_accounts: number;
        active_affinities: number;
      };
      keys: { total: number; enabled: number };
      requests_per_minute: number;
      window_5m: {
        requests: number;
        errors: number;
        error_rate: number;
      } | null;
      rpm_series?: Array<{ t: string; requests: number; errors: number }>;
      today?: {
        requests: number;
        errors: number;
        tokens_in: number;
        tokens_out: number;
        cached: number;
      };
      uptime_seconds: number;
      active_sessions: number;
    }>("/api/admin/summary").then((s) => ({
      pool: {
        strategy: s.pool.strategy,
        totalAccounts: s.pool.total_accounts,
        activeAccounts: s.pool.active_accounts,
        pausedAccounts: s.pool.paused_accounts,
        cooldownAccounts: s.pool.cooldown_accounts,
        errorAccounts: s.pool.error_accounts,
        activeAffinities: s.pool.active_affinities,
      },
      keys: s.keys,
      requestsPerMinute: s.requests_per_minute,
      window5m: s.window_5m
        ? {
            requests: s.window_5m.requests,
            errors: s.window_5m.errors,
            errorRate: s.window_5m.error_rate,
          }
        : null,
      rpmSeries: s.rpm_series ?? [],
      today: s.today
        ? {
            requests: s.today.requests,
            errors: s.today.errors,
            tokensIn: s.today.tokens_in,
            tokensOut: s.today.tokens_out,
            cached: s.today.cached,
          }
        : undefined,
      uptimeSeconds: s.uptime_seconds,
      activeSessions: s.active_sessions,
    })),

  accounts: {
    /** GET /api/admin/accounts */
    list: (): Promise<Account[]> =>
      get<{ accounts: RawAccount[] }>("/api/admin/accounts").then((r) =>
        (r.accounts ?? []).map(mapAccount),
      ),
    /** POST /api/admin/accounts/{id}/pause */
    pause: (id: string): Promise<void> =>
      post(`/api/admin/accounts/${encodeURIComponent(id)}/pause`),
    /** POST /api/admin/accounts/{id}/resume */
    resume: (id: string): Promise<void> =>
      post(`/api/admin/accounts/${encodeURIComponent(id)}/resume`),
    /** DELETE /api/admin/accounts/{id} — the auth file stays on disk. */
    remove: (id: string): Promise<void> =>
      del(`/api/admin/accounts/${encodeURIComponent(id)}`),
    /** POST /api/admin/accounts/login/start {provider}. */
    loginStart: (provider: Provider, label?: string): Promise<DeviceLogin> =>
      post<{
        device_code: string;
        user_code: string;
        verification_url: string;
        expires_at: string;
        interval_sec: number;
      }>("/api/admin/accounts/login/start", { provider, label }).then((d) => ({
        deviceCode: d.device_code,
        userCode: d.user_code,
        verificationUrl: d.verification_url,
        expiresAt: d.expires_at,
        intervalSec: d.interval_sec,
      })),
    /** POST /api/admin/accounts/login/poll {device_code}. */
    loginPoll: (deviceCode: string): Promise<LoginPoll> =>
      post<LoginPoll>("/api/admin/accounts/login/poll", {
        device_code: deviceCode,
      }),
    /** POST /api/admin/accounts/login/cancel {device_code}. */
    loginCancel: (deviceCode: string): Promise<void> =>
      req("/api/admin/accounts/login/cancel", {
        method: "POST",
        body: JSON.stringify({ device_code: deviceCode }),
        keepalive: true,
      }),
  },

  /**
   * GET /api/admin/usage — the sqlite aggregates. The engine aggregates one
   * (window, bucket, group_by) combo per call, so the page shape is joined
   * here from parallel calls: time series, per-model and per-account totals.
   */
  usage: (range: UsageRange): Promise<Usage> => {
    const cfg = RANGE_CFG[range];
    const agg = (params: string): Promise<RawAggRow[]> =>
      get<{ rows: RawAggRow[] }>(`/api/admin/usage?${params}`).then(
        (r) => r.rows ?? [],
      );

    return Promise.all([
      agg(`window=${cfg.window}&bucket=${cfg.bucket}&group_by=none`),
      agg(`window=${cfg.window}&bucket=day&group_by=model`),
      agg(`window=${cfg.window}&bucket=day&group_by=account`),
      get<{ accounts: RawAccount[] }>("/api/admin/accounts").catch(() => ({
        accounts: [] as RawAccount[],
      })),
    ]).then(([seriesRows, modelRows, accountRows, accounts]) => {
      const totals = seriesRows.reduce(
        (acc, r) => {
          acc.requests += r.requests;
          acc.errors += r.errors;
          acc.tokensIn += r.input_tokens;
          acc.tokensOut += r.output_tokens;
          acc.cached += r.cached_tokens;
          return acc;
        },
        { requests: 0, tokensIn: 0, tokensOut: 0, errors: 0, cached: 0 },
      );
      const series = seriesRows.map((r) => ({
        t: r.bucket,
        requests: r.requests,
        errors: r.errors,
        tokens: r.input_tokens + r.output_tokens,
      }));
      const sumBy = (rows: RawAggRow[]) => {
        const out = new Map<
          string,
          { requests: number; errors: number; in: number; out: number }
        >();
        for (const r of rows) {
          const cur = out.get(r.group ?? "") ?? {
            requests: 0,
            errors: 0,
            in: 0,
            out: 0,
          };
          cur.requests += r.requests;
          cur.errors += r.errors;
          cur.in += r.input_tokens;
          cur.out += r.output_tokens;
          out.set(r.group ?? "", cur);
        }
        return out;
      };
      const byModel = [...sumBy(modelRows).entries()]
        .map(([model, v]) => ({
          model,
          requests: v.requests,
          tokensIn: v.in,
          tokensOut: v.out,
          errors: v.errors,
        }))
        .sort((a, b) => b.requests - a.requests);
      const accountsById = new Map(
        (accounts.accounts ?? []).map((a) => [
          a.id,
          { label: a.label, provider: a.provider },
        ]),
      );
      const byAccount = [...sumBy(accountRows).entries()]
        .map(([id, v]) => ({
          accountId: id,
          label: accountsById.get(id)?.label ?? id,
          provider: accountsById.get(id)?.provider ?? "codex",
          requests: v.requests,
          tokens: v.in + v.out,
        }))
        .sort((a, b) => b.requests - a.requests);
      return { range, totals, series, byModel, byAccount };
    });
  },

  /** GET /api/admin/quota-history?window= — pooled remaining series. */
  quotaHistory: (range: QuotaRange): Promise<QuotaHistory> =>
    get<{
      window: string;
      series?: Array<{
        ts: string;
        remaining_pct: number;
        total_pct: number;
        drain_per_hour?: number;
      }>;
      accounts?: Array<{
        account_id: string;
        ts: string;
        primary_used: number;
        primary_resets_s: number;
        secondary_used: number;
        secondary_resets_s: number;
      }>;
      pooled: {
        remaining_pct: number;
        total_pct: number;
        accounts: number;
        drain_per_hour: number;
      };
      pooled_weekly: {
        remaining_pct: number;
        total_pct: number;
        accounts: number;
        drain_per_hour: number;
      };
    }>(`/api/admin/quota-history?window=${range}`).then((r) => ({
      range,
      series: (r.series ?? []).map((p) => ({
        t: p.ts,
        remainingPct: p.remaining_pct,
        totalPct: p.total_pct,
        drainPerHour: p.drain_per_hour ?? null,
      })),
      accounts: (r.accounts ?? []).map((a) => ({
        accountId: a.account_id,
        t: a.ts,
        primaryUsed: a.primary_used,
        primaryResetsS: a.primary_resets_s,
        secondaryUsed: a.secondary_used,
        secondaryResetsS: a.secondary_resets_s,
      })),
      pooled: {
        remainingPct: r.pooled.remaining_pct,
        totalPct: r.pooled.total_pct,
        accounts: r.pooled.accounts,
        drainPerHour: r.pooled.drain_per_hour,
      },
      pooledWeekly: {
        remainingPct: r.pooled_weekly.remaining_pct,
        totalPct: r.pooled_weekly.total_pct,
        accounts: r.pooled_weekly.accounts,
        drainPerHour: r.pooled_weekly.drain_per_hour,
      },
    })),

  events: {
    /** GET /api/admin/events/recent?limit=n — backlog for the live feed. */
    recent: (n: number): Promise<RequestEvent[]> =>
      get<{ events: RawEvent[] }>(`/api/admin/events/recent?limit=${n}`).then(
        (r) => (r.events ?? []).map(mapEvent),
      ),
    /**
     * SSE /api/admin/events/stream — one JSON usage event per message.
     * Returns an unsubscribe fn. Heartbeat comments keep proxies from
     * idling the connection; opts mirror the connection state for the UI.
     */
    stream: (
      handler: (e: RequestEvent) => void,
      opts?: { onOpen?: () => void; onError?: (closed: boolean) => void },
    ): (() => void) => {
      const es = new EventSource("/api/admin/events/stream");
      es.onopen = () => opts?.onOpen?.();
      es.onerror = () => {
        opts?.onError?.(es.readyState === EventSource.CLOSED);
        void api.auth
          .status()
          .then((s) => {
            if (!s.authed) window.dispatchEvent(new Event(unauthedEvent));
          })
          .catch(() => {});
      };
      es.onmessage = (msg) => {
        try {
          handler(mapEvent(JSON.parse(msg.data) as RawEvent));
        } catch {
          /* malformed frame: skip, the stream stays up */
        }
      };
      return () => es.close();
    },
  },

  routing: {
    /** GET /api/admin/routing */
    get: (): Promise<Routing> =>
      get<RawRouting>("/api/admin/routing").then(mapRouting),
    /** PUT /api/admin/routing — writes config.yaml (hot reload). */
    save: (next: Routing): Promise<Routing> =>
      put<RawRouting>("/api/admin/routing", {
        strategy: next.strategy,
        session_affinity: next.sessionAffinity,
        affinity_ttl: next.affinityTtlRaw ?? minToDur(next.affinityTtlMin),
        model_providers: next.modelProviders,
        failover: {
          max_attempts: next.failover.maxAttempts,
          cooldown:
            next.failover.cooldownRaw ?? minToDur(next.failover.cooldownMin),
          transient_statuses: next.failover.transientStatuses,
        },
      }).then(mapRouting),
  },

  models: {
    /** GET /api/admin/models — every catalog row with visibility state. */
    list: (): Promise<ModelsState> =>
      get<RawModelsState>("/api/admin/models").then(mapModels),
    /**
     * PUT /api/admin/models/visibility — full-set replace of the hidden
     * list (qualified "provider/model" ids; what the page shows is what
     * it sends). Writes config.yaml, applies right away.
     */
    save: (hidden: string[]): Promise<ModelsState> =>
      put<RawModelsState>("/api/admin/models/visibility", { hidden }).then(
        mapModels,
      ),
  },

  keys: {
    /** GET /api/admin/keys */
    list: (): Promise<ApiKey[]> =>
      get<{ keys: RawKey[] }>("/api/admin/keys").then((r) =>
        (r.keys ?? []).map(mapKey),
      ),
    /** POST /api/admin/keys {name, rpm} — the raw key is shown exactly once. */
    create: (input: {
      name: string;
      rpm: number | null;
    }): Promise<{ key: ApiKey; raw: string }> =>
      post<{ key: RawKey; raw: string }>("/api/admin/keys", {
        name: input.name,
        rpm: input.rpm ?? 0,
      }).then((r) => ({ key: mapKey(r.key), raw: r.raw })),
    /** PATCH /api/admin/keys/{name} {disabled}. */
    setDisabled: (name: string, disabled: boolean): Promise<void> =>
      patch(`/api/admin/keys/${encodeURIComponent(name)}`, { disabled }),
    /** DELETE /api/admin/keys/{name}. */
    delete: (name: string): Promise<void> =>
      del(`/api/admin/keys/${encodeURIComponent(name)}`),
  },

  environments: {
    /** GET /api/admin/environments — machines joined with key usage. */
    list: (): Promise<Environment[]> =>
      get<{
        environments: Array<{
          id: number;
          name: string;
          key_name: string;
          mode: string;
          last_seen_at: string;
          client_version: string;
          platform: string;
          created_at: string;
          requests: number;
          last_request_at?: string;
          key_disabled: boolean;
        }>;
      }>("/api/admin/environments").then((r) =>
        (r.environments ?? []).map((e) => ({
          id: e.id,
          name: e.name,
          keyName: e.key_name,
          mode: e.mode,
          lastSeenAt: isZeroTs(e.last_seen_at) ? null : e.last_seen_at,
          clientVersion: e.client_version,
          platform: e.platform,
          createdAt: e.created_at,
          requests: e.requests,
          lastRequestAt: isZeroTs(e.last_request_at ?? undefined)
            ? null
            : e.last_request_at!,
          keyDisabled: e.key_disabled,
        })),
      ),
    /** POST /api/admin/enroll-tokens {name} — raw token shown exactly once. */
    createToken: (name: string): Promise<MintedEnrollToken> =>
      post<{ id: number; name: string; token: string; expires_at: string }>(
        "/api/admin/enroll-tokens",
        { name },
      ).then((t) => ({
        id: t.id,
        name: t.name,
        token: t.token,
        expiresAt: t.expires_at,
      })),
    /** DELETE /api/admin/environments/{id} — revokes the key, live. */
    revoke: (id: number): Promise<void> => del(`/api/admin/environments/${id}`),
  },

  settings: {
    /** GET /api/admin/settings */
    get: (): Promise<Settings> =>
      get<{
        bind: { host: string; port: number };
        auth?: RawAuthSettings;
        config_yaml: string;
        first_run: boolean;
      }>("/api/admin/settings").then((s) => ({
        bind: s.bind,
        auth: mapAuthSettings(s.auth ?? { auth_mode: "password" }),
        configYaml: s.config_yaml,
        firstRun: s.first_run,
      })),
    /** PUT /api/admin/settings — bind and/or raw config.yaml (validated). */
    save: (next: {
      bind?: Settings["bind"];
      configYaml?: string;
    }): Promise<Settings> =>
      put<{
        bind: { host: string; port: number };
        auth?: RawAuthSettings;
        config_yaml: string;
        first_run: boolean;
      }>("/api/admin/settings", {
        bind: next.bind,
        config_yaml: next.configYaml,
      }).then((s) => ({
        bind: s.bind,
        auth: mapAuthSettings(s.auth ?? { auth_mode: "password" }),
        configYaml: s.config_yaml,
        firstRun: s.first_run,
      })),
    /**
     * POST /api/admin/settings/auth — flip auth_mode. Flipping to gateway
     * mints a fresh secret; `regenerate` rotates it in place; flipping back
     * to password clears it. The reply carries the settings snapshot with
     * the new secret in auth.gatewaySecret.
     */
    setAuthMode: (
      mode: "password" | "gateway",
      regenerate = false,
    ): Promise<Settings> =>
      post<{
        bind: { host: string; port: number };
        auth?: RawAuthSettings;
        config_yaml: string;
        first_run: boolean;
      }>("/api/admin/settings/auth", {
        auth_mode: mode,
        regenerate_secret: regenerate,
      }).then((s) => ({
        bind: s.bind,
        auth: mapAuthSettings(s.auth ?? { auth_mode: mode }),
        configYaml: s.config_yaml,
        firstRun: s.first_run,
      })),
  },
};

export type Api = typeof api;

/**
 * Drops the app to the login screen without a round-trip (used after an
 * explicit logout from page-level UI). Same channel 401s use.
 */
export function forceUnauthed(): void {
  window.dispatchEvent(new Event(unauthedEvent));
}

/** Subscribe to session loss (any 401). Returns an unsubscribe fn. */
export function onUnauthed(cb: () => void): () => void {
  const handler = () => cb();
  window.addEventListener(unauthedEvent, handler);
  return () => window.removeEventListener(unauthedEvent, handler);
}
