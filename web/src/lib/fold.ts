/** Volume thresholds for Usage rankings. */
import { fmtInt } from "./format.ts";

/** Selected-range tokens a row must be over to stay on a board's first view. */
export const BOARD_FOLD_TOKENS = {
  model: 200_000_000,
  provider: 450_000_000,
  account: 500_000_000,
} as const;

/** A quiet range — nothing over the floor — still shows this many top rows. */
export const BOARD_FOLD_MIN_ROWS = 3;

export interface FoldOptions<T> {
  /** The row's selected-range tokens. */
  tokensOf: (row: T) => number;
  /** A row strictly over this stays on first view. */
  floor: number;
  /** Leading rows pulled up when the floor keeps fewer than this. */
  minRows?: number;
  /** Rows that stay up whatever they carry (the Models board's pins). */
  keep?: (row: T) => boolean;
}

/**
 * Splits a volume-sorted board into what the first view shows and what the
 * fold hides. Over the floor, or kept, a row is shown; when that leaves
 * fewer than `minRows`, the largest remaining rows are pulled up so a quiet
 * range is never a bare fold. Both halves keep board order.
 */
export function foldBoard<T>(rows: readonly T[], opts: FoldOptions<T>): { shown: T[]; hidden: T[] } {
  const minRows = Math.min(opts.minRows ?? BOARD_FOLD_MIN_ROWS, rows.length);
  const up = new Set<number>();
  rows.forEach((row, i) => {
    if (opts.keep?.(row) || opts.tokensOf(row) > opts.floor) up.add(i);
  });
  for (let i = 0; i < rows.length && up.size < minRows; i++) up.add(i);
  const shown: T[] = [];
  const hidden: T[] = [];
  rows.forEach((row, i) => (up.has(i) ? shown : hidden).push(row));
  return { shown, hidden };
}

/** A fold's collapsed label: "Show 14 more models", never "1 more models". */
export function showMore(count: number, noun: string): string {
  return `Show ${fmtInt(count)} more ${noun}${count === 1 ? "" : "s"}`;
}
