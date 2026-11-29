/** Plot margins — shared so StackChart and LineChart share one axis frame. */
export const CHART_MARGIN = { left: 48, right: 8, top: 16, bottom: 28 } as const;

/** Axis text: 12px Plex Mono, muted ink. */
export const AXIS_FONT_SIZE = 12;
/** Plex Mono's advance at 12px, for sizing gutters and label spacing. */
export const AXIS_CHAR_W = 7.2;
export const AXIS_FONT = "var(--font-mono)";

/** At most 3 faint hairlines above the baseline; no vertical grid. */
export const GRID_LINES = 3;

/** How long a data change takes to morph the paths' shape (the `d`
 *  transition of StackChart and LineChart). Text cannot morph, so the axis
 *  labels dip through the same span (useDip). */
export const MORPH_MS = 480;

/** The scrub crosshair: the ink of the ramp, faint. */
export const SCRUB_COLOR = "rgb(241 236 227 / 0.5)";

/** Dots sit on the card surface; their ring matches it. */
export const DOT_RING = "var(--color-card)";

/** Hairline grid stroke over the card; the baseline is the one brighter line. */
export const GRID_STROKE = "rgb(241 236 227 / 0.07)";
export const BASELINE_STROKE = "rgb(241 236 227 / 0.16)";

/** Previous-period series as passed by UsageView (#3c5262 = 2.24:1 on the
 *  card) read as a ghost next to the current series. Lifted to a slate that
 *  clears the 3:1 graphics floor; the view keeps passing the old value. */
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

/** Left gutter that always fits the widest axis label — ticks like "16.7k"
 *  must never start left of the svg edge. */
export function axisLeft(yMax: number, lines: number): number {
  const ticks = Array.from({ length: lines + 1 }, (_, i) => (yMax * i) / lines);
  const widest = Math.max(...ticks.map((t) => axisLabel(t).length), 1);
  return Math.max(CHART_MARGIN.left, 12 + widest * AXIS_CHAR_W);
}

/** A mono label's width on the chart, at the axis font. */
export function monoWidth(text: string): number {
  return text.length * AXIS_CHAR_W;
}

/** Tooltip: its width and anchor — right of the crosshair, else left, else
 *  centred, always inside the chart. The width is set, never shrink-to-fit:
 *  anchored left of the crosshair near the right edge, an auto width would
 *  be squeezed to the room right of `left` and drop every series name. */
export function tipPlacement(cx: number | null, width: number) {
  const w = Math.min(260, Math.max(140, width - 24));
  if (cx == null || width <= 0) return { left: 0, transform: "translateX(12px)", width: w };
  if (cx + 12 + w <= width - 4) return { left: cx, transform: "translateX(12px)", width: w };
  if (cx - 12 - w >= 4) return { left: cx, transform: "translateX(calc(-100% - 12px))", width: w };
  return { left: width / 2, transform: "translateX(-50%)", width: w };
}
