import { test } from "node:test";
import assert from "node:assert/strict";
import type { UpdateOutcome, UpdateStatus } from "../src/api/types.ts";
import {
  DONE_TTL_MS,
  FAILURE_TTL_MS,
  GIVE_UP_MS,
  PENDING_KEY,
  SEEN_KEY,
  canAsk,
  checkLine,
  endedAt,
  parsePending,
  readPending,
  readSeen,
  updateNotice,
  type PendingRequest,
} from "../src/lib/update.ts";

const MIN = 60_000;
const HOUR = 60 * MIN;
const NOW = Date.parse("2026-12-14T12:00:00Z");
const iso = (ms: number) => new Date(ms).toISOString();

const base = (over: Partial<UpdateStatus> = {}): UpdateStatus => ({
  current: "v1.0.0",
  latest: "",
  has_update: false,
  check_enabled: true,
  checking: false,
  can_update: true,
  pending: false,
  last: null,
  ...over,
});

const available = (over: Partial<UpdateStatus> = {}): UpdateStatus =>
  base({ latest: "v2.0.0", has_update: true, checked_at: iso(NOW - HOUR), ...over });

const done = (over: Partial<UpdateOutcome> = {}): UpdateOutcome => ({
  id: "run-1",
  state: "done",
  started_at: iso(NOW - 2 * MIN),
  finished_at: iso(NOW - MIN),
  from: "v1.0.0",
  to: "v2.0.0",
  version: "v2.0.0",
  ...over,
});

const failed = (over: Partial<UpdateOutcome> = {}): UpdateOutcome => ({
  id: "run-2",
  state: "failed",
  started_at: iso(NOW - 2 * MIN),
  finished_at: iso(NOW - MIN),
  to: "v2.0.0",
  error: "checksum mismatch",
  ...over,
});

const waiting = (over: Partial<PendingRequest> = {}): PendingRequest => ({ id: "req-1", to: "v2.0.0", since: NOW - 10_000, ...over });

test("nothing to say while the engine knows of no newer release", () => {
  assert.deepEqual(updateNotice(null, null, "", NOW), { kind: "none" });
  assert.deepEqual(updateNotice(base(), null, "", NOW), { kind: "none" });
  // a finished update nobody in this browser was told about yet is said once
  assert.deepEqual(updateNotice(base({ last: done() }), null, "", NOW), { kind: "updated", to: "v2.0.0", id: "run-1" });
  // ...not twice, and not after an hour
  assert.deepEqual(updateNotice(base({ last: done() }), null, "run-1", NOW), { kind: "none" });
  assert.deepEqual(updateNotice(base({ last: done() }), null, "", NOW + 2 * HOUR), { kind: "none" });
  // a stale failure rests too
  assert.deepEqual(updateNotice(base({ last: failed() }), null, "", NOW + 25 * HOUR), { kind: "none" });
});

test("a newer release is offered with the one button, unless the engine says it cannot be taken here", () => {
  const offer = updateNotice(available(), null, "", NOW);
  assert.deepEqual(offer, { kind: "available", latest: "v2.0.0", current: "v1.0.0", blocked: "" });
  assert.equal(canAsk(available()), true);
  const blocked = updateNotice(available({ can_update: false, cant_update: "This install has no update helper yet. Run `sudo hangar update` once." }), null, "", NOW);
  assert.equal(blocked.kind, "available");
  if (blocked.kind === "available") {
    assert.equal(blocked.blocked, "This install has no update helper yet. Run `sudo hangar update` once.");
  }
  assert.equal(canAsk(available({ can_update: false })), false);
  assert.equal(canAsk(base()), false);
});

test("a request this tab made is followed through the restart until an outcome ends after it", () => {
  const mine = waiting();
  // the engine is down (the restart): no reply yet, still updating
  assert.deepEqual(updateNotice(null, mine, "", NOW), { kind: "updating", to: "v2.0.0", running: false });
  // a reply that knows nothing yet (the flag just filed)
  assert.deepEqual(updateNotice(available({ pending: true, pending_state: "requested", pending_to: "v2.0.0" }), mine, "", NOW), {
    kind: "updating",
    to: "v2.0.0",
    running: false,
  });
  // the helper is running it
  assert.deepEqual(updateNotice(available({ pending: true, pending_state: "running" }), mine, "", NOW), {
    kind: "updating",
    to: "v2.0.0",
    running: true,
  });
  // the outcome carries the request's id: done, whatever the clocks say
  const finished = base({ last: done({ id: "req-1", finished_at: iso(NOW - 5_000) }) });
  assert.deepEqual(updateNotice(finished, mine, "", NOW), { kind: "updated", to: "v2.0.0", id: "req-1" });
  // an outcome that ended after the request, under another id (a run already going), counts too
  assert.deepEqual(updateNotice(base({ last: done({ finished_at: iso(NOW - 1_000) }) }), mine, "", NOW), { kind: "updated", to: "v2.0.0", id: "run-1" });
  // an outcome older than the request does not: that was an earlier attempt
  assert.deepEqual(updateNotice(base({ last: done({ finished_at: iso(NOW - HOUR) }) }), mine, "", NOW), {
    kind: "updating",
    to: "v2.0.0",
    running: false,
  });
});

