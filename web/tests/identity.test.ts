import { test } from "node:test";
import assert from "node:assert/strict";
import {
  displayAccountName,
  displayAccountScope,
  displayEnvironmentName,
  displayKeyName,
  isEmailLike,
  rememberAccounts,
} from "../src/lib/identity.ts";
import { providerLabel, setProviderDirectory } from "../src/lib/palette.ts";

const clear = () => {
  setProviderDirectory([]);
  rememberAccounts([]);
};

test("account labels never fall back to login identities or internal ids", () => {
  clear();
  assert.equal(displayAccountName("Codex", "codex"), "Codex");
  assert.equal(displayAccountName("person@example.test", "codex"), "Codex");
  assert.equal(displayAccountName(undefined, "grok"), "Grok");
  assert.equal(displayAccountName("person@example.test", "cursor"), "Cursor");
  // the built-in names are the one table's (BOTH-03): the drift is gone
  assert.equal(displayAccountName(undefined, "opencode-go"), "OpenCode Go");
  assert.equal(displayAccountName(undefined, "zai"), "Z.ai");
  assert.equal(displayAccountName(undefined, "claude"), "Claude");
  // an operator's label is theirs, whatever the provider is called
  assert.equal(displayAccountName("Tiny Corp LLM", "tinygrad"), "Tiny Corp LLM");
  assert.equal(displayAccountName(undefined, undefined), "Unknown provider");
  assert.equal(displayAccountName(undefined, ""), "Unknown provider");
});

test("an account without a usable label takes its provider's live name", () => {
  clear();
  setProviderDirectory([
    { id: "acme", label: "Acme Lab", kind: "custom", login: "key", faces: [], activation: "active" },
  ]);
  // the same name in every list: the palette and the account row read one table
  assert.equal(displayAccountName(undefined, "acme"), "Acme Lab");
  assert.equal(displayAccountName("person@example.test", "acme"), providerLabel("acme"));
  assert.equal(providerLabel("acme"), "Acme Lab");
});

test("account scopes resolve live ids to labels and suppress stale ids", () => {
  clear();
  assert.equal(displayAccountScope("codex-private-slug", "Codex"), "Codex");
  assert.equal(displayAccountScope("codex-private-slug"), "Codex");
  assert.equal(displayAccountScope("unknown-private-slug"), "Account");
  assert.equal(displayAccountScope("opencode-go-abc"), "OpenCode Go");
});

test("a scope id that is a provider's own reads as that provider (CP-10)", () => {
  clear();
  assert.equal(displayAccountScope("tinygrad"), "Tinygrad");
  assert.equal(displayAccountScope("grok"), "Grok");
  // a custom id is never parsed apart: only metadata names it
  assert.equal(displayAccountScope("tinygrad-abc"), "Account");
  assert.equal(displayAccountScope("acme-lab-east"), "Account");
});

test("server metadata names a scope before any spelling does", () => {
  clear();
  setProviderDirectory([
    { id: "acme", label: "Acme Lab", kind: "custom", login: "key", faces: [], activation: "active" },
  ]);
  rememberAccounts([
    { id: "acme-lab-east", label: "", provider: "acme", state: "active" },
    { id: "codex-private-slug", label: "person@example.test", provider: "codex", state: "active" },
  ]);
  assert.equal(displayAccountScope("acme-lab-east"), "Acme Lab");
  assert.equal(displayAccountScope("codex-private-slug"), "Codex");
  // the listing is replaced whole: an account that is gone is not remembered
  rememberAccounts([]);
  assert.equal(displayAccountScope("acme-lab-east"), "Account");
  // a malformed listing changes nothing and never throws
  rememberAccounts(null);
  rememberAccounts([null as never, { nope: true } as never]);
  assert.equal(displayAccountScope("codex-private-slug"), "Codex");
});

test("email-like API key and environment names are replaced in display", () => {
  assert.equal(displayKeyName("env-nas"), "env-nas");
  assert.equal(displayKeyName("person@example.test"), "API key");
  assert.equal(displayEnvironmentName("desktop"), "desktop");
  assert.equal(displayEnvironmentName("person@example.test"), "Environment");
  assert.equal(isEmailLike("person@example.test"), true);
  assert.equal(isEmailLike("Codex"), false);
});

test("a provider the directory has not named takes the name its account row carries", () => {
  clear();
  rememberAccounts([{ id: "acme", provider: "acme", label: "", state: "active", provider_label: "Acme Lab" }]);
  assert.equal(displayAccountName(undefined, "acme"), "Acme Lab");
  assert.equal(providerLabel("acme"), "Acme Lab"); // the palette, the legends and the row agree
  assert.equal(displayAccountScope("acme"), "Acme Lab");
});
