/**
 * One fetch layer for the whole panel. Errors carry the engine's message;
 * a 401 dispatches `hangar:unauthed` so the shell can gate the UI — except
 * on auth endpoints, where a 401 is an answer ("wrong password"), not a
 * session drop.
 */
import type {
  AccountsReply,
  ApiKey,
  AuthStatus,
  AuthUpdateReply,
  DeviceLoginPoll,
  DeviceLoginStart,
  EnrollToken,
  Environment,
  ForecastReply,
  InsightsReply,
  ModelsReply,
  PasswordReply,
  QuotaHistory,
  RequestEvent,
  Routing,
  Settings,
  SettingsSaveReply,
  StreamEvent,
  StreamGap,
  Summary,
  UsageReply,
  VisibilityUpdate,
} from "./types";
import type { Bucket, Range } from "../lib/ranges";
import { resolveWindow } from "../lib/ranges";

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

/** The engine's own budget; a slow aggregation over a month overruns it. */
export const DEFAULT_TIMEOUT_MS = 20_000;
/** Usage aggregation scans the store — give it room, not three times. */
export const USAGE_TIMEOUT_MS = 60_000;

/**
 * Endpoints whose 401 is part of the conversation. A wrong current password
 * or a wrong login must not tear the shell down; the form shows the error.
 */
const AUTH_ENDPOINTS = [
  "/api/admin/login",
  "/api/admin/logout",
  "/api/admin/password",
  "/api/admin/settings/auth",
];

function isAuthEndpoint(path: string): boolean {
  const p = path.split("?")[0];
  return AUTH_ENDPOINTS.some((a) => p === a || p.startsWith(a + "/"));
}

/** Several parallel calls fail at once on an expired session; one event is enough. */
const UNAUTHED_DEDUPE_MS = 250;
let lastUnauthedAt = 0;

function dispatchUnauthed(path: string): void {
  const now = Date.now();
  if (now - lastUnauthedAt < UNAUTHED_DEDUPE_MS) return;
  lastUnauthedAt = now;
  window.dispatchEvent(new CustomEvent("hangar:unauthed", { detail: { path } }));
}

/** The server sends JSON errors, but a gateway 502 is text/plain and a CF
 *  error page is HTML; both must still produce a readable toast. */
async function errorMessage(res: Response): Promise<string> {
  const fallback = res.statusText || `HTTP ${res.status}`;
  let text = "";
  try {
    text = await res.text();
  } catch {
    return fallback;
  }
  if (!text.trim()) return fallback;
  try {
    const body = JSON.parse(text) as {
      error?: { message?: string } | string;
      message?: string;
    };
    const nested = typeof body?.error === "object" ? body.error?.message : undefined;
    const flat = typeof body?.error === "string" ? body.error : undefined;
    const m = nested ?? flat ?? (typeof body?.message === "string" ? body.message : undefined);
    if (m) return m;
  } catch {
    /* not JSON — plain text or an HTML error page */
  }
  if (/^\s*</.test(text)) return fallback;
  return text.trim().slice(0, 300) || fallback;
}

// Analytics replies can be several megabytes. Transfer the encoded bytes
// and parse them on a worker; smaller replies avoid the worker round trip.
let parseWorker: Worker | undefined;
let parseId = 0;
const pendingParses = new Map<number, (reply: { data?: unknown; error?: boolean }) => void>();

function parseAnalytics(bytes: ArrayBuffer, localDays: boolean): Promise<unknown> {
  if ((!localDays && bytes.byteLength < 96 * 1024) || typeof Worker === "undefined") {
    const text = new TextDecoder().decode(bytes);
    return Promise.resolve(text.trim() ? JSON.parse(text) : undefined);
  }
  if (!parseWorker) {
    parseWorker = new Worker(new URL("../lib/analytics.worker.ts", import.meta.url), { type: "module" });
    parseWorker.onmessage = ({ data }) => pendingParses.get(data.id)?.(data);
    parseWorker.onerror = () => {
      parseWorker?.terminate();
      parseWorker = undefined;
      for (const complete of pendingParses.values()) complete({ error: true });
    };
  }
  const worker = parseWorker;
  const id = ++parseId;
  return new Promise((resolve, reject) => {
    pendingParses.set(id, (reply) => {
      pendingParses.delete(id);
      if (reply.error) reject(new SyntaxError("Invalid analytics reply"));
      else resolve(reply.data);
    });
    try {
      worker.postMessage({ id, bytes, localDays }, [bytes]);
    } catch (error) {
      pendingParses.delete(id);
      reject(error);
    }
  });
}

