/**
 * The four ranges the ledger can be read over. The engine retains 720h
 * (30 days), so every longer window is the same data — "All" is honest
 * about that: it reads the whole store and the meta line reports where
 * the data actually starts.
 */
import { addDays, localMidnight, startOfHour } from "./format";

export type Bucket = "minute" | "hour" | "day";

export type RangeId = "24h" | "7d" | "30d" | "all";

export const RANGES: { id: RangeId; label: string; note?: string }[] = [
  { id: "24h", label: "24h", note: "hourly" },
  { id: "7d", label: "7d" },
  { id: "30d", label: "30d" },
  { id: "all", label: "All", note: "≈30d kept" },
];

export interface Window {
  from: Date;
  to: Date;
  bucket: Bucket;
  title: string;
}

function valid(d: Date | null | undefined): d is Date {
  return d instanceof Date && Number.isFinite(d.getTime());
}

export function resolveWindow(range: RangeId, now: Date): Window {
  const n = valid(now) ? now : new Date();
  switch (range) {
    case "24h": {
      // whole hours: 24 buckets, not 25 uneven ones
      const to = startOfHour(n);
      return {
        from: new Date(to.getTime() - 24 * 3600_000),
        to,
        bucket: "hour",
        title: "Last 24 hours",
      };
    }
    case "7d":
      return {
        from: localMidnight(addDays(n, -6)),
        to: n,
        bucket: "day",
        title: "Last 7 days",
      };
    case "30d":
    case "all":
      return {
        from: localMidnight(addDays(n, -29)),
        to: n,
        bucket: "day",
        title: range === "all" ? "All data" : "Last 30 days",
      };
  }
}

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
  /** rows that actually reported a time to first token (>0) */
  ttft_count: number;
}

export interface Totals {
  requests: number;
  errors: number;
  in: number;
  out: number;
  cached: number;
  latencySum: number;
  ttftSum: number;
  ttftCount: number;
}

export function sumRows(rows: AggRow[]): Totals {
  const t: Totals = {
    requests: 0, errors: 0, in: 0, out: 0, cached: 0,
    latencySum: 0, ttftSum: 0, ttftCount: 0,
  };
  for (const r of rows) {
    t.requests += r.requests;
    t.errors += r.errors;
    t.in += r.input_tokens;
    t.out += r.output_tokens;
    t.cached += r.cached_tokens;
    t.latencySum += r.latency_ms_sum;
    t.ttftSum += r.ttft_ms_sum;
    t.ttftCount += r.ttft_count ?? 0;
  }
  return t;
}

/** The period a delta is measured against, already clamped to retained data. */
export interface Baseline {
  requests: number;
  tokens: number;
  errors: number;
  label: string;
}

/** Under three days a percentage is an artifact of retention, not of growth. */
export const MIN_BASELINE_DAYS = 3;

export const DAY_MS = 86400_000;
