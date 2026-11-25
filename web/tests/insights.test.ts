import { test } from "node:test";
import assert from "node:assert/strict";
import {
  cycleKey,
  describePlanEvent,
  groupCycles,
  groupWindows,
  normalizeInsights,
  planEventKind,
  speedRange,
  streamTotals,
  toolLeaderboard,
  toolsCapped,
  toCount,
  tsMs,
} from "../src/lib/insights.ts";
import type { PlanLimitCycle, PlanLimitEvent, PlanLimitWindow, StreamInsight, ToolInsight } from "../src/api/types.ts";

/* ---------- change kinds ---------- */

test("a change kind reads the same in the engine's spelling and the bare one", () => {
  // the engine writes window_added / window_removed / window_length_changed
  assert.equal(planEventKind("window_added"), "added");
  assert.equal(planEventKind("window_removed"), "removed");
  assert.equal(planEventKind("window_length_changed"), "length_changed");
  assert.equal(planEventKind("label_changed"), "label_changed");
  // the bare spellings are accepted too, in any case, padded or not
  assert.equal(planEventKind("added"), "added");
  assert.equal(planEventKind("REMOVED"), "removed");
  assert.equal(planEventKind(" length_changed "), "length_changed");
});

test("an unknown change kind is unknown, not mistaken for another", () => {
  for (const kind of ["window_split", "", "added_elsewhere", "unlabeled", "constructor", "toString", "__proto__", "hasOwnProperty"]) {
    assert.equal(planEventKind(kind), null, kind);
  }
  assert.equal(planEventKind(undefined as never), null);
});

test("an event is worded by its kind, with old → new", () => {
  const none = () => undefined;
  const base = { ts: "2026-11-25T10:00:00Z", account_id: "a", provider: "zai", window_key: "weekly" };
  assert.equal(describePlanEvent({ ...base, kind: "window_added", new_value: "Weekly" }, none).title, "Weekly added");
  assert.equal(describePlanEvent({ ...base, kind: "removed", old_value: "Weekly" }, none).title, "Weekly removed");
  assert.equal(describePlanEvent({ ...base, kind: "window_length_changed", old_value: "604800", new_value: "86400" }, none).title, "length 7d → 1d");
  assert.equal(describePlanEvent({ ...base, kind: "label_changed", old_value: "Weekly", new_value: "Weekly Plus" }, none).title, "renamed Weekly → Weekly Plus");
});

test("a removed window keeps the name it went by; a live one reads today's label", () => {
  const base = { ts: "2026-11-25T10:00:00Z", account_id: "a", provider: "zai", window_key: "5h" };
  const today = () => "5-hour window";
  const gone = describePlanEvent({ ...base, kind: "window_removed", old_value: "5-hour window" }, () => undefined);
  assert.equal(gone.window, "5-hour window");
  const added = describePlanEvent({ ...base, kind: "window_added", new_value: "Old name" }, today);
  assert.equal(added.window, "5-hour window");
  // neither a current label nor a carried one: the key is all there is
  assert.equal(describePlanEvent({ ...base, kind: "window_length_changed", old_value: "1", new_value: "2" }, () => undefined).window, "5h");
});

test("an unknown event is shown raw, never dropped or misworded", () => {
  const ev: PlanLimitEvent = {
    ts: "2026-11-25T10:00:00Z", account_id: "a", provider: "zai", window_key: "weekly",
    kind: "window_split", old_value: "x", new_value: "y",
  };
  const text = describePlanEvent(ev, () => undefined);
  assert.equal(text.kind, null);
  assert.equal(text.title, "window_split (x → y)");
  assert.equal(describePlanEvent({ ...ev, kind: "mystery", old_value: undefined, new_value: undefined }, () => undefined).title, "mystery");
});

test("a length is read in people's units when the value is seconds, verbatim otherwise", () => {
  const base = { ts: "2026-11-25T10:00:00Z", account_id: "a", provider: "zai", window_key: "k" };
  assert.equal(describePlanEvent({ ...base, kind: "length_changed", old_value: "3600", new_value: "18000" }, () => undefined).title, "length 1h → 5h");
  assert.equal(describePlanEvent({ ...base, kind: "length_changed", old_value: "weekly", new_value: "daily" }, () => undefined).title, "length weekly → daily");
});

/* ---------- normalization ---------- */

test("a reply missing a section reaches the page as an empty one", () => {
  const empty = { streams: [], tools: [], plan_limits: { windows: [], cycles: [], events: [] } };
  assert.deepEqual(normalizeInsights(null), empty);
  assert.deepEqual(normalizeInsights(undefined), empty);
  assert.deepEqual(normalizeInsights({}), empty);
  assert.deepEqual(normalizeInsights({ streams: null, tools: null, plan_limits: null }), empty);
});

