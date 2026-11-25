import { test } from "node:test";
import assert from "node:assert/strict";
import { FORECAST_STALE_MS, forecastAccounts, forecastView, matchForecast } from "../src/lib/forecast.ts";
import type { ForecastWindow, UsageWindow } from "../src/api/types.ts";

/** A local Wednesday morning, so nothing here depends on the machine's zone. */
const NOW = new Date(2026, 10, 25, 10, 0).getTime();
const seen = new Date(2026, 10, 25, 9, 58).toISOString();
const at = (h: number, m = 0) => new Date(2026, 10, 25, h, m).toISOString();

const row = (over: Partial<ForecastWindow>): ForecastWindow => ({
  account_id: "a", provider: "zai", window_key: "weekly", window_label: "Weekly", window_seconds: 604800,
  percent_used: 42, slope_per_hour: 3.21, confidence: "high", samples: 289, since_ts: seen, last_seen_ts: seen,
  ...over,
});

test("a draining window reads as an estimate with its burn and the time it projects", () => {
  const v = forecastView(row({ hours_to_full: 4.03, projected_full_at: at(14, 2) }), NOW);
  assert.equal(v.state, "draining");
  assert.equal(v.rate, "3.21%/h");
  assert.equal(v.headline, "full ≈ 14:02");
  assert.equal(v.confidence, "high");
  assert.equal(v.seen, "seen 2m ago");
  assert.equal(v.stale, false);
  assert.equal(v.tone, undefined);
});

test("a projection later in the week names its day", () => {
  assert.equal(forecastView(row({ hours_to_full: 50, projected_full_at: new Date(2026, 10, 27, 14, 2).toISOString() }), NOW).headline, "full ≈ Fri 14:02");
  assert.equal(forecastView(row({ hours_to_full: 200, projected_full_at: new Date(2026, 11, 3, 14, 2).toISOString() }), NOW).headline, "full ≈ Dec 3");
});

test("a window that resets first says so, carries no time, and is not an estimate of one", () => {
  const v = forecastView(row({ slope_per_hour: 0.31, resets_before_full: true }), NOW);
  assert.equal(v.state, "resets");
  assert.equal(v.headline, "resets before full");
  assert.equal(v.tone, "green");
  assert.equal(v.rate, "0.31%/h");
});

test("a window at its cap is full now; it never reads as a projection", () => {
  assert.equal(forecastView(row({ percent_used: 100, hours_to_full: 0, projected_full_at: seen }), NOW).state, "full");
  const v = forecastView(row({ percent_used: 103, hours_to_full: 0 }), NOW);
  assert.equal(v.headline, "full now");
  assert.equal(v.tone, "red");
});

test("a flat slope has nothing to project and no burn to show", () => {
  for (const slope of [0, -0.4]) {
    const v = forecastView(row({ slope_per_hour: slope }), NOW);
    assert.equal(v.state, "flat", String(slope));
    assert.equal(v.headline, "not rising · no projection");
    assert.equal(v.rate, null);
  }
});

test("a low-confidence line says so; a high one does not count its samples", () => {
  const low = forecastView(row({ confidence: "low", samples: 3, hours_to_full: 18, projected_full_at: at(22) }), NOW);
  assert.equal(low.confidence, "low");
  assert.equal(low.samples, 3);
  // an unreadable confidence is never allowed to read as high
  assert.equal(forecastView(row({ confidence: "certain" as ForecastWindow["confidence"] }), NOW).confidence, "low");
});

test("a reading older than a quarter hour is stale; a fresh one is not", () => {
  assert.equal(FORECAST_STALE_MS, 15 * 60_000);
  const old = new Date(NOW - 16 * 60_000).toISOString();
  assert.equal(forecastView(row({ last_seen_ts: old }), NOW).stale, true);
  assert.equal(forecastView(row({ last_seen_ts: old }), NOW).seen, "seen 16m ago");
  assert.equal(forecastView(row({ last_seen_ts: new Date(NOW - 14 * 60_000).toISOString() }), NOW).stale, false);
  assert.equal(forecastView(row({ last_seen_ts: new Date(NOW - 3 * 3600_000).toISOString() }), NOW).seen, "seen 3h ago");
});

test("a reading from the last minute was just seen", () => {
  assert.equal(forecastView(row({ last_seen_ts: new Date(NOW - 20_000).toISOString() }), NOW).seen, "seen just now");
});

test("a projection that has already passed keeps its day, so it cannot pass for one ahead", () => {
  const v = forecastView(row({ hours_to_full: 1, projected_full_at: new Date(2026, 10, 25, 8, 0).toISOString() }), NOW);
  assert.equal(v.headline, "full ≈ Nov 25 08:00");
});

test("a missing projected time falls back to the span the engine did report", () => {
  assert.equal(forecastView(row({ hours_to_full: 7 }), NOW).headline, "full ≈ in 7h");
  assert.equal(forecastView(row({ hours_to_full: 2.5 }), NOW).headline, "full ≈ in 2h 30m");
});

test("unreadable input never vouches for itself", () => {
  const v = forecastView(row({ last_seen_ts: "yesterday", slope_per_hour: NaN, hours_to_full: NaN }), NOW);
  assert.equal(v.seen, "no recent observation");
  assert.equal(v.stale, true);
  assert.equal(v.rate, null);
  assert.equal(v.state, "flat");
});

test("resets-before-full outranks a depletion time the payload should not have sent", () => {
  const v = forecastView(row({ hours_to_full: 3, projected_full_at: at(13), resets_before_full: true }), NOW);
  assert.equal(v.state, "resets");
});

/* ---------- matching rows to windows ---------- */

const windows: UsageWindow[] = [
  { key: "5h", label: "5-hour window", percent_used: 96 },
  { key: "monthly", label: "Monthly", percent_used: 40 },
  { key: "", label: "Weekly", percent_used: 12 },
];

test("a forecast row matches its window by key, then by label, and is keyed the way the card is", () => {
  const rows = [
    row({ window_key: "5h", window_label: "Whatever the provider calls it now" }),
    // the provider renamed a key between the stored sample and the report
    row({ window_key: "renamed-upstream", window_label: "monthly" }),
    row({ window_key: "weekly", window_label: "Weekly" }),
  ];
  const by = matchForecast(windows, rows);
  assert.equal(by.get("5h")?.window_key, "5h");
  assert.equal(by.get("monthly")?.window_key, "renamed-upstream");
  assert.equal(by.get("Weekly")?.window_key, "weekly");
  assert.equal(by.size, 3);
});

test("a window with no forecast row gets none — a header-only window never borrows one", () => {
  const by = matchForecast(windows, [row({ window_key: "other", window_label: "Other" })]);
  assert.equal(by.size, 0);
  assert.equal(matchForecast(windows, undefined).size, 0);
  assert.equal(matchForecast([], [row({})]).size, 0);
});

test("two windows sharing a key share the first row: a caller narrows rows to one account first", () => {
  const by = matchForecast(
    [{ key: "weekly", label: "Weekly", percent_used: 1 }, { key: "weekly", label: "Weekly", percent_used: 2 }],
    [row({ account_id: "a" }), row({ account_id: "b" })],
  );
  assert.equal(by.size, 1);
  assert.equal(by.get("weekly")?.account_id, "a");
});

test("each account is listed once, in reply order", () => {
  assert.deepEqual(forecastAccounts([row({ account_id: "z" }), row({ account_id: "a" }), row({ account_id: "z" }), row({ account_id: "" })]), ["z", "a"]);
  assert.deepEqual(forecastAccounts(undefined), []);
});
