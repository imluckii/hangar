/**
 * The ranges the ledger can be read over: four presets plus a custom span.
 * The engine retains 720h (30 days), so every longer window is the same
 * data — "All" is honest about that: it reads the whole store and the meta
 * line reports where the data actually starts.
 */
import { addDays, fmtDay, localDayKey, localMidnight } from "./format.ts"; // .ts: see the note in fold.ts

export type Bucket = "minute" | "hour" | "day";

export type RangeId = "today" | "week" | "month" | "all";

export interface PresetRange {
  kind: "preset";
  id: RangeId;
}

/** A custom window at day precision in the browser's timezone. The end day
 *  is inclusive, and today stays open through `now` so a page left on a
 *  custom range keeps gathering traffic. */
export interface CustomRange {
  kind: "custom";
  /** YYYY-MM-DD, browser-local */
  from: string;
  /** YYYY-MM-DD, browser-local, inclusive */
  to: string;
}

export type Range = PresetRange | CustomRange;

export const DEFAULT_RANGE: Range = { kind: "preset", id: "all" };

export const RANGES: { id: RangeId; label: string; note: string }[] = [
  { id: "today", label: "Today", note: "hourly" },
  { id: "week", label: "This week", note: "daily" },
  { id: "month", label: "This month", note: "daily" },
  { id: "all", label: "All time", note: "kept 30 days" },
];

const PRESET_PERIOD: Record<RangeId, string> = {
  today: "the same length of time yesterday",
  week: "the equal-length period before this week",
  month: "the equal-length period before this month",
  all: "",
};

export function presetRange(id: RangeId): PresetRange {
  return { kind: "preset", id };
}

export function isAll(range: Range): boolean {
  return range.kind === "preset" && range.id === "all";
}

/** A stable identity for a range, for effect keys and reply tagging. */
export function rangeKey(range: Range): string {
  return range.kind === "preset" ? `p:${range.id}` : `c:${range.from}:${range.to}`;
}

/** "2026-12-02" -> local midnight of that day. */
export function parseDay(day: string): Date {
  const [y, m, d] = day.split("-").map(Number);
  return new Date(y || 1970, (m || 1) - 1, d || 1);
}

/** The trigger's face and every chart title: "This month", "Nov 3 → Nov 12". */
export function rangeLabel(range: Range, now = new Date()): string {
  if (range.kind === "preset") return RANGES.find((r) => r.id === range.id)?.label ?? "All time";
  const start = parseDay(range.from);
  const end = parseDay(range.to);
  const sameYear = start.getFullYear() === end.getFullYear();
  const startLabel =
    start.getFullYear() === now.getFullYear() ? fmtDay(start) : `${fmtDay(start)}, ${start.getFullYear()}`;
  const endLabel = sameYear ? fmtDay(end) : `${fmtDay(end)}, ${end.getFullYear()}`;
  return `${startLabel} → ${endLabel}`;
}

/** The period a custom span's delta is measured against, in words. */
export function periodName(range: Range, now: Date): string {
  if (range.kind === "preset") return PRESET_PERIOD[range.id];
  const w = resolveWindow(range, now);
  const span = Math.max(0, w.to.getTime() - w.from.getTime());
  if (span < 48 * 3600_000) return `the previous ${Math.max(1, Math.round(span / 3600_000))} hours`;
  return `the previous ${Math.max(1, Math.round(span / 86400_000))} days`;
}

export interface Window {
  from: Date;
  to: Date;
  bucket: Bucket;
  title: string;
}

function valid(d: Date | null | undefined): d is Date {
  return d instanceof Date && Number.isFinite(d.getTime());
}

export function resolveWindow(range: Range, now: Date): Window {
  const n = valid(now) ? now : new Date();
  if (range.kind === "custom") {
    const start = parseDay(range.from);
    const endDay = parseDay(range.to);
    // exclusive next midnight, held to now while that day is today
    const endExclusive = new Date(endDay.getFullYear(), endDay.getMonth(), endDay.getDate() + 1);
    const end = endExclusive.getTime() > n.getTime() ? n : endExclusive;
    const from = start.getTime() < end.getTime() ? start : localMidnight(n);
    const span = Math.max(0, end.getTime() - from.getTime());
    return {
      from,
      to: end,
      bucket: span <= 48 * 3600_000 ? "hour" : "day",
      title: rangeLabel(range, n),
    };
  }
  const from = range.id === "today" ? localMidnight(n)
    : range.id === "week" ? new Date(n.getFullYear(), n.getMonth(), n.getDate() - (n.getDay() + 6) % 7)
    : range.id === "month" ? new Date(n.getFullYear(), n.getMonth(), 1)
    : localMidnight(addDays(n, -29));
  const short = n.getTime() - from.getTime() < 48 * 3600_000;
  return { from, to: n, bucket: range.id !== "all" && short ? "hour" : "day", title: rangeLabel(range, n) };
}

/** The baseline is the same elapsed duration, ending at the displayed start. */
export function previousWindow(win: Window): { from: Date; to: Date } {
  const end = win.from.getTime();
  return { from: new Date(end - (win.to.getTime() - end)), to: win.from };
}

/** The date(s) actually included by an exclusive end. */
export function windowDays(win: Window, separator = " – "): string {
  const end = new Date(Math.max(win.from.getTime(), win.to.getTime() - 1));
  const start = fmtDay(win.from);
  return localDayKey(win.from) === localDayKey(end) ? start : `${start}${separator}${fmtDay(end)}`;
}

export interface RangePresentation {
  requested: string;
  applied: Range;
  window?: Window;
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