test("anything in a list that is not a row is dropped, not rendered", () => {
  const got = normalizeInsights({
    streams: [null, "junk"],
    tools: [null, { provider: "zai", model: "glm-5.3-flash", requests: 3, calls: 9, tools: [null, { name: "read", calls: 9, requests: 3 }] }],
    plan_limits: { windows: [null], cycles: [undefined], events: [null] },
  });
  assert.deepEqual(got.streams, []);
  assert.equal(got.tools.length, 1);
  assert.deepEqual(got.tools[0].tools, [{ name: "read", calls: 9, requests: 3 }]);
  assert.deepEqual(got.plan_limits, { windows: [], cycles: [], events: [] });
});

test("a count that is not a number reads as zero, never as NaN on a row", () => {
  assert.equal(toCount(12), 12);
  assert.equal(toCount(0), 0);
  for (const junk of [undefined, null, Number.NaN, Number.POSITIVE_INFINITY, "7"]) {
    assert.equal(toCount(junk as never), 0, String(junk));
  }
});

test("a model whose tool list is missing keeps its totals and lists no tools", () => {
  const got = normalizeInsights({ tools: [{ provider: "zai", model: "glm-5.3-flash", requests: 3, calls: 9, tools: undefined }] });
  assert.equal(got.tools[0].calls, 9);
  assert.deepEqual(got.tools[0].tools, []);
});

/* ---------- streaming ---------- */

const streams: StreamInsight[] = [
  { provider: "codex", model: "a", streams: 412, stall_requests: 9, stalls: 14, gap_p50_ms: 48.5, gap_p95_ms: 212.3, tps_p50: 41.73 },
  { provider: "zai", model: "b", streams: 238, stall_requests: 0, stalls: 0, gap_p50_ms: 95.2, gap_p95_ms: 310, tps_p50: 63.4 },
  { provider: "zai", model: "c", streams: 3, stall_requests: 1, stalls: 2, gap_p50_ms: 1, gap_p95_ms: 2, tps_p50: 0 },
];

test("stream totals sum every model, stalls included", () => {
  assert.deepEqual(streamTotals(streams), { streams: 653, stalled: 10, stalls: 16 });
  assert.deepEqual(streamTotals([]), { streams: 0, stalled: 0, stalls: 0 });
});

test("the speed range spans the model medians and skips a model that measured none", () => {
  assert.deepEqual(speedRange(streams), { min: 41.73, max: 63.4 });
  assert.equal(speedRange([]), null);
  assert.equal(speedRange([streams[2]]), null);
});

/* ---------- tools ---------- */

const tools: ToolInsight[] = [
  { provider: "zai", model: "m1", requests: 190, calls: 804, tools: [
    { name: "read", calls: 412, requests: 190 },
    { name: "bash", calls: 201, requests: 120 },
    { name: "grep", calls: 73, requests: 61 },
    { name: "edit", calls: 73, requests: 40 },
    { name: "write", calls: 45, requests: 30 },
  ] },
  { provider: "codex", model: "m2", requests: 112, calls: 480, tools: [
    { name: "read", calls: 140, requests: 80 },
    { name: "shell", calls: 230, requests: 96 },
    { name: "grep", calls: 110, requests: 52 },
  ] },
];

test("the leaderboard sums a tool across models and ranks it by total calls", () => {
  const lead = toolLeaderboard(tools);
  assert.deepEqual(lead.map((t) => t.name), ["read", "shell", "bash", "grep", "edit", "write"]);
  // read: 412 calls in 190 requests on one model, 140 in 80 on another
  assert.deepEqual(lead[0], { name: "read", calls: 552, requests: 270, models: 2 });
  // grep: 73 on one model, 110 on the other
  assert.deepEqual(lead[3], { name: "grep", calls: 183, requests: 113, models: 2 });
  // a tool one model called is one model, however many times
  assert.deepEqual(lead[1], { name: "shell", calls: 230, requests: 96, models: 1 });
});

test("the leaderboard breaks ties by requests, then by name", () => {
  const lead = toolLeaderboard([
    { provider: "zai", model: "m", requests: 10, calls: 30, tools: [
      { name: "zeta", calls: 10, requests: 2 },
      { name: "alpha", calls: 10, requests: 2 },
      { name: "mid", calls: 10, requests: 5 },
    ] },
  ]);
  assert.deepEqual(lead.map((t) => t.name), ["mid", "alpha", "zeta"]);
});

test("a model is capped at 20 names, not at 19", () => {
  const many = (n: number): ToolInsight => ({
    provider: "codex", model: "m", requests: 1, calls: n,
    tools: Array.from({ length: n }, (_, i) => ({ name: `t${i}`, calls: 1, requests: 1 })),
  });
  assert.equal(toolsCapped([many(20)]), true);
  assert.equal(toolsCapped([many(19)]), false);
  assert.equal(toolsCapped([many(19), many(20)]), true);
  assert.equal(toolsCapped([]), false);
});

/* ---------- plan limits ---------- */

