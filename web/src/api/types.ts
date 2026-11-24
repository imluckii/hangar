/** Wire shapes — the engine's admin API, typed. */

/**
 * One aggregate bucket row. The engine omits `group` when it is empty
 * (pre-v3 rows can lack a model or key), so readers normalize with
 * `r.group ?? ""`; the type stays a plain string to match the chart layer.
 */
export interface AggRow {
  bucket: string;
  group: string;
  requests: number;
  errors: number;
  input_tokens: number;
  output_tokens: number;
  cached_tokens: number;
  latency_ms_sum: number;
  ttft_ms_sum: number;
  /**
   * Rows in the bucket that actually reported a first token. The ttft
   * average is ttft_ms_sum / ttft_count — never / requests, which would
   * read every non-streamed row as instantaneous.
   */
  ttft_count: number;
}

export interface UsageReply {
  window: string;
  from: string;
  to: string;
  bucket: string;
  group_by: string;
  rows: AggRow[];
  /** The store's row cap cut the result short: totals are partial. */
  truncated: boolean;
  /** Oldest retained request, unix ms; 0 = empty store. */
  data_start: number;
}

export interface LimitWindow {
  percent_used: number;
  window_seconds: number;
  resets_in_seconds: number;
}

/** One normalized provider usage window (OpenCode Go reports three, Z.AI one
 *  or two, Grok one, Codex the legacy pair). resets_at is the absolute
 *  rollover when the upstream reports one. */
export interface UsageWindow {
  key: string;
  label: string;
  percent_used: number;
  window_seconds?: number;
  resets_at?: string;
  resets_in_seconds?: number;
}

/** Background usage reporter result for one account. */
export interface QuotaReport {
  provider: string;
  account_id: string;
  label?: string;
  windows: UsageWindow[];
  captured_at?: string;
  stale: boolean;
  error?: string;
  connected: boolean;
}

export interface AccountsReply {
  accounts: Account[];
  /** Polled reporters, including the optional Cursor entry (which may be
   *  present as not connected). */
  quota_reporters?: QuotaReport[];
}

export interface Account {
  id: string;
  provider: string;
  label: string;
  state: string;
  email?: string;
  plan?: string;
  last_seen?: string;
  requests_24h?: number;
  tokens_in_24h?: number;
  tokens_out_24h?: number;
  limits?: {
    primary?: LimitWindow;
    secondary?: LimitWindow;
    windows?: UsageWindow[];
    captured_at?: string;
  };
  quota?: QuotaReport;
}

export interface ApiKey {
  name: string;
  key_hash: string;
  disabled: boolean;
  last_used?: string;
  created?: string;
  accounts?: string[];
}

export interface Environment {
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
}

export interface ModelInfo {
  id: string;
  display_name: string;
  provider: string;
  visible: boolean;
  context_window?: number;
  reasoning_levels?: string[];
}

/** GET /api/admin/models and the visibility reply: the catalog plus hidden
 *  entries that no longer match any catalog row (kept so they can be
 *  un-hidden instead of lost). */
export interface ModelsReply {
  models: ModelInfo[];
  unknown_hidden: string[];
}

/**
 * PUT /api/admin/models/visibility accepts either a full replace
 * (`{hidden:[...]}`) or a merge delta (`{hide:[],show:[]}`).
 */
export type VisibilityUpdate = { hidden: string[] } | { hide: string[]; show: string[] };

export interface Routing {
  strategy: string;
  session_affinity: boolean;
  affinity_ttl: string;
  failover: { max_attempts: number; cooldown: string; transient_statuses: number[] };
  model_providers: Record<string, string>;
}

export interface Bind {
  host: string;
  port: number;
}

/** GET /api/admin/settings. `config_yaml` is the raw file with the gateway
 *  secret, password hash and consumer key hashes replaced by a mask; saving
 *  the mask back keeps the stored value. */
export interface Settings {
  bind: Bind;
  auth: { auth_mode: string; has_secret: boolean };
  /** config.yaml does not exist on disk yet */
  first_run: boolean;
  config_yaml: string;
}

/** PUT /api/admin/settings — the fresh state plus which sections need a
 *  restart before they take effect (bind, data_dir, log_level, providers,
 *  usage.retention). Hot-reloadable edits are already live. */
export interface SettingsSaveReply extends Settings {
  restart_required: boolean;
  restart_reasons?: string[];
}

/** POST /api/admin/settings/auth — the GET shape plus the new secret, which
 *  appears only on a mint/rotate reply. */
export interface AuthUpdateReply {
  bind: Bind;
  auth: { auth_mode: string; has_secret: boolean; gateway_secret?: string };
  first_run: boolean;
  config_yaml?: string;
}

export interface AuthStatus {
  password_set: boolean;
  auth_mode: "password" | "gateway";
  authed: boolean;
  version: string;
}

export interface RequestEvent {
  time: string;
  /** When the request finished (time + latency); the feed orders by this. */
  completed_at?: string;
  account_id: string;
  provider: string;
  model: string;
  key_name?: string;
  face: string;
  stream: boolean;
  status: number;
  latency_ms: number;
  ttft_ms: number;
  input_tokens: number;
  output_tokens: number;
  total_tokens: number;
  cached_tokens: number;
  reasoning_tokens?: number;
  /** Requested reasoning effort (low/medium/high/…). */
  effort?: string;
  /** Pool failover attempts; 1 (or absent) = clean. */
  attempts?: number;
  /** Affinity/session key the pool routed on. */
  session?: string;
  error_kind?: string;
  error?: string;
  /** Live-feed sequence id (SSE `id:`); absent on stored rows. */
  seq?: number;
}

/** One frame off the live feed: the server sequence and the decoded event. */
export interface StreamEvent {
  seq: number | null;
  event: RequestEvent;
}

/** `event: gap` payload — rows were lost, the backlog must be re-fetched. */
export interface StreamGap {
  reason: string;
  /** Rows lost; negative means "more than the buffer holds". */
  dropped: number;
  last_id: number;
}

export interface QuotaHistory {
  window?: string;
  accounts: {
    account_id: string;
    ts: string;
    primary_used: number;
    primary_resets_s: number;
    secondary_used: number;
    secondary_resets_s: number;
  }[];
  pooled?: { remaining_pct: number; total_pct?: number; accounts: number; drain_per_hour: number };
  pooled_weekly?: { remaining_pct: number; total_pct?: number; accounts: number; drain_per_hour: number };
  series: { ts: string; remaining_pct: number; total_pct: number; drain_per_hour?: number }[];
  /** First series point actually present (window start when the store is empty). */
  series_from?: string;
  /** The store's row cap stopped the scan early. */
  truncated?: boolean;
}

export interface Summary {
  requests_per_minute: number;
  active_sessions: number;
  keys: { enabled: number; total: number };
  pool: {
    strategy: string;
    total_accounts: number;
    active_accounts: number;
    paused_accounts: number;
    cooldown_accounts: number;
    error_accounts: number;
  };
}

/** POST /api/admin/password (bootstrap) — a session cookie rides along. */
export interface PasswordReply {
  ok: boolean;
  bootstrap?: boolean;
  authed?: boolean;
}

export interface DeviceLoginStart {
  device_code: string;
  user_code?: string;
  verification_url?: string;
  interval_sec?: number;
  expires_at?: string;
}

/** POST /api/admin/accounts/login/poll. `message` and `error` are always
 *  present so the wizard can show the provider's own text. */
export interface DeviceLoginPoll {
  status: "pending" | "complete" | "expired";
  message?: string;
  error?: string;
  account?: Account;
}
