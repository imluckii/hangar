/** Insights uses the shared request, auth and deadline handling. Each
 * section keeps its own refresh cadence and cancellation signal. */
import { get } from "../api/client";
import type { Account } from "../api/types";
import { Cancelled } from "./insights";
import { sectionPath, type Range } from "./ranges";

export { Cancelled, isCancelled } from "./insights";

/* ---------- the wire shapes (the contract, spelled once) ---------- */

/** Common fields of a windowed section reply. */
export interface WindowMeta {
  window: "24h" | "7d" | "30d" | "custom";
  /** UTC RFC3339; the bounds the engine applied, not the ones asked for. */
  from: string;
  to: string;
  /** The snapshot instant the reply was computed for, UTC RFC3339. */
  as_of: string;
  /** Earliest eligible retained HTTP event, Unix ms; 0 when there is none. */
  data_start: number;
  /** Integer compute time on the original miss. */
  server_ms: number;
}

/** One provider/model series' streaming quality in the window. */
export interface StreamRow {
  provider: string;
  model: string;
  streams: number;
  /** Streamed replies with a gap measured (a zero maximum gap counts). */
  measured_streams: number;
  /** Replies that stalled at least once. */
  stall_requests: number;
  /** Individual pauses over two seconds. */
  stalls: number;
  /** 100 × stall_requests / measured_streams; null on a zero denominator. */
  stall_rate_pct: number | null;
  /** An approximate 95th percentile of each reply's longest gap; null with no measurement. */
  gap_max_p95_ms: number | null;
  throughput_samples: number;
  /** Generated tokens per second over qualifying streams; null under 20 samples. */
  output_tokens_per_sec: number | null;
}

export type StreamsReply = WindowMeta & {
  streams: StreamRow[];
  models_truncated: boolean;
};

export interface ToolRow {
  name: string;
  /** Every use of the name, repetitions included. */
  calls: number;
  /** Distinct requests that used the name at least once. */
  requests: number;
}

export interface ToolModel {
  provider: string;
  model: string;
  requests: number;
  calls: number;
  tools: ToolRow[];
  tool_names_truncated: boolean;
}

export type ToolsReply = WindowMeta & {
  /** The only two totals the engine vouches for. */
  totals: { requests: number; calls: number };
  /** Ranked across every model before any per-model cut. */
  top_tools: ToolRow[];
  tool_names_truncated: boolean;
  tools: ToolModel[];
  models_truncated: boolean;
};

export type WindowKind = "fixed" | "rolling" | "unknown";

export interface QuotaIdentity {
  account_id: string;
  provider: string;
  window_key: string;
}

/** A quota window as the pollers last saw it. */
export interface QuotaWindow extends QuotaIdentity {
  window_label: string;
  kind: WindowKind;
  /** Elapsed length in seconds; 0 when unknown. */
  window_seconds: number;
  percent_used: number;
  /** Null for a non-fixed window or unknown reset evidence. */
  resets_at: string | null;
  since_ts: string;
  last_seen_ts: string;
  observations: number;
  /** Stale ten minutes after last_seen_ts. */
  freshness: "current" | "stale";
}

/** One reset-to-reset span with the traffic that landed inside it. */
export interface QuotaCycle extends QuotaIdentity {
  start_ts: string;
  end_ts: string;
  peak_percent: number;
  /** Includes cancels, as each token total includes its cancelled subtotal. */
  requests: number;
  input_tokens: number;
  output_tokens: number;
  cancelled_requests: number;
  cancelled_input_tokens: number;
  cancelled_output_tokens: number;
}

export type PlanEventKind = "window_added" | "window_removed" | "window_length_changed" | "label_changed";

/** One change the pollers observed. The kind is typed as the contract
 *  spells it and read as a string: a kind this panel does not know is
 *  shown raw, never dropped. */
export interface PlanEvent extends QuotaIdentity {
  ts: string;
  kind: PlanEventKind | string;
  /** The missing side of an add or remove is null. */
  old_value: string | null;
  new_value: string | null;
}

export type PlanLimitsReply = {
  from: string;
  to: string;
  as_of: string;
  server_ms: number;
  windows: QuotaWindow[];
  cycles: QuotaCycle[];
  events: PlanEvent[];
  cycles_truncated: boolean;
};

export type ProjectionStatus =
  | "projected"
  | "full"
  | "resets_before_full"
  | "insufficient"
  | "stale"
  | "rolling"
  | "unknown";

/** The engine's projection for one window over the last 48 hours. The
 *  optional fields stay omitted when unavailable. */
export interface ForecastRow extends QuotaIdentity {
  window_label: string;
  kind: WindowKind;
  window_seconds?: number;
  percent_used: number;
  resets_at?: string;
  since_ts: string;
  last_seen_ts: string;
  samples: number;
  confidence: "high" | "low";
  /** Percentage points per hour. */
  slope_per_hour: number;
  hours_to_full?: number;
  projected_full_at?: string;
  resets_before_full?: boolean;
  projection_status: ProjectionStatus;
}

export type ForecastReply = {
  from: string;
  to: string;
  forecast: ForecastRow[];
};

export type AccountsReply = { accounts: Account[] };

/* ---------- one request, with its deadline and its cancel ---------- */

/** Well past the engine's own three-second section budget, short of a hang. */
export const INSIGHTS_TIMEOUT_MS = 15_000;

/** Several parallel reads fail at once on an expired session; one event is enough. */
async function readJson<T>(path: string, { signal }: { signal?: AbortSignal }): Promise<T> {
  if (signal?.aborted) throw new Cancelled();
  try {
    return await get<T>(path, { signal, timeoutMs: INSIGHTS_TIMEOUT_MS });
  } catch (error) {
    if (signal?.aborted) throw new Cancelled();
    throw error;
  }
}

/* ---------- the reads ---------- */

export const insightsApi = {
  /** Streaming quality over the selected range. */
  streams: (range: Range, signal?: AbortSignal, now = new Date()) =>
    readJson<StreamsReply>(sectionPath("streams", range, now), { signal }),
  /** Tool usage over the selected range. */
  tools: (range: Range, signal?: AbortSignal, now = new Date()) =>
    readJson<ToolsReply>(sectionPath("tools", range, now), { signal }),
  /** Every plan window and its 30-day history. Takes no range: fixed. */
  planLimits: (signal?: AbortSignal) => readJson<PlanLimitsReply>("/api/admin/insights/plan-limits", { signal }),
  /** Quota burn projections; takes no range. */
  forecast: (signal?: AbortSignal) => readJson<ForecastReply>("/api/admin/forecast", { signal }),
  /** Account labels. A decoration read: nothing waits on it. */
  accounts: (signal?: AbortSignal) => readJson<AccountsReply>("/api/admin/accounts", { signal }),
};
