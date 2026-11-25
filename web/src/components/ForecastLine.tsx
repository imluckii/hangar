import type { ForecastWindow } from "../api/types";
import { fmtInt } from "../lib/format";
import { forecastView } from "../lib/forecast";

const TONE = { green: "var(--color-green)", red: "var(--color-red)" } as const;

/**
 * The forecast under one quota window row: two quiet lines. The first
 * carries the numbers — burn per hour and what they project, or the state
 * that rules a projection out. The second says how far to trust it: that it
 * is an estimate, the confidence, and how old the reading is. `now` is epoch
 * ms from the page's clock, so a reading's age never depends on render time.
 */
export function ForecastLine({ forecast, now }: { forecast: ForecastWindow; now: number }) {
  const v = forecastView(forecast, now);
  // a projected time and a projected outcome are estimates; a window that is
  // already full is a reading, and "not rising" projects nothing
  const estimate = v.state === "draining" || v.state === "resets";
  return (
    <div className="quota-fc">
      <div className="quota-fc-nums">
        {v.rate && <span>{v.rate}</span>}
        {v.rate && <span aria-hidden>·</span>}
        <span
          className={v.tone || v.state === "draining" ? "text-label font-medium" : undefined}
          style={v.tone ? { color: TONE[v.tone] } : undefined}
        >
          {v.headline}
        </span>
      </div>
      <div className="quota-fc-meta">
        {estimate && <span>estimate</span>}
        <span>
          {v.confidence} confidence
          {v.confidence === "low" && v.samples > 0
            ? ` · ${fmtInt(v.samples)} sample${v.samples === 1 ? "" : "s"}`
            : ""}
        </span>
        <span className={v.stale ? "stale" : undefined}>{v.seen}</span>
      </div>
    </div>
  );
}
