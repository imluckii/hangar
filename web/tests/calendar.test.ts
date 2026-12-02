import { test } from "node:test";
import assert from "node:assert/strict";
import {
  RETAINED_DAYS,
  clampDay,
  dayLabel,
  daysAgo,
  monthGrid,
  monthLabel,
  spanDays,
  stepDay,
  stepMonth,
  weekIndex,
} from "../src/lib/calendar.ts";

test("a month grid is Monday-first and knows its length", () => {
  // 1 November 2026 is a Sunday, so six blank cells lead it
  assert.deepEqual(monthGrid(2026, 10), { lead: 6, days: 30 });
  // February 2026 begins on a Sunday too, and is not a leap month
  assert.deepEqual(monthGrid(2026, 1), { lead: 6, days: 28 });
  // February 2028 is a leap month
  assert.deepEqual(monthGrid(2028, 1).days, 29);
  // June 2026 begins on a Monday: no lead at all
  assert.deepEqual(monthGrid(2026, 5).lead, 0);
});

test("stepping a day crosses months and years, and survives a DST change", () => {
  assert.equal(stepDay("2026-11-30", 1), "2026-12-01");
  assert.equal(stepDay("2026-12-31", 1), "2027-01-01");
  assert.equal(stepDay("2026-01-01", -1), "2025-12-31");
  // US DST ends on 1 November 2026; a local rebuild must not slip a day
  assert.equal(stepDay("2026-10-31", 1), "2026-11-01");
  assert.equal(stepDay("2026-11-01", 1), "2026-11-02");
  // and starts again on 8 March 2026
  assert.equal(stepDay("2026-03-07", 1), "2026-03-08");
  assert.equal(stepDay("2026-03-08", 1), "2026-03-09");
});

test("stepping a month clamps to the shorter month", () => {
  assert.equal(stepMonth("2026-01-31", 1), "2026-02-28");
  assert.equal(stepMonth("2026-03-31", -1), "2026-02-28");
  assert.equal(stepMonth("2028-01-31", 1), "2028-02-29");
  assert.equal(stepMonth("2026-12-15", 1), "2027-01-15");
  assert.equal(stepMonth("2026-01-15", -1), "2025-12-15");
});

test("the weekday index is Monday-based", () => {
  assert.equal(weekIndex("2026-11-09"), 0); // Monday
  assert.equal(weekIndex("2026-11-14"), 5); // Saturday
  assert.equal(weekIndex("2026-11-15"), 6); // Sunday
});

test("clamping keeps a key inside the retained window", () => {
  assert.equal(clampDay("2026-10-01", "2026-11-03", "2026-12-02"), "2026-11-03");
  assert.equal(clampDay("2027-01-01", "2026-11-03", "2026-12-02"), "2026-12-02");
  assert.equal(clampDay("2026-11-20", "2026-11-03", "2026-12-02"), "2026-11-20");
});

test("a span is inclusive on both days", () => {
  assert.equal(spanDays("2026-11-20", "2026-11-20"), 1);
  assert.equal(spanDays("2026-11-20", "2026-11-26"), 7);
  // the 25-hour day when DST ends still counts once
  assert.equal(spanDays("2026-11-01", "2026-11-02"), 2);
});

test("the calendar's floor is the retained window", () => {
  const now = new Date(2026, 11, 2, 15, 20, 0);
  assert.equal(RETAINED_DAYS, 30);
  assert.equal(daysAgo(29, now), "2026-11-03");
  assert.equal(daysAgo(0, now), "2026-12-02");
  // and it is a local calendar day, not a 24-hour subtraction
  assert.equal(daysAgo(1, new Date(2026, 2, 8, 12, 0, 0)), "2026-03-07");
});

test("the visible labels name the month and the day", () => {
  assert.equal(monthLabel(2026, 10), "November 2026");
  assert.equal(monthLabel(2026, 0), "January 2026");
  assert.equal(dayLabel("2026-11-20"), "November 20, 2026");
});
