import { test } from "node:test";
import assert from "node:assert/strict";
import {
  ERROR_MESSAGES,
  FEED_START,
  RETRIES_BEFORE_PROBE,
  attemptsOf,
  eventClock,
  eventKey,
  eventId,
  failureClass,
  failureReason,
  firstTokenMs,
  isCancel,
  isFailure,
  isFailureOrCancel,
  legacyKey,
  mergeEvents,
  nextConn,
  outcomeWord,
  pillTone,
  reportedTokens,
  retriesOf,
  statusWord,
  type LiveEvent,
} from "../src/lib/live-events.ts";
import {
  attributeModel,
  firstTokenAvg,
  indexCatalog,
  knownProviders,
  meanLatency,
  measure,
  metricDefinition,
  modelMark,
  outputSpeed,
  stripProvider,
} from "../src/lib/metrics.ts";

/* ---------- fixtures ---------- */

/** A row as both wires send it: every field the two share. */
function row(over: Partial<LiveEvent> = {}): LiveEvent {
  return {
    time: "2026-12-07T10:00:00.250Z",
    account_id: "zai-coding",
    provider: "zai",
    model: "glm-5.3-flash",
    key_name: "env-nas",
    face: "chat/completions",
    stream: true,
    status: 200,
    latency_ms: 1420,
    ttft_ms: 412,
    input_tokens: 9800,
    output_tokens: 2500,
    total_tokens: 12300,
    cached_tokens: 4100,
    ...over,
  };
}

const REQ = (n: number) => `req_${String(n).padStart(32, "0")}`;

/* ---------- identity (LOG-11) ---------- */

test("a row with a well-formed event_id is keyed by it, on either wire", () => {
  const stored = row({ event_id: REQ(7) });
  const streamed = row({ event_id: REQ(7), seq: 91 });
  assert.equal(eventId(stored), REQ(7));
  assert.equal(eventKey(stored), `id:${REQ(7)}`);
  // seq is a transport cursor: the same request is the same key with or without it
  assert.equal(eventKey(streamed), eventKey(stored));
  assert.equal(eventId(row({ event_id: "db_412" })), "db_412");
});

test("an event_id that is not one of the engine's two spellings is no identity", () => {
  for (const bad of ["", "req_123", "req_" + "g".repeat(32), "db_", "db_x", "<img onerror=1>", "req_" + "a".repeat(32) + " ", ` ${REQ(1)}`]) {
    assert.equal(eventId(row({ event_id: bad })), null, JSON.stringify(bad));
  }
});

test("two requests in one millisecond, one model and one key are two rows", () => {
  const a = row({ event_id: REQ(1), latency_ms: 800 });
  const b = row({ event_id: REQ(2), latency_ms: 900 });
  // the audit's collision: 13 such pairs in a 96,000-row store
  assert.notEqual(eventKey(a), eventKey(b));
  const merged = mergeEvents([a], [b], 150);
  assert.equal(merged.length, 2);
  assert.deepEqual(merged.map((e) => e.event_id), [REQ(2), REQ(1)]);
});

test("the streamed and the stored copy of one request merge into one row, the streamed one winning", () => {
  const stored = row({ event_id: REQ(3), completed_at: undefined });
  const streamed = row({ event_id: REQ(3), seq: 12, completed_at: "2026-12-07T10:00:01.670Z" });
  const merged = mergeEvents([stored], [streamed], 150);
  assert.equal(merged.length, 1);
  assert.equal(merged[0].seq, 12);
});

test("a row stored before event IDs is told apart by everything both wires carry", () => {
  const a = row({ time: "2026-12-07T10:00:00.250123456Z" }); // the stream's finer clock
  const b = row({ time: "2026-12-07T10:00:00.250Z", latency_ms: 1500 });
  assert.notEqual(eventKey(a), eventKey(b));
  // the same request: the stream's copy and the store's copy share the identity
  const stored = row({ time: "2026-12-07T10:00:00.250Z" });
  assert.equal(eventKey(a), eventKey(stored));
  assert.equal(legacyKey(a), legacyKey(stored));
});

