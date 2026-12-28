import assert from "node:assert/strict";
import { test } from "node:test";

import { axisMax, axisTop } from "../src/charts/scale.ts";

test("axisTop clears v and divides into clean ticks", () => {
  // a 2B top over three gridlines ticked at 1.33B/667M; it must become 3B
  assert.equal(axisTop(1.995e9, 3), 3e9);
  // whole units stay put: 3B over three lines is already 1B steps
  assert.equal(axisTop(3e9, 3), 3e9);
  // small scales: 44.1 becomes 45 (15-step ticks), not 50 (16.67-step)
  assert.equal(axisTop(44.1, 3), 45);
  // half-steps are clean: 150 over three lines is 50-step
  assert.equal(axisTop(145, 3), 150);
  // zero and garbage fall back to a usable 1
  assert.equal(axisTop(0, 3), 1);
  assert.equal(axisTop(Number.NaN, 3), 1);
});

test("axisMax keeps the 5% headroom rule on a clean top", () => {
  // max 1.9B -> 1.995B with headroom -> clean 3B top
  assert.equal(axisMax([1.9e9], 3), 3e9);
  // a flat zero series still yields a usable scale
  assert.equal(axisMax([0], 3), 1);
});

test("the four-interval chart keeps headroom without doubling the scale", () => {
  assert.equal(axisMax([104e6], 4), 120e6);
  assert.equal(axisMax([1520], 4), 1600);
});
