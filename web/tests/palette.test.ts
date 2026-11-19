import { test } from "node:test";
import assert from "node:assert/strict";
import { tailCode, providerColor } from "../src/lib/palette.ts";

test("tail codes compress model ids to registration marks", () => {
  assert.equal(tailCode("gpt-6.1-sol"), "6.1 SOL");
  assert.equal(tailCode("glm-5.3-flash"), "5.3 FLASH");
  assert.equal(tailCode("grok-4.7"), "4.7");
  assert.equal(tailCode("muse-ember-1.0"), "EMBER 1.0");
  assert.equal(tailCode("opencode-go/pulse-alpha-free"), "PULSE ALPHA");
  assert.equal(tailCode(""), "—");
});

test("every provider resolves to a color", () => {
  for (const p of ["codex", "opencode-go", "zai", "grok", "nope"]) {
    assert.match(providerColor(p), /^#/);
  }
});
