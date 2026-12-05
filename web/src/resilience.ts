/**
 * What a view does with a read that failed or ran out of time. Usage and
 * Insights share it: a failed read never blanks a view, and a month that
 * overruns the engine's budget is read through a narrower window, once.
 */
import { ApiError } from "./api/client";
import { presetRange, type Range } from "./lib/ranges";

/**
 * A read that ran out of time: the engine's own 504 ("insights query timed
 * out; use a narrower window"), a gateway's, or the panel's own timeout
 * (status 0).
 */
export const isTimeout = (err: unknown): boolean =>
  err instanceof ApiError && (err.status === 504 || err.status === 0);

/** The engine's words when it sent any; a plain sentence when it did not. */
export const failureNote = (err: unknown, fallback: string): string =>
  (err instanceof ApiError && err.message) || fallback;

/** The window a month that timed out is read through instead. */
export const FALLBACK_RANGE: Range = presetRange("7d");

export const isThirtyDays = (range: Range): boolean => range.kind === "preset" && range.id === "30d";
