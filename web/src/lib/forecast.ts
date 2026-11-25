/**
 * Pure shaping for the quota forecast lines under the Usage quota rows.
 *
 * The engine projects each polled window from its current cycle's burn and
 * already decides what is projectable: a window that would outlast its
 * reset arrives as `resets_before_full` with no depletion time, and a flat
 * slope arrives with neither. The view only translates that verdict into
 * words — it never fits, extrapolates or invents a time of its own.
 */
import type { ForecastWindow } from "../api/types";
import { fmtAgo, fmtRate, fmtWhen, resetSpan } from "./format.ts"; // .ts: see the note in fold.ts

/** A snapshot older than this has missed three 5-minute samplings: the
 *  poller is failing or the account is gone, and the projection is being
 *  read against old numbers. */
export const FORECAST_STALE_MS = 15 * 60_000;

export type ForecastState = "draining" | "resets" | "full" | "flat";

export interface ForecastView {
  state: ForecastState;
  /** "3.21%/h"; null when the slope is not a positive number. */
  rate: string | null;
  /** The one thing to read: "full ≈ Thu 14:02", "resets before full",
   *  "full now", or why there is nothing to project. */
  headline: string;
  /** An iOS semantic where the state carries one; absent when neutral. */
  tone?: "green" | "red";
  confidence: "high" | "low";
  samples: number;
  /** "seen 2m ago" — the newest observation behind the projection. */
  seen: string;
  stale: boolean;
}

function ts(v: string | undefined): number {
  const t = v ? Date.parse(v) : NaN;
  return Number.isFinite(t) ? t : NaN;
}

/** One forecast row in the words the quota card shows. `now` is epoch ms. */
export function forecastView(fc: ForecastWindow, now: number): ForecastView {
  const confidence: "high" | "low" = fc.confidence === "high" ? "high" : "low";
  const seenMs = ts(fc.last_seen_ts);
  // an unreadable timestamp cannot vouch for freshness
  const stale = !Number.isFinite(seenMs) || now - seenMs > FORECAST_STALE_MS;
  const age = Number.isFinite(seenMs) ? (now - seenMs) / 1000 : 0;
  const seen = !Number.isFinite(seenMs)
    ? "no recent observation"
    : age < 60
      ? "seen just now"
      : `seen ${fmtAgo(age)} ago`;
  const slope = Number.isFinite(fc.slope_per_hour) ? fc.slope_per_hour : 0;
  const rate = slope > 0 ? `${fmtRate(slope)}%/h` : null;
  const base = { confidence, samples: fc.samples, seen, stale, rate };

  const hours = typeof fc.hours_to_full === "number" && Number.isFinite(fc.hours_to_full) ? fc.hours_to_full : null;
  if (fc.percent_used >= 100 || hours === 0) {
    return { ...base, state: "full", headline: "full now", tone: "red" };
  }
  if (fc.resets_before_full) {
    return { ...base, state: "resets", headline: "resets before full", tone: "green" };
  }
  if (hours !== null && hours > 0) {
    const at = ts(fc.projected_full_at);
    const when = Number.isFinite(at)
      ? fmtWhen(new Date(at), new Date(now))
      : `in ${resetSpan(hours * 3600)}`;
    return { ...base, state: "draining", headline: `full ≈ ${when}` };
  }
  return { ...base, state: "flat", headline: "not rising · no projection" };
}

/**
 * Forecast rows keyed by the quota window they describe (`key`, else its
 * label). A row matches on the upstream window key, then on a matching
 * label — enough for a window whose key was renamed upstream to keep its
 * projection.
 */
export function matchForecast(
  windows: { key?: string; label?: string }[],
  forecast: ForecastWindow[] | undefined,
): Map<string, ForecastWindow> {
  const out = new Map<string, ForecastWindow>();
  const rows = forecast ?? [];
  for (const w of windows) {
    const byKey = w.key ? rows.find((f) => f.window_key === w.key) : undefined;
    const label = (w.label ?? "").trim().toLowerCase();
    const hit = byKey ?? (label ? rows.find((f) => (f.window_label ?? "").trim().toLowerCase() === label) : undefined);
    if (hit) out.set(w.key || w.label || "", hit);
  }
  return out;
}

/** Distinct account ids in the reply, in reply order. */
export function forecastAccounts(forecast: ForecastWindow[] | undefined): string[] {
  const out: string[] = [];
  for (const f of forecast ?? []) if (f.account_id && !out.includes(f.account_id)) out.push(f.account_id);
  return out;
}
