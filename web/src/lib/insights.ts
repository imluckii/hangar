/**
 * Pure shaping for the rebuilt Insights page: the reading summary, quota
 * urgency, streaming ranks, the tool board and the plan history. Everything
 * here works on replies already fetched, so a range change simply re-runs
 * it, and every list is defensive: the engine answers arrays, but a section
 * must never crash a page because one arrived missing.
 *
 * The rules are the product contract's (decisions-product.md, "Insights
 * information architecture"), kept out of the components so each one is a
 * plain function with a test: what counts as a stalled model, which quota
 * window leads, when a projection is reliable, what an idle cycle is.
 */
import type {
  ForecastRow,
  PlanEvent,
  QuotaCycle,
  QuotaWindow,
  StreamRow,
  ToolRow,
  ToolsReply,
  WindowKind,
} from "./insightsClient.ts"; // types only: erased by Node's type stripping
import { fmtInt, fmtRate, shortDuration } from "./format.ts"; // .ts: see the note in fold.ts
import { displayAccountName } from "./identity.ts";
import { providerLabel } from "./palette.ts";

/* ---------- change kinds ---------- */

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

/** One change event in words. `windowLabel` resolves a window key to the
 *  label the account reports today. A kind this panel does not know is
 *  shown raw, never dropped. */
