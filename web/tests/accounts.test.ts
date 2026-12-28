import { test } from "node:test";
import assert from "node:assert/strict";
import type { Account } from "../src/api/types.ts";
import {
  canReauthAccount,
  formatAuthCompletion,
  isAuthStale,
  staleAuthDetail,
  staleAuthHint,
} from "../src/lib/accounts.ts";
import { setProviderDirectory, type ProviderMeta } from "../src/lib/palette.ts";

const directory: ProviderMeta[] = [
  { id: "codex", label: "Codex", kind: "builtin", login: "device", activation: "active" },
  { id: "claude", label: "Claude", kind: "builtin", login: "device", activation: "active" },
  { id: "grok", label: "Grok", kind: "builtin", login: "device", activation: "active" },
  { id: "opencode-go", label: "OpenCode Go", kind: "builtin", login: "key", activation: "active" },
  { id: "zai", label: "Z.ai", kind: "builtin", login: "disabled", activation: "unavailable" },
  { id: "acme", label: "Acme Lab", kind: "custom", login: "key", activation: "active" },
  { id: "pending", label: "Pending", kind: "custom", login: "key", activation: "restart_required" },
];

const base = (over: Partial<Account> = {}): Account => ({
  id: "codex-dana",
  provider: "codex",
  label: "Dana",
  state: "active",
  ...over,
});

test("isAuthStale detects auth cooldowns, credential errors and 401/403 quota polls", () => {
  assert.equal(isAuthStale(base()), false);
  assert.equal(isAuthStale(base({ state: "paused", reason: "paused by admin" })), false);
  // Rate-limit cooldown is not stale auth.
  assert.equal(
    isAuthStale(base({ state: "cooldown", cooldown_class: "quota", reason: "rate limited (429), clears in 4m" })),
    false,
  );
  assert.equal(isAuthStale(base({ state: "error", reason: "quota check timed out" })), false);
  assert.equal(isAuthStale(base({ state: "error", reason: "provider not registered" })), false);
  assert.equal(isAuthStale(base({ state: "error", reason: "invalid API key" })), true);
  // Explicit class=auth cooldown is stale auth.
  assert.equal(
    isAuthStale(base({ state: "cooldown", cooldown_class: "auth", reason: "authentication failed (401), retry after 5m0s" })),
    true,
  );
  // Legacy engine without cooldown_class falls back to auth reason text.
  assert.equal(
    isAuthStale(base({ state: "cooldown", reason: "authentication failed (401), retry after 5m0s" })),
    true,
  );
  // Missing auth file error is stale auth, while a pending restart is not.
  assert.equal(isAuthStale(base({ state: "error", reason: "auth file missing: /data/codex-dana.json" })), true);
  assert.equal(
    isAuthStale(base({ id: "pending", provider: "pending", state: "error", reason: "provider not registered", activation: "restart_required" })),
    false,
  );
  // Polled wham 401/403 marks stale auth even if the account was paused by hand.
  assert.equal(
    isAuthStale(
      base({
        state: "paused",
        quota: {
          provider: "codex",
          account_id: "codex-dana",
          windows: [],
          stale: true,
          connected: false,
          error: "usage check failed (upstream status 401)",
        },
      }),
    ),
    true,
  );
  // A transient 502 or timeout quota poll is not stale auth.
  assert.equal(
    isAuthStale(
      base({
        quota: {
          provider: "codex",
          account_id: "codex-dana",
          windows: [],
          stale: true,
          connected: false,
          error: "usage check timed out",
        },
      }),
    ),
    false,
  );
});

test("canReauthAccount respects provider login mode and activation", () => {
  setProviderDirectory([]);
  assert.equal(canReauthAccount(base({ provider: "codex" }), directory), "device");
  assert.equal(canReauthAccount(base({ provider: "opencode-go" }), directory), "key");
  assert.equal(canReauthAccount(base({ provider: "acme" }), directory), "key");
  assert.equal(canReauthAccount(base({ provider: "zai", activation: "unavailable" }), directory), null);
  assert.equal(canReauthAccount(base({ provider: "pending", activation: "restart_required" }), directory), null);
});

test("staleAuthHint and staleAuthDetail phrase missing vs expired credentials honestly", () => {
  const missing = base({ state: "error", reason: "auth file missing: /data/codex-dana.json" });
  assert.equal(staleAuthHint(missing, "device"), "Credentials missing · re-authenticate");
  assert.equal(staleAuthDetail(missing, "device"), "auth file missing: /data/codex-dana.json");

  const expiredKey = base({
    provider: "acme",
    state: "cooldown",
    cooldown_class: "auth",
    reason: "authentication failed (401), retry after 5m0s",
  });
  assert.equal(staleAuthHint(expiredKey, "key"), "Authentication expired · update API key");
  assert.equal(staleAuthDetail(expiredKey, "key"), "authentication failed (401), retry after 5m0s");

  assert.equal(staleAuthHint(base(), "device"), null);
});

test("formatAuthCompletion sentence-cases engine messages and falls back by mode", () => {
  assert.equal(formatAuthCompletion("account re-authenticated", true), "Account re-authenticated");
  assert.equal(formatAuthCompletion("account added", false), "Account added");
  assert.equal(formatAuthCompletion("Account added", false), "Account added");
  assert.equal(formatAuthCompletion("", true), "Account re-authenticated");
  assert.equal(formatAuthCompletion(undefined, false), "Account added");
});
