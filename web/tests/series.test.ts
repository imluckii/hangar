import { test } from "node:test";
import assert from "node:assert/strict";
import {
  MODEL_CHART_TOKEN_THRESHOLD,
  cumulativeStacks,
  cumulativeTotal,
  cumulativeValues,
  eligibleModelGroups,
} from "../src/lib/series.ts";

interface Row {
  group: string;
  input_tokens: number;
  output_tokens: number;
}

const tokens = (r: Row) => r.input_tokens + r.output_tokens;
const eligible = (rows: Row[], pinned: string[] = []) =>
  eligibleModelGroups(rows, { groupOf: (r) => r.group, tokensOf: tokens, pinned });

test("model chart threshold: under, at, and over 1M tokens", () => {
  assert.equal(MODEL_CHART_TOKEN_THRESHOLD, 1_000_000);
  const rows: Row[] = [
    { group: "below", input_tokens: 999_999, output_tokens: 0 },
    { group: "at", input_tokens: 600_000, output_tokens: 400_000 },
    { group: "above", input_tokens: 1_200_000, output_tokens: 300_000 },
  ];
  const got = eligible(rows);
  assert.equal(got.has("below"), false);
  assert.equal(got.has("at"), true);
  assert.equal(got.has("above"), true);
});

test("model chart threshold accumulates across buckets in the range", () => {
  const rows: Row[] = [
    { group: "split", input_tokens: 400_000, output_tokens: 100_000 },
    { group: "split", input_tokens: 300_000, output_tokens: 200_000 },
  ];
  // 500k + 500k = 1M across two buckets: included at the threshold.
  assert.equal(eligible(rows).has("split"), true);
  // Drop one bucket (a narrower range) and the model falls below.
  assert.equal(eligible(rows.slice(0, 1)).has("split"), false);
});

test("model chart threshold re-evaluates when the selected range changes", () => {
  const week: Row[] = [{ group: "glm-5.3", input_tokens: 1_200_000, output_tokens: 50_000 }];
  const day: Row[] = [{ group: "glm-5.3", input_tokens: 400_000, output_tokens: 50_000 }];
  assert.equal(eligible(week).has("glm-5.3"), true);
  assert.equal(eligible(day).has("glm-5.3"), false);
});

test("a pin overrides the model chart threshold", () => {
  const rows: Row[] = [
    { group: "gpt-6.2-sol", input_tokens: 90_000, output_tokens: 10_000 },
    { group: "tiny", input_tokens: 5_000, output_tokens: 0 },
  ];
  const got = eligible(rows, ["gpt-6.2-sol"]);
  assert.equal(got.has("gpt-6.2-sol"), true);
  assert.equal(got.has("tiny"), false);
});

test("cumulative values are monotonically nondecreasing with sparse buckets", () => {
  const values = cumulativeValues([3, null, 0, 4, null, 2]);
  assert.deepEqual(values, [3, 3, 3, 7, 7, 9]);
  for (let i = 1; i < values.length; i++) assert.ok(values[i] >= values[i - 1]);
});

test("cumulative stacks end at the selected-range total", () => {
  // Deterministic 7-bucket fixture, one provider skipping a bucket.
  const daily = [
    { key: "codex", label: "Codex", color: "#1", values: [10, 20, 0, 15, 5, 0, 25] },
    { key: "zai", label: "Z.ai", color: "#2", values: [0, 4, null, 6, 0, 8, 2] },
  ];
  const rangeTotal = daily.reduce(
    (sum, st) => sum + st.values.reduce<number>((s, v) => s + (typeof v === "number" ? v : 0), 0),
    0,
  );
  const cumulative = cumulativeStacks(daily);
  const perBucket = cumulative[0].values.map((_, i) =>
    cumulative.reduce((sum, st) => sum + (st.values[i] ?? 0), 0),
  );
  for (let i = 1; i < perBucket.length; i++) assert.ok(perBucket[i] >= perBucket[i - 1]);
  assert.equal(perBucket[perBucket.length - 1], rangeTotal);
  assert.equal(cumulativeTotal(daily), rangeTotal);
  assert.equal(cumulative[0].label, "Codex");
});
