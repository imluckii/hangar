import { test } from "node:test";
import assert from "node:assert/strict";
import { BOARD_FOLD_MIN_ROWS, BOARD_FOLD_TOKENS, foldBoard, showMore } from "../src/lib/fold.ts";

const M = 1_000_000;
const names = (rows: { name: string }[]) => rows.map((r) => r.name);
const row = (name: string, tokens: number) => ({ name, tokens });
/** A volume-sorted board: tokens descend with the name. */
const board = (tokens: number[]) => tokens.map((t, i) => row(`m${i}`, t));

test("each board keeps rows over its own token floor", () => {
  assert.equal(BOARD_FOLD_TOKENS.model, 200 * M);
  assert.equal(BOARD_FOLD_TOKENS.provider, 450 * M);
  assert.equal(BOARD_FOLD_TOKENS.account, 500 * M);
  const rows = board([950 * M, 451 * M, 450 * M, 200 * M, 199 * M, 1 * M]);
  // minRows 0 isolates the floor: only what is strictly over it stays up
  const by = (floor: number) =>
    names(foldBoard(rows, { tokensOf: (r) => r.tokens, floor, minRows: 0 }).shown);
  assert.deepEqual(by(BOARD_FOLD_TOKENS.provider), ["m0", "m1"]);
  assert.deepEqual(by(BOARD_FOLD_TOKENS.account), ["m0"]);
});

test("a row must be strictly over the floor: at the floor it folds", () => {
  const rows = board([200 * M + 1, 200 * M, 200 * M - 1, 1]);
  const { shown, hidden } = foldBoard(rows, {
    tokensOf: (r) => r.tokens,
    floor: BOARD_FOLD_TOKENS.model,
    minRows: 1,
  });
  assert.deepEqual(names(shown), ["m0"]);
  assert.deepEqual(names(hidden), ["m1", "m2", "m3"]);
});

test("a quiet range still shows its top rows and folds the rest", () => {
  const rows = board([120 * M, 90 * M, 40 * M, 30 * M, 10 * M]);
  const { shown, hidden } = foldBoard(rows, { tokensOf: (r) => r.tokens, floor: BOARD_FOLD_TOKENS.model });
  assert.equal(shown.length, BOARD_FOLD_MIN_ROWS);
  assert.deepEqual(names(shown), ["m0", "m1", "m2"]);
  assert.deepEqual(names(hidden), ["m3", "m4"]);
});

test("a board with no more rows than the minimum never folds", () => {
  for (const tokens of [[500], [500, 1], [1, 1, 1]]) {
    const { shown, hidden } = foldBoard(board(tokens), {
      tokensOf: (r) => r.tokens,
      floor: BOARD_FOLD_TOKENS.model,
    });
    assert.equal(shown.length, tokens.length);
    assert.deepEqual(hidden, []);
  }
});

test("the floor re-evaluates against the selected range", () => {
  const month = board([400 * M, 300 * M, 250 * M, 150 * M, 80 * M, 20 * M]);
  const day = board([30 * M, 22 * M, 18 * M, 11 * M, 6 * M, 2 * M]);
  const split = (rows: ReturnType<typeof board>) => foldBoard(rows, { tokensOf: (r) => r.tokens, floor: BOARD_FOLD_TOKENS.model });
  assert.deepEqual(names(split(month).shown), ["m0", "m1", "m2"]);
  assert.deepEqual(names(split(month).hidden), ["m3", "m4", "m5"]);
  // a day of the same traffic keeps only the minimum
  assert.deepEqual(names(split(day).shown), ["m0", "m1", "m2"]);
  assert.deepEqual(names(split(day).hidden), ["m3", "m4", "m5"]);
});

test("a kept row stays up whatever it carries, in its board position", () => {
  // a pinned, barely-used model leads the Models board
  const rows = [row("pinned", 2 * M), ...board([900 * M, 100 * M, 60 * M, 5 * M])];
  const { shown, hidden } = foldBoard(rows, {
    tokensOf: (r) => r.tokens,
    floor: BOARD_FOLD_TOKENS.model,
    keep: (r) => r.name === "pinned",
  });
  // pinned + the one row over the floor, then the largest remaining rows fill to three
  assert.deepEqual(names(shown), ["pinned", "m0", "m1"]);
  assert.deepEqual(names(hidden), ["m2", "m3"]);
});

test("the minimum is a floor, not a cap: every row over it stays up", () => {
  const rows = board([900, 800, 700, 600, 500, 400, 300].map((t) => t * M));
  const { shown, hidden } = foldBoard(rows, { tokensOf: (r) => r.tokens, floor: 250 * M });
  assert.equal(shown.length, 7);
  assert.deepEqual(hidden, []);
});

test("both halves keep board order, whatever the floors single out", () => {
  // not volume-sorted on purpose: only order preservation is under test
  const rows = board([5, 900, 1, 800, 0, 700, 2].map((t) => t * M));
  const { shown, hidden } = foldBoard(rows, { tokensOf: (r) => r.tokens, floor: 250 * M });
  assert.deepEqual(names(shown), ["m1", "m3", "m5"]);
  assert.deepEqual(names(hidden), ["m0", "m2", "m4", "m6"]);
});

test("the disclosure counts only the rows still hidden on this screen", () => {
  const rows = board([8, 7, 6, 5, 4, 3]);
  for (const [minRows, label] of [[4, "Show 2 more models"], [5, "Show 1 more model"]] as const) {
    const { shown, hidden } = foldBoard(rows, { tokensOf: (r) => r.tokens, floor: BOARD_FOLD_TOKENS.model, minRows });
    assert.equal(shown.length, minRows);
    assert.equal(showMore(hidden.length, "model"), label);
  }
});
