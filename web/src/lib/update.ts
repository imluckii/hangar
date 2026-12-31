/**
 * The panel's Update button: what one status reply means for the strip
 * above the views, and the two small things a tab remembers across a
 * reload. Pure — no timers, no storage, no fetching; those live in
 * useUpdate.ts. The engine does the release check and decides what can be
 * updated (the `updates` block of config.yaml); this only reads its answer.
 */
import type { UpdateOutcome, UpdateStatus } from "../api/types.ts";
import { fmtAgo } from "./format.ts";

/** sessionStorage: the request this tab is waiting on, across a reload. */
export const PENDING_KEY = "hangar.update.pending";
/** localStorage: the finished update this browser has already been told about. */
export const SEEN_KEY = "hangar.update.seen";
/** How long a tab keeps waiting for its own request before it calls it lost. */
export const GIVE_UP_MS = 10 * 60_000;
/** A failed attempt stays on screen this long after it ended. */
export const FAILURE_TTL_MS = 24 * 3600_000;
/** A finished update is confirmed this long after it ended, once per browser. */
export const DONE_TTL_MS = 3600_000;
/** The engine's clock and this one may disagree by this much. */
const SKEW_MS = 60_000;

/** The request this tab asked for: its id, what it set out to install, when. */
export interface PendingRequest {
  id: string;
  to: string;
  since: number;
}

export type UpdateNotice =
  | { kind: "none" }
  /** A newer release exists. `blocked` is the engine's one sentence saying
   *  why this install cannot take it from the panel (empty when it can). */
  | { kind: "available"; latest: string; current: string; blocked: string }
  /** A request is waiting for the helper, or the helper is running it. */
  | { kind: "updating"; to: string; running: boolean }
  /** This tab's request ended well: say so once. */
  | { kind: "updated"; to: string; id: string }
  /** An attempt failed. `retry` is false when the engine says it cannot
   *  update from here; `blocked` is its sentence then. */
  | {
      kind: "failed";
      id: string;
      to: string;
      current: string;
      error: string;
      rolledBack: boolean;
      log: string;
      retry: boolean;
      blocked: string;
    };

/** When an attempt ended: its own end if it recorded one, else its start. */
export function endedAt(last: UpdateOutcome): number {
  const finished = Date.parse(last.finished_at ?? "");
  if (Number.isFinite(finished)) return finished;
  const started = Date.parse(last.started_at);
  return Number.isFinite(started) ? started : 0;
}

/**
 * What the strip shows. A tab waiting on its own request is answered by
 * the outcome that ends after it asked (or carries its id); a failure or a
 * finished update it did not ask for is shown for a while and then rests.
 */
export function updateNotice(
  status: UpdateStatus | null,
  pending: PendingRequest | null,
  seen: string,
  now: number,
): UpdateNotice {
  if (pending) {
    if (status?.pending) {
      return { kind: "updating", to: status.pending_to || pending.to, running: status.pending_state === "running" };
    }
    const last = status?.last ?? null;
    if (last && (last.id === pending.id || endedAt(last) >= pending.since - SKEW_MS)) {
      return outcome(last, status);
    }
    if (now - pending.since >= GIVE_UP_MS) {
      return {
        kind: "failed",
        id: pending.id,
        to: pending.to,
        current: status?.current ?? "",
        error: "The panel stopped hearing about this update.",
        rolledBack: false,
        log: "",
        retry: true,
        blocked: "",
      };
    }
    // no answer yet: the restart the update is
    return { kind: "updating", to: pending.to, running: false };
  }
  if (status?.pending) {
    return { kind: "updating", to: status.pending_to || status.latest, running: status.pending_state === "running" };
  }
  const last = status?.last ?? null;
  if (status?.has_update) {
    if (last?.state === "failed" && now - endedAt(last) < FAILURE_TTL_MS) {
      return outcome(last, status);
    }
    return {
      kind: "available",
      latest: status.latest,
      current: status.current,
      blocked: status.can_update ? "" : (status.cant_update ?? ""),
    };
  }
  if (last?.state === "done" && last.id !== seen && now - endedAt(last) < DONE_TTL_MS) {
    return outcome(last, status);
  }
  return { kind: "none" };
}

/** An attempt that ended, as the strip or the toast says it. */
function outcome(last: UpdateOutcome, status: UpdateStatus | null): UpdateNotice {
  if (last.state === "done") {
    return { kind: "updated", to: last.version || last.to || status?.current || "", id: last.id };
  }
  return {
    kind: "failed",
    id: last.id,
    to: last.to || "",
    current: status?.current ?? "",
    error: last.error || "The update did not finish.",
    rolledBack: Boolean(last.rolled_back),
    log: last.log ?? "",
    retry: Boolean(status?.can_update),
    blocked: status?.can_update ? "" : (status?.cant_update ?? ""),
  };
}

/** The Settings page's one line about the release check. */
export function checkLine(status: UpdateStatus | null, now: number): { text: string; warn: boolean } {
  if (!status) return { text: "The update status could not be read", warn: true };
  if (!status.check_enabled) return { text: "Off. Hangar won’t ask GitHub about new releases", warn: false };
  if (status.check_error) return { text: `Couldn’t check for updates: ${status.check_error}`, warn: true };
  if (status.checking || !status.checked_at) return { text: "Checking for a new release", warn: false };
  const at = Date.parse(status.checked_at);
  if (!Number.isFinite(at)) return { text: "Not checked yet", warn: false };
  return { text: `Checked ${fmtAgo((now - at) / 1000)} ago`, warn: false };
}

/** The request a tab was waiting on, if it is still worth waiting for. */
export function readPending(storage: { getItem(key: string): string | null }): PendingRequest | null {
  return parsePending(storage.getItem(PENDING_KEY));
}

/** The finished update this browser was already told about. */
export function readSeen(storage: { getItem(key: string): string | null }): string {
  return storage.getItem(SEEN_KEY) ?? "";
}

export function parsePending(raw: string | null): PendingRequest | null {
  if (!raw) return null;
  try {
    const v = JSON.parse(raw) as Partial<PendingRequest> | null;
    if (typeof v?.id === "string" && v.id && typeof v.to === "string" && typeof v.since === "number" && Number.isFinite(v.since)) {
      return { id: v.id, to: v.to, since: v.since };
    }
  } catch {
    /* not ours */
  }
  return null;
}

/** Whether a status reply says an update can be asked for from here. */
export function canAsk(status: UpdateStatus | null): status is UpdateStatus & { has_update: true; can_update: true } {
  return Boolean(status?.has_update && status.can_update);
}
