/**
 * The live feed's wire shapes and its pure logic.
 *
 * What one request event carries (the tracking and logging contract's
 * fields, each optional: the engine fills them in as its packages land, and
 * a row stored before them simply lacks them), the identity that dedupes a
 * streamed row against its stored copy, how rows merge, how a failure is
 * worded without ever touching the upstream's own error text, and how a
 * connection's signals become the states the feed shows.
 *
 * `api/types.ts` owns the shared wire types and belongs to another worker;
 * the Live fields are declared here until that file carries them. Nothing in
 * this file reads the DOM at import time, so the tests load it directly.
 */
import type { RequestEvent, StreamGap } from "../api/types.ts";

/* ---------- wire ---------- */

/** One request as the feed's two wires send it: the SSE `request` event
 *  and `GET /api/admin/events/recent`. */
export interface LiveEvent extends RequestEvent {
  /** `req_` plus 32 lowercase hex characters, minted by the engine at
   *  middleware entry; the same ID the client got and the journal logged. */
  request_id?: string;
  /** The row's identity on both wires: `request_id` for new rows,
   *  `db_<requests.id>` for rows stored before request IDs existed. */
  event_id?: string;
  /** How many upstream executions the pool ran for this request, throttle
   *  re-executions included. Zero when none ran; null on a WebSocket
   *  connection. The legacy `attempts` field is not this count. */
  attempt_count?: number | null;
  /** Middleware entry to the first generated delta that reached the
   *  client; null when nothing measured it. */
  first_token_ms?: number | null;
  /** Between the first and the last such write; null when unmeasured. */
  generation_ms?: number | null;
  /** Whether the provider reported tokens: `reported`, `unknown`, or
   *  `not_applicable` for a request refused before an account ran it. */
  usage_state?: string;
  /** `ok`, `error`, `cancelled`, `rejected` (refused by Hangar before an
   *  account ran it) or `interrupted` (the server drained mid-request). */
  outcome?: string;
  /** A fixed code from the logging contract; the panel prints the message
   *  that goes with it, never the upstream's own text. */
  error_code?: string;
}

/** A stream's state as the browser reports it. `retry` is an error while
 *  the browser is still reconnecting on its own (EventSource.CONNECTING);
 *  `closed` is final and stays so until the panel opens a new stream. */
export type FeedSignal = "reset" | "open" | "event" | "ping" | "retry" | "closed";

export type FeedPhase = "connecting" | "live" | "retrying" | "closed";

export interface FeedConn {
  phase: FeedPhase;
  /** Consecutive `retry` signals with no open, event or ping between them. */
  errors: number;
  /** Bumped each time the feed wants its one auth probe for this outage. */
  probe: number;
  /** True once this outage has asked for its probe: it asks once only. */
  probed: boolean;
}

export const FEED_START: FeedConn = { phase: "connecting", errors: 0, probe: 0, probed: false };

/** Consecutive failed retries, with no recovery, after which the feed
 *  checks whether the session is still valid. */
export const RETRIES_BEFORE_PROBE = 3;

/**
 * The connection as one pure step per signal. An outage asks for its auth
 * probe exactly once: at `closed`, or at the third consecutive `retry`.
 * Recovery (an open, an event or a ping) ends the outage, so the next one
 * may ask again.
 */
export function nextConn(state: FeedConn, signal: FeedSignal): FeedConn {
  switch (signal) {
    case "reset":
      return FEED_START;
    case "retry": {
      const errors = state.errors + 1;
      const ask = !state.probed && errors >= RETRIES_BEFORE_PROBE;
      return settle(state, { phase: "retrying", errors, probe: state.probe + (ask ? 1 : 0), probed: state.probed || ask });
    }
    case "closed":
      return settle(state, { phase: "closed", errors: state.errors, probe: state.probe + (state.probed ? 0 : 1), probed: true });
    default:
      // open, event, ping: the stream is carrying again
      return settle(state, { phase: "live", errors: 0, probe: state.probe, probed: false });
  }
}

/** The same object when nothing changed, so a repeated signal re-renders nothing. */
function settle(state: FeedConn, next: FeedConn): FeedConn {
  return next.phase === state.phase && next.errors === state.errors && next.probe === state.probe && next.probed === state.probed
    ? state
    : next;
}

