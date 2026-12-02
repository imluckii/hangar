/**
 * Pure day arithmetic for the range calendar. Every key is a local "YYYY-MM-DD"
 * and every step rebuilds a local Date, so a DST change never moves a cell to
 * the day before or after.
 */
import { localDayKey } from "./format.ts";
import { parseDay } from "./ranges.ts";

/** How many days the engine keeps; the calendar cannot offer more. */
export const RETAINED_DAYS = 30;

export interface MonthGrid {
  /** empty cells before the 1st, Monday-first */
  lead: number;
  /** days in the month */
  days: number;
}

export function monthGrid(y: number, m: number): MonthGrid {
  return {
    lead: (new Date(y, m, 1).getDay() + 6) % 7,
    days: new Date(y, m + 1, 0).getDate(),
  };
}

export function monthLabel(y: number, m: number): string {
  return new Intl.DateTimeFormat("en-US", { month: "long", year: "numeric" }).format(new Date(y, m, 1));
}

const LONG_DAY = new Intl.DateTimeFormat("en-US", { month: "long", day: "numeric", year: "numeric" });

/** "2026-11-20" -> "November 20, 2026" for screen readers. */
export function dayLabel(key: string): string {
  return LONG_DAY.format(parseDay(key));
}

export function stepDay(key: string, delta: number): string {
  const d = parseDay(key);
  return localDayKey(new Date(d.getFullYear(), d.getMonth(), d.getDate() + delta));
}

/** The same day-of-month a month away, clamped to the shorter month. */
export function stepMonth(key: string, delta: number): string {
  const d = parseDay(key);
  const y = d.getFullYear();
  const m = d.getMonth() + delta;
  const last = new Date(y, m + 1, 0).getDate();
  return localDayKey(new Date(y, m, Math.min(d.getDate(), last)));
}

/** Monday-based weekday of a key: 0 is Monday, 6 is Sunday. */
export function weekIndex(key: string): number {
  return (parseDay(key).getDay() + 6) % 7;
}

export function clampDay(key: string, min: string, max: string): string {
  return key < min ? min : key > max ? max : key;
}

/** Inclusive day count between two keys. */
export function spanDays(from: string, to: string): number {
  return Math.max(1, Math.round((parseDay(to).getTime() - parseDay(from).getTime()) / 86400_000) + 1);
}

/** A whole local day, n days from today: the calendar's floor. */
export function daysAgo(n: number, now = new Date()): string {
  return localDayKey(new Date(now.getFullYear(), now.getMonth(), now.getDate() - n));
}
