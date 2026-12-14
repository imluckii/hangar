/**
 * The panel's update status: read on a cadence, and followed closely while
 * an update is on its way.
 *
 * An update restarts the engine, so the page outlives its own connection:
 * while a request is pending the status is asked for every two seconds, a
 * failed ask is not an error (that is the restart), and the first answer
 * that comes back after a failure is reported to the shell so it can drop
 * its "unreachable" strip. The engine does the rest: it checks GitHub,
 * writes the request flag, and reads the helper's record back (see
 * lib/update.ts for what one reply means).
 */
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from "react";
import { api } from "../api/client";
import type { UpdateStatus } from "../api/types.ts";
import { PENDING_KEY, SEEN_KEY, readPending, readSeen, updateNotice, type PendingRequest, type UpdateNotice } from "./update.ts";

/**
 * The last status reply, shared: the strip reads it, and so does the
 * Settings page's switch, so both always say the same thing and only one
 * of them asks the engine.
 */
let latest: UpdateStatus | null = null;
const readers = new Set<() => void>();
let askAgain: () => void = () => {};

function publish(status: UpdateStatus): void {
  latest = status;
  for (const reader of readers) reader();
}

function subscribe(reader: () => void): () => void {
  readers.add(reader);
  return () => {
    readers.delete(reader);
  };
}

/** The engine's last answer about updates, as the shell read it. */
export function useUpdateStatus(): UpdateStatus | null {
  return useSyncExternalStore(subscribe, () => latest, () => null);
}

/** Ask the shell to read the status again now (a setting just changed). */
export function refreshUpdateStatus(): void {
  askAgain();
}

/** The engine checks GitHub every six hours; there is nothing to ask more often. */
const IDLE_MS = 6 * 3600_000;
/** A tab coming back reads at once once its answer is this old. */
const VISIBLE_AFTER_MS = 15 * 60_000;
/** While the engine is itself reading the release list. */
const CHECKING_MS = 3_000;
/** While an update is on its way (the restart included). */
const PENDING_MS = 2_000;
/** A page with nothing to wait for asks again this slowly after a failure. */
const RETRY_MS = 60_000;
/** One ask's own deadline: a restarting engine holds no connection. */
const STATUS_TIMEOUT_MS = 6_000;

export interface UpdateControl {
  notice: UpdateNotice;
  status: UpdateStatus | null;
  /** Ask for the update. Rejects with the engine's sentence when it refused. */
  request: () => Promise<void>;
  /** The request this tab waited on is answered: stop waiting, forget it. */
  settle: () => void;
  /** A finished update was announced: never announce that one again. */
  markSeen: (id: string) => void;
}

type Store = { getItem(key: string): string | null };
type Writer = { setItem(key: string, value: string): void; removeItem(key: string): void };

/** sessionStorage and localStorage can be missing or refused (a locked-down
 *  browser, a full quota); waiting for an update works without them, just
 *  not across a reload. */
function session(): Store & Writer | undefined {
  try {
    return typeof sessionStorage === "undefined" ? undefined : sessionStorage;
  } catch {
    return undefined;
  }
}

function local(): Store & Writer | undefined {
  try {
    return typeof localStorage === "undefined" ? undefined : localStorage;
  } catch {
    return undefined;
  }
}

function readStore<T>(storage: Store | undefined, read: (s: Store) => T, fallback: T): T {
  try {
    return storage ? read(storage) : fallback;
  } catch {
    return fallback;
  }
}

function writeStore(storage: Writer | undefined, key: string, value: string | null): void {
  try {
    if (!storage) return;
    if (value === null) storage.removeItem(key);
    else storage.setItem(key, value);
  } catch {
    /* refused: the tab still waits; a reload simply has nothing to resume */
  }
}

export function useUpdate(onRecovered?: () => void): UpdateControl {
  const [status, setStatus] = useState<UpdateStatus | null>(null);
  const [pending, setPending] = useState<PendingRequest | null>(() => readStore(session(), readPending, null));
  const [seen, setSeen] = useState<string>(() => readStore(local(), readSeen, ""));
  const [now, setNow] = useState(() => Date.now());
  /** Bumped to start the reading loop over, at once (a request just filed). */
  const [round, setRound] = useState(0);
  const failures = useRef(0);
  const lastGood = useRef(0);

  // What the loop reads, so it never closes over a stale render.
  const live = useRef({ pending, seen });
  useLayoutEffect(() => {
    live.current = { pending, seen };
  });
  const recovered = useRef(onRecovered);
  useLayoutEffect(() => {
    recovered.current = onRecovered;
  });

  // One read of the status; answers how long to wait before the next one.
  const readOnce = useCallback(async (): Promise<number> => {
    let reply: UpdateStatus;
    try {
      reply = await api.updateStatus({ timeoutMs: STATUS_TIMEOUT_MS });
    } catch {
      // the restart an update is, a gateway blip, an engine without the
      // route: never the page's problem to report
      failures.current += 1;
      setNow(Date.now()); // a request the engine never answers still ages out
      return live.current.pending ? PENDING_MS : RETRY_MS;
    }
    if (failures.current > 0) recovered.current?.();
    failures.current = 0;
    lastGood.current = Date.now();
    setNow(Date.now());
    setStatus(reply);
    publish(reply);
    // fast while an update is on its way, slower while the engine itself is
    // reading, then the cadence
    const waiting =
      live.current.pending && updateNotice(reply, live.current.pending, live.current.seen, Date.now()).kind === "updating";
    if (waiting || reply.pending) return PENDING_MS;
    return reply.checking ? CHECKING_MS : IDLE_MS;
  }, []);

  // The loop: read, wait as long as the read said, read again. A new round
  // stops the old timer and reads at once.
  useEffect(() => {
    let timer = 0;
    let stopped = false;
    const tick = async () => {
      const wait = await readOnce();
      if (!stopped) timer = window.setTimeout(() => void tick(), wait);
    };
    askAgain = () => setRound((r) => r + 1);
    void tick();
    const onVisible = () => {
      if (document.visibilityState !== "visible") return;
      if (Date.now() - lastGood.current >= VISIBLE_AFTER_MS) setRound((r) => r + 1);
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      stopped = true;
      askAgain = () => {};
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [readOnce, round]);

  const request = useCallback(async () => {
    const reply = await api.requestUpdate();
    const next: PendingRequest = { id: reply.id, to: reply.to, since: Date.now() };
    writeStore(session(), PENDING_KEY, JSON.stringify(next));
    live.current = { ...live.current, pending: next };
    setPending(next);
    setNow(Date.now());
    const optimistic = (s: UpdateStatus | null): UpdateStatus | null =>
      s ? { ...s, pending: true, pending_id: reply.id, pending_state: "requested", pending_to: reply.to } : s;
    setStatus(optimistic);
    if (latest) publish(optimistic(latest) as UpdateStatus);
    setRound((r) => r + 1);
  }, []);

  const settle = useCallback(() => {
    writeStore(session(), PENDING_KEY, null);
    live.current = { ...live.current, pending: null };
    setPending(null);
  }, []);

  const markSeen = useCallback((id: string) => {
    writeStore(local(), SEEN_KEY, id);
    live.current = { ...live.current, seen: id };
    setSeen(id);
  }, []);

  const notice = useMemo(() => updateNotice(status, pending, seen, now), [status, pending, seen, now]);
  return useMemo(() => ({ notice, status, request, settle, markSeen }), [notice, status, request, settle, markSeen]);
}
