/** Highest "nice" ceiling: 1/2/2.5/5 × 10^k. */
export function niceCeil(v: number): number {
  if (!Number.isFinite(v) || v <= 0) return 1;
  const exp = Math.floor(Math.log10(v));
  const base = Math.pow(10, exp);
  for (const m of [1, 2, 2.5, 5, 10]) {
    if (m * base >= v) return m * base;
  }
  return 10 * base;
}

/** Scale top for a value set: tallest finite value + 5% headroom, snapped nice. */
export function axisMax(values: Iterable<number>): number {
  let max = 0;
  for (const v of values) {
    if (Number.isFinite(v) && v > max) max = v;
  }
  return niceCeil(max * 1.05);
}

/** Gridlines above the baseline — shared so both charts read identically. */
export const AXIS_LINES = 4;

export function axisTicks(yMax: number, lines = AXIS_LINES): number[] {
  const top = Number.isFinite(yMax) && yMax > 0 ? yMax : 1;
  return Array.from({ length: lines + 1 }, (_, i) => (top * i) / lines);
}

/** Clamp a hover index into range; null / NaN clears it. */
export function clampHover(idx: number | null, count: number): number | null {
  if (idx == null || !Number.isFinite(idx) || count <= 0) return null;
  return Math.min(count - 1, Math.max(0, Math.trunc(idx)));
}

/** Label spacing that keeps a label's width plus padding between ticks.
 *  Geist Mono at 11px is ~6.6px per character; the caller passes the widest
 *  label on the axis so a 5-character day stamp and a 3-character hour both
 *  get a density that fits. */
export function tickEvery(band: number, labelWidth = 40): number {
  if (!Number.isFinite(band) || band <= 0) return 1;
  return Math.max(1, Math.ceil((labelWidth + 8) / band));
}
