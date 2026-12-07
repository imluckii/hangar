import { test } from "node:test";
import assert from "node:assert/strict";
import {
  Cancelled,
  MIN_MEASURED_STREAMS,
  NEAR_LIMIT_PCT,
  QUOTA_STALE_MS,
  TOOLS_SHOWN,
  accountLabel,
  deadlineSignal,
  cycleHistory,
  describePlanEvent,
  eventNamesWindow,
  fmtAgoSince,
  fmtGapMs,
  fmtInstant,
  fmtSpeed,
  fmtStallPct,
  instant,
  isCancelled,
  planEventKind,
  planEvents,
  providerName,
  quotaKey,
  quotaRows,
  rankStreams,
  readingSummary,
  resetText,
  stallCounts,
  streamSeries,
  toCount,
  toolBoard,
  toolShare,
  tsMs,
} from "../src/lib/insights.ts";
import type {
  ForecastRow,
  PlanEvent,
  QuotaCycle,
  QuotaIdentity,
  QuotaWindow,
  StreamRow,
  ToolsReply,
} from "../src/lib/insightsClient.ts";
import { presetRange, sectionPath } from "../src/lib/ranges.ts";

/* ---------- fixtures ---------- */

const MIN = 60_000;
const H = 3_600_000;
const DAY = 86_400_000;
/** A fixed moment, so every "in the future" and "how long ago" is exact. */
const now = Date.parse("2026-12-07T01:00:00Z");
const iso = (ms: number) => new Date(ms).toISOString();

const identity = (account_id: string, provider = "zai", window_key = "5h"): QuotaIdentity => ({ account_id, provider, window_key });

/** A fixed window, two minutes after its last check, with a reset in 42 minutes. */
const win = (id: QuotaIdentity, over: Partial<QuotaWindow> = {}): QuotaWindow => ({
  window_label: "5-hour window",
  kind: "fixed",
  window_seconds: 18000,
  percent_used: 10,
  resets_at: iso(now + 42 * MIN),
  since_ts: iso(now - 4 * H),
  last_seen_ts: iso(now - 2 * MIN),
  observations: 58,
  freshness: "current",
  ...id,
  ...over,
});

/** The engine's high-confidence projection for that window. */
const fc = (id: QuotaIdentity, over: Partial<ForecastRow> = {}): ForecastRow => ({
  window_label: "5-hour window",
  kind: "fixed",
  window_seconds: 18000,
  percent_used: 10,
  resets_at: iso(now + 42 * MIN),
  slope_per_hour: 4,
  confidence: "high",
  samples: 58,
  since_ts: iso(now - 4 * H),
  last_seen_ts: iso(now - 2 * MIN),
  projection_status: "projected",
  projected_full_at: iso(now + 18 * MIN),
  ...id,
  ...over,
});

const row = (w: QuotaWindow, forecast: ForecastRow[] | null = null, state: "pending" | "ok" | "failed" = "ok") =>
  quotaRows([w], forecast, state, now)[0];

const series = (over: Partial<StreamRow> & { provider: string; model: string }): StreamRow => ({
  streams: 100, measured_streams: 100, stall_requests: 0, stalls: 0, stall_rate_pct: 0,
  gap_max_p95_ms: 100, throughput_samples: 50, output_tokens_per_sec: 20,
  ...over,
});

/* ---------- change kinds ---------- */

test("a change kind reads the same in the engine's spelling and the bare one", () => {
  assert.equal(planEventKind("window_added"), "added");
  assert.equal(planEventKind("window_removed"), "removed");
  assert.equal(planEventKind("window_length_changed"), "length_changed");
  assert.equal(planEventKind("label_changed"), "label_changed");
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
  const base = { ts: "2026-11-25T10:00:00Z", ...identity("a", "zai", "weekly") };
  assert.equal(describePlanEvent({ ...base, kind: "window_added", new_value: "Weekly" }, none).title, "Weekly added");
  assert.equal(describePlanEvent({ ...base, kind: "removed", old_value: "Weekly" }, none).title, "Weekly removed");
  assert.equal(describePlanEvent({ ...base, kind: "window_length_changed", old_value: "604800", new_value: "86400" }, none).title, "length 7d → 1d");
  assert.equal(describePlanEvent({ ...base, kind: "label_changed", old_value: "Weekly", new_value: "Weekly Plus" }, none).title, "renamed Weekly → Weekly Plus");
});

test("a removed window keeps the name it went by; a live one reads today's label", () => {
  const base = { ts: "2026-11-25T10:00:00Z", account_id: "a", provider: "zai", window_key: "5h" };
  const today = () => "5-hour window";
  assert.equal(describePlanEvent({ ...base, kind: "window_removed", old_value: "5-hour window" }, () => undefined).window, "5-hour window");
  assert.equal(describePlanEvent({ ...base, kind: "window_added", new_value: "Old name" }, today).window, "5-hour window");
  // the window key reaches the label lookup with the event's own account
  const byAccount = (account: string, key: string) => (account === "a" && key === "5h" ? "Named for a" : undefined);
  assert.equal(describePlanEvent({ ...base, kind: "window_length_changed", old_value: "1", new_value: "2" }, byAccount, "a").window, "Named for a");
  // neither a current label nor a carried one: the key is all there is
  assert.equal(describePlanEvent({ ...base, kind: "window_length_changed", old_value: "1", new_value: "2" }, () => undefined).window, "5h");
});

