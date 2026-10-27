/**
 * Admin API shapes for the Hangar panel.
 *
 * These are the exact payloads the panel expects from `/api/admin/*`.
 * The mock client (mock.ts) produces fixtures with these shapes; the real
 * Go backend must match them field-for-field. See web/README.md.
 */

export type Provider = "codex" | "claude" | "gemini";

export type AccountStatus = "up" | "paused" | "cooldown" | "error";

export interface QuotaWindow {
  /** Percent of the window consumed, 0-100. */
  usedPct: number;
  /** ISO timestamp when the window resets. */
  resetsAt: string;
}

export interface Account {
  id: string;
  label: string;
  provider: Provider;
  plan: string;
  email: string;
  status: AccountStatus;
  /** Routing weight, 0-100. */
  weight: number;
  fiveHour: QuotaWindow;
  weekly: QuotaWindow;
  tokensToday: { in: number; out: number };
  requests24h: number;
  /** Last successful OAuth token refresh. */
  lastRefreshAt: string;
  lastUsedAt: string | null;
  /** Present while status === "cooldown". */
  cooldownUntil: string | null;
}

/** Step 2 of the device-flow wizard: what to show the user. */
export interface DeviceLogin {
  deviceCode: string;
  userCode: string;
  verificationUrl: string;
  expiresAt: string;
  /** Seconds the client should wait between polls. */
  intervalSec: number;
}

export type LoginPoll =
  | { status: "pending"; message?: string }
  | { status: "complete"; account: Account }
  | { status: "expired" };

export interface Summary {
  requestsPerMinute: number;
  requestsToday: number;
  /** Percent of requests that returned >= 400 in the last hour. */
  errorRatePct: number;
  uptimeSeconds: number;
  accounts: {
    up: number;
    paused: number;
    cooldown: number;
    error: number;
    total: number;
  };
  tokensToday: { in: number; out: number };
  activeSessions: number;
  /** Last 60 minutes, one point per minute. */
  rpmSeries: Array<{ t: string; rpm: number; errors: number }>;
}

export type UsageRange = "24h" | "7d" | "30d";

export interface UsageTotals {
  requests: number;
  tokensIn: number;
  tokensOut: number;
  errors: number;
  avgLatencyMs: number;
}

export interface UsageBucket {
  t: string;
  requests: number;
  tokens: number;
  errors: number;
}

export interface ModelUsage {
  model: string;
  requests: number;
  tokensIn: number;
  tokensOut: number;
  avgLatencyMs: number;
  errorPct: number;
}

export interface AccountUsage {
  accountId: string;
  label: string;
  provider: Provider;
  requests: number;
  tokens: number;
}

export interface Usage {
  range: UsageRange;
  totals: UsageTotals;
  series: UsageBucket[];
  byModel: ModelUsage[];
  byAccount: AccountUsage[];
  windows: Array<{
    accountId: string;
    label: string;
    provider: Provider;
    fiveHour: QuotaWindow;
    weekly: QuotaWindow;
  }>;
}

export interface RequestEvent {
  id: string;
  ts: string;
  accountId: string;
  accountLabel: string;
  provider: Provider;
  model: string;
  endpoint: string;
  tokensIn: number;
  tokensOut: number;
  latencyMs: number;
  /** HTTP status: 200, 429, 500... */
  status: number;
  stream: boolean;
  keyPrefix: string;
}

export type RoutingStrategy = "fill-first" | "round-robin" | "weighted";

export interface Routing {
  strategy: RoutingStrategy;
  /** accountId -> weight 0-100. */
  weights: Record<string, number>;
  failover: {
    /** Status codes (as strings) plus "empty-stream" that trigger failover. */
    retryOn: string[];
    maxRetries: number;
    cooldownMinutes: number;
    /** On quota errors: rebind to another account instead of failing. */
    rebindOnQuota: boolean;
  };
  affinity: {
    enabled: boolean;
    ttlMinutes: number;
    key: "auto" | "session-header" | "prompt-cache-key";
  };
}

export interface ApiKey {
  id: string;
  name: string;
  /** Shown prefix, e.g. "hk_c7a2" — the secret exists only at creation. */
  prefix: string;
  createdAt: string;
  lastUsedAt: string | null;
  limits: {
    rpm: number | null;
    requestsPerDay: number | null;
  };
  status: "active" | "revoked";
}

/** Returned exactly once at creation. */
export interface CreatedKey extends ApiKey {
  secret: string;
}

export interface Settings {
  bind: { host: string; port: number };
  configYaml: string;
}
