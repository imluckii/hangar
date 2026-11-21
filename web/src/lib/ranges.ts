/**
 * The five ways the ledger can be read. Every tab resolves to one
 * [from, to, bucket] triple the engine can aggregate, plus the headline
 * the period deserves.
 */
import { addDays, addMonths, firstOfMonth, fmtSpan, isoMonday, utcMidnight } from "./format";

export type ViewId = "current" | "daily" | "weekly" | "monthly" | "custom";
export type Bucket = "minute" | "hour" | "day";

export interface Window {
  from: Date;
  to: Date;
  bucket: Bucket;
  title: string;
}

export const VIEW_TABS: { id: ViewId; label: string }[] = [
  { id: "current", label: "Month compare" },
  { id: "daily", label: "Daily" },
  { id: "weekly", label: "Weekly" },
  { id: "monthly", label: "Monthly" },
  { id: "custom", label: "Custom" },
];

const MONTH_NAMES = [
  "January", "February", "March", "April", "May", "June",
  "July", "August", "September", "October", "November", "December",
];

/** Server-side ceiling: longer windows are truncated, so the axis matches. */
const MAX_WINDOW_MS = 366 * 86400_000;

function valid(d: Date | null | undefined): d is Date {
  return d instanceof Date && Number.isFinite(d.getTime());
}

export function resolveWindow(view: ViewId, now: Date, custom: { from: Date; to: Date }): Window {
  const n = valid(now) ? now : new Date();
  switch (view) {
    case "current": {
      const thisMonth = firstOfMonth(n);
      const lastMonth = addMonths(thisMonth, -1);
      return {
        from: lastMonth,
        to: n,
        bucket: "day",
        title: `${MONTH_NAMES[n.getUTCMonth()]} vs ${MONTH_NAMES[lastMonth.getUTCMonth()]}`,
      };
    }
    case "daily":
      return {
        from: utcMidnight(addDays(n, -29)),
        to: n,
        bucket: "day",
        title: "Last 30 days",
      };
    case "weekly": {
      const thisWeek = isoMonday(n);
      return {
        from: addDays(thisWeek, -7 * 7),
        to: n,
        bucket: "day",
        title: "Last 8 weeks",
      };
    }
    case "monthly":
      return {
        from: addMonths(firstOfMonth(n), -5),
        to: n,
        bucket: "day",
        title: "By month",
      };
    case "custom": {
      // A half-typed or inverted range must keep the page alive: fall back to
      // the last two weeks rather than passing an Invalid Date to the API.
      if (!valid(custom.from) || !valid(custom.to) || custom.from.getTime() >= custom.to.getTime()) {
        const from = utcMidnight(addDays(n, -13));
        return { from, to: n, bucket: "day", title: rangeTitle(from, n) };
      }
      const from =
        custom.from.getTime() < custom.to.getTime() - MAX_WINDOW_MS
          ? new Date(custom.to.getTime() - MAX_WINDOW_MS)
          : custom.from;
      const span = custom.to.getTime() - from.getTime();
      return {
        from,
        to: custom.to,
        bucket: span <= 3 * 86400_000 ? "hour" : "day",
        title: rangeTitle(from, custom.to),
      };
    }
  }
}