async function req<T>(path: string, init?: RequestInit, timeoutMs = DEFAULT_TIMEOUT_MS, localDays = false): Promise<T> {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  try {
    const res = await fetch(path, {
      ...init,
      signal: controller.signal,
      headers: { "Content-Type": "application/json", ...init?.headers },
    });
    if (!res.ok) {
      const message = await errorMessage(res);
      if (res.status === 401 && !isAuthEndpoint(path)) dispatchUnauthed(path);
      throw new ApiError(res.status, message);
    }
    if (res.status === 204) return undefined as T;
    const analytics = path.startsWith("/api/admin/usage?") || path.startsWith("/api/admin/insights?");
    if (analytics) {
      const bytes = await res.arrayBuffer();
      try {
        return await parseAnalytics(bytes, localDays) as T;
      } catch {
        throw new ApiError(res.status, "the engine's reply was not JSON");
      }
    }
    const text = await res.text();
    if (text.trim() === "") return undefined as T;
    try {
      return JSON.parse(text) as T;
    } catch {
      throw new ApiError(res.status, "the engine's reply was not JSON");
    }
  } catch (err) {
    if (controller.signal.aborted || (err instanceof Error && err.name === "AbortError")) {
      throw new ApiError(0, `engine did not answer in ${Math.round(timeoutMs / 1000)}s`);
    }
    throw err;
  } finally {
    clearTimeout(timer);
  }
}

const get = <T,>(path: string, timeoutMs?: number) => req<T>(path, undefined, timeoutMs);
const post = <T,>(path: string, body?: unknown) =>
  req<T>(path, { method: "POST", body: body === undefined ? undefined : JSON.stringify(body) });
const put = <T,>(path: string, body: unknown) =>
  req<T>(path, { method: "PUT", body: JSON.stringify(body) });
const del = <T,>(path: string) => req<T>(path, { method: "DELETE" });

export interface UsageQuery {
  from?: Date;
  to?: Date;
  bucket?: Bucket;
  group_by?: "none" | "provider" | "model" | "key" | "account";
  /** Shorthand range: "24h" | "30d" | "8w". Wins over from/to. */
  window?: string;
  /** Combine UTC-hour rows by browser-local date before returning them. */
  localDays?: boolean;
}

/** Auth changes broadcast to sibling tabs; a logout must not linger on
 *  another tab's live feed. */
const AUTH_CHANNEL = "hangar:auth";
export type AuthSignal = "login" | "logout";

export function broadcastAuth(signal: AuthSignal): void {
  try {
    if (typeof BroadcastChannel === "undefined") return;
    const bc = new BroadcastChannel(AUTH_CHANNEL);
    bc.postMessage(signal);
    bc.close();
  } catch {
    /* the visibilitychange recheck still covers old browsers */
  }
}

export function subscribeAuthSignal(cb: (signal: AuthSignal) => void): () => void {
  if (typeof BroadcastChannel === "undefined") return () => {};
  const bc = new BroadcastChannel(AUTH_CHANNEL);
  bc.onmessage = (m: MessageEvent) => {
    if (m.data === "login" || m.data === "logout") cb(m.data);
  };
  return () => bc.close();
}

/** A connected feed that says nothing for this long is probably stalled. */
export const STREAM_STALL_MS = 45_000;

export interface StreamHandlers {
  /** Every decoded request, with the server sequence attached as `.seq`. */
  onEvent?: (frame: StreamEvent) => void;
  onState?: (state: "open" | "closed") => void;
  /** Rows were lost (slow consumer or replay-window overrun): re-fetch the backlog. */
  onGap?: (gap: StreamGap) => void;
  onPing?: () => void;
}

export interface EventStreamHandle {
  close(): void;
  /** Sequence of the last frame seen; null before the first. */
  lastEventId(): number | null;
}

/**
 * The live feed, on the server's named events. `id:` is parsed into the
 * frame's sequence (EventSource also re-sends it as Last-Event-ID on
 * reconnect, which the server replays from its ring). Pings are real named
 * events, so silence is detectable: 45s of nothing closes the stream and
 * reports `closed` instead of pretending to be live forever.
 */
