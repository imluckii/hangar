import { test } from "node:test";
import assert from "node:assert/strict";
import {
  allowModelRows,
  groupModels,
  hiddenFromState,
} from "../src/lib/models.ts";

test("allowing one provider preserves the same id on another and absent models", () => {
  const models = [
    { provider: "codex", id: "shared/model", visible: false },
    { provider: "opencode-go", id: "shared/model", visible: false },
    { provider: "opencode-go", id: "zen-only", visible: true },
  ];
  const hidden = hiddenFromState({
    models,
    unknownHidden: ["claude/temporarily-unlisted"],
  });
  const next = allowModelRows(hidden, [models[0]], true);
  assert.deepEqual(next.sort(), [
    "claude/temporarily-unlisted",
    "opencode-go/shared/model",
  ]);
  assert.deepEqual(allowModelRows(next, models.slice(1), false).sort(), [
    "claude/temporarily-unlisted",
    "opencode-go/shared/model",
    "opencode-go/zen-only",
  ]);
});

test("a name search in a large catalog keeps whole-provider counts and bulk scope", () => {
  const models = Array.from({ length: 205 }, (_, i) => ({
    provider: "codex",
    id: `catalog-${i}`,
    displayName: i === 204 ? "Coding companion" : `Model ${i}`,
    visible: i < 2,
  }));
  const hidden = hiddenFromState({ models, unknownHidden: [] });
  const [group] = groupModels(models, hidden, "  CODING companion ");
  assert.equal(group.rows.length, 1);
  assert.equal(group.rows[0].id, "catalog-204");
  assert.equal(group.allRows.length, 205);
  assert.equal(group.allowed, 2);
  assert.deepEqual(allowModelRows(hidden, group.allRows, true), []);
  assert.deepEqual(groupModels(models, hidden, "missing name"), []);
  assert.equal(groupModels(models, hidden, "")[0].rows.length, 205);
});

test("a provider with no allowed models remains in the catalog", () => {
  const models = [
    { provider: "opencode-go", id: "only-model", visible: false },
  ];
  const groups = groupModels(
    models,
    hiddenFromState({ models, unknownHidden: [] }),
    "",
  );
  assert.equal(groups.length, 1);
  assert.equal(groups[0].allowed, 0);
  assert.equal(groups[0].rows.length, 1);
});