test("the window is said once: by the change where its kind names it, else by the line under it", () => {
  assert.equal(eventNamesWindow("added"), true);
  assert.equal(eventNamesWindow("removed"), true);
  assert.equal(eventNamesWindow("label_changed"), true);
  assert.equal(eventNamesWindow("length_changed"), false);
  assert.equal(eventNamesWindow(null), false);
});

test("an unknown event is shown raw, never dropped or misworded", () => {
  const ev: PlanEvent = {
    ts: "2026-11-25T10:00:00Z", ...identity("a", "zai", "weekly"),
    kind: "window_split", old_value: "x", new_value: "y",
  };
  const text = describePlanEvent(ev, () => undefined, "a");
  assert.equal(text.kind, null);
  assert.equal(text.title, "window_split (x → y)");
  assert.equal(describePlanEvent({ ...ev, kind: "mystery", old_value: null, new_value: null }, () => undefined, "a").title, "mystery");
});

test("a length is read in people's units when the value is seconds, verbatim otherwise", () => {
  const base = { ts: "2026-11-25T10:00:00Z", ...identity("a", "zai", "k") };
  assert.equal(describePlanEvent({ ...base, kind: "length_changed", old_value: "3600", new_value: "18000" }, () => undefined, "a").title, "length 1h → 5h");
  assert.equal(describePlanEvent({ ...base, kind: "length_changed", old_value: "weekly", new_value: "daily" }, () => undefined, "a").title, "length weekly → daily");
});

test("changes are newest first, and one without a time is not placed", () => {
  const base = identity("a");
  const at = (minutes: number, kind: string) => ({ ...base, ts: iso(now + minutes * MIN), kind });
  const sorted = planEvents([at(0, "window_added"), at(-30, "label_changed"), at(-5, "window_removed"), { ...base, ts: "not a date", kind: "window_added" }]);
  assert.deepEqual(sorted.map((e) => e.kind), ["window_added", "window_removed", "label_changed"]);
  assert.deepEqual(planEvents(null), []);
  assert.deepEqual(planEvents(undefined), []);
});

/* ---------- defensive reads ---------- */

test("anything in a list that is not a row is dropped, not rendered", () => {
  const got = streamSeries({ streams: [null, "junk", series({ provider: "zai", model: "glm-5.4" })] as unknown as StreamRow[] });
  assert.equal(got.length, 1);
  assert.equal(got[0].model, "glm-5.4");
  assert.deepEqual(streamSeries(null), []);
  assert.deepEqual(streamSeries({}), []);
  assert.deepEqual(streamSeries({ streams: null }), []);
  const plan = quotaRows([null, win(identity("a"))] as unknown as QuotaWindow[], null, "ok", now);
  assert.equal(plan.length, 1);
});

test("a count that is not a number reads as zero, never as NaN on a row", () => {
  assert.equal(toCount(12), 12);
  assert.equal(toCount(0), 0);
  for (const junk of [undefined, null, Number.NaN, Number.POSITIVE_INFINITY, "7"]) {
    assert.equal(toCount(junk as never), 0, String(junk));
  }
});

test("timestamps read as RFC3339, unix seconds or unix ms, and junk is NaN", () => {
  const ms = Date.parse("2026-11-25T10:00:00Z");
  assert.equal(tsMs("2026-11-25T10:00:00Z"), ms);
  assert.equal(tsMs("2026-11-25T10:00:00.123456Z"), Date.parse("2026-11-25T10:00:00.123Z"));
  assert.equal(tsMs(ms / 1000), ms);
  assert.equal(tsMs(ms), ms);
  for (const junk of ["", "not a date", undefined, null, NaN]) assert.ok(Number.isNaN(tsMs(junk as never)), String(junk));
});

test("the wire's declared unit is normalized once: an RFC3339 instant is epoch ms, or null", () => {
  assert.equal(instant("2026-12-07T01:00:00Z"), now);
  assert.equal(instant("2026-12-07T01:00:00.500Z"), now + 500);
  // a number is not the declared unit, and a blank is not an instant
  assert.equal(instant(""), null);
  assert.equal(instant(null), null);
  assert.equal(instant(undefined), null);
  assert.equal(instant("yesterday"), null);
  assert.equal(instant(String(now) as string), null);
});

/* ---------- words for figures ---------- */

test("a measured zero and an absent gap read differently, and a gap is always in milliseconds", () => {
  assert.equal(fmtGapMs(0), "0 ms");
  assert.equal(fmtGapMs(212.3), "212 ms");
  assert.equal(fmtGapMs(1840.9), "1,841 ms");
  assert.equal(fmtGapMs(null), "No gap measured");
  assert.equal(fmtGapMs(Number.NaN), "No gap measured");
});

test("output speed carries its separator and its unit", () => {
  assert.equal(fmtSpeed(2291.3), "2,291 tok/s");
  assert.equal(fmtSpeed(22.46), "22.5 tok/s");
  assert.equal(fmtSpeed(18.02), "18 tok/s");
  assert.equal(fmtSpeed(175.24), "175 tok/s");
});

test("a stalled share keeps only the decimals that carry information", () => {
  assert.equal(fmtStallPct(11.23), "11%");
  assert.equal(fmtStallPct(2.65), "2.7%");
  assert.equal(fmtStallPct(0.42), "0.4%");
  assert.equal(fmtStallPct(0), "0%");
  assert.equal(fmtStallPct(null), "No gap measured");
});

