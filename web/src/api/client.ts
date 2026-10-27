/**
 * The panel's API client — the ONE file to swap when the Go backend lands.
 *
 * Every method here delegates to the mock (./mock.ts). To go real, replace
 * each body with a fetch against the same path shown in the comment, e.g.
 *
 *   summary: () => get("/summary"),
 *
 * keeping the signatures and ./types.ts shapes untouched. `streamEvents`
 * becomes a WebSocket to /api/admin/events/stream.
 */
import * as mock from "./mock";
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

/**
 * When the real backend lands, each method becomes a fetch against the same
 * path shown in the comment, e.g.
 *
 *   async summary(): Promise<Summary> {
 *     const res = await fetch("/api/admin/summary", { credentials: "include" });
 *     if (!res.ok) throw new Error(`${res.status}`);
 *     return res.json();
 *   }
 */

export const api = {
  auth: {
    /** POST /api/admin/auth/login {password} — sets session cookie. */
    login: (password: string) => mock.login(password),
    /** POST /api/admin/auth/logout. */
    logout: () => mock.logout(),
    isAuthed: () => mock.isAuthed(),
    /** POST /api/admin/auth/password {current, next}. */
    changePassword: (current: string, next: string) => mock.changePassword(current, next),
  },

  /** GET /api/admin/summary */
  summary: (): Promise<Summary> => mock.summary(),

  accounts: {
    /** GET /api/admin/accounts */
    list: (): Promise<Account[]> => mock.listAccounts(),
    /** POST /api/admin/accounts/{id}/pause */
    pause: (id: string) => mock.pauseAccount(id),
    /** POST /api/admin/accounts/{id}/resume */
    resume: (id: string) => mock.resumeAccount(id),
    /** DELETE /api/admin/accounts/{id} */
    remove: (id: string) => mock.removeAccount(id),
    /** POST /api/admin/accounts/login/start {provider} */
    loginStart: (provider: Provider): Promise<DeviceLogin> => mock.loginStart(provider),
    /** POST /api/admin/accounts/login/poll {deviceCode} */
    loginPoll: (deviceCode: string): Promise<LoginPoll> => mock.loginPoll(deviceCode),
  },

  /** GET /api/admin/usage?range=24h|7d|30d */
  usage: (range: UsageRange): Promise<Usage> => mock.usage(range),

  events: {
    /** GET /api/admin/events/recent?n=48 — backlog for the live feed. */
    recent: (n: number): RequestEvent[] => mock.recentEvents(n),
    /**
     * WebSocket /api/admin/events/stream. Returns an unsubscribe fn.
     * The mock emits synthetic events every ~0.9-2.6s.
     */
    stream: (handler: (e: RequestEvent) => void): (() => void) =>
      mock.streamEvents(handler),
  },

  routing: {
    /** GET /api/admin/routing */
    get: (): Promise<Routing> => mock.getRouting(),
    /** PUT /api/admin/routing */
    save: (next: Routing): Promise<Routing> => mock.saveRouting(next),
  },

  keys: {
    /** GET /api/admin/keys */
    list: (): Promise<ApiKey[]> => mock.listKeys(),
    /** POST /api/admin/keys {name, limits{rpm, requestsPerDay}} */
    create: (input: {
      name: string;
      rpm: number | null;
      requestsPerDay: number | null;
    }): Promise<CreatedKey> => mock.createKey(input),
    /** DELETE /api/admin/keys/{id} */
    revoke: (id: string) => mock.revokeKey(id),
  },

  settings: {
    /** GET /api/admin/settings */
    get: (): Promise<Settings> => mock.getSettings(),
    /** PUT /api/admin/settings */
    save: (next: Settings): Promise<Settings> => mock.saveSettings(next),
  },
};

export type Api = typeof api;
