/**
 * Pure series shaping shared by the Usage chart and its tests.
 *
 * The model threshold and cumulative control are display rules, not store
 * queries: both operate on rows already fetched for the selected range, so
 * changing the range re-evaluates them against that range's tokens.
 */

/** Minimum selected-range tokens for a model series to appear in the Usage
 *  chart. Pins always override the threshold. */
export const MODEL_CHART_TOKEN_THRESHOLD = 1_000_000;

export interface ThresholdOptions<T> {
  groupOf: (row: T) => string;
  tokensOf: (row: T) => number;
  pinned: string[];
  threshold?: number;
}

/**
 * Groups at or above the token threshold in the supplied rows, plus every
 * pinned group. `rows` are the selected range's rows; callers pass the same
 * deduped grouping the chart stacks by.
 */
export function eligibleModelGroups<T>(rows: T[], opts: ThresholdOptions<T>): Set<string> {
  const threshold = opts.threshold ?? MODEL_CHART_TOKEN_THRESHOLD;
  const pinned = new Set(opts.pinned);
  const sums = new Map<string, number>();
  for (const row of rows) {
    const group = opts.groupOf(row);
    if (!group) continue;
    const tokens = opts.tokensOf(row);
    sums.set(group, (sums.get(group) ?? 0) + (Number.isFinite(tokens) ? tokens : 0));
  }
  const out = new Set<string>();
  for (const [group, tokens] of sums) {
    if (tokens >= threshold || pinned.has(group)) out.add(group);
  }
  return out;
}

/** Running sum per bucket. Null/NaN buckets count as 0 so the curve is
 *  monotonically nondecreasing even when a series skips a bucket. */
export function cumulativeValues(values: (number | null)[]): number[] {
  let run = 0;
  return values.map((v) => {
    if (typeof v === "number" && Number.isFinite(v)) run += v;
    return run;
  });
}

/** The cumulative view of every stack: each series' running total. Stacking
 *  the results makes the chart's top edge the cumulative selected-range
 *  total, so it ends exactly at the range total. */
export function cumulativeStacks<T extends { values: (number | null)[] }>(stacks: T[]): T[] {
  return stacks.map((st) => ({ ...st, values: cumulativeValues(st.values) }));
}

/** Sum of the last cumulative bucket across stacks — the selected-range
 *  total the curve must end at. */
export function cumulativeTotal(stacks: { values: (number | null)[] }[]): number {
  let total = 0;
  for (const st of stacks) {
    const values = cumulativeValues(st.values);
    total += values.length ? values[values.length - 1] : 0;
  }
  return total;
}