test("an instant reads as local time in the shortest form that still says when", () => {
  const local = new Date(2026, 11, 7, 1, 3, 0).getTime(); // the same wall clock as `now`, in this zone
  const p2 = (n: number) => String(n).padStart(2, "0");
  const hm = (d: Date) => `${p2(d.getHours())}:${p2(d.getMinutes())}`;
  const at = (days: number, hour = 9, minute = 5) => new Date(2026, 11, 7 + days, hour, minute).getTime();
  // today: the time alone
  assert.equal(fmtInstant(at(0), local), hm(new Date(at(0))));
  // inside a week: the weekday and the time
  assert.equal(fmtInstant(at(1), local), `${["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"][new Date(at(1)).getDay()]} ${p2(9)}:05`);
  assert.equal(fmtInstant(at(6), local), `${["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"][new Date(at(6)).getDay()]} 09:05`);
  // beyond: the day, with its time
  assert.equal(fmtInstant(at(8), local), "Dec 15 09:05");
  // a year out says so
  assert.equal(fmtInstant(new Date(2028, 0, 3, 9, 5).getTime(), local), "Jan 3 2028 09:05");
});

test("how long ago an instant was, in the smallest honest form", () => {
  assert.equal(fmtAgoSince(now, now), "just now");
  assert.equal(fmtAgoSince(now - 42_000, now), "just now");
  assert.equal(fmtAgoSince(now - 2 * MIN, now), "2m ago");
  assert.equal(fmtAgoSince(now - 3 * H, now), "3h ago");
  assert.equal(fmtAgoSince(now - (26 * H), now), "1d 2h ago");
  assert.equal(fmtAgoSince(now - (3 * DAY), now), "3d ago");
  assert.equal(fmtAgoSince(null, now), "unknown");
});

test("a provider is named, or says it is unknown; an account is its label, else its provider", () => {
  assert.equal(providerName("zai"), "Z.ai");
  assert.equal(providerName("some-new-provider"), "some-new-provider");
  assert.equal(providerName(""), "Unknown provider");
  assert.equal(providerName(undefined), "Unknown provider");
  const accounts = [{ id: "a", label: "Coding plan" }, { id: "b", label: "someone@example.com" }, { id: "c" }];
  assert.equal(accountLabel(accounts, "a", "zai"), "Coding plan");
  // an email is a login identity, not a name: the provider stands in
  assert.equal(accountLabel(accounts, "b", "zai"), "Z.ai");
  assert.equal(accountLabel(accounts, "c", "grok"), "Grok");
  // an account the list does not know yet is already readable
  assert.equal(accountLabel(null, "gone", "codex"), "Codex");
  assert.equal(accountLabel(undefined, "gone", "codex"), "Codex");
});

/* ---------- streaming quality ---------- */

test("one row per provider/model series: the same model name on two providers stays two rows", () => {
  const got = streamSeries({
    streams: [
      series({ provider: "tinygrad", model: "tinygrad/zai-org/GLM-5.3-Flash", output_tokens_per_sec: 175.2 }),
      series({ provider: "zai", model: "glm-5.3-flash", output_tokens_per_sec: 63.4 }),
      // a second row for a series already listed is not a second series
      series({ provider: "zai", model: "glm-5.3-flash", output_tokens_per_sec: 1 }),
    ],
  });
  assert.deepEqual(got.map((s) => s.key), ["tinygrad/tinygrad/zai-org/GLM-5.3-Flash", "zai/glm-5.3-flash"]);
  assert.deepEqual(got.map((s) => s.speed), [175.2, 63.4]);
});

test("a measured zero stays a zero, an absent measurement stays null, and nothing is averaged", () => {
  const [zero, none, pct] = streamSeries({
    streams: [
      series({ provider: "a", model: "m", gap_max_p95_ms: 0, stall_rate_pct: 0 }),
      series({ provider: "b", model: "m", measured_streams: 0, gap_max_p95_ms: null, stall_rate_pct: null, output_tokens_per_sec: null }),
      series({ provider: "c", model: "m", stall_requests: 21, stalls: 38, stall_rate_pct: 11.23, gap_max_p95_ms: 1840.9 }),
    ],
  });
  assert.equal(zero.gapP95Ms, 0);
  assert.equal(zero.stallRate, 0);
  assert.equal(none.gapP95Ms, null);
  assert.equal(none.stallRate, null);
  assert.equal(none.speed, null);
  // the wire's figures are used as they are
  assert.ok(Math.abs((pct.stallRate ?? 0) - 0.1123) < 1e-12);
  assert.equal(pct.gapP95Ms, 1840.9);
  assert.equal(stallCounts(pct), "21 of 100");
});

test("well-sampled rows rank by stalled share, then stalled count, then provider and model", () => {
  const ranked = rankStreams(streamSeries({
    streams: [
      series({ provider: "codex", model: "b", stall_rate_pct: 2.27, stall_requests: 9 }),
      series({ provider: "zai", model: "a", stall_rate_pct: 11.23, stall_requests: 21 }),
      series({ provider: "grok", model: "c", stall_rate_pct: 2.27, stall_requests: 14 }),
      series({ provider: "zai", model: "z", stall_rate_pct: 0 }),
      series({ provider: "abc", model: "m", stall_rate_pct: 2.27, stall_requests: 9 }),
    ],
  }));
  assert.deepEqual(ranked.lead.map((s) => s.key), ["zai/a", "grok/c", "abc/m", "codex/b", "zai/z"]);
  assert.equal(ranked.measured, 500);
});

