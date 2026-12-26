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

/** How a provider's accounts are added: a browser device sign-in, a pasted
 *  API key, or not at all in this configuration. */
export type ProviderLogin = "device" | "key" | "disabled";
/** Whether a provider is serving: live, recorded but waiting for a
 *  restart, or off in this configuration. */
export type ProviderActivation = "active" | "restart_required" | "unavailable";
export type ProviderKind = "builtin" | "custom";

/** One row of GET /api/admin/providers — the panel's one provider
 *  directory. The picker, the account labels, the palette and the legends
 *  all read their provider name and login kind from here, never from a
 *  second list of their own. */
export interface ProviderInfo {
  id: string;
  /** The display name: the engine's for a built-in, the operator's for a
   *  custom provider. */
  label: string;
  kind: ProviderKind;
  /** `disabled` rows are listed but cannot start a login. */
  login: ProviderLogin;
  /** The API faces this provider can serve, e.g. ["chat"]. */
  faces: string[];
  activation: ProviderActivation;
}

export interface ProvidersReply {
  /** Built-ins in picker order, then custom ids sorted lexically. */
  providers: ProviderInfo[];
}

/** POST /api/admin/providers/custom: a provider and its first account in
 *  one config transaction. The key is stored, never echoed. */
export interface CustomProviderCreate {
  /** Slug: ^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$ */
  id: string;
  /** At most 80 Unicode characters. */
  label: string;
  /** The full API prefix, up to and including any version segment. */
  base_url: string;
  api_key: string;
  /** Bearer (default) or X-API-Key. */
  auth?: "bearer" | "x-api-key";
  /** Exact, case-sensitive model ids. Empty or absent: the provider's
   *  whole catalog. */
  models?: string[];
}

/** The 201 reply. `account_id` equals the provider id. */
export interface CustomProviderCreated {
  id: string;
  account_id: string;
  /** Deduplicated model ids after the allowlist was applied. */
  model_count: number;
  activation: ProviderActivation;
  restart_reasons?: string[];
}

export interface Account {
  id: string;
  provider: string;
  /** The operator's own name for the account. Editable, and never
   *  overwritten by the provider's label. */
  label: string;
  /** Pool state: active | paused | cooldown | error. Independent of
   *  `activation`: a recorded provider has a pool state before it serves. */
  state: string;
  /** Why the pool is in a non-active state (absent when active). */
  reason?: string;
  /** Cooldown failure class (`auth` | `quota`), present when `state === "cooldown"`. */
  cooldown_class?: string;
  /** RFC3339: when a cooldown ends, present when `state === "cooldown"`. */
  cooldown_until?: string;
  email?: string;
  plan?: string;
  /** RFC3339: the last request served by this account. */
  last_seen?: string;
  requests_24h?: number;
  tokens_in_24h?: number;
  tokens_out_24h?: number;
  /** The provider's display name, as the directory reports it. */
  provider_label?: string;
  provider_kind?: ProviderKind;
  /** `restart_required`: recorded, serving nothing until the engine
   *  restarts. The panel shows "Restart required" in place of the pool's
   *  not-registered error. */
  activation?: ProviderActivation;
  /** Custom providers: host, with :port when it is not the default. */
  base_host?: string;
  /** Custom providers: none (no quota is reported) or openai-headers
   *  (quota is captured passively from response headers). */
  quota_mode?: "none" | "openai-headers";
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
  /** The last heartbeat. Older clients still send one; new ones need not,
   *  so this says nothing about whether the machine is in use. */
  last_seen_at: string;
  client_version: string;
  platform: string;
  created_at: string;
  /** Every retained request this machine's key made (not a 24h figure). */
  requests: number;
  /** RFC3339: when this machine last made a request. Absent until it has. */
  last_request_at?: string;
  key_disabled: boolean;
}

