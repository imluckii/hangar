import { test } from "node:test";
import assert from "node:assert/strict";
import { fmtCompact, fmtMs, isoMonday } from "../src/lib/format.ts";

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

test("iso monday is a monday", () => {
  const d = isoMonday(new Date("2026-11-19T10:00:00Z")); // Thursday
  assert.equal(d.getUTCDay(), 1);
  assert.equal(d.toISOString().slice(0, 10), "2026-11-16");
});
