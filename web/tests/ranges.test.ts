import { test } from "node:test";
import assert from "node:assert/strict";
import {
  DEFAULT_RANGE,
  INSIGHTS_DEFAULT_RANGE,
  INSIGHTS_HORIZON_MS,
  INSIGHTS_RANGES,
  RANGES,
  isAll,
  isElapsed,
  periodName,
  periodShort,
  presetRange,
  previousWindow,
  windowDays,
  rangeFromKey,
  rangeKey,
  rangeLabel,
  rangeSpanMs,
  resolveWindow,
  sectionQuery,
  type CustomRange,
} from "../src/lib/ranges.ts";

/* ---------- presets ---------- */

test("calendar presets resolve in local time and All time is the default", () => {
  const now = new Date(2026, 11, 5, 12, 34, 0);
  const cases = [
    ["today", new Date(2026, 11, 5), "hour", "Today", "Dec 5"],
    ["week", new Date(2026, 10, 30), "day", "This week", "Nov 30 – Dec 5"],
    ["month", new Date(2026, 11, 1), "day", "This month", "Dec 1 – Dec 5"],
  ] as const;
  for (const [id, from, bucket, title, caption] of cases) {
    const window = resolveWindow(presetRange(id), now);
    assert.deepEqual(window, { from, to: now, bucket, title });
    assert.equal(windowDays(window), caption);
    const before = previousWindow(window);
    assert.equal(before.to.getTime(), from.getTime());
    assert.equal(before.to.getTime() - before.from.getTime(), now.getTime() - from.getTime());
  }
  assert.equal(isAll(DEFAULT_RANGE), true);
  assert.equal(resolveWindow(DEFAULT_RANGE, now).title, "All time");
  assert.equal(periodName(DEFAULT_RANGE, now), "");
});