test("a row under the sample floor is never compared: it sits with the few, in the server's order", () => {
  const ranked = rankStreams(streamSeries({
    streams: [
      series({ provider: "a", model: "big", measured_streams: MIN_MEASURED_STREAMS, stall_requests: 1, stall_rate_pct: 5 }),
      // nineteen measured and every one stalled: still not a claim
      series({ provider: "b", model: "small-19", measured_streams: 19, stall_requests: 19, stall_rate_pct: 100 }),
      series({ provider: "c", model: "small-0", measured_streams: 0, stall_rate_pct: null }),
    ],
  }));
  assert.deepEqual(ranked.lead.map((s) => s.key), ["a/big"]);
  assert.deepEqual(ranked.few.map((s) => s.key), ["b/small-19", "c/small-0"]);
  assert.equal(ranked.measured, 20);
});

test("the headline names a model only with twenty measured replies and a stalled one among them", () => {
  const ranked = (rows: StreamRow[]) => rankStreams(streamSeries({ streams: rows })).headline;
  // stalled and well sampled
  assert.equal(ranked([series({ provider: "zai", model: "m", stall_requests: 21, stall_rate_pct: 21 })])?.key, "zai/m");
  // well sampled, never stalled: nothing to say
  assert.equal(ranked([series({ provider: "zai", model: "m" })]), null);
  // stalled, but on three replies
  assert.equal(ranked([series({ provider: "zai", model: "m", measured_streams: 3, stall_requests: 1, stall_rate_pct: 33 })]), null);
  assert.equal(ranked([]), null);
});

/* ---------- plan limits ---------- */

test("windows rank by urgency across accounts: full, may fill, near limit, the rest by percent, unsettled last", () => {
  const rows = quotaRows(
    [
      win(identity("fine-low")),
      win(identity("stale"), { freshness: "stale", percent_used: 100 }),
      win(identity("fine-high"), { percent_used: 61 }),
      win(identity("near"), { percent_used: 78 }),
      win(identity("full"), { percent_used: 100 }),
      win(identity("fills-late"), { percent_used: 50, resets_at: iso(now + 20 * H) }),
      win(identity("fills-soon"), { percent_used: 40 }),
    ],
    [
      fc(identity("fills-late"), { projected_full_at: iso(now + 9 * H), resets_at: iso(now + 20 * H) }),
      fc(identity("fills-soon"), { projected_full_at: iso(now + 30 * MIN) }),
    ],
    "ok",
    now,
  );
  assert.deepEqual(rows.map((r) => r.accountId), [
    "full", "fills-soon", "fills-late", "near", "fine-high", "fine-low", "stale",
  ]);
  assert.deepEqual(rows.map((r) => r.group), ["full", "may-fill", "may-fill", "near-limit", "fine", "fine", "unsettled"]);
});

test("each group says its status in words, with a tone that means something", () => {
  const full = row(win(identity("a"), { percent_used: 100 }));
  assert.equal(full.status, "Full now");
  assert.equal(full.tone, "bad");
  const may = row(win(identity("a")), [fc(identity("a"), { projected_full_at: iso(now + 18 * MIN) })]);
  assert.equal(may.status, `May fill ${fmtInstant(now + 18 * MIN, now)}`);
  assert.equal(may.tone, "warn");
  const near = row(win(identity("a"), { percent_used: 78 }));
  assert.equal(near.status, "Near limit");
  assert.equal(near.tone, "warn");
  const critical = row(win(identity("a"), { percent_used: 93 }));
  assert.equal(critical.status, "Near limit");
  assert.equal(critical.tone, "bad");
  const quiet = row(win(identity("a"), { percent_used: 30 }));
  assert.equal(quiet.status, "No estimate");
  assert.equal(quiet.tone, null);
});

test("Full now needs a fresh hundred; a stale hundred is a stale reading", () => {
  const stale = row(win(identity("a"), { percent_used: 100, freshness: "stale", last_seen_ts: iso(now - 50 * MIN) }));
  assert.equal(stale.group, "unsettled");
  assert.equal(stale.status, "Quota reading is stale");
  const fresh = row(win(identity("a"), { percent_used: 100 }));
  assert.equal(fresh.status, "Full now");
  // above the scale reads as full, not as more than full
  assert.equal(fresh.percent <= 100, true);
  const over = row(win(identity("a"), { percent_used: 104 }));
  assert.equal(over.percent, 100);
  assert.equal(over.status, "Full now");
});

test("a projection leads only when it is in the future, before the reset, fresh and high-confidence", () => {
  const leads = (over: Partial<ForecastRow>) => row(win(identity("a")), [fc(identity("a"), over)]);
  const good = leads({ projected_full_at: iso(now + 18 * MIN) });
  assert.equal(good.group, "may-fill");
  assert.equal(good.fillsAt, now + 18 * MIN);
  // in the past
  assert.equal(leads({ projected_full_at: iso(now - 18 * MIN) }).group, "fine");
  // missing
  assert.equal(leads({ projected_full_at: undefined }).group, "fine");
  // after the known reset
  assert.equal(leads({ projected_full_at: iso(now + 50 * MIN) }).group, "fine");
  // low confidence
  assert.equal(leads({ confidence: "low" }).group, "fine");
  // not the engine's own verdict
  assert.equal(leads({ projection_status: "insufficient" }).group, "fine");
  // the engine's own stale flag on the projection makes the row stale for urgency
  assert.equal(leads({ projection_status: "stale" }).group, "unsettled");
  // a projection from an old observation, whatever any flag says, never leads:
  // the reading itself is fresh, so the row keeps its place by percent used
  const oldProjection = leads({ last_seen_ts: iso(now - 12 * MIN) });
  assert.equal(oldProjection.group, "fine");
  assert.equal(oldProjection.fillsAt, null);
  assert.equal(oldProjection.status, "No estimate");
});

