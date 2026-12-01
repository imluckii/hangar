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
  /** The environment that owns this key; absent for a client key. */
  environment?: string;
}

/** POST /api/admin/enroll-tokens — `token` is the plaintext enroll token,
 *  shown once; the engine keeps only its hash. */
export interface EnrollToken {
  id: number;
  name: string;
  token: string;
  expires_at: string;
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
  /** The fill-first order by account id, as dragged in the panel. Accounts
   *  it does not name follow in name order. */
  account_order?: string[];
  failover: {
    max_attempts: number;
    cooldown: string;
    transient_statuses: number[];
    hold_throttle: { enabled: boolean; max_wait: string };
  };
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
  /** The snapshot config_yaml was rendered from. Send it back with a save;
   *  the engine refuses (409) a draft older than the live file instead of
   *  letting it drop whatever landed since. */
  config_rev: string;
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

/* ---------- insights read model: GET /api/admin/insights?window=24h|7d|30d|all ---------- */

/** One model's performance story in the window. Latency and TTFT
 *  percentiles come from successful requests only; the context fields stay
 *  absent when the catalog has no size for the model. */
export interface ModelInsight {
  provider: string;
  model: string;
  requests: number;
  errors: number;
  input_tokens: number;
  output_tokens: number;
  latency_p50_ms: number;
  latency_p95_ms: number;
  ttft_p50_ms: number;
  ttft_p95_ms: number;
  output_tokens_per_sec: number;
  context_window?: number;
  context_fill_pct?: number;
  context_fill_max_pct?: number;
}

export interface SessionInsight {
  session: string;
  key_name?: string;
  environment?: string;
  requests: number;
  input_tokens: number;
  output_tokens: number;
  first_ts: string;
  last_ts: string;
  span_seconds: number;
}

export interface EnvironmentInsight {
  key_name?: string;
  environment?: string;
  sessions: number;
  requests: number;
  input_tokens: number;
  output_tokens: number;
  first_ts: string;
  last_ts: string;
  span_seconds: number;
}

export interface ClientVersionInsight {
  version?: string;
  requests: number;
  input_tokens: number;
  output_tokens: number;
  first_seen: string;
  last_seen: string;
}

export interface ClientInsight {
  client: string;
  requests: number;
  versions: ClientVersionInsight[];
}

/** One model's streaming quality in the window. Only streamed requests
 *  with a measurable gap count (`streams`): a single-token reply has no gap
 *  and no throughput. A stall is a gap over two seconds. */
export interface StreamInsight {
  provider: string;
  model: string;
  streams: number;
  /** Streams that stalled at least once. */
  stall_requests: number;
  stalls: number;
  gap_p50_ms: number;
  gap_p95_ms: number;
  tps_p50: number;
}

/** One tool name under a model: real call total, and how many requests used it. */
export interface ToolCount {
  name: string;
  calls: number;
  requests: number;
}

/** One model's tool calls in the window. `tools` holds at most 20 names;
 *  `calls` still covers every call. */
export interface ToolInsight {
  provider: string;
  model: string;
  /** Requests that called at least one tool. */
  requests: number;
  calls: number;
  tools: ToolCount[];
}

/** A quota window as the pollers last saw it: observed percent used, the
 *  reset instant and length the provider reported, when the current cycle
 *  was first seen, and how many samples back it. No absolute allowance is
 *  inferred — an upstream that publishes only a percentage reports exactly
 *  that. */
export interface PlanLimitWindow {
  account_id: string;
  provider: string;
  window_key: string;
  window_label: string;
  window_seconds?: number;
  percent_used: number;
  resets_at?: string;
  since_ts: string;
  observations: number;
}

/** One completed reset-to-reset span of a window, with the traffic that
 *  landed inside it and the highest percent used seen. */
export interface PlanLimitCycle {
  account_id: string;
  provider: string;
  window_key: string;
  start_ts: string;
  end_ts: string;
  peak_percent: number;
  requests: number;
  input_tokens: number;
  output_tokens: number;
}

/** One add / remove / length / label change the pollers observed. The
 *  engine writes the kinds `window_added`, `window_removed`,
 *  `window_length_changed` and `label_changed`; `lib/insights.ts` also
 *  accepts the bare spellings. */
export interface PlanLimitEvent {
  ts: string;
  account_id: string;
  provider: string;
  window_key: string;
  kind: string;
  old_value?: string;
  new_value?: string;
}

/** Always the quota retention horizon (30 days), whatever the window. */
export interface PlanLimits {
  windows: PlanLimitWindow[];
  /** Newest cycle first. */
  cycles: PlanLimitCycle[];
  /** Newest first; the engine keeps the latest 50. */
  events: PlanLimitEvent[];
}

export interface InsightsReply {
  window: string;
  /** RFC3339; empty on `window=all`. */
  from: string;
  to: string;
  /** unix ms of the oldest retained request, 0 = empty store */
  data_start: number;
  models: ModelInsight[];
  sessions: SessionInsight[];
  session_count: number;
  sessions_truncated?: boolean;
  environments: EnvironmentInsight[];
  clients: ClientInsight[];
  streams: StreamInsight[];
  tools: ToolInsight[];
  plan_limits: PlanLimits;
}

/* ---------- quota forecast: GET /api/admin/forecast[?account=<id>] ---------- */

/** One account's projection for one polled quota window, fitted over the
 *  last 48 hours and restarted at the most recent reset. */
export interface ForecastWindow {
  account_id: string;
  provider: string;
  window_key: string;
  window_label: string;
  window_seconds?: number;
  percent_used: number;
  resets_at?: string;
  /** Rise in percent-used per hour over the current cycle. */
  slope_per_hour: number;
  /** Absent when the slope is flat, or when the window resets first
   *  (`resets_before_full`). Zero once the window is at its cap. */
  hours_to_full?: number;
  projected_full_at?: string;
  /** The projection lands after resets_at: this cycle ends before it
   *  drains, so no depletion time is reported. */
  resets_before_full?: boolean;
  confidence: "high" | "low";
  /** Samples backing the fit. */
  samples: number;
  since_ts: string;
  /** Newest observation behind the projection — a stale snapshot shows. */
  last_seen_ts: string;
}

export interface ForecastReply {
  from: string;
  to: string;
  forecast: ForecastWindow[];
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
