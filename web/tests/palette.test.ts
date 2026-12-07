import { test } from "node:test";
import assert from "node:assert/strict";
import {
  BUILTIN_PROVIDERS,
  PROVIDERS,
  providerColor,
  providerDirectory,
  providerLabel,
  providerLoginKind,
  noteProviderLabel,
  providerMeta,
  providerOrder,
  setProviderDirectory,
  subscribeProviders,
  tailCode,
} from "../src/lib/palette.ts";

const clear = () => setProviderDirectory([]);

test("tail codes compress model ids to registration marks", () => {
  assert.equal(tailCode("gpt-6.1-sol"), "6.1 SOL");
  assert.equal(tailCode("glm-5.3-flash"), "5.3 FLASH");
  assert.equal(tailCode("grok-4.7"), "4.7");
  assert.equal(tailCode("muse-ember-1.0"), "EMBER 1.0");
  assert.equal(tailCode("opencode-go/pulse-alpha-free"), "PULSE ALPHA");
  // a vendor namespace is routing chrome, never part of the model's name
  assert.equal(tailCode("zai-org/GLM-5.3-Flash"), "5.3 FLASH");
  assert.equal(tailCode("tinygrad/zai-org/GLM-5.3-Flash"), "5.3 FLASH");
  assert.equal(tailCode("qwen/Qwen3.8-Flash-Next"), "3.8 FLASH NEXT");
  assert.equal(tailCode(""), "—");
});

test("every provider resolves to a color", () => {
  for (const p of ["codex", "opencode-go", "zai", "grok", "claude", "nope"]) {
    assert.match(providerColor(p), /^#/);
  }
});

test("built-in labels are the fallback names, Tinygrad keeps its own, and nothing else is renamed", () => {
  clear();
  const labels = {
    codex: "Codex",
    claude: "Claude",
    grok: "Grok",
    "opencode-go": "OpenCode Go",
    zai: "Z.ai",
    cursor: "Cursor",
    tinygrad: "Tinygrad",
  };
  for (const [id, label] of Object.entries(labels)) assert.equal(providerLabel(id), label, id);
  // an unmapped provider shows its own name, in the neutral color
  assert.equal(providerLabel("acme-lab"), "acme-lab");
  assert.equal(providerColor("acme-lab"), providerColor("other"));
  // no provider at all
  assert.equal(providerLabel(undefined), "Unknown provider");
  assert.equal(providerLabel(""), "Unknown provider");
  assert.equal(providerColor(undefined), providerColor("other"));
  assert.equal(providerColor("nope"), providerColor("other"));
});

test("the fallback picker lists every built-in with its login kind and no Tinygrad entry", () => {
  clear();
  assert.deepEqual(
    BUILTIN_PROVIDERS.map((p) => `${p.id}:${p.login}`),
    ["codex:device", "claude:device", "grok:device", "opencode-go:key", "zai:key"],
  );
  assert.equal(providerLoginKind("claude"), "device");
  assert.equal(providerLoginKind("tinygrad"), "disabled"); // not a built-in to add any more
  assert.equal(providerLoginKind("never-heard-of"), "disabled");
  assert.equal(providerMeta("zai")?.kind, "builtin");
});

test("the engine's directory is the one source: its labels and login kinds win over the fallback", () => {
  clear();
  setProviderDirectory([
    { id: "codex", label: "Codex", kind: "builtin", login: "device", faces: ["chat"], activation: "active" },
    { id: "zai", label: "Z.ai", kind: "builtin", login: "disabled", faces: ["chat"], activation: "unavailable" },
    { id: "acme", label: "Acme Lab", kind: "custom", login: "key", faces: ["chat"], activation: "restart_required" },
  ]);
  assert.equal(providerLabel("acme"), "Acme Lab");
  assert.equal(providerMeta("acme")?.kind, "custom");
  assert.equal(providerMeta("acme")?.activation, "restart_required");
  assert.equal(providerLoginKind("zai"), "disabled");
  assert.equal(providerLoginKind("acme"), "key");
  // a built-in the directory left out still has its fallback name
  assert.equal(providerLabel("grok"), "Grok");
  // history keeps Tinygrad's name whether or not the directory lists it
  assert.equal(providerLabel("tinygrad"), "Tinygrad");
  assert.equal(providerColor("acme"), providerColor("other"), "a custom provider takes the neutral color");
  assert.deepEqual(providerDirectory().map((p) => p.id), ["codex", "zai", "acme"]);
});

test("a directory row the panel cannot read offers the least", () => {
  clear();
  setProviderDirectory([
    { id: "", label: "no id", kind: "builtin", login: "key", faces: [], activation: "active" },
    { id: "odd", label: "  ", kind: "custom", login: "telepathy" as never, faces: [], activation: "someday" as never },
    { id: "opencode-go", label: "", kind: "builtin", login: "key", faces: [], activation: "active" },
    null as never,
  ]);
  assert.deepEqual(providerDirectory().map((p) => `${p.id}:${p.label}:${p.login}:${p.activation}`), [
    "odd:odd:disabled:active",
    "opencode-go:OpenCode Go:key:active", // an empty label falls back to the built-in's name
  ]);
});

test("the directory snapshot changes reference only when the directory changes", () => {
  clear();
  const before = providerDirectory();
  let notified = 0;
  const stop = subscribeProviders(() => {
    notified += 1;
  });
  setProviderDirectory([]);
  assert.equal(providerDirectory(), before, "an empty directory after an empty one is no change");
  assert.equal(notified, 0);
  const rows = [
    { id: "acme", label: "Acme Lab", kind: "custom" as const, login: "key" as const, faces: [], activation: "active" as const },
  ];
  setProviderDirectory(rows);
  const after = providerDirectory();
  assert.notEqual(after, before);
  assert.equal(notified, 1);
  setProviderDirectory([...rows]);
  assert.equal(providerDirectory(), after, "the same directory is not a new snapshot");
  assert.equal(notified, 1, "and tells nobody");
  stop();
  setProviderDirectory([]);
  assert.equal(notified, 1, "an unsubscribed listener hears nothing");
});

test("provider order is the table's, and anything else sorts last", () => {
  assert.ok(providerOrder("codex") < providerOrder("claude"));
  assert.ok(providerOrder("claude") < providerOrder("grok"));
  assert.equal(providerOrder("acme"), providerOrder("other"));
  assert.equal(PROVIDERS.map((p) => p.id).includes("tinygrad"), true, "Tinygrad keeps its series hue");
});

test("a name the engine put on an account row stands in until the directory names the provider", () => {
  clear();
  noteProviderLabel("acme", " Acme Lab ");
  noteProviderLabel("", "no id");
  noteProviderLabel("blank", "   ");
  assert.equal(providerLabel("acme"), "Acme Lab");
  assert.equal(providerLabel("blank"), "blank"); // an empty label is no label
  // a name the engine sent beats the panel's own fallback for a built-in
  noteProviderLabel("zai", "Z.AI");
  assert.equal(providerLabel("zai"), "Z.AI");
  // and the directory beats both
  setProviderDirectory([
    { id: "zai", label: "Z.ai", kind: "builtin", login: "disabled", faces: [], activation: "unavailable" },
  ]);
  assert.equal(providerLabel("zai"), "Z.ai");
});
