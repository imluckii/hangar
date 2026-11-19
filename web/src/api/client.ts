/**
 * One fetch layer for the whole panel. Errors carry the engine's message;
 * a 401 dispatches `hangar:unauthed` so the shell can gate the UI.
 */
import type {
  Account,
  ApiKey,
  AuthStatus,
  Environment,
  ModelInfo,
  RequestEvent,
  QuotaHistory,
  Routing,
  Settings,
  Summary,
  UsageReply,
} from "./types";
import type { Bucket } from "../lib/ranges";

export class ApiError extends Error {
  status: number;
  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

async function req<T>(path: string, init?: RequestInit): Promise<T> {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 20_000);
  try {
    const res = await fetch(path, {
      signal: controller.signal,
      ...init,
      headers: { "Content-Type": "application/json", ...init?.headers },
    });
    if (!res.ok) {
      let message = res.statusText;
      try {
        const body = await res.json();
        message = body?.error?.message ?? message;
      } catch {
        /* keep statusText */
      }
      if (res.status === 401) window.dispatchEvent(new CustomEvent("hangar:unauthed"));
      throw new ApiError(res.status, message);
    }
    if (res.status === 204) return undefined as T;
    return (await res.json()) as T;
  } finally {
    clearTimeout(timer);
  }
}

const get = <T,>(path: string) => req<T>(path);
const post = <T,>(path: string, body?: unknown) =>
  req<T>(path, { method: "POST", body: body === undefined ? undefined : JSON.stringify(body) });
const put = <T,>(path: string, body: unknown) =>
  req<T>(path, { method: "PUT", body: JSON.stringify(body) });
const del = <T,>(path: string) => req<T>(path, { method: "DELETE" });

export interface UsageQuery {
  from: Date;
  to: Date;
  bucket: Bucket;
  group_by?: "none" | "provider" | "model" | "key" | "account";
}

export const api = {
  authStatus: () => get<AuthStatus>("/api/admin/auth/status"),
  login: (password: string) => post("/api/admin/login", { password }),
  logout: () => post("/api/admin/logout"),
  setPassword: (current: string, next: string) => post("/api/admin/password", { current, next }),
  setPasswordFirst: (password: string) => post("/api/admin/password", { password }),

  usage: (q: UsageQuery) =>
    get<UsageReply>(
      `/api/admin/usage?from=${Math.floor(q.from.getTime() / 1000)}&to=${Math.floor(q.to.getTime() / 1000)}&bucket=${q.bucket}` +
        (q.group_by ? `&group_by=${q.group_by}` : ""),
    ),

  summary: () => get<Summary>("/api/admin/summary"),
  accounts: () => get<{ accounts: Account[] }>("/api/admin/accounts").then((r) => r.accounts),
  pauseAccount: (id: string) => post(`/api/admin/accounts/${encodeURIComponent(id)}/pause`),
  resumeAccount: (id: string) => post(`/api/admin/accounts/${encodeURIComponent(id)}/resume`),
  deleteAccount: (id: string) => del(`/api/admin/accounts/${encodeURIComponent(id)}`),
  deviceLoginStart: (provider: string, label?: string) =>
    post<{ device_code: string; user_code?: string; verification_url?: string; interval_sec?: number }>(
      "/api/admin/accounts/login/start",
      { provider, label },
    ),
  deviceLoginPoll: (deviceCode: string) =>
    post<{ status: string; account?: Account }>("/api/admin/accounts/login/poll", {
      device_code: deviceCode,
    }),
  deviceLoginCancel: (deviceCode: string) =>
    post("/api/admin/accounts/login/cancel", { device_code: deviceCode }),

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

  models: () => get<{ models: ModelInfo[] }>("/api/admin/models").then((r) => r.models),
  /** Full-set replace of the hidden list (qualified "provider/model" ids). */
  setModelsHidden: (hidden: string[]) =>
    put("/api/admin/models/visibility", { hidden }),

  routing: () => get<Routing>("/api/admin/routing"),
  updateRouting: (r: Routing) =>
    put<Routing>("/api/admin/routing", {
      strategy: r.strategy,
      session_affinity: r.session_affinity,
      affinity_ttl: r.affinity_ttl,
      model_providers: r.model_providers,
      failover: r.failover,
    }),

  settings: () => get<Settings>("/api/admin/settings"),
  updateAuth: (auth_mode: string, regenerate_secret: boolean) =>
    post<{ auth: { auth_mode: string; gateway_secret?: string } }>("/api/admin/settings/auth", {
      auth_mode,
      regenerate_secret,
    }),

  quotaHistory: (window: "6h" | "24h" | "7d") =>
    get<QuotaHistory>(`/api/admin/quota-history?window=${window}`),

  eventsRecent: (limit = 60) =>
    get<{ events: RequestEvent[] }>(`/api/admin/events/recent?limit=${limit}`).then((r) => r.events),

  /** Live feed — returns a closer. */
  subscribeEvents(cb: (e: RequestEvent) => void, onState?: (s: "open" | "closed") => void): () => void {
    const es = new EventSource("/api/admin/events/stream");
    es.onopen = () => onState?.("open");
    es.onerror = () => onState?.("closed");
    es.onmessage = (m) => {
      try {
        cb(JSON.parse(m.data) as RequestEvent);
      } catch {
        /* heartbeat line */
      }
    };
    return () => es.close();
  },
};