export function openEventStream(handlers: StreamHandlers): EventStreamHandle {
  const es = new EventSource("/api/admin/events/stream");
  let seq: number | null = null;
  let timer: number | undefined;

  const touch = () => {
    if (timer !== undefined) window.clearTimeout(timer);
    timer = window.setTimeout(() => {
      if (es.readyState === EventSource.CLOSED) return;
      handlers.onState?.("closed");
      es.close();
    }, STREAM_STALL_MS);
  };

  const parseID = (raw: string | undefined, fallback: number | null): number | null => {
    if (!raw) return fallback;
    const n = Number.parseInt(raw, 10);
    return Number.isFinite(n) ? n : fallback;
  };

  const emit = (raw: string, rawID: string | undefined) => {
    let event: RequestEvent;
    try {
      event = JSON.parse(raw) as RequestEvent;
    } catch {
      return;
    }
    const id = parseID(rawID, seq);
    seq = id;
    if (id !== null) event.seq = id; // canonical dedupe key for the feed
    handlers.onEvent?.({ seq: id, event });
  };

  es.onopen = () => {
    touch();
    handlers.onState?.("open");
  };
  es.onerror = () => {
    if (timer !== undefined) {
      window.clearTimeout(timer);
      timer = undefined;
    }
    // CONNECTING means the browser retries on its own; CLOSED is final.
    handlers.onState?.("closed");
    if (es.readyState === EventSource.CLOSED) es.close();
  };

  es.addEventListener("request", (m) => {
    touch();
    const msg = m as MessageEvent<string>;
    emit(msg.data, msg.lastEventId);
  });
  es.addEventListener("gap", (m) => {
    touch();
    try {
      handlers.onGap?.(JSON.parse((m as MessageEvent<string>).data) as StreamGap);
    } catch {
      handlers.onGap?.({ reason: "unknown", dropped: -1, last_id: seq ?? 0 });
    }
  });
  es.addEventListener("ping", () => {
    touch();
    handlers.onPing?.();
  });
  // Named events never reach onmessage; only a proxy that strips event
  // names lands here, and then the data is the same request payload.
  es.onmessage = (m) => {
    touch();
    emit(m.data, m.lastEventId);
  };
  touch();

  return {
    close: () => {
      if (timer !== undefined) window.clearTimeout(timer);
      es.close();
    },
    lastEventId: () => seq,
  };
}

export interface SubscribeOptions {
  onGap?: (gap: StreamGap) => void;
  onPing?: () => void;
}

