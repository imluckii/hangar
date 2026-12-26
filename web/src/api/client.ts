/**
 * One fetch layer for the whole panel. Errors carry the engine's message;
 * a 401 dispatches `hangar:unauthed` so the shell can gate the UI — except
 * on auth endpoints, where a 401 is an answer ("wrong password"), not a
 * session drop.
 *
 * Every read takes an optional `signal`. A caller that stops caring (a view
 * change, a range change, an unmount) aborts it, and that is told apart from
 * the read's own deadline: a cancelled read rejects with an AbortError and
 * never reads as "the engine did not answer".
 */
import type {
  AccountsReply,
  ApiKey,
  AuthStatus,
  AuthUpdateReply,
  CustomProviderCreate,
  CustomProviderCreated,
  DeviceLoginPoll,
  DeviceLoginStart,
  EnrollToken,
  Environment,
  ForecastReply,
  InsightsReply,
  ModelsReply,
  OverviewReply,
  PasswordReply,
  PlanLimitsReply,
  ProvidersReply,
  QuotaHistory,
  RequestEvent,
  Routing,
  Settings,
  SettingsSaveReply,
  StreamEvent,
  StreamGap,
  StreamsReply,
  Summary,
  ToolsReply,
  UpdateStatus,
  UsageReply,
  VisibilityUpdate,
} from "./types";
import type { Bucket, Range } from "../lib/ranges";
import { resolveWindow } from "../lib/ranges";
import { rememberAccounts } from "../lib/identity";
import { setProviderDirectory } from "../lib/palette";

export class ApiError extends Error {
  status: number;
  /** The engine's own error type when it sent one: `invalid_request_error`,
   *  `conflict_error`, `upstream_error`, `server_error`. */
  type: string | undefined;
  constructor(status: number, message: string, type?: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.type = type;
  }
}

/** The request was stopped by its caller, not by the engine or a deadline. */
export const isCancelled = (err: unknown): boolean => err instanceof Error && err.name === "AbortError";

/** The engine's own budget; a slow aggregation over a month overruns it. */
export const DEFAULT_TIMEOUT_MS = 20_000;
/** Usage aggregation scans the store — give it room, not three times. */
export const USAGE_TIMEOUT_MS = 60_000;

/** Options every read accepts. */
export interface RequestOptions {
  /** The caller's cancellation: aborting it rejects the read with an
   *  AbortError (`isCancelled`), which no view should report as a failure. */
  signal?: AbortSignal | null;
  /** This read's own deadline, in place of the default. */
  timeoutMs?: number;
}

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

/** The engine's error as its JSON body carries it. */
interface EngineError {
  message: string;
  /** `invalid_request_error`, `conflict_error`, `upstream_error`,
   *  `server_error`: what kind of refusal it was. */
  type?: string;
}

/** The server sends JSON errors, but a gateway 502 is text/plain and a CF
 *  error page is HTML; both must still produce a readable toast. */
