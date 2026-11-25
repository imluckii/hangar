/**
 * Pure shaping for the Insights page's tracking-depth sections: streaming
 * quality, tool calls and the plan-limit history. Everything here works on
 * rows already fetched for the selected window, so a range change simply
 * re-runs it, and every list is defensive: the engine answers arrays, but a
 * section must never crash a page because one arrived missing.
 */
import type {
  InsightsReply,
  PlanLimitCycle,
  PlanLimitEvent,
  PlanLimitWindow,
  PlanLimits,
  StreamInsight,
  ToolInsight,
} from "../api/types";
import { shortDuration } from "./format.ts"; // .ts: see the note in fold.ts

export type PlanEventKind = "added" | "removed" | "length_changed" | "label_changed";

/** The engine writes `window_added`, `window_removed` and
 *  `window_length_changed`; the bare spellings read the same. */
const EVENT_KINDS: Record<string, PlanEventKind> = {
  window_added: "added",
  added: "added",
  window_removed: "removed",
  removed: "removed",
  window_length_changed: "length_changed",
  length_changed: "length_changed",
  label_changed: "label_changed",
};

/** null for a kind this panel does not know: the timeline shows it raw
 *  instead of dropping it — an unexplained event is still an event. The
 *  lookup asks whether the table owns the key: a kind spelled like an
 *  Object prototype member must read as unknown, not as that member. */
export function planEventKind(kind: string): PlanEventKind | null {
  const k = String(kind ?? "").trim().toLowerCase();
  return Object.hasOwn(EVENT_KINDS, k) ? EVENT_KINDS[k] : null;
}

export interface TrackingDepth {
  streams: StreamInsight[];
  tools: ToolInsight[];
  plan_limits: PlanLimits;
}

/** The three sections the panel reads out of the insights reply, with every
 *  list guaranteed to be an array of rows. */
export function normalizeInsights(reply: Partial<InsightsReply> | null | undefined): TrackingDepth {
  const plan = reply?.plan_limits;
  return {
    streams: rows(reply?.streams),
    tools: rows(reply?.tools).map((t) => ({ ...t, tools: rows(t.tools) })),
    plan_limits: {
      windows: rows(plan?.windows),
      cycles: rows(plan?.cycles),
      events: rows(plan?.events),
    },
  };
}

/** A list with anything that is not a row taken out: the engine sends
 *  arrays of objects, and a section must not crash on whatever else lands. */
function rows<T extends object>(v: T[] | null | undefined): T[] {
  return Array.isArray(v) ? v.filter((x): x is T => x != null && typeof x === "object") : [];
}

/** A wire count as a number a formatter can print: whatever is not a
 *  finite number reads as zero, never as "NaN" or "undefined" on a row. */
export function toCount(v: number | null | undefined): number {
  return typeof v === "number" && Number.isFinite(v) ? v : 0;
}

/* ---------- streaming quality ---------- */

export interface StreamTotals {
  /** Streamed replies with a measurable gap. */
  streams: number;
  /** Streams that stalled at least once. */
  stalled: number;
  stalls: number;
}

export function streamTotals(streams: StreamInsight[]): StreamTotals {
  const t: StreamTotals = { streams: 0, stalled: 0, stalls: 0 };
  for (const s of streams) {
    t.streams += toCount(s.streams);
    t.stalled += toCount(s.stall_requests);
    t.stalls += toCount(s.stalls);
  }
  return t;
}

/** The slowest and fastest model median, in tokens per second; null when
 *  no model measured a throughput. */
export function speedRange(streams: StreamInsight[]): { min: number; max: number } | null {
  let min = Infinity;
  let max = 0;
  for (const s of streams) {
    const v = toCount(s.tps_p50);
    if (v <= 0) continue;
    if (v < min) min = v;
    if (v > max) max = v;
  }
  return max > 0 ? { min, max } : null;
}

/* ---------- tool usage ---------- */

export interface ToolLead {
  name: string;
  calls: number;
  requests: number;
  /** Models that called it (among those that itemize it). */
  models: number;
}

/** Every tool summed across models, ranked by total calls. Built from the
 *  per-model breakdowns, so a tool outside a model's 20 itemized names
 *  contributes what that model did list — the leaderboard is a ranking,
 *  not an audit. */
export function toolLeaderboard(tools: ToolInsight[]): ToolLead[] {
  const by = new Map<string, ToolLead>();
  for (const m of tools) {
    for (const t of m.tools ?? []) {
      const cur = by.get(t.name) ?? { name: t.name, calls: 0, requests: 0, models: 0 };
      cur.calls += toCount(t.calls);
      cur.requests += toCount(t.requests);
      cur.models += 1;
      by.set(t.name, cur);
    }
  }
  return [...by.values()].sort(
    (a, b) => b.calls - a.calls || b.requests - a.requests || a.name.localeCompare(b.name),
  );
}

/** True when any model hit the engine's 20-name cap: its list is the most
 *  used tools, not all of them. */