test("a low-confidence projection stays in the detail with its instant, and never leads", () => {
  const r = row(win(identity("a"), { percent_used: 20 }), [fc(identity("a"), { confidence: "low", projected_full_at: iso(now + 49 * H) })]);
  assert.equal(r.group, "fine");
  assert.equal(r.status, "No estimate");
  assert.equal(r.fillsAt, null);
  assert.equal(r.lowConfidenceAt, now + 49 * H);
  assert.equal(r.forecast?.samples, 58);
});

test("Resets before full and No estimate explain a window that is not at risk", () => {
  const recovers = row(win(identity("a")), [fc(identity("a"), { projection_status: "resets_before_full", resets_before_full: true })]);
  assert.equal(recovers.status, "Resets before full");
  assert.equal(recovers.tone, "ok");
  const flat = row(win(identity("a")), [fc(identity("a"), { projection_status: "insufficient", slope_per_hour: 0 })]);
  assert.equal(flat.status, "No estimate");
  assert.equal(flat.tone, null);
  // a window at 78% is near its limit whatever its projection says
  const near = row(win(identity("a"), { percent_used: 78 }), [fc(identity("a"), { projection_status: "resets_before_full" })]);
  assert.equal(near.status, "Near limit");
});

test("Near limit starts at seventy percent used, on a fresh reading", () => {
  assert.equal(NEAR_LIMIT_PCT, 70);
  assert.equal(row(win(identity("a"), { percent_used: 70 })).group, "near-limit");
  assert.equal(row(win(identity("a"), { percent_used: 69.9 })).group, "fine");
  // a stale reading at 96% claims nothing
  assert.equal(row(win(identity("a"), { percent_used: 96, freshness: "stale" })).group, "unsettled");
});

test("stale is the contract's rule: the flag, the projection's flag, or ten minutes since the last observation", () => {
  assert.equal(QUOTA_STALE_MS, 10 * MIN);
  assert.equal(row(win(identity("a"), { last_seen_ts: iso(now - 10 * MIN) })).stale, false);
  assert.equal(row(win(identity("a"), { last_seen_ts: iso(now - 10 * MIN - 1) })).stale, true);
  assert.equal(row(win(identity("a"), { freshness: "stale" })).stale, true);
  assert.equal(row(win(identity("a"), { last_seen_ts: "" })).stale, true);
});

test("a rolling or an unknown window gets no fixed reset estimate", () => {
  const rolling = row(win(identity("a"), { kind: "rolling", window_label: "Rolling" }), [fc(identity("a"), { kind: "rolling", projection_status: "rolling", resets_at: undefined })]);
  assert.equal(rolling.kind, "rolling");
  // a reset instant on a non-fixed window is not one to count on
  assert.equal(rolling.resetsAt, null);
  assert.equal(rolling.status, "");
  assert.equal(resetText(rolling, now), "Rolling window");
  const unknown = row(win(identity("a"), { kind: "unknown", window_seconds: 0, resets_at: null }));
  assert.equal(unknown.resetsAt, null);
  assert.equal(unknown.status, "");
  assert.equal(resetText(unknown, now), "Window timing unavailable");
  // a projection never leads for either
  const rollingProjected = row(win(identity("a"), { kind: "rolling" }), [fc(identity("a"), { kind: "rolling", projected_full_at: iso(now + MIN) })]);
  assert.equal(rollingProjected.group, "fine");
});

test("a rolling window that is full, or near its limit, is still said to be", () => {
  const full = row(win(identity("a"), { kind: "rolling", percent_used: 100 }));
  assert.equal(full.group, "full");
  assert.equal(full.status, "Full now");
  assert.equal(row(win(identity("a"), { kind: "rolling", percent_used: 85 })).status, "Near limit");
});

test("the reset slot says when a fixed window recovers, or why it cannot", () => {
  const fixed = row(win(identity("a")));
  assert.equal(resetText(fixed, now), `Resets ${fmtInstant(now + 42 * MIN, now)}`);
  assert.equal(resetText(row(win(identity("a"), { resets_at: null })), now), "No reset time reported");
  assert.equal(resetText(row(win(identity("a"), { resets_at: iso(now - MIN) })), now), "Reset time passed");
  assert.equal(resetText(row(win(identity("a"), { resets_at: "not a date" })), now), "No reset time reported");
});

test("what an unrated window says depends on where the forecast stands", () => {
  const w = [win(identity("a"))];
  assert.equal(quotaRows(w, null, "pending", now)[0].status, "");
  assert.equal(quotaRows(w, null, "failed", now)[0].status, "Forecast unavailable");
  assert.equal(quotaRows(w, [], "ok", now)[0].status, "No estimate");
  assert.equal(quotaRows(w, [], "failed", now)[0].status, "Forecast unavailable");
  // the forecast's own stale or rolling status is no estimate either
  assert.equal(quotaRows(w, [fc(identity("a"), { projection_status: "stale", last_seen_ts: iso(now - 9 * MIN) })], "ok", now)[0].status, "Quota reading is stale");
  assert.equal(quotaRows(w, [fc(identity("a"), { projection_status: "unknown" })], "ok", now)[0].status, "No estimate");
  assert.equal(quotaRows(w, [fc(identity("a"), { projection_status: "full", percent_used: 100 })], "ok", now)[0].status, "No estimate");
});