/* ---------- identity ---------- */

/** The engine's two spellings of an event ID, and nothing else. */
const EVENT_ID = /^(?:req_[0-9a-f]{32}|db_\d{1,20})$/;

/** The row's server identity when it carries a well-formed one. */
export function eventId(e: LiveEvent): string | null {
  const id = e.event_id;
  return typeof id === "string" && EVENT_ID.test(id) ? id : null;
}

/**
 * The identity of a row stored before event IDs existed, built from every
 * field both wires carry for it. The stream sends a finer clock than the
 * store, so the time is cut to milliseconds first. Two requests that share
 * a millisecond, a model and a key (13 such pairs in a 96,000-row store at
 * the audit) still differ in their account, status, latency or tokens.
 */
export function legacyKey(e: LiveEvent): string {
  const ms = Date.parse(e.time);
  return [
    Number.isFinite(ms) ? ms : e.time,
    e.model,
    e.key_name ?? "",
    e.account_id ?? "",
    e.status,
    e.latency_ms,
    e.input_tokens,
    e.output_tokens,
    e.stream ? 1 : 0,
  ].join("|");
}

/**
 * One key per request, shared by the dedupe and the row's DOM identity:
 * the server's `event_id` when the row has one, the legacy identity
 * otherwise. `seq` is deliberately not part of it: it is a process-local
 * cursor that only the stream sends, so a key built on it would show the
 * streamed and the stored copy of one request as two rows.
 */
export function eventKey(e: LiveEvent): string {
  const id = eventId(e);
  return id ? `id:${id}` : `row:${legacyKey(e)}`;
}

/** The clock a row is ordered and stamped by: completion when the engine
 *  sends it (a request is only in the log once it finished), start otherwise. */
export function eventClock(e: LiveEvent): string {
  const done = e.completed_at;
  return done && done !== "" ? done : e.time;
}

export function eventMs(e: LiveEvent): number {
  const ms = Date.parse(eventClock(e));
  return Number.isFinite(ms) ? ms : 0;
}

/**
 * Dedupe, sort newest-first, cap. Pure, so it is safe inside a state
 * updater; incoming rows win over the copy already on screen (they carry
 * whatever fields are newest). Two requests in the same millisecond are two
 * rows: nothing collapses them.
 */
export function mergeEvents(prev: readonly LiveEvent[], incoming: readonly LiveEvent[], cap: number): LiveEvent[] {
  const seen = new Set<string>();
  const out: LiveEvent[] = [];
  for (const e of [...incoming, ...prev]) {
    const k = eventKey(e);
    if (seen.has(k)) continue;
    seen.add(k);
    out.push(e);
  }
  out.sort((a, b) => eventMs(b) - eventMs(a));
  return out.length > cap ? out.slice(0, cap) : out;
}

/* ---------- what a row means ---------- */

export const isCancel = (e: LiveEvent): boolean => e.outcome === "cancelled" || e.status === 499 || e.error_kind === "cancel";
export const isRejected = (e: LiveEvent): boolean => e.outcome === "rejected" || (e.error_kind === "client" && e.attempt_count === 0);
export const isInterrupted = (e: LiveEvent): boolean => e.outcome === "interrupted" || e.error_kind === "shutdown";

/** A failure: a failing status or an error class that is not a client cancel. */
export const isFailure = (e: LiveEvent): boolean => !isCancel(e) && (e.status >= 400 || Boolean(e.error_kind) || e.outcome === "rejected" || e.outcome === "interrupted" || e.outcome === "error");

/** Anything that is not a clean answer, and so has details worth opening. */
export const isFailureOrCancel = (e: LiveEvent): boolean => isFailure(e) || isCancel(e);

/** The message that goes with each fixed error code, verbatim from the
 *  logging contract. An unknown code is treated as no code: the class and
 *  status fallback words it instead of printing something unlisted. */