test("mergeEvents sorts newest first by completion time and caps the feed", () => {
  const older = row({ event_id: REQ(1), completed_at: "2026-12-07T09:00:00Z" });
  const newer = row({ event_id: REQ(2), completed_at: "2026-12-07T11:00:00Z" });
  assert.deepEqual(mergeEvents([newer], [older], 150).map((e) => e.event_id), [REQ(2), REQ(1)]);
  const many = Array.from({ length: 200 }, (_, i) => row({ event_id: REQ(i), time: new Date(1_700_000_000_000 + i).toISOString() }));
  const capped = mergeEvents([], many, 150);
  assert.equal(capped.length, 150);
  assert.equal(eventMs(capped[0]), 1_700_000_000_000 + 199);
});

function eventMs(e: LiveEvent): number {
  return Date.parse(eventClock(e));
}

/* ---------- what a row means ---------- */

test("every fixed error code words itself with the contract's exact message", () => {
  const contract: Record<string, string> = {
    invalid_key: "Invalid or missing API key",
    key_rate_limited: "API key rate limit exceeded",
    model_hidden: "Model is hidden",
    model_out_of_scope: "Model is outside this key's scope",
    invalid_request: "Invalid request",
    no_accounts: "No eligible accounts",
    upstream_rejected: "Upstream rejected the request",
    upstream_unavailable: "Upstream unavailable",
    upstream_stream_failed: "Upstream stream interrupted",
    missing_terminal: "Stream ended before completion",
    client_cancelled: "Client cancelled",
    server_shutdown: "Server stopped during request",
    internal_error: "Internal error",
  };
  assert.deepEqual({ ...ERROR_MESSAGES }, contract);
  for (const [code, message] of Object.entries(contract)) {
    assert.equal(failureReason(row({ status: 500, error_kind: "unknown", error_code: code })), message, code);
  }
});

test("the upstream's own error text never reaches a reason, a class or a pill", () => {
  const secret = "SECRET-UPSTREAM-BODY sk-live-123 <script>";
  const e = row({ status: 429, error_kind: "quota", error: secret, error_code: "upstream_rejected" });
  for (const text of [failureReason(e), failureClass(e), statusWord(e), outcomeWord(e)]) {
    assert.ok(!text.includes("SECRET"), text);
  }
  const legacy = row({ status: 502, error_kind: "transient", error: secret });
  assert.equal(failureReason(legacy), "A temporary upstream fault (502)");
});

test("a row with no error code is worded from its class and status", () => {
  assert.equal(failureReason(row({ status: 429, error_kind: "quota" })), "Rate limited (429)");
  assert.equal(failureReason(row({ status: 401, error_kind: "auth" })), "The account was refused (401)");
  assert.equal(failureReason(row({ status: 502, error_kind: "transient" })), "A temporary upstream fault (502)");
  assert.equal(failureReason(row({ status: 200, error_kind: "incomplete" })), "The stream ended early (200)");
  assert.equal(failureReason(row({ status: 503, error_kind: "shutdown" })), "The server stopped (503)");
});

test("a row with no class and no code is worded from its status, then gives up", () => {
  assert.equal(failureReason(row({ status: 429 })), "Rate limited (429)");
  assert.equal(failureReason(row({ status: 503 })), "The upstream failed (503)");
  assert.equal(failureReason(row({ status: 404 })), "Rejected (404)");
  assert.equal(failureReason(row({ status: 200, outcome: "error" })), "The request failed (200)");
  // no category applies: the caller words this as details unavailable
  assert.equal(failureReason(row({ status: 200 })), null);
  // the engine's "unknown" class is no class: a passing status then has no category either
  assert.equal(failureReason(row({ status: 200, error_kind: "unknown" })), null);
  assert.equal(failureReason(row({ status: 502, error_kind: "unknown" })), "The upstream failed (502)");
  // a code outside the fixed list is no code: the class words it instead
  assert.equal(failureReason(row({ status: 418, error_kind: "auth", error_code: "some_new_code" })), "The account was refused (418)");
});

