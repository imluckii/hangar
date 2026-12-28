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
  /** Added when the local-day worker approximates missing sample counts. */
  ttftEstimated?: boolean;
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
  display_name?: string;
  kind?: "chat" | "embedding" | "decision" | "other";
  pickable?: boolean;
  relay?: "in_block" | "missing_from_block" | "no_block" | "not_synced" | "not_applicable";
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
  unverified_hidden?: string[];
  providers?: {
    provider: string;
    state: "ok" | "stale" | "error" | "none";
    model_count: number;
    age_s?: number | null;
    error?: string;
  }[];
  relay_strays?: Record<string, string[]>;
  pickers?: {
    managed_blocks: string[] | null;
    passthrough: string[] | null;
    passthrough_implicit: string[] | null;
    unmanaged_hidden: Record<string, number>;
  };
  sync?: {
    t3: { prefs_written_at: string | null; cache_checked_at: string | null };
    blocks: Record<string, { status: string; cause?: string }>;
  };
  config_rev?: string;
}

/**
 * PUT /api/admin/models/visibility accepts either a full replace
 * (`{hidden:[...]}`) or a merge delta (`{hide:[],show:[]}`).
 */
export type VisibilityUpdate = { hide: string[]; show: string[] };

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

/** `event: gap` payload — rows were lost, the backlog must be re-fetched.
 *  `server_restarted`: the browser's Last-Event-ID is ahead of this
 *  process, which replayed what its ring holds and moved the cursor on. */
export interface StreamGap {
  reason: "slow_consumer" | "replay_window_exceeded" | "server_restarted" | "unknown";
  /** Rows lost; negative means "more than the buffer holds". */
  dropped: number;
  last_id: number;
}

// The Insights section API owns the current quota and projection shapes.
export type { ForecastRow as ForecastWindow } from "../lib/insightsClient";

export interface Summary {
  uptime_seconds?: number;
  today?: { requests: number; errors: number; tokens_in: number; tokens_out: number; cached?: number };
  window_5m?: { requests: number; errors: number; error_rate: number } | null;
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