test("a forecast is joined on all three identity fields, never on a name", () => {
  // the same window key on another account, and on another provider: neither is this window's
  const [mine] = quotaRows(
    [win(identity("a", "zai", "5h"), { percent_used: 96 })],
    [fc(identity("b", "zai", "5h"), { projected_full_at: iso(now + MIN) }), fc(identity("a", "grok", "5h"), { projected_full_at: iso(now + MIN) })],
    "ok",
    now,
  );
  assert.equal(mine.forecast, null);
  // nothing projected: the row says what it can from its own reading
  assert.equal(mine.fillsAt, null);
  assert.equal(mine.status, "Near limit");
  const [joined] = quotaRows([win(identity("a", "zai", "5h"))], [fc(identity("a", "zai", "5h"), { projected_full_at: iso(now + MIN) })], "ok", now);
  assert.equal(joined.forecast?.projected_full_at, iso(now + MIN));
  assert.equal(quotaKey(identity("a", "zai", "5h")), "a\x00zai\x005h");
});

test("ties break on provider, account and window key, so the order never flickers", () => {
  const rows = quotaRows(
    [win(identity("b", "zai", "5h")), win(identity("a", "zai", "weekly")), win(identity("a", "zai", "5h")), win(identity("a", "grok", "5h"))],
    null, "ok", now,
  );
  assert.deepEqual(rows.map((r) => `${r.provider}\x00${r.accountId}\x00${r.windowKey}`), ["grok\x00a\x005h", "zai\x00a\x005h", "zai\x00a\x00weekly", "zai\x00b\x005h"]);
});

test("a window whose percent is unusable claims nothing", () => {
  const r = row(win(identity("a"), { percent_used: Number.NaN }));
  assert.equal(r.known, false);
  assert.equal(r.group, "unsettled");
  assert.equal(r.status, "No quota reading");
});

/* ---------- cycle history ---------- */

const cycle = (id: QuotaIdentity, over: Partial<QuotaCycle> = {}): QuotaCycle => ({
  start_ts: iso(now - 6 * H), end_ts: iso(now - H), peak_percent: 80,
  requests: 120, input_tokens: 1000, output_tokens: 100,
  cancelled_requests: 0, cancelled_input_tokens: 0, cancelled_output_tokens: 0,
  ...id,
  ...over,
});

test("cycles group per window, newest first, with the idle ones folded away", () => {
  const idle = { requests: 0, input_tokens: 0, output_tokens: 0 };
  const history = cycleHistory(
    [
      cycle(identity("a"), { start_ts: iso(now - 16 * H), end_ts: iso(now - 11 * H) }),
      cycle(identity("a"), { ...idle, start_ts: iso(now - 6 * H), end_ts: iso(now - H) }),
      cycle(identity("a"), { start_ts: iso(now - 26 * H), end_ts: iso(now - 21 * H), peak_percent: 96 }),
      cycle(identity("b"), { requests: 9 }),
      cycle(identity("a"), { start_ts: iso(now - 36 * H), end_ts: iso(now - 31 * H), cancelled_requests: 3 }),
    ],
    quotaKey(identity("a")),
  );
  assert.ok(history);
  assert.deepEqual(history.withTraffic.map((c) => c.start), [now - 16 * H, now - 26 * H, now - 36 * H]);
  assert.deepEqual(history.withTraffic.map((c) => c.peak), [80, 96, 80]);
  assert.equal(history.withTraffic[2].cancelled, 3);
  assert.equal(history.idle.length, 1);
  assert.equal(history.idle[0].idle, true);
});

test("history that is missing or invalid is unavailable, never a list with rows quietly dropped", () => {
  // no cycle list at all
  assert.equal(cycleHistory(null, "k"), null);
  assert.equal(cycleHistory(undefined, "k"), null);
  assert.equal(cycleHistory({} as unknown as QuotaCycle[], "k"), null);
  // one bad row for this window makes its history unavailable
  assert.equal(cycleHistory([cycle(identity("a"), { end_ts: iso(now - 9 * H) })], quotaKey(identity("a"))), null);
  assert.equal(cycleHistory([cycle(identity("a"), { start_ts: "nope" })], quotaKey(identity("a"))), null);
  assert.equal(cycleHistory([cycle(identity("a"), { peak_percent: Number.NaN })], quotaKey(identity("a"))), null);
  // junk in the list is not a row of this window; a row that fails to parse is
  assert.ok(cycleHistory([null, "junk", cycle(identity("a"))] as unknown as QuotaCycle[], quotaKey(identity("a"))));
  assert.equal(cycleHistory([cycle(identity("a"), { end_ts: undefined as unknown as string })], quotaKey(identity("a"))), null);
  assert.equal(cycleHistory([cycle(identity("a"), { peak_percent: "80" as unknown as number })], quotaKey(identity("a"))), null);
  // a bad row for another window leaves this one whole
  assert.ok(cycleHistory([cycle(identity("b"), { end_ts: "" }), cycle(identity("a"))], quotaKey(identity("a"))));
  // a window with no cycles yet has none: that is an empty history, not a missing one
  const empty = cycleHistory([cycle(identity("b"))], quotaKey(identity("a")));
  assert.deepEqual(empty, { withTraffic: [], idle: [] });
});

