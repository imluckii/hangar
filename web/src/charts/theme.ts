/** Plot margins — shared so StackChart and LineChart share one axis frame. */
export const CHART_MARGIN = { left: 46, right: 8, top: 14, bottom: 26 } as const;

/** Axis text: 12px SF Pro, secondary label color. */
export const AXIS_FONT_SIZE = 12;

/** Apple Health grids: at most 3 faint hairlines above the baseline. */
export const GRID_LINES = 3;

/** The scrub highlight — the one accent, on the crosshair. */
export const SCRUB_COLOR = "#0a84ff";

/** Dots sit on the card surface; their ring matches it. */
export const DOT_RING = "#1c1c1e";

/** Hairline grid stroke over the card. */
export const GRID_STROKE = "rgb(255 255 255 / 0.09)";
export const BASELINE_STROKE = "rgb(255 255 255 / 0.2)";

/** Previous-period series as passed by UsageView (#3c5262 = 2.24:1 on bg1)
 *  read as a ghost next to the current series (16.12:1). Lifted to a steel
 *  that clears the 3:1 graphics floor; the view keeps passing the old value. */
const LEGACY_GHOST = "#3c5262";
export const PREV_SERIES_COLOR = "#7d94a6";

export function seriesColor(color: string): string {
  return color.trim().toLowerCase() === LEGACY_GHOST ? PREV_SERIES_COLOR : color;
}

/** The frost on every elevated surface. Inline on purpose: the CSS pipeline
 *  downlevels `backdrop-filter` to the -webkit- alias for its oldest target
 *  and drops the standard property; inline styles survive it. */
export const FROST24 = { WebkitBackdropFilter: "blur(24px)", backdropFilter: "blur(24px)" } as const;
export const FROST30 = { WebkitBackdropFilter: "blur(30px)", backdropFilter: "blur(30px)" } as const;
export const FROST40 = { WebkitBackdropFilter: "blur(40px)", backdropFilter: "blur(40px)" } as const;

/** Gradient/pattern id slug: aria labels carry spaces ("tokens for Last 30
 *  days") and a space inside url(#…) is an invalid reference — the fill
 *  silently drops to black. Everything that goes into an id goes through
 *  here. */
export function gidSlug(...parts: (string | number | null | undefined)[]): string {
  return parts
    .filter((p) => p != null && p !== "")
    .join("-")
    .replace(/[^a-zA-Z0-9-]+/g, "-")
    .replace(/-+/g, "-")
    .replace(/^-|-$/g, "")
    .toLowerCase() || "g";
}

/** Y-axis label: compact above a thousand (16.7k), integral below, one
 *  decimal only when it carries information. Never a raw float. */
export function axisLabel(v: number): string {
  if (!Number.isFinite(v)) return "0";
  const q = (n: number, div: number): number => {
    const x = n / div;
    return x >= 100 ? Math.round(x) : x >= 10 ? Math.round(x * 10) / 10 : Math.round(x * 100) / 100;
  };
  if (v >= 1e9) return `${q(v, 1e9)}B`;
  if (v >= 1e6) return `${q(v, 1e6)}M`;
  if (v >= 9999.5) return `${q(v, 1e3)}k`;
  if (v >= 100) return String(Math.round(v));
  const r = Math.round(v * 10) / 10;
  return Number.isInteger(r) ? String(r) : r.toFixed(1);
}

/** Left gutter that always fits the widest axis label (SF Pro ≈ 6.4px/char
 *  at 12px) — ticks like "16.7k" must never start left of the svg edge. */
export function axisLeft(yMax: number, lines: number): number {
  const ticks = Array.from({ length: lines + 1 }, (_, i) => (yMax * i) / lines);
  const widest = Math.max(...ticks.map((t) => axisLabel(t).length), 1);
  return Math.max(CHART_MARGIN.left, 12 + widest * 6.4);
}

/** Tooltip anchor: right of the crosshair, else left, else centred — always
 *  inside the chart, so a frosted card cannot hang off a phone. */
export function tipPlacement(cx: number | null, width: number) {
  const w = Math.min(260, Math.max(140, width - 24));
  if (cx == null || width <= 0) return { left: 0, transform: "translateX(12px)", width: w };
  if (cx + 12 + w <= width - 4) return { left: cx, transform: "translateX(12px)", width: w };
  if (cx - 12 - w >= 4) return { left: cx, transform: "translateX(calc(-100% - 12px))", width: w };
  return { left: width / 2, transform: "translateX(-50%)", width: w };
}
