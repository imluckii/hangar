import { test } from "node:test";
import assert from "node:assert/strict";
import {
  displayAccountName,
  displayAccountScope,
  displayEnvironmentName,
  displayKeyName,
  isEmailLike,
} from "../src/lib/identity.ts";

test("account labels never fall back to login identities or internal ids", () => {
  assert.equal(displayAccountName("Codex", "codex"), "Codex");
  assert.equal(displayAccountName("person@example.test", "codex"), "Codex");
  assert.equal(displayAccountName(undefined, "grok"), "Grok");
  assert.equal(displayAccountName("person@example.test", "cursor"), "Cursor");
  assert.equal(displayAccountName(undefined, undefined), "Other");
});

test("account scopes resolve live ids to labels and suppress stale ids", () => {
  assert.equal(displayAccountScope("codex-private-slug", "Codex"), "Codex");
  assert.equal(displayAccountScope("codex-private-slug"), "Codex");
  assert.equal(displayAccountScope("unknown-private-slug"), "Account");
  assert.equal(displayAccountScope("opencode-go-abc"), "OpenCode");
});

test("email-like API key and environment names are replaced in display", () => {
  assert.equal(displayKeyName("env-nas"), "env-nas");
  assert.equal(displayKeyName("person@example.test"), "API key");
  assert.equal(displayEnvironmentName("desktop"), "desktop");
  assert.equal(displayEnvironmentName("person@example.test"), "Environment");
  assert.equal(isEmailLike("person@example.test"), true);
  assert.equal(isEmailLike("Codex"), false);
});