export function toolsCapped(tools: ToolInsight[]): boolean {
  return tools.some((m) => (m.tools?.length ?? 0) >= 20);
}

/* ---------- plan limits ---------- */

/** An engine timestamp (RFC3339; unix seconds or ms are read too) as epoch
 *  ms, or NaN. */
export function tsMs(v: string | number | null | undefined): number {
  if (typeof v === "number") return Number.isFinite(v) ? (v < 1e12 ? v * 1000 : v) : NaN;
  if (typeof v !== "string" || v === "") return NaN;
  const t = Date.parse(v);
  return Number.isFinite(t) ? t : Number(v);
}

export interface WindowGroup {
  account_id: string;
  provider: string;
  windows: PlanLimitWindow[];
}

/** Windows grouped per account and provider, in card order.
 *  `accountRank` orders the accounts (the panel's own list first, unknown
 *  ones after); the account id then keeps each one's windows together, since
 *  every unknown account shares a rank; `windowRank` orders an account's
 *  windows (the provider's own order); provider and key break ties, so the
 *  result is stable. */
export function groupWindows(
  windows: PlanLimitWindow[],
  accountRank: (accountId: string) => number = () => 0,
  windowRank: (w: PlanLimitWindow) => number = () => 0,
): WindowGroup[] {
  const sorted = [...windows].sort(
    (a, b) =>
      accountRank(a.account_id) - accountRank(b.account_id) ||
      (a.account_id ?? "").localeCompare(b.account_id ?? "") ||
      (a.provider ?? "").localeCompare(b.provider ?? "") ||
      windowRank(a) - windowRank(b) ||
      (a.window_key ?? "").localeCompare(b.window_key ?? ""),
  );
  const out: WindowGroup[] = [];
  for (const w of sorted) {
    const last = out[out.length - 1];
    if (last && last.account_id === w.account_id && last.provider === w.provider) {
      last.windows.push(w);
    } else {
      out.push({ account_id: w.account_id, provider: w.provider ?? "", windows: [w] });
    }
  }
  return out;
}

export interface CycleGroup {
  account_id: string;
  provider: string;
  window_key: string;
  /** Newest cycle first. */
  cycles: PlanLimitCycle[];
  /** Highest percent used across the group's cycles; null with no cycles. */
  peak: number | null;
}

export const cycleKey = (g: { account_id: string; provider: string; window_key: string }): string =>
  `${g.account_id}\x00${g.provider}\x00${g.window_key}`;

/** Completed cycles keyed by `cycleKey`, each newest first. */
export function groupCycles(cycles: PlanLimitCycle[]): Map<string, CycleGroup> {
  const by = new Map<string, CycleGroup>();
  for (const c of cycles ?? []) {
    const id = { account_id: c.account_id ?? "", provider: c.provider ?? "", window_key: c.window_key ?? "" };
    const key = cycleKey(id);
    let cur = by.get(key);
    if (!cur) {
      cur = { ...id, cycles: [], peak: null };
      by.set(key, cur);
    }
    cur.cycles.push(c);
    const peak = toCount(c.peak_percent);
    if (cur.peak === null || peak > cur.peak) cur.peak = peak;
  }
  for (const g of by.values()) {
    g.cycles.sort((a, b) => tsMs(b.start_ts) - tsMs(a.start_ts) || tsMs(b.end_ts) - tsMs(a.end_ts));
  }
  return by;
}

export interface PlanEventText {
  kind: PlanEventKind | null;
  /** The change itself: "Weekly removed", "length 7d → 1d". */
  title: string;
  /** The window's name for the line under the change: the label the
   *  account reports today; else the name the event itself carries (a
   *  removed window keeps the label it went by); else its key. */
  window: string;
}

/** One change event in words. `windowLabel` resolves a window key to the
 *  label the account reports today. A kind this panel does not know is
 *  shown raw, never dropped. */
export function describePlanEvent(
  ev: PlanLimitEvent,
  windowLabel: (accountId: string, key: string) => string | undefined,
): PlanEventText {
  const kind = planEventKind(ev.kind);
  const oldValue = ev.old_value ?? "";
  const newValue = ev.new_value ?? "";
  const carried = kind === "added" ? newValue : kind === "removed" ? oldValue : "";
  const window = windowLabel(ev.account_id, ev.window_key) || carried || ev.window_key || "";
  const seconds = (v: string): string => {
    const secs = Number.parseInt(v, 10);
    return Number.isFinite(secs) ? shortDuration(secs) : v;
  };
  let title: string;
  switch (kind) {
    case "added":
      title = `${newValue || window} added`;
      break;
    case "removed":
      title = `${oldValue || window} removed`;
      break;
    case "length_changed":
      title = `length ${seconds(oldValue)} → ${seconds(newValue)}`;
      break;
    case "label_changed":
      title = `renamed ${oldValue} → ${newValue}`;
      break;
    default: {
      const values = [oldValue, newValue].filter(Boolean);
      title = values.length > 0 ? `${ev.kind} (${values.join(" → ")})` : String(ev.kind ?? "change");
    }
  }
  return { kind, title, window };
}
