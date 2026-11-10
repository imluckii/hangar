import { test } from "node:test";
import assert from "node:assert/strict";
import { timePositions } from "../src/lib/chart.ts";
test("quota captures keep idle gaps proportional to elapsed time", () => {
  const points = [0, 1, 10].map((hour) => ({
    t: new Date(Date.UTC(2026, 0, 1, hour)).toISOString(),
  }));
  assert.deepEqual(timePositions(points), [0, 0.1, 1]);
  assert.deepEqual(timePositions([]), []);
  assert.deepEqual(timePositions([points[0]]), [0]);
  assert.deepEqual(timePositions([points[0], points[0]]), [0, 1]);
});
