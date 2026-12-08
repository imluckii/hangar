/**
 * The ranges the ledger can be read over: four presets plus a custom span.
 * The engine retains 720h (30 days), so every longer window is the same
 * data — "All" is honest about that: it reads the whole store and the meta
 * line reports where the data actually starts.
 *
 * Insights selects from a second, smaller set: three elapsed windows that
 * each end at the moment they are read (the section API's own presets), plus
 * the same custom span. Its API has a hard horizon of the past 30×24h, so
 * Insights has no "All" and its calendar offers nothing older.
 */
import { addDays, fmtDay, localDayKey, localMidnight } from "./format.ts"; // .ts: see the note in fold.ts

export type Bucket = "minute" | "hour" | "day";

/** Usage's calendar presets, then Insights' elapsed windows. */
export type RangeId = "today" | "week" | "month" | "all" | "24h" | "7d" | "30d";

/** An elapsed window; the spelling is the section API's own `window` value. */
export type ElapsedId = Extract<RangeId, "24h" | "7d" | "30d">;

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

/** Every preset's name on its control and in the picker. */
const LABELS: Record<RangeId, string> = {
  today: "Today",
  week: "This week",
  month: "This month",
  all: "All time",
  "24h": "Last 24 hours",
  "7d": "Last 7 days",
  "30d": "Last 30 days",
};

export const RANGES: { id: RangeId; label: string; note: string }[] = [
  { id: "today", label: LABELS.today, note: "hourly" },
  { id: "week", label: LABELS.week, note: "daily" },
  { id: "month", label: LABELS.month, note: "daily" },
  { id: "all", label: LABELS.all, note: "kept 30 days" },
];

/**
 * Insights' three windows. Each is an elapsed span ending at the request:
 * the longest read that reliably fits the engine's budget leads, so the
 * page opens on data rather than on a timeout (all time never did fit).
 */
export const INSIGHTS_RANGES: { id: RangeId; label: string; note: string }[] = [
  { id: "24h", label: LABELS["24h"], note: "" },
  { id: "7d", label: LABELS["7d"], note: "" },
  { id: "30d", label: LABELS["30d"], note: "" },
];

export const INSIGHTS_DEFAULT_RANGE: Range = presetRange("24h");

/** The section API reads nothing older or longer than this. */
export const INSIGHTS_HORIZON_MS = 30 * 86_400_000;

const ELAPSED_MS: Record<ElapsedId, number> = {
  "24h": 86_400_000,
  "7d": 7 * 86_400_000,
  "30d": INSIGHTS_HORIZON_MS,
};

export function isElapsed(id: RangeId): id is ElapsedId {
  return Object.hasOwn(ELAPSED_MS, id);
}

const PRESET_PERIOD: Record<RangeId, string> = {
  today: "the same length of time yesterday",
  week: "the equal-length period before this week",
  month: "the equal-length period before this month",
  all: "",
  "24h": "",
  "7d": "",
  "30d": "",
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

/** The range a `rangeKey` spells, for a reply that was tagged with one;
 *  null for a key no range here spells. */
export function rangeFromKey(key: string): Range | null {
  if (key.startsWith("p:")) {
    const id = key.slice(2) as RangeId;
    return Object.hasOwn(LABELS, id) ? presetRange(id) : null;
  }
  const m = /^c:(\d{4}-\d{2}-\d{2}):(\d{4}-\d{2}-\d{2})$/.exec(key);
  return m ? { kind: "custom", from: m[1], to: m[2] } : null;
}

/** "2026-12-02" -> local midnight of that day. */
export function parseDay(day: string): Date {
  const [y, m, d] = day.split("-").map(Number);
  return new Date(y || 1970, (m || 1) - 1, d || 1);
}

/** The trigger's face and every chart title: "This month", "Nov 3 → Nov 12". */
export function rangeLabel(range: Range, now = new Date()): string {
  if (range.kind === "preset") return LABELS[range.id] ?? "All time";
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

/** The period a delta's share compares against, in the words that fit
 *  beside a figure ("last week"). The tooltip keeps `periodName`'s whole
 *  sentence; this is what stays on show. */
export function periodShort(range: Range, now: Date): string {
  if (range.kind === "preset") {
    if (range.id === "today") return "yesterday";
    if (range.id === "week") return "last week";
    if (range.id === "month") return "last month";
    return "";
  }
  return periodName(range, now).replace(/^the /, "");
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
  // an elapsed window runs back from the clock, not from a calendar edge
  if (isElapsed(range.id)) {
    return {
      from: new Date(n.getTime() - ELAPSED_MS[range.id]),
      to: n,
      bucket: range.id === "24h" ? "hour" : "day",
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

/** How long a selection reads, in ms: the basis of "longer than 24 hours".
 *  "All time" reads the whole store (30 days). */
export function rangeSpanMs(range: Range, now = new Date()): number {
  if (isAll(range)) return INSIGHTS_HORIZON_MS;
  const w = resolveWindow(range, now);
  return Math.max(0, w.to.getTime() - w.from.getTime());
}

export type SectionQuery = { window: ElapsedId } | { from: number; to: number };

/**
 * What a windowed section read asks for. A preset goes by name — the
 * engine resolves it at a UTC minute boundary and reports the bounds it
 * applied, which the page then shows. A custom span goes as both ends in
 * integer seconds, inside the API's 30×24h horizon (the calendar's floor
 * already keeps it there). A Usage preset has no name on this API; the
 * window of its own length stands in, so no read is ever sent `all`.
 */
export function sectionQuery(range: Range, now = new Date()): SectionQuery {
  if (range.kind === "preset") {
    if (isElapsed(range.id)) return { window: range.id };
    return { window: range.id === "today" ? "24h" : range.id === "week" ? "7d" : "30d" };
  }
  const w = resolveWindow(range, now);
  const nowS = Math.floor(now.getTime() / 1000);
  // the horizon is the API's rule; a span that somehow reaches past it is
  // pulled back inside rather than sent to be refused
  const from = Math.max(Math.floor(w.from.getTime() / 1000), nowS - INSIGHTS_HORIZON_MS / 1000);
  const to = Math.min(Math.floor(w.to.getTime() / 1000), nowS);
  // nothing of the span is inside the horizon: read the whole horizon
  return to > from ? { from, to } : { window: "30d" };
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

export type SectionName = "streams" | "tools";

/**
 * A windowed section's path. A preset goes by name (`window=24h`, never
 * left to the wire's own `7d` default); a custom span goes as both ends.
 */
export function sectionPath(section: SectionName, range: Range, now = new Date()): string {
  const q = sectionQuery(range, now);
  const p = new URLSearchParams();
  if ("window" in q) p.set("window", q.window);
  else {
    p.set("from", String(q.from));
    p.set("to", String(q.to));
  }
  return `/api/admin/insights/${section}?${p.toString()}`;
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