export const ERROR_MESSAGES: Readonly<Record<string, string>> = {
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

/** The error class in words, for a row with no error code (the engine
 *  before fixed codes, or a class the code list does not cover). */
const CLASS_WORDS: Readonly<Record<string, string>> = {
  quota: "rate limited",
  auth: "the account was refused",
  client: "not accepted",
  transient: "a temporary upstream fault",
  stream: "the upstream stream broke",
  incomplete: "the stream ended early",
  transform: "the reply could not be translated",
  timeout: "the upstream timed out",
  cancel: "client cancelled",
  shutdown: "the server stopped",
  internal: "an internal error",
};

/** A short word for the status pill: the outcome where the contract names
 *  one, the class otherwise, and never more than two words. */
const CLASS_SHORT: Readonly<Record<string, string>> = {
  quota: "Rate limited",
  auth: "Auth failed",
  client: "Rejected",
  transient: "Upstream error",
  stream: "Stream error",
  incomplete: "Incomplete",
  transform: "Transform failed",
  timeout: "Timed out",
  internal: "Server error",
};

/** The row's outcome in the contract's words when it says which one it is;
 *  an empty string for a clean answer. */
export function outcomeWord(e: LiveEvent): string {
  if (isCancel(e)) return "Cancelled";
  if (isInterrupted(e)) return "Interrupted";
  if (isRejected(e)) return "Rejected";
  return "";
}

/** What the status pill says after its number: the outcome, else the class,
 *  else "Failed" for anything that still is a failure. "" for a clean answer. */
export function statusWord(e: LiveEvent): string {
  const own = outcomeWord(e);
  if (own) return own;
  const kind = e.error_kind ?? "";
  if (CLASS_SHORT[kind]) return CLASS_SHORT[kind];
  if (e.outcome === "error" || kind || e.status >= 400) return "Failed";
  return "";
}

/** Why a request did not answer cleanly, in fixed words. The row's own
 *  `error` text (the upstream's body) is never read: it can hold anything.
 *
 *  In order: the message of its fixed `error_code`; then the class in words
 *  with the status; then the status band; then nothing, which the caller
 *  words as "Failure details unavailable". */
export function failureReason(e: LiveEvent): string | null {
  const code = e.error_code;
  if (typeof code === "string" && Object.hasOwn(ERROR_MESSAGES, code)) return ERROR_MESSAGES[code];
  const kind = e.error_kind ?? "";
  if (CLASS_WORDS[kind]) return `${capitalize(CLASS_WORDS[kind])} (${e.status})`;
  if (isInterrupted(e)) return `Server stopped during request (${e.status})`;
  if (e.status === 429) return `Rate limited (${e.status})`;
  if (e.status >= 500) return `The upstream failed (${e.status})`;
  if (e.status >= 400) return `Rejected (${e.status})`;
  // "unknown" is the engine's word for no class at all: no category applies
  if ((kind && kind !== "unknown") || e.outcome === "error") return `The request failed (${e.status})`;
  return null;
}

/** The class and status as one quiet line under the reason: "429, rate
 *  limited"; the outcome word when the contract named one. */
export function failureClass(e: LiveEvent): string {
  const kind = e.error_kind ?? "";
  const own = outcomeWord(e);
  const words = own.toLowerCase() || CLASS_WORDS[kind] || "failed";
  return `${e.status}, ${words}`;
}

function capitalize(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1);
}

/** The status pill's class of answer: a 2xx is quiet, a 4xx is worth a look,
 *  a 5xx (or any failure that is not a client cancel) is a fault, and a
 *  client cancel is muted: the client walked away, the pool did not fail. */
export function pillTone(e: LiveEvent): "ok" | "warn" | "bad" | "mute" {
  if (isCancel(e)) return "mute";
  if (e.status >= 500) return "bad";
  if (e.status >= 400) return "warn";
  if (isFailure(e)) return "bad";
  return "ok";
}

/** The verified first-token timing when the row has the field, else the
 *  legacy measurement (streamed rows that reported one); null when none. */
export function firstTokenMs(e: LiveEvent): number | null {
  // the field decides when the row has it, a measured 0 ms included; null is "not measured"
  if (e.first_token_ms !== undefined) {
    return typeof e.first_token_ms === "number" && e.first_token_ms >= 0 ? e.first_token_ms : null;
  }
  return e.stream && e.ttft_ms > 0 ? e.ttft_ms : null;
}