export const api = {
  authStatus: () => get<AuthStatus>("/api/admin/auth/status"),
  login: (password: string) => post<{ ok?: boolean }>("/api/admin/login", { password }),
  logout: async () => {
    await post("/api/admin/logout");
    broadcastAuth("logout");
  },
  setPassword: (current: string, next: string) =>
    post<PasswordReply>("/api/admin/password", { current, next }),
  /** First run: the reply is 201 {bootstrap:true, authed:true} plus the session cookie. */
  setPasswordFirst: (password: string) =>
    post<PasswordReply>("/api/admin/password", { password }),

  usage: (q: UsageQuery) => {
    const p = new URLSearchParams();
    if (q.window) {
      p.set("window", q.window);
    } else {
      if (q.from) p.set("from", String(Math.floor(q.from.getTime() / 1000)));
      if (q.to) p.set("to", String(Math.floor(q.to.getTime() / 1000)));
    }
    if (q.bucket) p.set("bucket", q.bucket);
    if (q.group_by) p.set("group_by", q.group_by);
    return req<UsageReply>(`/api/admin/usage?${p.toString()}`, undefined, USAGE_TIMEOUT_MS, q.localDays);
  },

  summary: () => get<Summary>("/api/admin/summary"),
  accounts: () => get<AccountsReply>("/api/admin/accounts"),
  pauseAccount: (id: string) => post(`/api/admin/accounts/${encodeURIComponent(id)}/pause`),
  resumeAccount: (id: string) => post(`/api/admin/accounts/${encodeURIComponent(id)}/resume`),
  deleteAccount: (id: string) => del(`/api/admin/accounts/${encodeURIComponent(id)}`),
  /** Renames an account: its config label, the name the panel prints. */
  renameAccount: (id: string, label: string) =>
    req<{ id: string; label: string }>(`/api/admin/accounts/${encodeURIComponent(id)}`, {
      method: "PATCH",
      body: JSON.stringify({ label }),
    }),
  deviceLoginStart: (provider: string, label?: string) =>
    post<DeviceLoginStart>("/api/admin/accounts/login/start", { provider, label }),
  deviceLoginPoll: (deviceCode: string) =>
    post<DeviceLoginPoll>("/api/admin/accounts/login/poll", { device_code: deviceCode }),
  deviceLoginCancel: (deviceCode: string) =>
    post("/api/admin/accounts/login/cancel", { device_code: deviceCode }),
  /** Paste-key providers (zai, opencode-go): the engine validates the key
   *  against the provider catalog and registers the account. */
  accountKey: (provider: string, label: string, key: string) =>
    post<DeviceLoginPoll>("/api/admin/accounts/key", { provider, label, key }),

  keys: () => get<{ keys: ApiKey[] }>("/api/admin/keys").then((r) => r.keys),
  mintKey: (name: string, rpm = 0) =>
    post<{ key: ApiKey; raw: string }>("/api/admin/keys", { name, rpm }),
  revokeKey: (name: string) => del(`/api/admin/keys/${encodeURIComponent(name)}`),
  setKeyDisabled: (name: string, disabled: boolean) =>
    req(`/api/admin/keys/${encodeURIComponent(name)}`, {
      method: "PATCH",
      body: JSON.stringify({ disabled }),
    }),

  environments: () =>
    get<{ environments: Environment[] }>("/api/admin/environments").then((r) => r.environments),
  deleteEnvironment: (id: number) => del(`/api/admin/environments/${id}`),
  /** Mints a single-use enroll token for one machine; the plaintext token
   *  comes back once and the connect script spends it. */
  mintEnrollToken: (name: string) => post<EnrollToken>("/api/admin/enroll-tokens", { name }),

  /** The full catalog reply, including hidden entries the catalog lost. */
  modelsState: () => get<ModelsReply>("/api/admin/models"),
  models: () => get<ModelsReply>("/api/admin/models").then((r) => r.models),
  /** Full-set replace of the hidden list (qualified "provider/model" ids). */
  setModelsHidden: (hidden: string[]) =>
    put<ModelsReply>("/api/admin/models/visibility", { hidden }),
  /** Merge delta: hide these, show those, leave the rest untouched. */
  setModelsVisibility: (change: VisibilityUpdate) =>
    put<ModelsReply>("/api/admin/models/visibility", change),

  routing: () => get<Routing>("/api/admin/routing"),
  /** The whole routing at once: a save that leaves account_order out would
   *  drop the drag order, so every caller sends it back. */
  updateRouting: (r: Routing) =>
    put<Routing>("/api/admin/routing", {
      strategy: r.strategy,
      session_affinity: r.session_affinity,
      affinity_ttl: r.affinity_ttl,
      account_order: r.account_order ?? [],
      failover: r.failover,
    }),

  /** The GET carries config.yaml with credentials masked. */
  settings: () => get<Settings>("/api/admin/settings"),
  /** Validate + save the raw config; the reply says whether a restart is needed.
   *  `config_rev` is the revision the draft was loaded from: a draft older
   *  than the live file is refused (409) instead of overwriting it. */
  saveConfig: (config_yaml: string, config_rev?: string) =>
    put<SettingsSaveReply>("/api/admin/settings", { config_yaml, config_rev }),
  /** Mint/rotate reply carries the new secret exactly once. */
  updateAuth: (auth_mode: string, regenerate_secret: boolean, password?: string) =>
    post<AuthUpdateReply>("/api/admin/settings/auth", {
      auth_mode,
      regenerate_secret,
      ...(password ? { password } : {}),
    }),

  quotaHistory: (window: "6h" | "24h" | "7d" | "30d" | string) =>
    get<QuotaHistory>(`/api/admin/quota-history?window=${encodeURIComponent(window)}`),

  /** The analytics read model: per-model speed, streaming quality, tool
   *  calls and the plan-limit history, all scoped to one window (plan
   *  limits always cover the retention horizon). One store scan — the
   *  usage budget, not the default. The same admin guard as every other
   *  /api/admin route protects it. */
  insights: (range: Range, now = new Date()) => {
    const p = new URLSearchParams();
    if (range.kind === "preset" && range.id === "all") {
      p.set("window", "all");
    } else {
      const win = resolveWindow(range, now);
      p.set("from", String(Math.floor(win.from.getTime() / 1000)));
      p.set("to", String(Math.floor(win.to.getTime() / 1000)));
    }
    return get<InsightsReply>(`/api/admin/insights?${p.toString()}`, USAGE_TIMEOUT_MS);
  },

  /** Quota burn projection for every polled window; `account` narrows it. */
  forecast: (account?: string) =>
    get<ForecastReply>(
      account ? `/api/admin/forecast?account=${encodeURIComponent(account)}` : "/api/admin/forecast",
    ),

  eventsRecent: (limit = 60) =>
    get<{ events: RequestEvent[] }>(`/api/admin/events/recent?limit=${limit}`).then((r) => r.events),

  /**
   * Live feed — returns a closer. The callback gets each request with the
   * server sequence attached, so the feed's dedupe key survives reconnects
   * and replays. `lastEventId` is reachable through openEventStream.
   */
  subscribeEvents(
    cb: (e: RequestEvent) => void,
    onState?: (s: "open" | "closed") => void,
    opts?: SubscribeOptions,
  ): () => void {
    const handle = openEventStream({
      onEvent: (frame) => cb(frame.event),
      onState,
      onGap: opts?.onGap,
      onPing: opts?.onPing,
    });
    return handle.close;
  },
};
