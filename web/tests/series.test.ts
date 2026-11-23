import { test } from "node:test";
import assert from "node:assert/strict";
import {
  MODEL_CHART_TOKEN_THRESHOLD,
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