/* ---------- tool usage ---------- */

const toolsReply = (over: Partial<ToolsReply> = {}): ToolsReply => ({
  window: "24h", from: "", to: "", as_of: "", data_start: 0, server_ms: 1,
  totals: { requests: 396, calls: 1484 },
  top_tools: [
    { name: "read", calls: 631, requests: 322 }, { name: "bash", calls: 265, requests: 165 },
    { name: "shell", calls: 230, requests: 96 }, { name: "edit", calls: 118, requests: 88 },
    { name: "apply_patch", calls: 110, requests: 52 }, { name: "grep", calls: 73, requests: 61 },
    { name: "write", calls: 22, requests: 18 },
  ],
  tool_names_truncated: false,
  tools: [
    { provider: "zai", model: "glm-5.3-flash", requests: 190, calls: 804, tool_names_truncated: false, tools: [{ name: "read", calls: 412, requests: 190 }] },
    { provider: "codex", model: "gpt-6.2-sol", requests: 112, calls: 480, tool_names_truncated: true, tools: [{ name: "shell", calls: 230, requests: 96 }] },
  ],
  models_truncated: false,
  ...over,
});

test("the board is the engine's: its totals, its leaderboard in its order, its flags", () => {
  const board = toolBoard(toolsReply());
  assert.equal(board.calls, 1484);
  assert.equal(board.requests, 396);
  assert.deepEqual(board.top.map((t) => t.name), ["read", "bash", "shell", "edit", "apply_patch", "grep", "write"]);
  // 631 is the figure summed across every model before any cut, not the 412 of one model's list
  assert.equal(board.top[0].calls, 631);
  assert.equal(board.top[0].requests, 322);
  assert.equal(board.namesTruncated, false);
  assert.equal(board.modelsTruncated, false);
  assert.equal(board.models.length, 2);
  // no cap is guessed: a list is shortened only when the engine says so
  assert.equal(board.someListsShortened, true);
  assert.equal(toolBoard(toolsReply({ tools: [] })).someListsShortened, false);
});

test("coverage is the engine's word, and the missing reply is an empty board", () => {
  const board = toolBoard(toolsReply({ tool_names_truncated: true, models_truncated: true }));
  assert.equal(board.namesTruncated, true);
  assert.equal(board.modelsTruncated, true);
  assert.deepEqual(toolBoard(null), { calls: 0, requests: 0, top: [], namesTruncated: false, models: [], modelsTruncated: false, someListsShortened: false });
  const partial = toolBoard({ totals: { calls: "9" as unknown as number }, top_tools: [null, { name: "read", calls: 3 }] } as unknown as ToolsReply);
  assert.equal(partial.calls, 0);
  assert.deepEqual(partial.top, [{ name: "read", calls: 3, requests: 0 }]);
  // a second row for a model already listed is not a second model
  assert.equal(toolBoard(toolsReply({ tools: [...toolsReply().tools, ...toolsReply().tools] })).models.length, 2);
});

test("every leaderboard bar shares the leader's scale", () => {
  assert.equal(TOOLS_SHOWN, 6);
  const top = toolsReply().top_tools;
  assert.equal(toolShare(631, top), 1);
  assert.equal(toolShare(22, top), 22 / 631);
  assert.equal(toolShare(0, top), 0);
  assert.equal(toolShare(50, []), 0);
});

/* ---------- the reading summary ---------- */

const nameOf = () => "Coding plan";

test("the summary names the most urgent quota window, in the words of its state", () => {
  const summary = (w: QuotaWindow[], forecast: ForecastRow[] | null = null) => readingSummary(quotaRows(w, forecast, "ok", now), null, nameOf, now);
  assert.deepEqual(summary([win(identity("a"), { percent_used: 100 })]), [
    { text: `Coding plan: 5-hour window is full and resets at ${fmtInstant(now + 42 * MIN, now)}.`, tone: "bad" },
  ]);
  assert.deepEqual(summary([win(identity("a"), { percent_used: 96 })], [fc(identity("a"), { projected_full_at: iso(now + 18 * MIN) })]), [
    { text: `Coding plan: 5-hour window is 96% used and may fill at ${fmtInstant(now + 18 * MIN, now)}.`, tone: "warn" },
  ]);
  assert.deepEqual(summary([win(identity("a"), { percent_used: 78 })]), [{ text: "Coding plan: 5-hour window is 78% used.", tone: "warn" }]);
  // the first row leads, whoever it belongs to
  const two = summary([win(identity("quiet"), { percent_used: 12 }), win(identity("loud"), { percent_used: 95 })]);
  assert.equal(two[0].text, "Coding plan: 5-hour window is 95% used.");
});

test("with nothing at risk the summary says so, and with no current reading it says that instead", () => {
  const quiet = readingSummary(quotaRows([win(identity("a"))], null, "ok", now), null, nameOf, now);
  assert.deepEqual(quiet, [{ text: "No plan window is near its limit.", tone: "ok" }]);
  const unseen = readingSummary(
    quotaRows([win(identity("a"), { freshness: "stale", last_seen_ts: iso(now - 3 * H) }), win(identity("b"), { freshness: "stale", last_seen_ts: iso(now - 9 * H) })], null, "ok", now),
    null, nameOf, now,
  );
  assert.deepEqual(unseen, [{ text: "The newest quota reading is 3h old, so plan limits may be out of date.", tone: "warn" }]);
  const unreadable = readingSummary(quotaRows([win(identity("a"), { last_seen_ts: "" })], null, "ok", now), null, nameOf, now);
  assert.deepEqual(unreadable, [{ text: "Plan limits have no current quota reading.", tone: "warn" }]);
});

