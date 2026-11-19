/**
 * The five ways the ledger can be read. Every tab resolves to one
 * [from, to, bucket] triple the engine can aggregate, plus the headline
 * the period deserves.
 */
import { addDays, addMonths, firstOfMonth, isoMonday, utcMidnight } from "./format";

export type ViewId = "current" | "daily" | "weekly" | "monthly" | "custom";
export type Bucket = "minute" | "hour" | "day";

export interface Window {
  from: Date;
  to: Date;
  bucket: Bucket;
  title: string;
  /** day-of-month axis (current view) or natural buckets */
  alignByDayOfMonth?: boolean;
}

export const VIEW_TABS: { id: ViewId; label: string }[] = [
  { id: "current", label: "Current" },
  { id: "daily", label: "Daily" },
  { id: "weekly", label: "Weekly" },
  { id: "monthly", label: "Monthly" },
  { id: "custom", label: "Custom" },
];

const MONTH_NAMES = [
  "January", "February", "March", "April", "May", "June",
  "July", "August", "September", "October", "November", "December",
];

export function resolveWindow(view: ViewId, now: Date, custom: { from: Date; to: Date }): Window {
  switch (view) {
    case "current": {
      const thisMonth = firstOfMonth(now);
      const lastMonth = addMonths(thisMonth, -1);
      return {
        from: lastMonth,
        to: now,
        bucket: "day",
        title: `${MONTH_NAMES[now.getUTCMonth()]} vs ${MONTH_NAMES[lastMonth.getUTCMonth()]}`,
        alignByDayOfMonth: true,
      };
    }
    case "daily":
      return {
        from: utcMidnight(addDays(now, -29)),
        to: now,
        bucket: "day",
        title: "Last 30 days",
      };
    case "weekly": {
      const thisWeek = isoMonday(now);
      return {
        from: addDays(thisWeek, -7 * 7),
        to: now,
        bucket: "day",
        title: "Last 8 weeks",
      };
    }
    case "monthly":
      return {
        from: addMonths(firstOfMonth(now), -5),
        to: now,
        bucket: "day",
        title: "By month",
      };
    case "custom": {
      const span = custom.to.getTime() - custom.from.getTime();
      return {
        from: custom.from,
        to: custom.to,
        bucket: span <= 3 * 86400_000 ? "hour" : "day",
        title: rangeTitle(custom.from, custom.to),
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
}

export interface Totals {
  requests: number;
  errors: number;
  in: number;
  out: number;
  cached: number;
  latencySum: number;
  ttftSum: number;
}

export function sumRows(rows: AggRow[]): Totals {
  const t: Totals = { requests: 0, errors: 0, in: 0, out: 0, cached: 0, latencySum: 0, ttftSum: 0 };
  for (const r of rows) {
    t.requests += r.requests;
    t.errors += r.errors;
    t.in += r.input_tokens;
    t.out += r.output_tokens;
    t.cached += r.cached_tokens;
    t.latencySum += r.latency_ms_sum;
    t.ttftSum += r.ttft_ms_sum;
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

/**
 * Split provider rows at the month boundary for the Current view and
 * produce two aligned series over the shared day-of-month axis.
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
  const lastPrevDay = new Date(thisFirst.getTime() - 86400_000).getUTCDate();
  const maxDay = Math.max(now.getUTCDate(), lastPrevDay);
  const days = Array.from({ length: maxDay }, (_, i) => i + 1);
  return { days, current, previous };
}