test("the status word names the outcome the contract names: Rejected, Cancelled, Interrupted", () => {
  assert.equal(outcomeWord(row({ status: 401, outcome: "rejected", error_kind: "client", attempt_count: 0 })), "Rejected");
  assert.equal(outcomeWord(row({ status: 499, outcome: "cancelled", error_kind: "cancel" })), "Cancelled");
  assert.equal(outcomeWord(row({ status: 499 })), "Cancelled"); // a legacy cancel row
  assert.equal(outcomeWord(row({ status: 503, outcome: "interrupted", error_kind: "shutdown" })), "Interrupted");
  assert.equal(statusWord(row({ status: 429, error_kind: "quota" })), "Rate limited");
  assert.equal(statusWord(row({ status: 401, error_kind: "auth" })), "Auth failed");
  assert.equal(statusWord(row({ status: 400, error_kind: "client" })), "Rejected");
  assert.equal(statusWord(row({ status: 200, error_kind: "incomplete" })), "Incomplete");
  assert.equal(statusWord(row({ status: 502, error_kind: "unknown" })), "Failed");
  assert.equal(statusWord(row({ status: 500 })), "Failed");
  assert.equal(statusWord(row({})), "");
  assert.equal(failureClass(row({ status: 429, error_kind: "quota" })), "429, rate limited");
  assert.equal(failureClass(row({ status: 499 })), "499, cancelled");
});

test("failure, cancel and tone sort every row one way", () => {
  assert.equal(isFailure(row({})), false);
  assert.equal(isFailure(row({ status: 200, outcome: "error", error_code: "missing_terminal" })), true);
  assert.equal(isFailure(row({ status: 499 })), false);
  assert.equal(isFailure(row({ status: 429 })), true);
  assert.equal(isCancel(row({ status: 499, error_kind: "quota" })), true);
  assert.equal(isFailureOrCancel(row({ status: 401, outcome: "rejected" })), true);
  assert.equal(pillTone(row({})), "ok");
  assert.equal(pillTone(row({ status: 429 })), "warn");
  assert.equal(pillTone(row({ status: 502 })), "bad");
  assert.equal(pillTone(row({ status: 200, error_kind: "stream" })), "bad");
  assert.equal(pillTone(row({ status: 499 })), "mute");
});

test("the fields a row may lack: first token, tokens, attempts", () => {
  assert.equal(firstTokenMs(row({ first_token_ms: 0 })), 0); // a measured 0 ms is a measurement
  assert.equal(firstTokenMs(row({ first_token_ms: null, ttft_ms: 412 })), null); // the field decides, not the legacy one
  assert.equal(firstTokenMs(row({ ttft_ms: 412 })), 412);
  assert.equal(firstTokenMs(row({ ttft_ms: 412, stream: false })), null);
  assert.equal(reportedTokens(row({})), 12300);
  assert.equal(reportedTokens(row({ usage_state: "unknown", total_tokens: 0 })), null);
  assert.equal(reportedTokens(row({ usage_state: "reported", total_tokens: 0, input_tokens: 0, output_tokens: 0 })), 0);
  assert.equal(reportedTokens(row({ total_tokens: 0, input_tokens: 0, output_tokens: 0 })), null);
  assert.equal(retriesOf(row({ attempt_count: 2, attempts: 1 })), 2);
  assert.equal(retriesOf(row({ attempt_count: 1, attempts: 3 })), null); // the legacy count is not trusted
  assert.equal(retriesOf(row({ attempt_count: 0 })), null);
  assert.equal(retriesOf(row({ attempt_count: null })), null);
  assert.equal(attemptsOf(row({ attempt_count: 1.5 })), null);
});

/* ---------- the connection ---------- */

test("one outage asks for its auth probe once: at closed", () => {
  let s = FEED_START;
  s = nextConn(s, "open");
  assert.equal(s.phase, "live");
  s = nextConn(s, "closed");
  assert.deepEqual(s, { phase: "closed", errors: 0, probe: 1, probed: true });
  const again = nextConn(s, "closed");
  assert.equal(again, s); // nothing new: no second probe, no re-render
});

