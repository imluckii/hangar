import { afterEach, test } from "node:test";
import assert from "node:assert/strict";
import { api, ApiError } from "../src/api/client.ts";
const original = globalThis.fetch;
afterEach(() => {
  globalThis.fetch = original;
});
const reply = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
test("unrelated routing saves preserve subminute durations and model overrides", async () => {
  const raw = {
    strategy: "fill-first",
    session_affinity: true,
    affinity_ttl: "30s",
    model_providers: { sample: "codex" },
    failover: { max_attempts: 2, cooldown: "1m30s", transient_statuses: [] },
  };
  let sent: Record<string, unknown> | undefined;
  globalThis.fetch = async (_url, init) => {
    if (init?.method === "PUT") sent = JSON.parse(String(init.body));
    return reply(raw);
  };
  const routing = await api.routing.get();
  routing.strategy = "round-robin";
  await api.routing.save(routing);
  assert.ok(sent);
  assert.equal(sent.affinity_ttl, "30s");
  assert.deepEqual(sent.model_providers, { sample: "codex" });
  assert.equal((sent.failover as { cooldown: string }).cooldown, "1m30s");
});
test("transport failures and invalid response bodies provide a next step", async () => {
  globalThis.fetch = async () => {
    throw new TypeError("Failed to fetch");
  };
  await assert.rejects(
    api.accounts.list(),
    (e) => e instanceof ApiError && e.message.includes("try again"),
  );
  globalThis.fetch = async () =>
    new Response("<html>failure</html>", {
      headers: { "Content-Type": "text/html" },
    });
  await assert.rejects(api.accounts.list(), /Retry the request/);
  globalThis.fetch = async () =>
    new Response("Service unavailable", { status: 503 });
  await assert.rejects(api.accounts.list(), /failed \(503\)\. Try again/);
});
test("usage chart includes the partial first bucket included in totals", async () => {
  globalThis.fetch = async (url) =>
    String(url).includes("/accounts")
      ? reply({ accounts: [] })
      : reply({
          rows: [
            {
              bucket: new Date(Date.now() - 24 * 3600000 - 30000).toISOString(),
              requests: 5,
              errors: 1,
              input_tokens: 7,
              output_tokens: 3,
              cached_tokens: 0,
              group: "sample",
            },
          ],
        });
  const usage = await api.usage("24h");
  assert.equal(usage.totals.requests, 5);
  assert.equal(usage.series[0].requests, 5);
});

test("device login cancellation survives document unload", async () => {
  let sent: RequestInit | undefined;
  globalThis.fetch = async (_url, init) => {
    sent = init;
    return reply({ ok: true });
  };
  await api.accounts.loginCancel("own-disposable-code");
  assert.equal(sent?.keepalive, true);
  assert.deepEqual(JSON.parse(String(sent?.body)), {
    device_code: "own-disposable-code",
  });
});

test("admin model rows retain supplied decision facts", async () => {
  globalThis.fetch = async () =>
    reply({
      models: [
        {
          provider: "codex",
          id: "shared",
          visible: false,
          display_name: "Coding model",
          context_window: 500000,
          reasoning_levels: ["low", "max"],
        },
      ],
      unknown_hidden: ["claude/absent"],
    });
  const state = await api.models.list();
  assert.deepEqual(state.models[0], {
    provider: "codex",
    id: "shared",
    visible: false,
    displayName: "Coding model",
    contextWindow: 500000,
    reasoningLevels: ["low", "max"],
  });
  assert.deepEqual(state.unknownHidden, ["claude/absent"]);
});

test("wrong current password is a form error; an expired admin session still signs out", async () => {
  const previousWindow = globalThis.window;
  const events = new EventTarget();
  let unauthenticated = 0;
  events.addEventListener("hangar:unauthed", () => unauthenticated++);
  globalThis.window = events as unknown as Window & typeof globalThis;
  try {
    globalThis.fetch = async () =>
      reply({ error: { message: "current password is wrong" } }, 401);
    await assert.rejects(
      api.auth.changePassword("wrong", "new-password"),
      /current password is wrong/,
    );
    assert.equal(unauthenticated, 0);
    globalThis.fetch = async () =>
      reply({ error: { message: "admin authentication required" } }, 401);
    await assert.rejects(
      api.auth.changePassword("wrong", "new-password"),
      /admin authentication required/,
    );
    assert.equal(unauthenticated, 1);
  } finally {
    globalThis.window = previousWindow;
  }
});

test("usage from removed accounts stays unattributed instead of inventing a provider", async () => {
  globalThis.fetch = async (url) =>
    String(url).includes("/accounts")
      ? reply({ accounts: [] })
      : reply({
          rows: [
            {
              bucket: new Date().toISOString(),
              group: "removed-account",
              requests: 1,
              errors: 0,
              input_tokens: 7,
              output_tokens: 3,
              cached_tokens: 0,
            },
          ],
        });
  assert.equal((await api.usage("24h")).byAccount[0].provider, null);
});