const win = (account: string, key: string, provider = "zai"): PlanLimitWindow => ({
  account_id: account, provider, window_key: key, window_label: key, percent_used: 10,
  since_ts: "2026-11-25T10:00:00Z", observations: 5,
});

test("windows group per account, in the panel's account order, then in the provider's window order", () => {
  const windows = [win("gone", "5h"), win("b", "weekly", "codex"), win("b", "5h", "codex"), win("a", "weekly"), win("a", "rolling")];
  const groups = groupWindows(windows, (id) => (id === "b" ? 0 : id === "a" ? 1 : 9), (w) => (w.window_key === "rolling" ? 0 : 1));
  assert.deepEqual(groups.map((g) => g.account_id), ["b", "a", "gone"]);
  assert.deepEqual(groups[1].windows.map((w) => w.window_key), ["rolling", "weekly"]);
  assert.equal(groups[0].provider, "codex");
});

test("an account files under one group per provider, and unknown accounts keep the server's order", () => {
  const groups = groupWindows([win("a", "x", "zai"), win("a", "y", "grok"), win("a", "z", "zai")]);
  assert.deepEqual(groups.map((g) => `${g.account_id}/${g.provider}`), ["a/grok", "a/zai"]);
  assert.deepEqual(groups[1].windows.map((w) => w.window_key), ["x", "z"]);
});

test("two accounts the panel does not know each file under one card, however their windows interleave", () => {
  // every unknown account shares a rank, so nothing but the id keeps them apart
  const windows = [win("zai-b", "5h"), win("zai-a", "weekly"), win("zai-b", "weekly"), win("zai-a", "5h")];
  const groups = groupWindows(windows);
  assert.deepEqual(groups.map((g) => g.account_id), ["zai-a", "zai-b"]);
  assert.deepEqual(groups.map((g) => g.windows.map((w) => w.window_key)), [["5h", "weekly"], ["5h", "weekly"]]);
  // with the server's own order (by account, provider, key) the result is the same
  const server = [win("zai-a", "5h"), win("zai-a", "weekly"), win("zai-b", "5h"), win("zai-b", "weekly")];
  assert.deepEqual(groupWindows(server), groupWindows(windows));
});

test("a known account keeps its rank ahead of unknown ones, each unknown one still whole", () => {
  const windows = [win("gone-b", "5h"), win("known", "weekly"), win("gone-a", "weekly"), win("gone-b", "weekly"), win("gone-a", "5h")];
  const groups = groupWindows(windows, (id) => (id === "known" ? 0 : 9));
  assert.deepEqual(groups.map((g) => g.account_id), ["known", "gone-a", "gone-b"]);
  assert.deepEqual(groups[2].windows.map((w) => w.window_key), ["5h", "weekly"]);
});

const cyc = (account: string, key: string, start: string, peak: number, provider = "zai"): PlanLimitCycle => ({
  account_id: account, provider, window_key: key, start_ts: start, end_ts: "2026-11-25T00:00:00Z",
  peak_percent: peak, requests: 10, input_tokens: 100, output_tokens: 10,
});

test("cycles group per window, newest first, carrying the highest peak seen", () => {
  const groups = groupCycles([
    cyc("a", "5h", "2026-11-23T00:00:00Z", 44),
    cyc("a", "5h", "2026-11-25T00:00:00Z", 96),
    cyc("a", "weekly", "2026-11-20T00:00:00Z", 71),
    cyc("a", "5h", "2026-11-24T00:00:00Z", 58),
    cyc("b", "5h", "2026-11-24T00:00:00Z", 12),
  ]);
  const five = groups.get(cycleKey({ account_id: "a", provider: "zai", window_key: "5h" }));
  assert.ok(five);
  assert.deepEqual(five.cycles.map((c) => c.peak_percent), [96, 58, 44]);
  assert.equal(five.peak, 96);
  assert.equal(groups.size, 3);
  // the same key on another account is another window
  assert.equal(groups.get(cycleKey({ account_id: "b", provider: "zai", window_key: "5h" }))?.peak, 12);
});

test("the same window key on two providers is two windows", () => {
  const groups = groupCycles([cyc("a", "weekly", "2026-11-20T00:00:00Z", 71), cyc("a", "weekly", "2026-11-20T00:00:00Z", 9, "grok")]);
  assert.equal(groups.size, 2);
});

/* ---------- timestamps ---------- */

test("timestamps read as RFC3339, unix seconds or unix ms, and junk is NaN", () => {
  const ms = Date.parse("2026-11-25T10:00:00Z");
  assert.equal(tsMs("2026-11-25T10:00:00Z"), ms);
  assert.equal(tsMs("2026-11-25T10:00:00.123456Z"), Date.parse("2026-11-25T10:00:00.123Z"));
  assert.equal(tsMs(ms / 1000), ms);
  assert.equal(tsMs(ms), ms);
  for (const junk of ["", "not a date", undefined, null, NaN]) assert.ok(Number.isNaN(tsMs(junk as never)), String(junk));
});
