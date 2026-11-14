/**
 * Admin API shapes — these mirror the Go handlers field-for-field
 * (snake_case, as the engine emits them). See internal/server/admin.go and
 * internal/server/panel.go.
 */

export type Provider = "codex" | "claude" | "grok" | "opencode-go" | "zai";

export type AccountState = "active" | "paused" | "cooldown" | "error";

/** One upstream usage-limit window (e.g. the 5h rolling window). */
export interface LimitWindow {
  percentUsed: number;
  /** Window length in seconds; 0 when the header was absent. */
  windowSeconds: number;
  resetsInSeconds: number;
}

/**
 * Latest usage windows for an account, captured in-memory on the engine
 * from upstream response headers. Refreshes on the account's next request;
 * starts clean on restart.
 */
export interface RateLimits {
  /** The ~5h rolling window. */
  primary: LimitWindow | null;
  /** The weekly window. */
  secondary: LimitWindow | null;
  /** When the engine read these headers (ISO). */
  capturedAt: string;
}

/** One fleet card: pool state + auth-file identity + 24h burn. */
export interface Account {
  id: string;
  provider: Provider;
  label: string;
  state: AccountState;
  /** Set unless state is "active". */
  reason?: string;
  /** ISO timestamp while state === "cooldown". */
  cooldownUntil: string | null;
  email?: string;
  plan?: string;
  authFile: string;
  requests24h: number;
  tokensIn24h: number;
  tokensOut24h: number;
  lastRefreshAt: string | null;
  /** Time of the account's last served request (ISO), from the usage db. */
  lastSeenAt: string | null;
  limits: RateLimits | null;
}

/** GET /api/admin/auth/status — drives the panel boot flow. */
export interface AuthStatus {
  /** False on first run: the login screen becomes "set your password". */
  passwordSet: boolean;
  /** "gateway" = login disabled, the auth-gateway fronts the panel. */
  authMode: "password" | "gateway";
  authed: boolean;
  version: string;
}

/** GET /api/admin/summary — dashboard + topbar pulse. */
export interface Summary {
  pool: {
    strategy: string;
    totalAccounts: number;
    activeAccounts: number;
    pausedAccounts: number;
    cooldownAccounts: number;
    errorAccounts: number;
    activeAffinities: number;
  };
  keys: { total: number; enabled: number };
  requestsPerMinute: number;
  window5m: { requests: number; errors: number; errorRate: number } | null;
  /** Zero-filled, one point per minute. */
  rpmSeries: Array<{ t: string; requests: number; errors: number }>;
  today?: {
    requests: number;
    errors: number;
    tokensIn: number;
    tokensOut: number;
    cached: number;
  };
  uptimeSeconds: number;
  /** Live session affinities (pinned conversations). */
  activeSessions: number;
}

export type UsageRange = "24h" | "7d" | "30d";

/** Chart windows for the quota history (the engine clamps others). */
export type QuotaRange = "6h" | "24h" | "7d";

/** One folded point of the pooled remaining series. */
export interface QuotaPoint {
  t: string;
  /** Σ(100 − used) over reporting accounts at t, in percent. */
  remainingPct: number;
  totalPct: number;
  /** Drop between consecutive points, % per hour; null on the first. */
  drainPerHour: number | null;
}

/** Latest persisted snapshot for one account. */
export interface QuotaAccount {
  accountId: string;
  t: string;
  /** -1 = window absent on that capture. */
  primaryUsed: number;
  primaryResetsS: number;
  secondaryUsed: number;
  secondaryResetsS: number;
}

/** Pooled remaining summary. Accounts without the window are excluded. */
export interface QuotaPooled {
  remainingPct: number;
  totalPct: number;
  accounts: number;
  drainPerHour: number;
}

/** GET /api/admin/quota-history — the dashboard quota story in one call. */
export interface QuotaHistory {
  range: QuotaRange;
  series: QuotaPoint[];
  accounts: QuotaAccount[];
  pooled: QuotaPooled;
  pooledWeekly: QuotaPooled;
}

export interface UsageTotals {
  requests: number;
  tokensIn: number;
  tokensOut: number;
  errors: number;
  /** Prompt-cache hits inside tokensIn. */
  cached: number;
}

