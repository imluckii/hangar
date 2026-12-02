import { test } from "node:test";
import assert from "node:assert/strict";
import {
  DEFAULT_RANGE,
  isAll,
  periodName,
  presetRange,
  rangeKey,
  rangeLabel,
  resolveWindow,
  type CustomRange,
} from "../src/lib/ranges.ts";

/* ---------- presets ---------- */

test("the four presets keep the bucket and title they always had", () => {
  // a fixed local noon, so a timezone cannot move the day boundaries
  const now = new Date(2026, 11, 2, 12, 34, 0);
  const h = resolveWindow(presetRange("24h"), now);
  assert.equal(h.bucket, "hour");
  assert.equal(h.title, "Last 24 hours");
  assert.equal(h.to.getTime(), new Date(Math.floor(now.getTime() / 3600_000) * 3600_000).getTime());

  const w = resolveWindow(presetRange("7d"), now);
  assert.equal(w.bucket, "day");
  assert.equal(w.from.getTime(), new Date(2026, 10, 26, 0, 0, 0).getTime());

  const m = resolveWindow(presetRange("30d"), now);
  assert.equal(m.from.getTime(), new Date(2026, 10, 3, 0, 0, 0).getTime());

  const all = resolveWindow(presetRange("all"), now);
  assert.equal(all.title, "All data");
  assert.equal(isAll(presetRange("all")), true);
  assert.equal(isAll(DEFAULT_RANGE), false);
});

/* ---------- custom ---------- */

test("a custom range is inclusive of both days and stays open through today", () => {
  const now = new Date(2026, 11, 2, 15, 20, 0);
  const range: CustomRange = { kind: "custom", from: "2026-11-28", to: "2026-12-02" };
  const w = resolveWindow(range, now);
  assert.equal(w.from.getTime(), new Date(2026, 10, 28, 0, 0, 0).getTime());
  // the end day is today: the window runs to the clock, not to its midnight
  assert.equal(w.to.getTime(), now.getTime());
  assert.equal(w.bucket, "day");
  assert.equal(w.title, "Nov 28 → Dec 2");
});

test("a custom range that ended in the past closes at the next midnight", () => {
  const now = new Date(2026, 11, 2, 15, 20, 0);
  const range: CustomRange = { kind: "custom", from: "2026-11-20", to: "2026-11-22" };
  const w = resolveWindow(range, now);
  assert.equal(w.from.getTime(), new Date(2026, 10, 20, 0, 0, 0).getTime());
  assert.equal(w.to.getTime(), new Date(2026, 10, 23, 0, 0, 0).getTime());
});

test("a two-day custom span is charted hourly; three days and up, daily", () => {
  const now = new Date(2026, 11, 2, 15, 20, 0);
  const two: CustomRange = { kind: "custom", from: "2026-12-01", to: "2026-12-02" };
  assert.equal(resolveWindow(two, now).bucket, "hour");
  const three: CustomRange = { kind: "custom", from: "2026-11-30", to: "2026-12-02" };
  assert.equal(resolveWindow(three, now).bucket, "day");
});

test("a custom range across years keeps both years in its label", () => {
  const now = new Date(2026, 1, 3, 12, 0, 0);
  const range: CustomRange = { kind: "custom", from: "2025-12-28", to: "2026-01-03" };
  assert.equal(rangeLabel(range, now), "Dec 28, 2025 → Jan 3, 2026");
});

test("the delta period for a custom span names the span it compares against", () => {
  const now = new Date(2026, 11, 2, 15, 20, 0);
  const week: CustomRange = { kind: "custom", from: "2026-11-26", to: "2026-12-02" };
  assert.equal(periodName(week, now), "the previous 7 days");
  const hours: CustomRange = { kind: "custom", from: "2026-12-01", to: "2026-12-02" };
  assert.equal(periodName(hours, now), "the previous 39 hours");
});

/* ---------- identity ---------- */

test("a range key is stable for the same span and distinct across spans", () => {
  assert.equal(rangeKey(presetRange("30d")), "p:30d");
  assert.notEqual(rangeKey(presetRange("7d")), rangeKey(presetRange("30d")));
  assert.equal(rangeKey({ kind: "custom", from: "2026-11-01", to: "2026-11-09" }), "c:2026-11-01:2026-11-09");
});
