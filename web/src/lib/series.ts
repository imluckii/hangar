/**
 * Pure series shaping shared by the Usage chart and its tests.
 *
 * The model threshold is a display rule, not a store query: it operates on
 * rows already fetched for the selected range, so changing the range
 * re-evaluates it against that range's tokens.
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