/** A request's reported tokens, or null when the provider reported none
 *  (an aborted stream, a WebSocket connection). */
export function reportedTokens(e: LiveEvent): number | null {
  if (e.usage_state === "unknown") return null;
  const total = e.total_tokens || e.input_tokens + e.output_tokens;
  if (e.usage_state === "reported") return total;
  // a row from before the field: a positive count is the only evidence
  return total > 0 ? total : null;
}

/** The attempt count when the row carries the verified field: a number, or
 *  null when it is absent or a WebSocket connection's. The legacy
 *  `attempts` is not trusted (it undercounted failover). */
export function attemptsOf(e: LiveEvent): number | null {
  return typeof e.attempt_count === "number" && Number.isInteger(e.attempt_count) && e.attempt_count >= 0 ? e.attempt_count : null;
}

/** The count the row wears as "×N": only a verified count above one. */
export function retriesOf(e: LiveEvent): number | null {
  const n = attemptsOf(e);
  return n !== null && n > 1 ? n : null;
}

/* ---------- the stream itself ---------- */

/** A connected feed that says nothing for this long is probably stalled. */
export const STREAM_STALL_MS = 45_000;

export interface LiveStreamHandlers {
  onEvent(e: LiveEvent): void;
  onSignal(signal: FeedSignal): void;
  /** Rows were lost (a slow consumer, a replay the ring could not cover, a
   *  server restart): the backlog must be read again. */
  onGap(gap: StreamGap): void;
}

/**
 * The live feed, on the server's named events. `id:` is the server's
 * sequence; it is attached to the row as `seq` for diagnostics and is not
 * its identity (see eventKey).
 *
 * The connection's errors are reported by what the browser is doing about
 * them: an error while it is still reconnecting on its own is a `retry`,
 * and a connection it has given up on is `closed`. The panel shows the two
 * differently: a retry is a blip until it has lasted two seconds, a closed
 * stream is a disconnect.
 */
export function openLiveStream(handlers: LiveStreamHandlers): () => void {
  const es = new EventSource("/api/admin/events/stream");
  let timer: number | undefined;

  const arm = () => {
    if (timer !== undefined) window.clearTimeout(timer);
    timer = window.setTimeout(() => {
      if (es.readyState === EventSource.CLOSED) return;
      handlers.onSignal("closed");
      es.close();
    }, STREAM_STALL_MS);
  };

  const emit = (raw: string, rawID: string | undefined) => {
    let event: LiveEvent;
    try {
      event = JSON.parse(raw) as LiveEvent;
    } catch {
      return;
    }
    const seq = rawID ? Number.parseInt(rawID, 10) : NaN;
    if (Number.isFinite(seq)) event.seq = seq;
    handlers.onEvent(event);
  };

  es.onopen = () => {
    arm();
    handlers.onSignal("open");
  };
  es.onerror = () => {
    if (timer !== undefined) {
      window.clearTimeout(timer);
      timer = undefined;
    }
    if (es.readyState === EventSource.CLOSED) {
      es.close();
      handlers.onSignal("closed");
      return;
    }
    // CONNECTING: the browser retries on its own; say so and say nothing final
    handlers.onSignal("retry");
  };
  es.addEventListener("request", (m) => {
    arm();
    const msg = m as MessageEvent<string>;
    emit(msg.data, msg.lastEventId);
  });
  es.addEventListener("gap", (m) => {
    arm();
    try {
      handlers.onGap(JSON.parse((m as MessageEvent<string>).data) as StreamGap);
    } catch {
      handlers.onGap({ reason: "unknown", dropped: -1, last_id: 0 });
    }
  });
  es.addEventListener("ping", () => {
    arm();
    handlers.onSignal("ping");
  });
  // Named events never reach onmessage; only a proxy that strips event
  // names lands here, and then the data is the same request payload.
  es.onmessage = (m) => {
    arm();
    emit(m.data, m.lastEventId);
  };
  arm();

  return () => {
    if (timer !== undefined) window.clearTimeout(timer);
    es.close();
  };
}
