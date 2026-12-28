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

/** Tick steps that read clean off an axis: 1/1.5/2/2.5/3/4/4.5/5/6/8 × 10^k. */
const CLEAN_STEPS = [1, 1.5, 2, 2.5, 3, 4, 4.5, 5, 6, 8, 10];

function isCleanStep(v: number): boolean {
  if (!Number.isFinite(v) || v <= 0) return false;
  const base = Math.pow(10, Math.floor(Math.log10(v)));
  return CLEAN_STEPS.some((m) => Math.abs(v / base - m) < 1e-9);
}

/** For four gridlines, choose a readable tick interval directly. Requiring
 * the top to also be a round step can waste half the plotting area. */
export function axisTop(v: number, lines = 3): number {
  if (!Number.isFinite(v) || v <= 0) return 1;
  if (lines === 4) {
    const base = 10 ** Math.floor(Math.log10(v / lines));
    for (const step of CLEAN_STEPS) {
      const top = step * base * lines;
      if (top >= v) return top;
    }
  }
  const exp = Math.floor(Math.log10(v));
  for (let e = exp; e <= exp + 1; e++) {
    const base = Math.pow(10, e);
    for (const m of CLEAN_STEPS) {
      const top = m * base;
      if (top < v) continue;
      if (isCleanStep(top / lines)) return top;
    }
  }
  return niceCeil(v);
}

/** Scale top for a value set: tallest finite value + 5% headroom, snapped
 *  so the gridline labels stay clean (see axisTop). */
export function axisMax(values: Iterable<number>, lines = 3): number {
  let max = 0;
  for (const v of values) {
    if (Number.isFinite(v) && v > max) max = v;
  }
  return axisTop(max * 1.05, lines);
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
 *  Funnel Sans at 12px averages about 7px per character; the caller passes the widest
 *  label on the axis so a 5-character day stamp and a 3-character hour both
 *  get a density that fits. */
export function tickEvery(band: number, labelWidth = 40): number {
  if (!Number.isFinite(band) || band <= 0) return 1;
  return Math.max(1, Math.ceil((labelWidth + 8) / band));
}