test("a request that is never answered is given up on after ten minutes, and can be retried", () => {
  const mine = waiting({ since: NOW - GIVE_UP_MS + 1_000 });
  assert.equal(updateNotice(available(), mine, "", NOW).kind, "updating");
  const lost = updateNotice(available(), waiting({ since: NOW - GIVE_UP_MS }), "", NOW);
  assert.equal(lost.kind, "failed");
  if (lost.kind === "failed") {
    assert.equal(lost.error, "The panel stopped hearing about this update.");
    assert.equal(lost.retry, true);
    assert.equal(lost.id, "req-1");
  }
});

test("a failure keeps the helper's own words and says whether the old version is back", () => {
  const rolled = updateNotice(available({ last: failed({ rolled_back: true }) }), null, "", NOW);
  assert.equal(rolled.kind, "failed");
  if (rolled.kind === "failed") {
    assert.equal(rolled.error, "checksum mismatch");
    assert.equal(rolled.rolledBack, true);
    assert.equal(rolled.retry, true);
    assert.equal(rolled.current, "v1.0.0");
  }
  // the request this tab made was answered by a failure under its id
  const mine = updateNotice(available({ last: failed({ id: "req-1", error: "Nothing started the update." }) }), waiting(), "", NOW);
  assert.equal(mine.kind, "failed");
  if (mine.kind === "failed") assert.equal(mine.error, "Nothing started the update.");
  // when the engine cannot update from here the failure carries its sentence instead of a button
  const blocked = updateNotice(available({ can_update: false, cant_update: "Run `sudo hangar update`.", last: failed() }), null, "", NOW);
  if (blocked.kind !== "failed") throw new Error("expected a failure");
  assert.equal(blocked.retry, false);
  assert.equal(blocked.blocked, "Run `sudo hangar update`.");
});

test("another tab's update is followed too, and its failure stays a day", () => {
  assert.deepEqual(updateNotice(available({ pending: true, pending_to: "v2.0.0", pending_state: "running" }), null, "", NOW), {
    kind: "updating",
    to: "v2.0.0",
    running: true,
  });
  assert.equal(updateNotice(available({ last: failed() }), null, "", NOW).kind, "failed");
  assert.equal(updateNotice(available({ last: failed() }), null, "", NOW + FAILURE_TTL_MS + 1).kind, "available");
});

test("a dev build is offered any stable release and told what it is", () => {
  const dev = updateNotice(available({ current: "dev" }), null, "", NOW);
  if (dev.kind !== "available") throw new Error("expected an offer");
  assert.equal(dev.current, "dev");
});

test("the Settings line says how the last check went", () => {
  assert.deepEqual(checkLine(null, NOW), { text: "The update status could not be read", warn: true });
  assert.deepEqual(checkLine(base({ check_enabled: false }), NOW), { text: "Off. Hangar won’t ask GitHub about new releases", warn: false });
  assert.deepEqual(checkLine(base({ check_error: "GitHub rate limit" }), NOW), { text: "Couldn’t check for updates: GitHub rate limit", warn: true });
  assert.deepEqual(checkLine(base({ checking: true, checked_at: iso(NOW) }), NOW), { text: "Checking for a new release", warn: false });
  assert.deepEqual(checkLine(base(), NOW), { text: "Checking for a new release", warn: false });
  assert.deepEqual(checkLine(available(), NOW), { text: "Checked 1h ago", warn: false });
});

test("a tab remembers the request it waits on, and only a well-formed one", () => {
  const store = new Map<string, string>();
  const storage = { getItem: (k: string) => store.get(k) ?? null };
  assert.equal(readPending(storage), null);
  assert.equal(readSeen(storage), "");
  assert.equal(parsePending("{not json"), null);
  assert.equal(parsePending(JSON.stringify({ id: "x" })), null);
  assert.equal(parsePending(JSON.stringify({ id: "x", to: "v2", since: "yesterday" })), null);
  const mine = waiting();
  store.set(PENDING_KEY, JSON.stringify(mine));
  store.set(SEEN_KEY, "run-1");
  assert.deepEqual(readPending(storage), mine);
  assert.equal(readSeen(storage), "run-1");
});

test("endedAt falls back to the start and to never", () => {
  assert.equal(endedAt(done()), NOW - MIN);
  assert.equal(endedAt(failed({ finished_at: undefined })), NOW - 2 * MIN);
  assert.equal(endedAt(failed({ finished_at: "nonsense" })), NOW - 2 * MIN);
  assert.equal(endedAt(failed({ finished_at: "nonsense", started_at: "nonsense" })), 0);
  // within the hour a finished update is still news; DONE_TTL_MS is what says so
  assert.ok(DONE_TTL_MS > MIN);
});
