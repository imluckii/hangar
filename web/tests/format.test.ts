import { test } from "node:test";
import assert from "node:assert/strict";
import { fmtCompact, fmtMs, isoMonday, resetSpan } from "../src/lib/format.ts";

test("compact figures read like a ledger", () => {
  assert.equal(fmtCompact(961_234_567), "961M");
  assert.equal(fmtCompact(1_490_000_000), "1.49B");
  assert.equal(fmtCompact(455_123), "455k");
  assert.equal(fmtCompact(999), "999");
});

test("latency formats", () => {
  assert.equal(fmtMs(820), "820ms");
  assert.equal(fmtMs(1420), "1.42s");
  assert.equal(fmtMs(45_012), "45.0s");
});

const H = 3600;

test("a reset a day or more out always carries its day", () => {
  // 24h..48h used to drop the whole day: "1d 6h" rendered as "6h 0m" and
  // "1d 0h" (24h 59m) as "59m", so a tomorrow reset read as an hour away.
  assert.equal(resetSpan(24 * H + 59 * 60), "1d 0h");
  assert.equal(resetSpan(25 * H + 31 * 60), "1d 1h");
  assert.equal(resetSpan(30 * H), "1d 6h");
  assert.equal(resetSpan(48 * H - 60), "1d 23h");
  assert.equal(resetSpan(48 * H), "2d 0h");
  assert.equal(resetSpan(6 * 24 * H + 12 * H), "6d 12h");
});

test("a reset under a day out keeps hours and minutes", () => {
  assert.equal(resetSpan(23 * H + 59 * 60), "23h 59m");
  assert.equal(resetSpan(5 * H), "5h");
  assert.equal(resetSpan(90 * 60 + 5), "1h 30m");
  assert.equal(resetSpan(54 * 60), "54m");
  assert.equal(resetSpan(-5), "0m");
});

test("grok's real weekly window read as tomorrow, not as the hour hand", () => {
  // Live window reported by xAI on 2026-11-23: period end Tue 20:01 IST.
  const end = Date.parse("2026-11-24T14:31:17.404Z");
  const seenAt = Date.parse("2026-11-23T13:31:54Z"); // Mon 19:01:54 IST
  assert.equal(resetSpan((end - seenAt) / 1000), "1d 0h");
});

test("iso monday is a monday", () => {
  const d = isoMonday(new Date("2026-11-19T10:00:00Z")); // Thursday
  assert.equal(d.getUTCDay(), 1);
  assert.equal(d.toISOString().slice(0, 10), "2026-11-16");
});