test("one outage asks for its auth probe once: at the third retry with no recovery", () => {
  let s = nextConn(FEED_START, "open");
  for (let i = 1; i < RETRIES_BEFORE_PROBE; i++) {
    s = nextConn(s, "retry");
    assert.equal(s.phase, "retrying");
    assert.equal(s.probe, 0, `retry ${i} probed early`);
  }
  s = nextConn(s, "retry");
  assert.deepEqual(s, { phase: "retrying", errors: 3, probe: 1, probed: true });
  s = nextConn(s, "retry");
  assert.deepEqual(s, { phase: "retrying", errors: 4, probe: 1, probed: true });
});

test("recovery ends an outage, so the next one may probe again", () => {
  let s = nextConn(nextConn(FEED_START, "open"), "closed");
  assert.equal(s.probe, 1);
  s = nextConn(s, "open");
  assert.deepEqual(s, { phase: "live", errors: 0, probe: 1, probed: false });
  s = nextConn(s, "closed");
  assert.equal(s.probe, 2);
});

test("a ping or an event recovers a retrying stream and resets its count", () => {
  let s = nextConn(nextConn(FEED_START, "open"), "retry");
  s = nextConn(s, "retry");
  assert.equal(s.errors, 2);
  s = nextConn(s, "ping");
  assert.deepEqual(s, { phase: "live", errors: 0, probe: 0, probed: false });
  s = nextConn(nextConn(s, "retry"), "retry");
  assert.equal(s.errors, 2); // the count restarted, not carried over
  assert.equal(s.probe, 0);
});

test("a reset starts over", () => {
  const s = nextConn({ phase: "closed", errors: 5, probe: 2, probed: true }, "reset");
  assert.deepEqual(s, FEED_START);
});

/* ---------- the measurements ---------- */

const measures = { requests: 10, latencySum: 20_000, ttftSum: 4_000, ttftCount: 4, output: 3_000 };

test("response time is the mean over every counted request", () => {
  assert.equal(meanLatency(measures), 2000);
  assert.equal(meanLatency({ ...measures, requests: 0 }), null);
});

test("time to first token divides by the requests that reported one, never by all", () => {
  assert.equal(firstTokenAvg(measures), 1000);
  // the old mistake, for contrast: 4000 / 10
  assert.equal(firstTokenAvg({ ...measures, ttftCount: 0 }), null);
});

test("output speed is output tokens per second of request time", () => {
  assert.ok(Math.abs((outputSpeed(measures) as number) - 150) < 1e-9);
  assert.equal(outputSpeed({ ...measures, latencySum: 0 }), null);
  assert.equal(measure("latency", measures), 2000);
  assert.equal(measure("ttft", measures), 1000);
});

test("each measurement says how it is taken and over how many samples", () => {
  assert.equal(
    metricDefinition("latency", measures),
    "Average time per request, over 10 requests. Client cancels are not counted.",
  );
  assert.equal(metricDefinition("latency", { ...measures, requests: 1 }), "Average time per request, over 1 request. Client cancels are not counted.");
  assert.equal(metricDefinition("latency", { ...measures, requests: 0 }), "Average time per request. No requests in this range.");
  assert.equal(
    metricDefinition("ttft", measures),
    "Average time until the first token reached the client, over the 4 streamed requests that reported one.",
  );
  assert.match(metricDefinition("ttft", measures, true), /may include non-streaming samples/);
  assert.match(metricDefinition("ttft", { ...measures, ttftCount: 0 }), /No streamed request reported one/);
  assert.equal(metricDefinition("tok/s", measures), "Output tokens per second of request time, across every counted request.");
});

/* ---------- attribution (BOTH-16) ---------- */

test("a provider segment the row itself names is the actual provider", () => {
  const known = knownProviders([], ["acme", "zai", "tinygrad"]);
  const catalog = indexCatalog([], known);
  assert.equal(attributeModel("acme/rocket-1", { known, catalog }), "acme");
  assert.equal(attributeModel("tinygrad/zai-org/GLM-5.3-Flash", { known, catalog }), "tinygrad");
  assert.equal(stripProvider("acme/rocket-1", known), "rocket-1");
});

