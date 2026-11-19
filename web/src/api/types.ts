/** Wire shapes — the engine's admin API, typed. */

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
}

export interface UsageReply {
  window: string;
  from: string;
  to: string;
  bucket: string;
  group_by: string;
  rows: AggRow[];
}

export interface LimitWindow {
  percent_used: number;
  window_seconds: number;
  resets_in_seconds: number;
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
  };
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

export interface Routing {
  strategy: string;
  session_affinity: boolean;
  affinity_ttl: string;
  failover: { max_attempts: number; cooldown: string; transient_statuses: number[] };
  model_providers: Record<string, string>;
}

export interface Settings {
  bind: { host: string; port: number };
  auth: { auth_mode: string; gateway_secret?: string; has_secret: boolean };
  config_yaml: string;
}

export interface AuthStatus {
  password_set: boolean;
  auth_mode: "password" | "gateway";
  authed: boolean;
  version: string;
}

export interface RequestEvent {
  time: string;
  account_id: string;
  provider: string;
  model: string;
  key_name: string;
  face: string;
  stream: boolean;
  status: number;
  latency_ms: number;
  ttft_ms: number;
  input_tokens: number;
  output_tokens: number;
  total_tokens: number;
  cached_tokens: number;
  error_kind: string;
  error: string;
}

export interface QuotaHistory {
  accounts: {
    account_id: string;
    ts: string;
    primary_used: number;
    primary_resets_s: number;
    secondary_used: number;
    secondary_resets_s: number;
  }[];
  pooled?: { remaining_pct: number; accounts: number; drain_per_hour: number };
  pooled_weekly?: { remaining_pct: number; accounts: number; drain_per_hour: number };
  series: { ts: string; remaining_pct: number; total_pct: number; drain_per_hour?: number }[];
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