test("the stall clause carries both counts and the percentage, or is left out", () => {
  const ranked = (rows: StreamRow[]) => rankStreams(streamSeries({ streams: rows }));
  const withStalls = readingSummary(null, ranked([series({ provider: "opencode-go", model: "deepseek-v4.1-flash", stall_requests: 21, stall_rate_pct: 11.23 })]), nameOf, now);
  assert.deepEqual(withStalls, [{ text: "deepseek-v4.1-flash on OpenCode Go had the most stalled replies by rate: 21 of 100 (11%).", tone: "warn" }]);
  const clean = readingSummary(null, ranked([series({ provider: "zai", model: "glm-5.3-flash" })]), nameOf, now);
  assert.deepEqual(clean, [{ text: "No stalled replies among 100 measured replies.", tone: "ok" }]);
  // nothing measured, or nothing on screen: no clause at all
  assert.deepEqual(readingSummary(null, ranked([]), nameOf, now), []);
  assert.deepEqual(readingSummary(null, null, nameOf, now), []);
  assert.deepEqual(readingSummary(null, ranked([series({ provider: "a", model: "m", measured_streams: 3 })]), nameOf, now), []);
});

test("a section that is not on screen adds nothing, and never a guess", () => {
  assert.deepEqual(readingSummary(null, null, nameOf, now), []);
  assert.deepEqual(readingSummary([], null, nameOf, now), []);
});

/* ---------- the reads ---------- */

test("a windowed read asks for its preset by name, and a custom span by both ends", () => {
  const at = new Date(2026, 11, 7, 15, 20, 0);
  assert.equal(sectionPath("streams", presetRange("24h"), at), "/api/admin/insights/streams?window=24h");
  assert.equal(sectionPath("tools", presetRange("30d"), at), "/api/admin/insights/tools?window=30d");
  const custom = sectionPath("streams", { kind: "custom", from: "2026-12-05", to: "2026-12-06" }, at);
  assert.match(custom, /^\/api\/admin\/insights\/streams\?from=\d+&to=\d+$/);
  // never the legacy aggregate, its `all`, or Overview
  for (const path of [custom, sectionPath("tools", presetRange("all"), at)]) {
    assert.equal(path.includes("/api/admin/insights?"), false);
    assert.equal(path.includes("overview"), false);
    assert.equal(path.includes("=all"), false);
  }
});

/** A caller's cancel and a deadline, as one signal: the small machine
 *  behind every read on this page. */
function observes(signal: AbortSignal) {
  const seen: string[] = [];
  signal.addEventListener("abort", () => seen.push("aborted"));
  return seen;
}

test("a live read is aborted by whichever comes first, and the outcome names it", async () => {
  const caller = new AbortController();
  const deal = deadlineSignal(caller.signal, 60_000);
  const seen = observes(deal.signal);
  assert.equal(deal.outcome(), "live");
  assert.equal(deal.signal.aborted, false);
  caller.abort();
  assert.equal(deal.signal.aborted, true);
  assert.equal(deal.outcome(), "cancelled");
  assert.deepEqual(seen, ["aborted"]);
  deal.dispose();
});

test("a deadline that passes is a timeout, not a cancel", async () => {
  const deal = deadlineSignal(undefined, 15);
  const seen = observes(deal.signal);
  await new Promise((r) => setTimeout(r, 40));
  assert.equal(deal.signal.aborted, true);
  assert.equal(deal.outcome(), "expired");
  assert.deepEqual(seen, ["aborted"]);
  deal.dispose();
});

test("the caller's cancel wins over a deadline that fires at the same moment", async () => {
  const caller = new AbortController();
  const deal = deadlineSignal(caller.signal, 10);
  await new Promise((r) => setTimeout(r, 30));
  caller.abort();
  assert.equal(deal.outcome(), "cancelled");
  deal.dispose();
});

test("a caller already cancelled aborts at once, and a disposed read lets the caller go", () => {
  const gone = new AbortController();
  gone.abort();
  const late = deadlineSignal(gone.signal, 60_000);
  assert.equal(late.signal.aborted, true);
  assert.equal(late.outcome(), "cancelled");
  late.dispose();

  const caller = new AbortController();
  const deal = deadlineSignal(caller.signal, 60_000);
  deal.dispose();
  // after dispose the caller's abort is no longer anyone's business
  caller.abort();
  assert.equal(deal.signal.aborted, false);
  assert.equal(deal.outcome(), "cancelled");
});

test("a disposed deadline never fires", async () => {
  const deal = deadlineSignal(undefined, 15);
  deal.dispose();
  await new Promise((r) => setTimeout(r, 40));
  assert.equal(deal.signal.aborted, false);
  assert.equal(deal.outcome(), "live");
});

test("a cancel is its own thing: an Error nobody should show", () => {
  const err = new Cancelled();
  assert.ok(err instanceof Error);
  assert.equal(isCancelled(err), true);
  assert.equal(isCancelled(new Error("cancelled")), false);
  assert.equal(isCancelled(null), false);
  assert.equal(isCancelled(undefined), false);
});