export function describePlanEvent(
  ev: Pick<PlanEvent, "kind" | "old_value" | "new_value" | "window_key">,
  windowLabel: (accountId: string, key: string) => string | undefined = () => undefined,
  accountId = "",
): PlanEventText {
  const kind = planEventKind(ev.kind);
  const oldValue = ev.old_value ?? "";
  const newValue = ev.new_value ?? "";
  const carried = kind === "added" ? newValue : kind === "removed" ? oldValue : "";
  const window = windowLabel(accountId, ev.window_key) || carried || ev.window_key || "";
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

/** True for the kinds whose title already names the window (an add, a
 *  remove, a rename); the line under such a change must not say it twice. */
export const eventNamesWindow = (kind: PlanEventKind | null): boolean =>
  kind === "added" || kind === "removed" || kind === "label_changed";

export interface PlanEventText {
  kind: PlanEventKind | null;
  /** The change itself: "Weekly added", "length 7d → 1d". */
  title: string;
  /** The window's name for the line under the change: the label the
   *  account reports today; else the name the event itself carries (a
   *  removed window keeps the label it went by); else its key. */
  window: string;
}

/* ---------- defensive reads ---------- */

/** A list with anything that is not a row taken out. */
function rows<T extends object>(v: T[] | null | undefined): T[] {
  return Array.isArray(v) ? v.filter((x): x is T => x != null && typeof x === "object") : [];
}

/** A wire count as a number a formatter can print: whatever is not a
 *  finite number reads as zero, never as "NaN" or "undefined" on a row. */
export function toCount(v: number | null | undefined): number {
  return typeof v === "number" && Number.isFinite(v) ? v : 0;
}

/** An engine timestamp (RFC3339; unix seconds or ms are read too) as epoch
 *  ms, or NaN. */
export function tsMs(v: string | number | null | undefined): number {
  if (typeof v === "number") return Number.isFinite(v) ? (v < 1e12 ? v * 1000 : v) : NaN;
  if (typeof v !== "string" || v === "") return NaN;
  const t = Date.parse(v);
  return Number.isFinite(t) ? t : Number(v);
}

/** The section API's declared unit, normalized once: an RFC3339 instant as
 *  epoch ms, or null when it is missing or unreadable. */
export function instant(v: string | null | undefined): number | null {
  if (typeof v !== "string" || v === "") return null;
  const t = Date.parse(v);
  return Number.isFinite(t) ? t : null;
}

/* ---------- a read's deadline ---------- */

/** The caller cancelled a read (a range change, the view hidden). Not an
 *  error to show: the read is simply no longer wanted. */
export class Cancelled extends Error {
  constructor() {
    super("cancelled");
    this.name = "Cancelled";
  }
}

export const isCancelled = (err: unknown): boolean => err instanceof Cancelled;

export type ReadOutcome = "live" | "cancelled" | "expired";

/**
 * A caller's AbortSignal and a request deadline as one signal: whichever
 * comes first aborts the fetch, and the outcome says which, so the caller's
 * cancel is never reported as a timeout. `dispose` detaches from the
 * caller once the read is over.
 */
export function deadlineSignal(
  caller: AbortSignal | undefined,
  timeoutMs: number,
): { signal: AbortSignal; outcome: () => ReadOutcome; dispose: () => void } {
  const controller = new AbortController();
  let expired = false;
  const onAbort = () => controller.abort();
  if (caller?.aborted) controller.abort();
  else caller?.addEventListener("abort", onAbort, { once: true });
  const timer = setTimeout(() => {
    expired = true;
    controller.abort();
  }, timeoutMs);
  return {
    signal: controller.signal,
    // the caller's reason wins over a deadline that fired at the same moment
    outcome: () => (caller?.aborted ? "cancelled" : expired ? "expired" : "live"),
    dispose: () => {
      clearTimeout(timer);
      caller?.removeEventListener("abort", onAbort);
    },
  };
}

/** The identity every quota row, cycle and forecast is keyed by. */
export const quotaKey = (id: { account_id?: string; provider?: string; window_key?: string }): string =>
  `${id.account_id ?? ""}\x00${id.provider ?? ""}\x00${id.window_key ?? ""}`;

/** The provider's name as the panel prints it; missing means missing. */
export function providerName(id: string | null | undefined): string {
  return id ? providerLabel(id) : "Unknown provider";
}

/** An account's name: its configured label when the panel has one, else its
 *  provider's name. Never its id, and never a wait: a window whose account
 *  list has not arrived yet is already readable under its provider. */
export function accountLabel(
  accounts: readonly { id: string; label?: string }[] | null | undefined,
  id: string,
  provider: string,
): string {
  return displayAccountName(accounts?.find((a) => a.id === id)?.label, provider);
}

const clamp100 = (v: number): number => Math.max(0, Math.min(100, v));

/* ---------- words for figures and instants ---------- */

/** A local instant in the shortest form that still says when: "14:43"
 *  today, "Thu 14:43" inside a week, "Nov 30 14:43" beyond. The full
 *  timestamp rides along as the element's `title` and `datetime`. */
export function fmtInstant(ms: number, now: number): string {
  const d = new Date(ms);
  const n = new Date(now);
  const p2 = (x: number) => String(x).padStart(2, "0");
  const time = `${p2(d.getHours())}:${p2(d.getMinutes())}`;
  if (d.toDateString() === n.toDateString()) return time;
  const days = Math.round((new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
    - new Date(n.getFullYear(), n.getMonth(), n.getDate()).getTime()) / 86_400_000);
  if (days > 0 && days < 7) return `${["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"][d.getDay()]} ${time}`;
  const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
  return `${MONTHS[d.getMonth()]} ${d.getDate()}${days > 0 && days < 365 ? "" : ` ${d.getFullYear()}`} ${time}`;
}

/** The same instant written out: "Dec 7 14:43" (the accessible precise form). */
export function fmtFull(ms: number): string {
  const d = new Date(ms);
  const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
  const p2 = (x: number) => String(x).padStart(2, "0");
  return `${MONTHS[d.getMonth()]} ${d.getDate()}, ${d.getFullYear()} ${p2(d.getHours())}:${p2(d.getMinutes())}`;
}

/** How long ago an instant was: "just now", "42s ago", "3h ago", "2d ago". */
export function fmtAgoSince(ms: number | null, now: number): string {
  if (ms === null || !Number.isFinite(ms)) return "unknown";
  const s = Math.max(0, Math.floor((now - ms) / 1000));
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)}m ago`;
  if (s < 86_400) return `${Math.floor(s / 3600)}h ago`;
  const d = Math.floor(s / 86_400);
  const h = Math.floor((s % 86_400) / 3600);
  return h ? `${d}d ${h}h ago` : `${d}d ago`;
}

/** Time until an instant, as a short span: "41m", "1d 6h". */
export function fmtUntil(ms: number, now: number): string {
  return shortDuration((ms - now) / 1000);
}

/** A stall share as the wire reports it (0–100): "11%", "2.7%", "0%". */
export function fmtStallPct(pct: number | null): string {
  if (pct === null || !Number.isFinite(pct)) return "No gap measured";
  if (pct === 0 || pct >= 10) return `${Math.round(pct)}%`;
  return `${Math.round(pct * 10) / 10}%`;
}

/** The long-gap measure, always in milliseconds and in the panel's one
 *  spelling of a duration ("412ms", as Usage and Live write it): "0ms",
 *  "212ms", "1,841ms". */
export function fmtGapMs(ms: number | null): string {
  return ms === null || !Number.isFinite(ms) ? "No gap measured" : `${fmtInt(Math.max(0, Math.round(ms)))}ms`;
}

/** Output speed with its unit and its separator: "2,291 tok/s", "22.5 tok/s". */
export function fmtSpeed(v: number): string {
  return `${v >= 1000 ? fmtInt(Math.round(v)) : fmtRate(v)} tok/s`;
}

/* ---------- streaming quality ---------- */

/** Replies a row needs before it is compared with the others. */
export const MIN_MEASURED_STREAMS = 20;

export interface StreamSeries {
  /** `provider/model`: one row per provider/model series. */
  key: string;
  provider: string;
  model: string;
  /** Every streamed reply in the window. */
  streams: number;
  /** Replies with a gap measured. */
  measured: number;
  /** Replies that stalled at least once. */
  stalled: number;
  /** Individual pauses over two seconds. */
  stalls: number;
  /** The wire's `stall_rate_pct` over 100; null when nothing was measured. */
  stallRate: number | null;
  /** An approximate 95th percentile of each reply's longest gap, in ms.
   *  Null when no gap was measured; a measured zero stays zero. */
  gapP95Ms: number | null;
  speedSamples: number;
  /** Generated tokens per second; null under 20 samples. */
  speed: number | null;
}

/** One row per provider/model series, as the engine sends them. Rows are
 *  never merged here: the same model name on two providers is two paths,
 *  and each keeps its own provider and its own figures. */
export function streamSeries(reply: { streams?: StreamRow[] | null } | null | undefined): StreamSeries[] {
  const seen = new Set<string>();
  const out: StreamSeries[] = [];
  for (const s of rows(reply?.streams)) {
    const provider = typeof s.provider === "string" ? s.provider : "";
    const model = typeof s.model === "string" ? s.model : "";
    const key = `${provider}/${model}`;
    if (seen.has(key)) continue;
    seen.add(key);
    const rate = typeof s.stall_rate_pct === "number" && Number.isFinite(s.stall_rate_pct) ? s.stall_rate_pct : null;
    out.push({
      key,
      provider,
      model,
      streams: toCount(s.streams),
      measured: toCount(s.measured_streams),
      stalled: toCount(s.stall_requests),
      stalls: toCount(s.stalls),
      stallRate: rate === null ? null : Math.max(0, Math.min(100, rate)) / 100,
      gapP95Ms: typeof s.gap_max_p95_ms === "number" && Number.isFinite(s.gap_max_p95_ms) ? Math.max(0, s.gap_max_p95_ms) : null,
      speedSamples: toCount(s.throughput_samples),
      speed: typeof s.output_tokens_per_sec === "number" && Number.isFinite(s.output_tokens_per_sec) ? s.output_tokens_per_sec : null,
    });
  }
  return out;
}

export interface StreamRanking {
  /** Well-sampled rows, most stalled first: by the stalled share, then the
   *  stalled count, then provider and model. */
  lead: StreamSeries[];
  /** Rows under the sample floor, in the server's order: shown with their
   *  counts, and compared with nothing. */
  few: StreamSeries[];
  /** The lead row when it stalled: the one the headline names. */
  headline: StreamSeries | null;
  /** Replies with a gap measured, over the well-sampled rows. */
  measured: number;
}

export function rankStreams(series: StreamSeries[]): StreamRanking {
  const lead = series.filter((s) => s.measured >= MIN_MEASURED_STREAMS);
  const few = series.filter((s) => s.measured < MIN_MEASURED_STREAMS);
  lead.sort(
    (a, b) =>
      (b.stallRate ?? -1) - (a.stallRate ?? -1) ||
      b.stalled - a.stalled ||
      a.provider.localeCompare(b.provider) ||
      a.model.localeCompare(b.model),
  );
  const top = lead[0];
  return {
    lead,
    few,
    headline: top && top.stalled > 0 ? top : null,
    measured: lead.reduce((sum, s) => sum + s.measured, 0),
  };
}

/** "21 of 187": the counts behind a stalled share. */
export const stallCounts = (s: StreamSeries): string =>
  `${fmtInt(s.stalled)} of ${fmtInt(s.measured)}`;

/* ---------- plan limits ---------- */

/** A window this used, or more, is near its limit. */
export const NEAR_LIMIT_PCT = 70;
/** The data contract's freshness rule: stale ten minutes after the last observation. */
export const QUOTA_STALE_MS = 10 * 60_000;

export type QuotaGroup = "full" | "may-fill" | "near-limit" | "fine" | "unsettled";
export type Tone = "bad" | "warn" | "ok";

const GROUP_RANK: Record<QuotaGroup, number> = { full: 0, "may-fill": 1, "near-limit": 2, fine: 3, unsettled: 4 };

/** Where the forecast read stands: it decides what an unrated window says. */
export type ForecastState = "pending" | "ok" | "failed";

export interface QuotaRow {
  key: string;
  accountId: string;
  provider: string;
  windowKey: string;
  windowLabel: string;
  kind: WindowKind;
  /** 0–100. */
  percent: number;
  /** False when the wire value was not a usable number. */
  known: boolean;
  /** Only a fixed window with a reported reset instant; null otherwise. */
  resetsAt: number | null;
  /** When the current cycle was first seen. */
  since: number | null;
  lastSeen: number | null;
  observations: number;
  /** Stale by the contract (the reading or the projection), or by age. */
  stale: boolean;
  group: QuotaGroup;
  /** The row's one phrase; empty while its forecast is still on the way,
   *  and for a rolling or unknown window that has nothing to estimate. */
  status: string;
  tone: Tone | null;
  forecast: ForecastRow | null;
  /** When a reliable projection says the window fills. */
  fillsAt: number | null;
  /** A low-confidence projection's instant: the expanded detail only. */
  lowConfidenceAt: number | null;
}

/**
 * Every plan window, ranked by urgency across accounts: full now first,
 * then the windows a reliable projection fills (soonest first), then those
 * near their limit, then the rest by percent used, then the readings that
 * cannot vouch for themselves (stale, or no usable percent). Provider,
 * account and window key break every tie, so the order is stable.
 *
 * A projection counts only when it is in the future, before any known
 * reset, fresh and high-confidence; a low-confidence one is kept for the
 * detail and never leads. A rolling or unknown window gets no estimate.
 */
export function quotaRows(
  windows: QuotaWindow[] | null | undefined,
  forecast: ForecastRow[] | null,
  forecastState: ForecastState,
  now: number,
): QuotaRow[] {
  const byId = new Map<string, ForecastRow>();
  for (const f of rows(forecast)) byId.set(quotaKey(f), f);
  const out: QuotaRow[] = [];
  for (const w of rows(windows)) {
    const accountId = typeof w.account_id === "string" ? w.account_id : "";
    const provider = typeof w.provider === "string" ? w.provider : "";
    const windowKey = typeof w.window_key === "string" ? w.window_key : "";
    const f = byId.get(quotaKey(w)) ?? null;
    const lastSeen = instant(w.last_seen_ts);
    // stale is the contract's rule, read off the wire: the reading's own
    // flag, the projection's flag, or ten minutes since the reading (the
    // flag was set when the reply was built; the page may have been open since)
    const stale =
      w.freshness === "stale" ||
      f?.projection_status === "stale" ||
      lastSeen === null ||
      now - lastSeen > QUOTA_STALE_MS;
    // a projection is trusted only while its own last observation is fresh
    // too. An old one takes nothing from the reading beside it: the row
    // keeps its place by percent used, and the projection simply cannot lead.
    const seen = instant(f?.last_seen_ts);
    const projectionFresh = !stale && (seen === null || now - seen <= QUOTA_STALE_MS);
    const raw = w.percent_used;
    const known = typeof raw === "number" && Number.isFinite(raw);
    const percent = known ? clamp100(raw) : 0;
    const kind: WindowKind = w.kind === "fixed" || w.kind === "rolling" ? w.kind : "unknown";
    // a non-fixed window has no reset instant to count on, whatever arrived
    const resetsAt = kind === "fixed" ? instant(w.resets_at) : null;
    const projected = instant(f?.projected_full_at);
    const reliable =
      projectionFresh &&
      kind === "fixed" &&
      known &&
      percent < 100 &&
      f?.projection_status === "projected" &&
      f.confidence === "high" &&
      projected !== null &&
      projected > now &&
      (resetsAt === null || projected < resetsAt);
    const fillsAt = reliable ? projected : null;
    const lowConfidenceAt =
      !reliable && projectionFresh && f?.projection_status === "projected" && f.confidence === "low" && projected !== null && projected > now
        ? projected
        : null;

    let group: QuotaGroup;
    let status: string;
    let tone: Tone | null;
    if (!stale && known && percent >= 100) {
      group = "full";
      status = "Full now";
      tone = "bad";
    } else if (fillsAt !== null) {
      group = "may-fill";
      status = `May fill ${fmtInstant(fillsAt, now)}`;
      tone = "warn";
    } else if (!stale && known && percent >= NEAR_LIMIT_PCT) {
      group = "near-limit";
      status = "Near limit";
      tone = percent >= 90 ? "bad" : "warn";
    } else if (stale || !known) {
      group = "unsettled";
      status = stale ? "Quota reading is stale" : "No quota reading";
      tone = stale ? "warn" : null;
    } else {
      group = "fine";
      tone = null;
      if (kind !== "fixed") {
        status = ""; // "Rolling window" or "Window timing unavailable" sits in the reset slot
      } else if (forecastState === "pending") {
        status = "";
      } else if (f === null) {
        status = forecastState === "failed" ? "Forecast unavailable" : "No estimate";
      } else if (f.projection_status === "resets_before_full") {
        status = "Resets before full";
        tone = "ok";
      } else {
        status = "No estimate";
      }
    }
    out.push({
      key: quotaKey({ account_id: accountId, provider, window_key: windowKey }),
      accountId,
      provider,
      windowKey,
      windowLabel: typeof w.window_label === "string" ? w.window_label : windowKey,
      kind,
      percent,
      known,
      resetsAt,
      since: instant(w.since_ts),
      lastSeen,
      observations: toCount(w.observations),
      stale,
      group,
      status,
      tone,
      forecast: f,
      fillsAt,
      lowConfidenceAt,
    });
  }
  out.sort(
    (a, b) =>
      GROUP_RANK[a.group] - GROUP_RANK[b.group] ||
      (a.fillsAt ?? Infinity) - (b.fillsAt ?? Infinity) ||
      b.percent - a.percent ||
      a.provider.localeCompare(b.provider) ||
      a.accountId.localeCompare(b.accountId) ||
      a.windowKey.localeCompare(b.windowKey),
  );
  return out;
}

/** What the reset slot of a row says: when a fixed window recovers, or
 *  why there is no such time. */
export function resetText(row: QuotaRow, now: number): string {
  if (row.kind === "rolling") return "Rolling window";
  if (row.kind === "unknown") return "Window timing unavailable";
  if (row.resetsAt === null) return "No reset time reported";
  if (row.resetsAt <= now) return "Reset time passed";
  return `Resets ${fmtInstant(row.resetsAt, now)}`;
}

/* ---------- the reading summary ---------- */

export interface Finding {
  text: string;
  tone: Tone | null;
}

/** The one reading summary: the most urgent credible quota issue, and the
 *  highest measured stall rate. A clause is left out, never guessed, when
 *  its section has nothing on screen or nothing worth saying.
 *
 *  Each finding is one headline line in the row's own words (its account and
 *  window, its percent, "may fill", "resets"): the sentence a row would
 *  already have said is not repeated as prose. */
export function readingSummary(
  quota: QuotaRow[] | null,
  streams: StreamRanking | null,
  nameOf: (row: QuotaRow) => string,
  now: number,
): Finding[] {
  const out: Finding[] = [];
  const first = quota?.[0];
  if (quota && first) {
    const who = `${nameOf(first)}: ${first.windowLabel}`;
    const used = `${Math.round(first.percent)}% used`;
    if (first.group === "full") {
      const when = first.resetsAt !== null && first.resetsAt > now ? `, resets ${fmtInstant(first.resetsAt, now)}` : "";
      out.push({ text: `${who} full${when}`, tone: "bad" });
    } else if (first.group === "may-fill" && first.fillsAt !== null) {
      out.push({ text: `${who} ${used}, may fill ${fmtInstant(first.fillsAt, now)}`, tone: "warn" });
    } else if (first.group === "near-limit") {
      out.push({ text: `${who} ${used}`, tone: first.tone });
    } else if (first.group === "fine") {
      out.push({ text: "No plan window near its limit", tone: "ok" });
    } else {
      // nothing on the list vouches for itself: say how old the best reading is
      const newest = Math.max(...quota.map((r) => r.lastSeen ?? -Infinity));
      const age = Number.isFinite(newest) ? fmtAgoSince(newest, now) : "unknown";
      out.push({
        text: age === "unknown" || age === "just now"
          ? "Plan limits have no current quota reading"
          : `Newest quota reading ${age.replace(" ago", "")} old, plan limits may be out of date`,
        tone: "warn",
      });
    }
  }
  if (streams && streams.headline) {
    const s = streams.headline;
    out.push({
      text: `${s.model} on ${providerName(s.provider)}: highest stall rate, ${stallCounts(s)} (${fmtStallPct((s.stallRate ?? 0) * 100)})`,
      tone: "warn",
    });
  } else if (streams && streams.lead.length > 0) {
    out.push({ text: `No stalled replies among ${fmtInt(streams.measured)} measured replies`, tone: "ok" });
  }
  return out;
}

/* ---------- cycle history and changes ---------- */

export interface CycleRow {
  start: number;
  end: number;
  /** The highest percent used seen in the cycle. */
  peak: number;
  /** Includes cancels. */
  requests: number;
  input: number;
  output: number;
  cancelled: number;
  /** A valid cycle no request landed in. */
  idle: boolean;
}

export interface CycleHistory {
  /** Newest first: the cycles with traffic, then the idle ones folded away. */
  withTraffic: CycleRow[];
  idle: CycleRow[];
}

/**
 * One window's completed cycles. Null means the history is missing or
 * invalid — the reply has no cycle list, or one of this window's rows does
 * not parse into a positive span — and the page says so rather than show a
 * list with rows quietly dropped. Nothing here decides what a cycle is:
 *  every evidenced reset the engine reports is kept.
 *
 * `key` is the window's `quotaKey`.
 */
export function cycleHistory(cycles: QuotaCycle[] | null | undefined, key: string): CycleHistory | null {
  if (!Array.isArray(cycles)) return null;
  const mine: CycleRow[] = [];
  for (const c of cycles) {
    if (!c || typeof c !== "object" || quotaKey(c) !== key) continue;
    const start = instant(c.start_ts);
    const end = instant(c.end_ts);
    const peak = c.peak_percent;
    if (start === null || end === null || end <= start || typeof peak !== "number" || !Number.isFinite(peak)) return null;
    const requests = toCount(c.requests);
    const input = toCount(c.input_tokens);
    const output = toCount(c.output_tokens);
    mine.push({
      start,
      end,
      peak: clamp100(peak),
      requests,
      input,
      output,
      cancelled: toCount(c.cancelled_requests),
      idle: requests === 0 && input === 0 && output === 0,
    });
  }
  mine.sort((a, b) => b.start - a.start || b.end - a.end);
  return { withTraffic: mine.filter((c) => !c.idle), idle: mine.filter((c) => c.idle) };
}

/** The change events as the engine sends them, newest first. */
export function planEvents(events: PlanEvent[] | null | undefined): PlanEvent[] {
  return rows(events)
    .filter((e) => instant(e.ts) !== null)
    .sort((a, b) => (instant(b.ts) ?? 0) - (instant(a.ts) ?? 0));
}

/* ---------- tool usage ---------- */

/** Tools on the first view of the leaderboard. */
export const TOOLS_SHOWN = 6;

export interface ToolLead {
  name: string;
  calls: number;
  requests: number;
}

export interface ToolModelView {
  key: string;
  provider: string;
  model: string;
  /** Requests that called at least one tool. */
  requests: number;
  calls: number;
  tools: ToolLead[];
  shortened: boolean;
}

export interface ToolBoard {
  /** The two totals the engine vouches for. */
  calls: number;
  requests: number;
  /** The engine's ranked names, in its order (calls, then name). */
  top: ToolLead[];
  /** A name exists beyond the ranked list. */
  namesTruncated: boolean;
  models: ToolModelView[];
  /** Model rows exist beyond the list. */
  modelsTruncated: boolean;
  /** At least one model lists only its most-used names. */
  someListsShortened: boolean;
}

const lead = (t: ToolRow): ToolLead => ({ name: String(t?.name ?? ""), calls: toCount(t?.calls), requests: toCount(t?.requests) });

/** The tool board straight off the reply: the leaderboard is the engine's
 *  own `top_tools` (summed across every model before any cut), never a sum
 *  of the per-model lists, and coverage is what the engine's flags say —
 *  no cap is guessed here. */
export function toolBoard(reply: Pick<ToolsReply, "totals" | "top_tools" | "tool_names_truncated" | "tools" | "models_truncated"> | null | undefined): ToolBoard {
  const tools = rows(reply?.tools);
  const models: ToolModelView[] = [];
  const seen = new Set<string>();
  for (const m of tools) {
    const key = `${m.provider}/${m.model}`;
    if (seen.has(key)) continue;
    seen.add(key);
    models.push({
      key,
      provider: m.provider,
      model: m.model,
      requests: toCount(m.requests),
      calls: toCount(m.calls),
      tools: rows(m.tools).map(lead),
      shortened: m.tool_names_truncated === true,
    });
  }
  return {
    calls: toCount(reply?.totals?.calls),
    requests: toCount(reply?.totals?.requests),
    top: rows(reply?.top_tools).map(lead),
    namesTruncated: reply?.tool_names_truncated === true,
    models,
    modelsTruncated: reply?.models_truncated === true,
    someListsShortened: models.some((m) => m.shortened),
  };
}

/** The one scale every leaderboard bar shares: the leader's calls. */
export const toolShare = (calls: number, top: ToolLead[]): number => {
  const max = top[0]?.calls ?? 0;
  return max > 0 ? Math.max(0, Math.min(1, calls / max)) : 0;
};
