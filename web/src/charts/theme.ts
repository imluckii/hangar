/** Plot margins — shared so StackChart and LineChart share one axis frame. */
export const CHART_MARGIN = { left: 46, right: 6, top: 12, bottom: 24 } as const;

/** Axis text: 10.5px was at the edge of legible at this contrast. */
export const AXIS_FONT_SIZE = 12;

/** Previous-period series as passed by UsageView (#3c5262 = 2.24:1 on bg1)
 *  read as a ghost next to the current series (16.12:1). Lifted to a steel
 *  that clears the 3:1 graphics floor; the view keeps passing the old value. */
const LEGACY_GHOST = "#3c5262";
export const PREV_SERIES_COLOR = "#7d94a6";

export function seriesColor(color: string): string {
  return color.trim().toLowerCase() === LEGACY_GHOST ? PREV_SERIES_COLOR : color;
}

/** Tooltip anchor: right of the crosshair, else left, else centred — always
 *  inside the chart, so a 260px card cannot hang off a phone. */
export function tipPlacement(cx: number | null, width: number) {
  const w = Math.min(260, Math.max(140, width - 24));
  if (cx == null || width <= 0) return { left: 0, transform: "translateX(12px)", width: w };
  if (cx + 12 + w <= width - 4) return { left: cx, transform: "translateX(12px)", width: w };
  if (cx - 12 - w >= 4) return { left: cx, transform: "translateX(calc(-100% - 12px))", width: w };
  return { left: width / 2, transform: "translateX(-50%)", width: w };
}