export interface ModelInfo {
  id: string;
  display_name: string;
  provider: string;
  /** The provider's display name, as the directory reports it. */
  provider_label?: string;
  provider_kind?: ProviderKind;
  activation?: ProviderActivation;
  visible: boolean;
  context_window?: number;
  reasoning_levels?: string[];
  /** The catalog could not be refreshed: this row is the last good read. */
  catalog_stale?: boolean;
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
  /** The config revision this document was read at (config.Revision). Every
   *  PUT sends it back; a stale one answers 409 and the panel reloads. */
  rev?: string;
  strategy: string;
  session_affinity: boolean;
  affinity_ttl: string;
  /** A limited request reports when any account is free again, not when
   *  the failing account's own window resets. On unless config says off. */
  earliest_limit_reset?: boolean;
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
 *  secret, password hash and consumer key hashes already replaced by a mask
 *  on the server: it is readable as it arrives, and saving the mask back
 *  keeps the stored value. No credential ever leaves the engine in it. */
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

/** One attempt to update, as the root helper recorded it (or as the engine
 *  answered for one that never ran). `error` is the updater's own words. */
export interface UpdateOutcome {
  id: string;
  state: "done" | "failed";
  started_at: string;
  finished_at?: string;
  from?: string;
  to?: string;
  /** What /health answered once the run was over. */
  version?: string;
  /** A failed run put the previous binary back. */
  rolled_back?: boolean;
  error?: string;
  /** The tail of the updater's output. */
  log?: string;
}

/** GET /api/admin/update: the engine's release check, whether this install
 *  can take an update from the panel, the request in flight if one is, and
 *  the last attempt's outcome. The engine checks GitHub itself (at most one
 *  anonymous read every few hours); the panel only reads this. */
export interface UpdateStatus {
  current: string;
  /** The newest stable release, when newer than `current`; else empty. */
  latest: string;
  has_update: boolean;
  /** updates.check: the release check is on. */
  check_enabled: boolean;
  /** A read of the release list is in flight. */
  checking: boolean;
  checked_at?: string;
  /** The last check failed; `latest` is then the last good answer. */
  check_error?: string;
  /** The panel's Update button works on this install. */
  can_update: boolean;
  /** One plain sentence saying why not, when it does not. */
  cant_update?: string;
  /** A request is waiting for the helper, or the helper is running it. */
  pending: boolean;
  pending_id?: string;
  pending_state?: "requested" | "running";
  pending_to?: string;
  last: UpdateOutcome | null;
}

/** What a request ended as. Absent or empty means a row stored before
 *  outcomes were recorded (legacy); read those by status and error_kind. */
export type RequestOutcome = "ok" | "error" | "cancelled" | "rejected" | "interrupted";
/** Whether the provider's usage report was seen: `reported` (at least one
 *  token count, 0 included), `unknown` (routed, but no report: an abort, a
 *  WebSocket), `not_applicable` (refused before any account was picked). */
export type UsageState = "reported" | "unknown" | "not_applicable";

export interface RequestEvent {
  time: string;
  /** When the request finished (time + latency); the feed orders by this. */
  completed_at?: string;
  /** Hangar's id for the request, minted at entry: the same value as the
   *  client's X-Request-Id response header and the journal's line. New
   *  rows only. Safe to copy. */
  request_id?: string;
  /** The row's identity on both wires (the live feed and the recent
   *  backlog): `request_id` for new rows, `db_<requests.id>` for rows
   *  stored before ids existed. The feed's merge key: rows that share a
   *  millisecond, a model and a key never collide on it. */
  event_id?: string;
  account_id: string;
  provider: string;
  model: string;
  key_name?: string;
  face: string;
  stream: boolean;
  status: number;
  latency_ms: number;
  /** Compatibility field. New rows carry `first_token_ms` instead. */
  ttft_ms: number;
  input_tokens: number;
  output_tokens: number;
  total_tokens: number;
  cached_tokens: number;
  reasoning_tokens?: number;
  /** Requested reasoning effort (low/medium/high/…). */
  effort?: string;
  /** Compatibility field, and unreliable: a success after a failed pick
   *  read as 1. Prefer `attempt_count`. */
  attempts?: number;
  /** Executions that actually ran, a successful retry included. 0 means
   *  refused before any attempt; null means not an HTTP inference
   *  execution (a WebSocket). Absent on legacy rows. */
  attempt_count?: number | null;
  /** Milliseconds from entry to the first generated delta. Null when it
   *  was not measured (a non-stream reply, a WebSocket). */
  first_token_ms?: number | null;
  /** Milliseconds between the first and the last generated delta. Null
   *  when not measured. */
  generation_ms?: number | null;
  /** Absent or empty: a legacy row. */
  usage_state?: UsageState;
  /** Absent or empty: a legacy row. */
  outcome?: RequestOutcome;
  error_kind?: string;
  /** A fixed code (invalid_key, upstream_rejected, missing_terminal, …):
   *  the one error detail that is always safe to show and copy. */
  error_code?: string;
  /** Stable safe text from the engine's own table, or empty. Never an
   *  upstream body. */
  error?: string;
  /** Live-feed sequence id (SSE `id:`); absent on stored rows. A transport
   *  cursor only: rows are merged on `event_id`. */
  seq?: number;
}

/** One frame off the live feed: the server sequence and the decoded event. */
export interface StreamEvent {
  seq: number | null;
  event: RequestEvent;
}

/** `event: gap` payload — rows were lost, the backlog must be re-fetched.
 *  `server_restarted`: the browser's Last-Event-ID is ahead of this
 *  process, which replayed what its ring holds and moved the cursor on. */
export interface StreamGap {
  reason: "slow_consumer" | "replay_window_exceeded" | "server_restarted" | "unknown";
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

/* ---------- insights sections: the split reads ---------- */
//
// GET /api/admin/insights/overview, /streams and /tools each answer one
// windowed section; GET /api/admin/insights/plan-limits is always the last
// 30 days and takes no parameters; GET /api/admin/forecast stays the 48-hour
// projection. Each read fails on its own, so one section's 504 never takes
// another's data with it. Arrays are always arrays; a nullable field is
// present as null when it was not measured.

/** Common header of every windowed section. */
export interface WindowMeta {
  window: "24h" | "7d" | "30d" | "custom";
  /** UTC RFC3339, from inclusive and to exclusive. */
  from: string;
  to: string;
  /** When the engine computed the reply. */
  as_of: string;
  /** Earliest retained HTTP inference event, unix ms; 0 when none. */
  data_start: number;
  /** Compute time of the original (uncached) read, integer ms. */
  server_ms: number;
}

/** Request counts and token totals over the window. `requests` is all HTTP
 *  inference outcomes, local rejections included. WebSocket connections are
 *  Live's, not Insights'. */
export interface Counts {
  requests: number;
  ok_requests: number;
  errors: number;
  cancelled_requests: number;
  rejected_requests: number;
  interrupted_requests: number;
  /** A subset of `errors`: a stream that ended before its terminal marker. */
  incomplete_requests: number;
  usage_reported_requests: number;
  usage_unknown_requests: number;
  input_tokens: number;
  output_tokens: number;
  /** A subset of input_tokens. */
  cached_tokens: number;
  cancelled_input_tokens: number;
  cancelled_output_tokens: number;
  cancelled_cached_tokens: number;
  /** cached_tokens / reported input_tokens; null on a zero denominator. */
  cache_read_pct: number | null;
  /** errors / (ok + errors); null on a zero denominator. */
  error_rate_pct: number | null;
  /** Sums to `errors`; unrecognized kinds count as unknown. */
  errors_by_kind: {
    quota: number;
    auth: number;
    client: number;
    transient: number;
    stream: number;
    incomplete: number;
    unknown: number;
  };
  /** Sums to `rejected_requests`. */
  rejections_by_code: {
    invalid_key: number;
    key_rate_limited: number;
    model_hidden: number;
    model_out_of_scope: number;
    invalid_request: number;
  };
}

/** End-to-end latency and time to first token over successful HTTP
 *  inference. A percentile is approximate (bucketed, 1 ms wide under a
 *  second); null when nothing qualified. Zero is a measured value. */
export interface Speed {
  latency_samples: number;
  latency_p50_ms: number | null;
  latency_p95_ms: number | null;
  ttft_samples: number;
  ttft_p50_ms: number | null;
  ttft_p95_ms: number | null;
}

/** A window's totals: every count and both timing measures. */
export interface OverviewTotals extends Counts, Speed {}

/** One model's requests, tokens, error classes and timing in the window.
 *  An empty provider and model is traffic nobody can attribute. */
export interface OverviewModelRow extends Counts, Speed {
  /** Raw provider id as the traffic was recorded. */
  provider: string;
  model: string;
}

export interface OverviewReply extends WindowMeta {
  totals: OverviewTotals;
  /** Sorted by requests descending, at most 200 rows. Totals cover all rows. */
  models: OverviewModelRow[];
  models_truncated: boolean;
}

export interface StreamRow {
  /** Raw provider id as the traffic was recorded. */
  provider: string;
  model: string;
  /** HTTP streams in ok or error outcomes. */
  streams: number;
  /** Streams that could be measured for gaps (a gap over 0 ms, or two
   *  emissions with a measured 0 ms gap). */
  measured_streams: number;
  /** Streams with at least one pause over two seconds. */
  stall_requests: number;
  /** Every pause over two seconds, counted. */
  stalls: number;
  /** 100 * stall_requests / measured_streams; null on a zero denominator. */
  stall_rate_pct: number | null;
  /** An approximate percentile of each measured stream's largest pause:
   *  "the longest pause in 95% of measured replies". Null when unmeasured. */
  gap_max_p95_ms: number | null;
  throughput_samples: number;
  /** 1000 * sum(output tokens) / sum(generation ms) over successful streams
   *  with positive output and at least 250 ms of generation; null under 20
   *  samples. Never rank a null. */
  output_tokens_per_sec: number | null;
}

export interface StreamsReply extends WindowMeta {
  /** Sorted by stream count descending, at most 200 rows. */
  streams: StreamRow[];
  models_truncated: boolean;
}

/** One tool name: how many times it ran, and how many requests called it. */
export interface ToolRow {
  name: string;
  calls: number;
  requests: number;
}

/** One model's tool calls. `calls` covers every call; `tools` holds at most
 *  20 names (calls descending, then name). */
export interface ToolModel {
  provider: string;
  model: string;
  /** Requests that called a tool at least once. */
  requests: number;
  calls: number;
  tools: ToolRow[];
  /** A 21st distinct name exists. */
  tool_names_truncated: boolean;
}

export interface ToolsReply extends WindowMeta {
  /** Exact totals over every row, named tools or not. */
  totals: { requests: number; calls: number };
  /** Across all models before any per-model cut: at most 20 names. */
  top_tools: ToolRow[];
  tool_names_truncated: boolean;
  /** Sorted by calls descending, at most 200 rows. */
  tools: ToolModel[];
  models_truncated: boolean;
}

/** fixed: a window with a known length and reset. rolling: a moving window
 *  (the `rolling` key). unknown: neither. Only fixed windows get cycles and
 *  a projection. */
export type WindowKind = "fixed" | "rolling" | "unknown";

/** A quota window's identity: the three fields every plan row is joined on. */
export type Identity = {
  account_id: string;
  provider: string;
  window_key: string;
};

/** One quota window as the pollers last saw it. Percent is observed; no
 *  absolute allowance is inferred. Stale: the last observation is over ten
 *  minutes old. */
export interface QuotaWindow {
  account_id: string;
  provider: string;
  window_key: string;
  window_label: string;
  kind: WindowKind;
  /** Seconds; 0 when unknown. */
  window_seconds: number;
  /** 0-100. */
  percent_used: number;
  /** Null for rolling or unknown windows, or when no reset was reported. */
  resets_at: string | null;
  /** When the current cycle was first observed. */
  since_ts: string;
  last_seen_ts: string;
  observations: number;
  freshness: "current" | "stale";
}

/** One completed reset-to-reset span of a fixed window. `requests` and the
 *  token totals include the cancelled subtotals. */
export interface QuotaCycle {
  account_id: string;
  provider: string;
  window_key: string;
  /** Observed boundary instants, not inferred ones. */
  start_ts: string;
  end_ts: string;
  /** Observed; no inferred cap. */
  peak_percent: number;
  requests: number;
  input_tokens: number;
  output_tokens: number;
  cancelled_requests: number;
  cancelled_input_tokens: number;
  cancelled_output_tokens: number;
}

/** A change the pollers observed in a window's definition. Length changes
 *  carry decimal-second strings; the missing side of an add or remove is null. */
export interface PlanEvent {
  account_id: string;
  provider: string;
  window_key: string;
  ts: string;
  kind: "window_added" | "window_removed" | "window_length_changed" | "label_changed";
  old_value: string | null;
  new_value: string | null;
}

/** GET /api/admin/insights/plan-limits: the fixed last 30 days. */
export interface PlanLimitsReply {
  from: string;
  to: string;
  as_of: string;
  server_ms: number;
  windows: QuotaWindow[];
  /** At most 200, newest first. */
  cycles: QuotaCycle[];
  /** At most 50, newest first. */
  events: PlanEvent[];
  cycles_truncated: boolean;
}

/* ---------- quota forecast: GET /api/admin/forecast[?account=<id>] ---------- */

export type ProjectionStatus =
  | "projected"
  | "full"
  | "resets_before_full"
  | "insufficient"
  | "stale"
  | "rolling"
  | "unknown";

/** One account's projection for one quota window, fitted over the last 48
 *  hours and restarted at the most recent reset. Optional fields are omitted
 *  when they do not apply: a rolling or unknown window has no reset instant,
 *  no hours_to_full and no projected_full_at. */
export interface ForecastRow {
  account_id: string;
  provider: string;
  window_key: string;
  window_label: string;
  kind: WindowKind;
  window_seconds?: number;
  percent_used: number;
  resets_at?: string;
  since_ts: string;
  /** Newest observation behind the projection: a stale snapshot shows. */
  last_seen_ts: string;
  /** Samples backing the fit. */
  samples: number;
  confidence: "high" | "low";
  /** Rise in percent-used per hour over the current cycle. */
  slope_per_hour: number;
  /** Absent when flat, or when the window resets first. */
  hours_to_full?: number;
  projected_full_at?: string;
  /** Only in its matching status (`resets_before_full`). */
  resets_before_full?: boolean;
  projection_status: ProjectionStatus;
}

/** The name the legacy Insights read model knows ForecastRow by. */
export type ForecastWindow = ForecastRow;

export interface ForecastReply {
  from: string;
  to: string;
  forecast: ForecastRow[];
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
  /** True when the login refreshed credentials for an existing account. */
  reauthenticated?: boolean;
  account?: Account;
}