export function rangeTitle(from: Date, to: Date): string {
  const f = `${MONTH_NAMES[from.getUTCMonth()].slice(0, 3)} ${from.getUTCDate()}`;
  const t = `${MONTH_NAMES[to.getUTCMonth()].slice(0, 3)} ${to.getUTCDate()}`;
  return `${f} – ${t}`;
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

/** Aggregate day rows into months (used by the Monthly tab). */
export function groupByMonth(rows: AggRow[]): { label: string; key: string; rows: AggRow[] }[] {
  const map = new Map<string, { label: string; rows: AggRow[] }>();
  for (const r of rows) {
    const key = r.bucket.slice(0, 7); // yyyy-mm
    const [y, m] = key.split("-").map(Number);
    if (!map.has(key)) map.set(key, { label: `${MONTH_NAMES[m - 1]} ${y}`, rows: [] });
    map.get(key)!.rows.push(r);
  }
  return [...map.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([key, v]) => ({ key, label: v.label, rows: v.rows }));
}

/** Aggregate day rows into ISO weeks (used by the Weekly tab). */
export function groupByWeek(rows: AggRow[]): { label: string; key: string; rows: AggRow[] }[] {
  const map = new Map<string, { label: string; rows: AggRow[] }>();
  for (const r of rows) {
    const d = new Date(r.bucket);
    const monday = isoMonday(d);
    const key = monday.toISOString().slice(0, 10);
    if (!map.has(key)) map.set(key, { label: `${monday.getUTCDate()} ${MONTH_NAMES[monday.getUTCMonth()].slice(0, 3)}`, rows: [] });
    map.get(key)!.rows.push(r);
  }
  return [...map.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([key, v]) => ({ key, label: v.label, rows: v.rows }));
}

/** Every ISO Monday in [from, to) — the axis comes from the window, not the rows. */
export function weekAxis(from: Date, to: Date): { key: string; label: string }[] {
  const out: { key: string; label: string }[] = [];
  const end = to.getTime();
  let d = isoMonday(from);
  while (d.getTime() < end) {
    out.push({
      key: d.toISOString().slice(0, 10),
      label: `${d.getUTCDate()} ${MONTH_NAMES[d.getUTCMonth()].slice(0, 3)}`,
    });
    d = addDays(d, 7);
  }
  return out;
}

/** Every month in [from, to) — zero-fills months the engine has no rows for. */
export function monthAxis(from: Date, to: Date): { key: string; label: string }[] {
  const out: { key: string; label: string }[] = [];
  const end = to.getTime();
  let d = firstOfMonth(from);
  while (d.getTime() < end) {
    out.push({
      key: d.toISOString().slice(0, 7),
      label: MONTH_NAMES[d.getUTCMonth()].slice(0, 3),
    });
    d = addMonths(d, 1);
  }
  return out;
}

/**
 * Split provider rows at the month boundary for the Current view and
 * produce two aligned series over the shared day-of-month axis.
 * The axis stops at today: month-to-date has no right-hand emptiness.
 */
export function splitCurrent(rows: AggRow[], now: Date): {
  days: number[];
  current: AggRow[];
  previous: AggRow[];
} {
  const thisFirst = firstOfMonth(now);
  const boundary = thisFirst.toISOString().slice(0, 10);
  const current: AggRow[] = [];
  const previous: AggRow[] = [];
  for (const r of rows) {
    if (r.bucket >= boundary) current.push(r);
    else previous.push(r);
  }
  const today = now.getUTCDate();
  const days = Array.from({ length: today }, (_, i) => i + 1);
  return { days, current, previous };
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

const DAY_MS = 86400_000;

function bucketMs(bucket: string): number {
  // hour keys are truncated by the charts; full buckets are RFC3339
  return new Date(bucket.length === 16 ? `${bucket}:00Z` : bucket).getTime();
}

/**
 * The baseline for a month comparison: the previous month clipped to the
 * store's retained history. The label reports the coverage actually measured
 * ("vs Oct 27–31"), never a bare "full" month, and the whole delta is
 * suppressed while that coverage is only a couple of days.
 */
export function baselineForMonth(rows: AggRow[], now: Date, dataStart: number): Baseline | null {
  const thisFirst = firstOfMonth(now);
  const prevFirst = addMonths(thisFirst, -1);
  const endMs = thisFirst.getTime();
  const retained = dataStart > 0 ? dataStart : prevFirst.getTime();
  const startMs = Math.max(prevFirst.getTime(), retained);
  if (endMs - startMs < MIN_BASELINE_DAYS * DAY_MS) return null;
  const previous = rows.filter((r) => {
    const ms = bucketMs(r.bucket);
    return ms >= startMs && ms < endMs;
  });
  if (previous.length === 0) return null;
  const t = sumRows(previous);
  return {
    requests: t.requests,
    tokens: t.in + t.out,
    errors: t.errors,
    label:
      startMs > prevFirst.getTime()
        ? `vs ${fmtSpan(new Date(startMs), new Date(endMs - DAY_MS))}`
        : `vs ${MONTH_NAMES[prevFirst.getUTCMonth()].slice(0, 3)}`,
  };
}