async function engineError(res: Response): Promise<EngineError> {
  const fallback = res.statusText || `HTTP ${res.status}`;
  let text = "";
  try {
    text = await res.text();
  } catch {
    return { message: fallback };
  }
  if (!text.trim()) return { message: fallback };
  try {
    const body = JSON.parse(text) as {
      error?: { message?: string; type?: string } | string;
      message?: string;
    };
    const nested = typeof body?.error === "object" ? body.error : undefined;
    const flat = typeof body?.error === "string" ? body.error : undefined;
    const m = nested?.message ?? flat ?? (typeof body?.message === "string" ? body.message : undefined);
    if (m) return { message: m, type: nested?.type };
  } catch {
    /* not JSON — plain text or an HTML error page */
  }
  if (/^\s*</.test(text)) return { message: fallback };
  return { message: text.trim().slice(0, 300) || fallback };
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

/** A read's two reasons to stop, as one signal: the caller's own and the
 *  deadline. Whichever fires first aborts the fetch. */
function composeSignals(caller: AbortSignal | null | undefined, own: AbortSignal): AbortSignal {
  if (!caller) return own;
  if (typeof AbortSignal.any === "function") return AbortSignal.any([caller, own]);
  const link = new AbortController();
  const forward = (from: AbortSignal) => link.abort(from.reason);
  for (const source of [caller, own]) {
    if (source.aborted) forward(source);
    else source.addEventListener("abort", () => forward(source), { once: true });
  }
  return link.signal;
}

/** The caller's cancellation as an error: its own reason when it gave one. */
function cancelled(caller: AbortSignal): Error {
  const reason: unknown = caller.reason;
  if (reason instanceof Error) return reason;
  try {
    return new DOMException("The request was cancelled", "AbortError");
  } catch {
    const err = new Error("The request was cancelled");
    err.name = "AbortError";
    return err;
  }
}

interface Send {
  method?: string;
  body?: string;
  signal?: AbortSignal | null;
  timeoutMs?: number;
  localDays?: boolean;
  /** A secondary read: its 401 must not sign the shell out on its own, and
   *  it starts no other reads. */
  quiet?: boolean;
}

const isSectionRead = (path: string): boolean =>
  path.startsWith("/api/admin/usage?") ||
  path.startsWith("/api/admin/insights?") ||
  path.startsWith("/api/admin/insights/");

/** A successful read of the panel's own data (anything under /api/admin
 *  but the auth probes and the directory itself) makes sure the provider
 *  directory is fresh. */
function shouldWarm(path: string, send: Send): boolean {
  return !send.quiet && (send.method ?? "GET") === "GET" && path.startsWith("/api/admin/") && !path.startsWith("/api/admin/auth/");
}

async function req<T>(path: string, send: Send = {}): Promise<T> {
  const timeoutMs = send.timeoutMs ?? DEFAULT_TIMEOUT_MS;
  const caller = send.signal ?? null;
  const deadline = new AbortController();
  const timer = setTimeout(() => deadline.abort(), timeoutMs);
  const signal = composeSignals(caller, deadline.signal);
  try {
    const res = await fetch(path, {
      method: send.method ?? "GET",
      body: send.body,
      signal,
      headers: { "Content-Type": "application/json" },
    });
    if (!res.ok) {
      const { message, type } = await engineError(res);
      if (res.status === 401 && !send.quiet && !isAuthEndpoint(path)) dispatchUnauthed(path);
      throw new ApiError(res.status, message, type);
    }
    if (shouldWarm(path, send)) warmProviders();
    if (res.status === 204) return undefined as T;
    if (isSectionRead(path)) {
      const bytes = await res.arrayBuffer();
      try {
        return (await parseAnalytics(bytes, Boolean(send.localDays))) as T;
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
    // the caller's own stop is never the engine's fault: it reads as an
    // AbortError, not as a read that timed out
    if (caller?.aborted) throw cancelled(caller);
    if (deadline.signal.aborted || (err instanceof Error && err.name === "AbortError")) {
      throw new ApiError(0, `engine did not answer in ${Math.round(timeoutMs / 1000)}s`);
    }
    throw err;
  } finally {
    clearTimeout(timer);
  }
}

/* ---------- the provider directory ---------- */

const DIRECTORY_TTL_MS = 60_000;
/** The last directory read: whether it has settled and how, when it settled,
 *  and what it settled to. */
let directoryState: { at: number; settled: boolean; ok: boolean; promise: Promise<ProvidersReply> } | null = null;

function readProviders(): Promise<ProvidersReply> {
  let settle = (_ok: boolean) => {};
  const promise = req<ProvidersReply>("/api/admin/providers", { quiet: true }).then(
    (reply) => {
      settle(true);
      setProviderDirectory(reply?.providers);
      return reply;
    },
    (err: unknown) => {
      settle(false);
      throw err;
    },
  );
  const record = { at: Date.now(), settled: false, ok: false, promise };
  settle = (ok: boolean) => {
    record.settled = true;
    record.ok = ok;
    record.at = Date.now();
  };
  directoryState = record;
  return promise;
}

/**
 * The engine's directory feeds the one provider table every screen reads its
 * names from. Any successful admin GET makes sure it is fresh, at most once a
 * minute whether it succeeded or failed: a view that never asks for it (a
 * chart legend, the live feed) still shows the names the engine reports. A
 * failed read never reaches the shell as a failure of its own; the fallback
 * names stand until one lands.
 */
function warmProviders(): void {
  if (directoryState?.settled && Date.now() - directoryState.at < DIRECTORY_TTL_MS) return;
  if (directoryState && !directoryState.settled) return; // already on its way
  void readProviders().catch(() => {
    /* the fallback names stand until a read lands */
  });
}

/** The directory for a caller that asked for it: the read in flight, or a
 *  success less than a minute old. A failure is never handed back twice, so
 *  a retry is always a real read. */
function providers(fresh: boolean): Promise<ProvidersReply> {
  const state = directoryState;
  if (state && (!state.settled || (!fresh && state.ok && Date.now() - state.at < DIRECTORY_TTL_MS))) return state.promise;
  return readProviders();
}

const get = <T,>(path: string, opts?: RequestOptions) =>
  req<T>(path, { signal: opts?.signal, timeoutMs: opts?.timeoutMs });
const post = <T,>(path: string, body?: unknown, opts?: RequestOptions) =>
  req<T>(path, { method: "POST", body: body === undefined ? undefined : JSON.stringify(body), signal: opts?.signal, timeoutMs: opts?.timeoutMs });
const put = <T,>(path: string, body: unknown, opts?: RequestOptions) =>
  req<T>(path, { method: "PUT", body: JSON.stringify(body), signal: opts?.signal, timeoutMs: opts?.timeoutMs });
const del = <T,>(path: string, opts?: RequestOptions) => req<T>(path, { method: "DELETE", signal: opts?.signal, timeoutMs: opts?.timeoutMs });

export interface UsageQuery {
  from?: Date;
  to?: Date;
  bucket?: Bucket;
  group_by?: "none" | "provider" | "model" | "key" | "account";
  /** Shorthand range: "24h" | "30d" | "8w". Wins over from/to. */
  window?: string;
  /** Combine UTC-hour rows by browser-local date before returning them. */
  localDays?: boolean;
  /** The caller's cancellation. */
  signal?: AbortSignal;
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
 *
 * The sequence is a transport cursor only. Rows are identified by the
 * `event_id` the engine puts on every event (see RequestEvent).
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
    if (id !== null) event.seq = id; // transport cursor, not the row's identity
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

/* ---------- the Insights section reads ---------- */

/** A section read over one of the engine's presets. The wire default is 7d,
 *  so the panel always says which it wants. */
export type SectionWindow = "24h" | "7d" | "30d";

/** A section read over an explicit span, inside the last 30×24h: RFC3339
 *  timestamps or integer unix seconds, from inclusive and to exclusive. */
export interface SectionBounds {
  from: string | number;
  to: string | number;
}

export type SectionQuery = { window: SectionWindow } | SectionBounds;

/** `window=24h` alone, or `from` and `to` together: exactly one of the two
 *  shapes the section routes accept. Anything else is refused (400). */
function sectionPath(base: string, q: SectionQuery): string {
  const p = new URLSearchParams();
  if ("window" in q) {
    p.set("window", q.window);
  } else {
    p.set("from", String(q.from));
    p.set("to", String(q.to));
  }
  return `${base}?${p.toString()}`;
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
    return req<UsageReply>(`/api/admin/usage?${p.toString()}`, {
      timeoutMs: USAGE_TIMEOUT_MS,
      localDays: q.localDays,
      signal: q.signal,
    });
  },

  summary: () => get<Summary>("/api/admin/summary"),

  /** The pool's accounts. Their labels and provider names also refresh the
   *  panel's account and provider tables as they arrive. */
  accounts: (opts?: RequestOptions) =>
    get<AccountsReply>("/api/admin/accounts", opts).then((r) => {
      rememberAccounts(r?.accounts);
      return r;
    }),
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
  /** Paste-key providers: the engine validates the key against the
   *  provider's catalog and registers the account. Which providers take a
   *  key is the directory's say (`api.providers`). */
  accountKey: (provider: string, label: string, key: string) =>
    post<DeviceLoginPoll>("/api/admin/accounts/key", { provider, label, key }),
  /** Starts a browser sign-in flow targeting an existing account to refresh
   *  its credentials in place. Polling and cancelling share `deviceLoginPoll`
   *  and `deviceLoginCancel`. */
  reauthDeviceStart: (id: string) =>
    post<DeviceLoginStart>(`/api/admin/accounts/${encodeURIComponent(id)}/reauth/start`),
  /** Validates and replaces the stored API key for an existing account. */
  reauthAccountKey: (id: string, key: string) =>
    post<DeviceLoginPoll>(`/api/admin/accounts/${encodeURIComponent(id)}/reauth/key`, { key }),

  /** The provider directory: every provider the engine knows, with its
   *  display name, how its accounts are added and whether it is serving.
   *  Shared: callers inside a minute of a success get the one read. */
  providers: (opts?: { fresh?: boolean }) => providers(Boolean(opts?.fresh)),
  /** A provider and its first account, in one config transaction. The key
   *  goes up once and is never returned; a refusal names what to change. */
  createCustomProvider: (body: CustomProviderCreate, opts?: RequestOptions) =>
    post<CustomProviderCreated>("/api/admin/providers/custom", body, opts),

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
   *  drop the drag order, so every caller sends it back, together with the
   *  `rev` the document was read at (the engine refuses a stale one with 409). */
  updateRouting: (r: Routing) =>
    put<Routing>("/api/admin/routing", {
      ...(r.rev === undefined ? {} : { rev: r.rev }),
      strategy: r.strategy,
      session_affinity: r.session_affinity,
      affinity_ttl: r.affinity_ttl,
      ...(r.earliest_limit_reset === undefined ? {} : { earliest_limit_reset: r.earliest_limit_reset }),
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

  /** The engine's release check and Update button. Quiet: the 401 a
   *  restart costs would otherwise sign the shell out while the page is
   *  waiting for that very restart to end. */
  updateStatus: (opts?: RequestOptions) =>
    req<UpdateStatus>("/api/admin/update", { signal: opts?.signal, timeoutMs: opts?.timeoutMs, quiet: true }),

  /** Ask for an update to the newest release. The 202 carries the request's
   *  id; the engine then restarts, and GET /api/admin/update reports the
   *  outcome under that id. */
  requestUpdate: () => req<{ ok: true; id: string; state: "requested"; to: string }>("/api/admin/update", { method: "POST" }),

  /** Turn the release check on or off (updates.check). */
  setUpdateCheck: (check: boolean) =>
    req<{ check: boolean }>("/api/admin/update/settings", { method: "PUT", body: JSON.stringify({ check }) }),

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
   *  /api/admin route protects it.
   *
   *  The compatibility read, kept for callers outside the panel. The panel's
   *  Insights page reads the sections below instead. */
  insights: (range: Range, now = new Date()) => {
    const p = new URLSearchParams();
    if (range.kind === "preset" && range.id === "all") {
      p.set("window", "all");
    } else {
      const win = resolveWindow(range, now);
      p.set("from", String(Math.floor(win.from.getTime() / 1000)));
      p.set("to", String(Math.floor(win.to.getTime() / 1000)));
    }
    return get<InsightsReply>(`/api/admin/insights?${p.toString()}`, { timeoutMs: USAGE_TIMEOUT_MS });
  },

  /** Per-model requests, tokens, error classes and timing. */
  insightsOverview: (q: SectionQuery, opts?: RequestOptions) =>
    get<OverviewReply>(sectionPath("/api/admin/insights/overview", q), opts),
  /** Per-model pauses and output speed. */
  insightsStreams: (q: SectionQuery, opts?: RequestOptions) =>
    get<StreamsReply>(sectionPath("/api/admin/insights/streams", q), opts),
  /** Tool calls, ranked. */
  insightsTools: (q: SectionQuery, opts?: RequestOptions) =>
    get<ToolsReply>(sectionPath("/api/admin/insights/tools", q), opts),
  /** Quota windows, cycles and changes: always the last 30 days, whatever
   *  the traffic range is. Takes no parameters. */
  planLimits: (opts?: RequestOptions) => get<PlanLimitsReply>("/api/admin/insights/plan-limits", opts),

  /** Quota burn projection for every polled window; `account` narrows it. */
  forecast: (account?: string, opts?: RequestOptions) =>
    get<ForecastReply>(
      account ? `/api/admin/forecast?account=${encodeURIComponent(account)}` : "/api/admin/forecast",
      opts,
    ),

  eventsRecent: (limit = 60) =>
    get<{ events: RequestEvent[] }>(`/api/admin/events/recent?limit=${limit}`).then((r) => r.events),

  /**
   * Live feed — returns a closer. The callback gets each request with the
   * server sequence attached; rows are told apart by the `event_id` the
   * engine puts on each. `lastEventId` is reachable through openEventStream.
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
