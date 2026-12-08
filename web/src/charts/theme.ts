/** Plot margins — shared so StackChart and LineChart share one axis frame. */
export const CHART_MARGIN = { left: 44, right: 8, top: 12, bottom: 28 } as const;

/** Axis text: the interface face at 12px, muted ink, tabular. */
export const AXIS_FONT_SIZE = 12;
/** Funnel Sans's advance at 12px for the widest kind of tick label (a day
 * stamp like "Nov 22", a unit like "ms"), for sizing gutters and label
 * spacing. Its digits are 6.6px; the wider letters are covered by the
 * constant floor in axisLeft. */
export const AXIS_CHAR_W = 7.2;
export const AXIS_FONT = "var(--font-sans)";

/** Four levels above the baseline (quarters read cleaner than thirds, and
 *  leave less empty air over the tallest bar); no vertical grid. */
export const GRID_LINES = 4;

export { DATA_MORPH_MS as MORPH_MS } from "../lib/motion";

/** The scrub's mark on the baseline: white, still past the 3:1 graphics floor. */
export const SCRUB_COLOR = "rgb(255 255 255 / 0.7)";

/** Dots sit on the panel surface; their ring matches it. */
export const DOT_RING = "var(--color-card)";

/** The ruler: the grid is a whisper across the plot, the baseline and the
 * vertical rule the one solid lines, a step brighter. */
export const GRID_STROKE = "rgb(255 255 255 / 0.05)";
export const BASELINE_STROKE = "rgb(255 255 255 / 0.18)";
/** the vertical rule the y labels hang off */
export const RULE_STROKE = "rgb(255 255 255 / 0.14)";
/** the short solid dash beside each y label, and under each x label */
export const TICK_STROKE = "rgb(255 255 255 / 0.28)";

/** A previous-period series as passed by UsageView (#3c5262 = 2.24:1 on the
 *  card) reads as a ghost next to the current series. Lifted to the palette's
 *  slate, which clears the 3:1 graphics floor; the view keeps passing the old
 *  value. */
const LEGACY_GHOST = "#3c5262";
export const PREV_SERIES_COLOR = "#7d94a6";

export function seriesColor(color: string): string {
  return color.trim().toLowerCase() === LEGACY_GHOST ? PREV_SERIES_COLOR : color;
}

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

/**
 * Tick labels for an axis in milliseconds, in ONE unit for the whole scale:
 * milliseconds under a second ("820ms"), seconds up to two minutes ("45s",
 * "22.5s"), minutes beyond ("3m"). A duration never reads as a raw count
 * ("45k").
 */
export function durationTicks(top: number): (v: number) => string {
  if (top < 1000) return (v) => `${Math.round(v)}ms`;
  if (top < 120_000) return (v) => `${axisLabel(v / 1000)}s`;
  return (v) => `${axisLabel(v / 60_000)}m`;
}

/** Left gutter that always fits the widest axis label — ticks like "16.7k"
 *  or "120ms" must never start left of the svg edge. */
export function axisLeft(yMax: number, lines: number, fmt: (v: number) => string = axisLabel): number {
  const ticks = Array.from({ length: lines + 1 }, (_, i) => (yMax * i) / lines);
  const widest = Math.max(...ticks.map((t) => fmt(t).length), 1);
  return Math.max(CHART_MARGIN.left, 12 + widest * AXIS_CHAR_W);
}

/** An axis label's width on the chart, at the axis font. */
export function monoWidth(text: string): number {
  return text.length * AXIS_CHAR_W;
}

/** Tooltip: its width and anchor — right of the crosshair, else left, else
 *  centred, always inside the chart. The width is set, never shrink-to-fit:
 *  anchored left of the crosshair near the right edge, an auto width would
 *  be squeezed to the room right of `left` and drop every series name. */
export function tipPlacement(cx: number | null, width: number) {
  const w = Math.min(260, Math.max(140, width - 24));
  if (cx == null || width <= 0) return { x: 12, width: w };
  if (cx + 12 + w <= width - 4) return { x: cx + 12, width: w };
  if (cx - 12 - w >= 4) return { x: cx - 12 - w, width: w };
  return { x: (width - w) / 2, width: w };
}