export interface UsageBucket {
  t: string;
  requests: number;
  errors: number;
  tokens: number;
}

export interface ModelUsage {
  model: string;
  requests: number;
  tokensIn: number;
  tokensOut: number;
  errors: number;
}

export interface AccountUsage {
  accountId: string;
  label: string;
  provider: Provider | null;
  requests: number;
  tokens: number;
}

/** Assembled client-side from the sqlite aggregates (see client.ts). */
export interface Usage {
  range: UsageRange;
  totals: UsageTotals;
  series: UsageBucket[];
  byModel: ModelUsage[];
  byAccount: AccountUsage[];
}

/** One served request, from the live stream / recent backlog. */
export interface RequestEvent {
  id: string;
  ts: string;
  accountId: string;
  provider: Provider;
  model: string;
  /** API face that served it, e.g. "chat/completions". */
  endpoint: string;
  keyName: string | null;
  tokensIn: number;
  tokensOut: number;
  latencyMs: number;
  status: number;
  stream: boolean;
  errorKind?: string;
}

export type RoutingStrategy = "fill-first" | "round-robin";

/** GET/PUT /api/admin/routing — exactly config.yaml's routing block. */
export interface Routing {
  strategy: RoutingStrategy;
  sessionAffinity: boolean;
  /** Whole minutes; serialized as a Go duration on save. */
  affinityTtlMin: number;
  affinityTtlRaw?: string;
  modelProviders?: Record<string, string>;
  failover: {
    /** Total attempts per request, >= 1. */
    maxAttempts: number;
    /** Cooldown after quota/auth errors, in whole minutes. */
    cooldownMin: number;
    cooldownRaw?: string;
    /** Upstream statuses that fail over per request without cooldown. */
    transientStatuses: number[];
  };
}

/** GET /api/admin/models — one catalog row per serving provider. */
export interface ModelRow {
  displayName?: string;
  contextWindow?: number;
  reasoningLevels?: string[];
  /** Owning provider; an id served twice appears once per provider. */
  provider: string;
  id: string;
  /** False when the model is hidden (unlisted, requests rejected). */
  visible: boolean;
}

/** Hidden entries that match no current catalog row (the catalog rotates). */
export interface ModelsState {
  models: ModelRow[];
  unknownHidden: string[];
}

/** GET /api/admin/keys — consumer keys (hash only; the raw exists once). */
export interface ApiKey {
  name: string;
  /** sha256 hex of the raw key — safe to display truncated. */
  keyHash: string;
  disabled: boolean;
  /** 0 = unlimited. */
  rpm: number;
  accounts: string[];
  lastUsedAt: string | null;
  createdAt: string | null;
}

/** One enrolled connect machine (GET /api/admin/environments). */
export interface Environment {
  id: number;
  name: string;
  /** Consumer key backing this machine (env-<name>); revoked = no access. */
  keyName: string;
  mode: string;
  lastSeenAt: string | null;
  clientVersion: string;
  platform: string;
  createdAt: string;
  /** Lifetime request count attributed to this environment's key. */
  requests: number;
  lastRequestAt: string | null;
  /** True when the key exists but is switched off. */
  keyDisabled: boolean;
}

/** POST /api/admin/enroll-tokens — the raw token is shown exactly once. */
export interface MintedEnrollToken {
  id: number;
  name: string;
  token: string;
  expiresAt: string;
}

export interface Settings {
  bind: { host: string; port: number };
  /** Admin auth: gateway mode disables login (X-Hangar-Trust instead). */
  auth: {
    authMode: "password" | "gateway";
    gatewaySecret: string;
    hasSecret: boolean;
  };
  configYaml: string;
  /** config.yaml does not exist on disk yet (true first run). */
  firstRun: boolean;
}

/** POST /api/admin/accounts/login/start. */
export interface DeviceLogin {
  deviceCode: string;
  userCode: string;
  verificationUrl: string;
  expiresAt: string;
  intervalSec: number;
}

export type LoginPoll =
  | { status: "pending"; message?: string }
  | {
      status: "complete";
      account: {
        id: string;
        provider: Provider;
        label: string;
        email?: string;
        plan?: string;
      };
    }
  | { status: "expired"; error?: string };