test("week and month switch from hourly to daily at 48 elapsed hours", () => {
  assert.equal(resolveWindow(presetRange("week"), new Date(2026, 11, 1, 23)).bucket, "hour");
  assert.equal(resolveWindow(presetRange("week"), new Date(2026, 11, 2)).bucket, "day");
  assert.equal(resolveWindow(presetRange("month"), new Date(2026, 11, 2, 23)).bucket, "hour");
  assert.equal(resolveWindow(presetRange("month"), new Date(2026, 11, 3)).bucket, "day");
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

test("a delta's short period is the words that fit beside a figure", () => {
  const now = new Date(2026, 11, 5, 12, 34, 0);
  assert.equal(periodShort(presetRange("today"), now), "yesterday");
  assert.equal(periodShort(presetRange("week"), now), "last week");
  assert.equal(periodShort(presetRange("month"), now), "last month");
  assert.equal(periodShort(DEFAULT_RANGE, now), "");
  const week: CustomRange = { kind: "custom", from: "2026-11-26", to: "2026-12-02" };
  assert.equal(periodShort(week, new Date(2026, 11, 2, 15, 20, 0)), "previous 7 days");
});

/* ---------- identity ---------- */

test("a range key is stable for the same span and distinct across spans", () => {
  assert.equal(rangeKey(presetRange("month")), "p:month");
  assert.notEqual(rangeKey(presetRange("week")), rangeKey(presetRange("month")));
  assert.equal(rangeKey({ kind: "custom", from: "2026-11-01", to: "2026-11-09" }), "c:2026-11-01:2026-11-09");
});

/* ---------- Insights: elapsed windows of its own ---------- */

test("Insights opens on the last 24 hours, and offers only windows inside the API's horizon", () => {
  // the read that always fits the engine's budget; Usage's default is untouched
  assert.equal(isAll(DEFAULT_RANGE), true);
  assert.deepEqual(INSIGHTS_DEFAULT_RANGE, { kind: "preset", id: "24h" });
  assert.deepEqual(INSIGHTS_RANGES.map((r) => [r.id, r.label]), [
    ["24h", "Last 24 hours"],
    ["7d", "Last 7 days"],
    ["30d", "Last 30 days"],
  ]);
  // Usage keeps its four; neither list borrows from the other
  assert.deepEqual(RANGES.map((r) => r.id), ["today", "week", "month", "all"]);
  assert.equal(INSIGHTS_HORIZON_MS, 30 * 86_400_000);
});

test("an elapsed preset runs back from the clock to the same time of day", () => {
  const now = new Date(2026, 11, 7, 1, 3, 0);
  const cases = [
    ["24h", 86_400_000, "hour", "Last 24 hours"],
    ["7d", 7 * 86_400_000, "day", "Last 7 days"],
    ["30d", INSIGHTS_HORIZON_MS, "day", "Last 30 days"],
  ] as const;
  for (const [id, ms, bucket, label] of cases) {
    assert.deepEqual(resolveWindow(presetRange(id), now), {
      from: new Date(now.getTime() - ms), to: now, bucket, title: label,
    });
  }
  assert.equal(rangeLabel(INSIGHTS_DEFAULT_RANGE), "Last 24 hours");
  assert.equal(rangeLabel(presetRange("30d")), "Last 30 days");
  // nothing upstream of an elapsed window to compare against
  assert.equal(periodName(presetRange("24h"), now), "");
});

test("a selection is longer than a day exactly when its window is", () => {
  const now = new Date(2026, 11, 7, 15, 20, 0);
  assert.equal(rangeSpanMs(presetRange("24h"), now), 86_400_000);
  assert.equal(rangeSpanMs(presetRange("7d"), now) > 86_400_000, true);
  assert.equal(rangeSpanMs(presetRange("30d"), now), INSIGHTS_HORIZON_MS);
  // yesterday midnight to the clock is 39h20m: longer; today alone is 15h20m: not
  assert.equal(rangeSpanMs({ kind: "custom", from: "2026-12-06", to: "2026-12-07" }, now) > 86_400_000, true);
  assert.equal(rangeSpanMs({ kind: "custom", from: "2026-12-07", to: "2026-12-07" }, now) > 86_400_000, false);
});

test("a section read asks for the preset by name, never the wire's default", () => {
  assert.deepEqual(sectionQuery(presetRange("24h")), { window: "24h" });
  assert.deepEqual(sectionQuery(presetRange("7d")), { window: "7d" });
  assert.deepEqual(sectionQuery(presetRange("30d")), { window: "30d" });
});

test("a custom span goes as both ends in seconds, inside the last 30x24h", () => {
  const now = new Date(2026, 11, 7, 15, 20, 0);
  // a span that ended in the past closes at its next midnight
  const closed = sectionQuery({ kind: "custom", from: "2026-12-05", to: "2026-12-06" }, now);
  assert.deepEqual(closed, {
    from: Math.floor(new Date(2026, 11, 5).getTime() / 1000),
    to: Math.floor(new Date(2026, 11, 7).getTime() / 1000),
  });
  // a span through today runs to the clock
  const open = sectionQuery({ kind: "custom", from: "2026-12-06", to: "2026-12-07" }, now) as { from: number; to: number };
  assert.equal(open.from, Math.floor(new Date(2026, 11, 6).getTime() / 1000));
  assert.equal(open.to, Math.floor(now.getTime() / 1000));
});

test("a span that reaches past the horizon is pulled back inside, never sent to be refused", () => {
  const now = new Date(2026, 11, 7, 15, 20, 0);
  // 40 days back: the start is clamped to the horizon, the end stays
  const clamped = sectionQuery({ kind: "custom", from: "2026-10-28", to: "2026-11-20" }, now) as { from: number; to: number };
  const horizon = Math.floor(now.getTime() / 1000) - INSIGHTS_HORIZON_MS / 1000;
  assert.equal(clamped.from, horizon);
  assert.ok(clamped.to > clamped.from);
  // entirely before the horizon: read the whole horizon instead
  assert.deepEqual(sectionQuery({ kind: "custom", from: "2026-10-01", to: "2026-10-03" }, now), { window: "30d" });
});

test("a Usage preset on a section read becomes the window of its own length, never `all`", () => {
  const now = new Date(2026, 11, 7, 15, 20, 0);
  assert.deepEqual(sectionQuery(presetRange("today"), now), { window: "24h" });
  assert.deepEqual(sectionQuery(presetRange("week"), now), { window: "7d" });
  assert.deepEqual(sectionQuery(presetRange("month"), now), { window: "30d" });
  assert.deepEqual(sectionQuery(presetRange("all"), now), { window: "30d" });
  for (const range of [presetRange("today"), presetRange("week"), presetRange("month"), presetRange("all")]) {
    const q = sectionQuery(range, now) as Record<string, unknown>;
    assert.notEqual(q.window, "all");
  }
});

test("every range's key spells it again", () => {
  for (const range of [presetRange("today"), INSIGHTS_DEFAULT_RANGE, presetRange("30d")]) {
    assert.deepEqual(rangeFromKey(rangeKey(range)), range);
  }
  const custom: CustomRange = { kind: "custom", from: "2026-11-28", to: "2026-12-02" };
  assert.deepEqual(rangeFromKey(rangeKey(custom)), custom);
  // a key no range spells is nothing, not a guess
  assert.equal(rangeFromKey("p:yesterday"), null);
  assert.equal(rangeFromKey("plan-limits"), null);
  assert.equal(rangeFromKey("c:x"), null);
  assert.ok(isElapsed("24h") && isElapsed("30d"));
  assert.equal(isElapsed("all"), false);
});