test("a vendor namespace that is not a provider stays part of the name", () => {
  const known = knownProviders([], ["zai"]);
  assert.equal(stripProvider("qwen/Qwen3.8-Flash-Next", known), "qwen/Qwen3.8-Flash-Next");
  assert.equal(stripProvider("zai/glm-5.3-flash", known), "glm-5.3-flash");
  assert.equal(stripProvider("glm-5.3-flash", known), "glm-5.3-flash");
});

test("exact catalog metadata attributes a model, and only one provider may list it", () => {
  const models = [
    { id: "zai/glm-5.3-flash", provider: "zai" },
    { id: "opencode-go/deepseek-v4.1-flash", provider: "opencode-go" },
    { id: "gpt-6.2-sol", provider: "codex" },
  ];
  const known = knownProviders(models, []);
  const catalog = indexCatalog(models, known);
  const a = { known, catalog };
  assert.equal(attributeModel("glm-5.3-flash", a), "zai");
  assert.equal(attributeModel("deepseek-v4.1-flash", a), "opencode-go");
  assert.equal(attributeModel("gpt-6.2-sol", a), "codex");
  // an exact match only: a tail of some other id is not this model
  assert.equal(attributeModel("GLM-5.3-Flash", a), null);
  assert.equal(attributeModel("glm-5.4", a), null);
});

test("an unknown model is nobody's: never the fallback provider it used to be painted", () => {
  const models = [{ id: "zai/glm-5.3-flash", provider: "zai" }];
  const known = knownProviders(models, ["opencode-go"]);
  const catalog = indexCatalog(models, known);
  for (const id of ["acme/rocket-1", "rocket-1", "some-unlisted-model", "mimo-v2", "pulse-alpha"]) {
    assert.equal(attributeModel(id, { known, catalog }), null, id);
  }
});

test("one model id on two providers: the one serving in the range, else neutral", () => {
  const models = [
    { id: "opencode-go/deepseek-v4.1-flash", provider: "opencode-go" },
    { id: "acme/deepseek-v4.1-flash", provider: "acme" },
  ];
  const known = knownProviders(models, []);
  const catalog = indexCatalog(models, known);
  assert.equal(attributeModel("deepseek-v4.1-flash", { known, catalog }), null);
  assert.equal(attributeModel("deepseek-v4.1-flash", { known, catalog, active: new Set(["opencode-go", "codex"]) }), "opencode-go");
  assert.equal(attributeModel("deepseek-v4.1-flash", { known, catalog, active: new Set(["opencode-go", "acme"]) }), null);
  assert.equal(attributeModel("deepseek-v4.1-flash", { known, catalog, active: new Set(["codex"]) }), null);
  // the row that names its provider is not asked of the catalog
  assert.equal(attributeModel("acme/deepseek-v4.1-flash", { known, catalog, active: new Set(["opencode-go"]) }), "acme");
});

/* ---------- a model's compact name (BOTH-12, BOTH-15) ---------- */

test("the compact name keeps the family the tail code drops", () => {
  assert.equal(modelMark("glm-5.3-flash"), "GLM 5.3 FLASH");
  assert.equal(modelMark("glm-5.4"), "GLM 5.4");
  assert.equal(modelMark("gpt-6.2-sol"), "GPT 6.2 SOL");
  assert.equal(modelMark("deepseek-v4.1-flash"), "DEEPSEEK 4.1 FLASH"); // the tail code drops the v before a version
  assert.equal(modelMark("grok-4.7"), "GROK 4.7");
  assert.equal(modelMark("zai-org/GLM-5.3-Flash"), "GLM 5.3 FLASH");
  assert.equal(modelMark("qwen/Qwen3.8-Flash-Next"), "QWEN 3.8 FLASH NEXT");
  assert.equal(modelMark("qwen3.8-flash-next"), "QWEN 3.8 FLASH NEXT");
});

test("a model with no family to put back keeps its tail code as it was", () => {
  assert.equal(modelMark("opencode-go/pulse-alpha-free"), "PULSE ALPHA");
  assert.equal(modelMark("acme/rocket-1"), "ROCKET 1");
  assert.equal(modelMark("muse-ember-1.0"), "MUSE EMBER 1.0");
  assert.equal(modelMark(""), "—");
});
