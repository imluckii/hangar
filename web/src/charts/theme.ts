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

/** Tooltip anchor: right of the crosshair, else left, else centred — always
 *  inside the chart, so a frosted card cannot hang off a phone. */
export function tipPlacement(cx: number | null, width: number) {
  const w = Math.min(260, Math.max(140, width - 24));
  if (cx == null || width <= 0) return { left: 0, transform: "translateX(12px)", width: w };
  if (cx + 12 + w <= width - 4) return { left: cx, transform: "translateX(12px)", width: w };
  if (cx - 12 - w >= 4) return { left: cx, transform: "translateX(calc(-100% - 12px))", width: w };
  return { left: width / 2, transform: "translateX(-50%)", width: w };
}
