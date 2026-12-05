import { Fragment, memo, useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { MotionNumber, wholeNumber } from "../components/MotionNumber";
import { api } from "../api/client";
import type { RequestEvent } from "../api/types";
import { fmtClock, fmtCompact, fmtInt, fmtMs } from "../lib/format";
import { providerColor, providerLabel, tailCode } from "../lib/palette";
import { Dot, Empty, Glyph, MenuButton, SearchField, Segmented, Skeleton, TailCode } from "../components/ui";
import { displayKeyName } from "../lib/identity";
import { useScrollFade } from "../useScrollFade";
import { SNAPPY, canAnimate, currentTranslateY, reducedMotion, scrollAtLastPaint, scrollSettled, useFlowPresence } from "../lib/motion";
import type { FeedLamp } from "../App";

/** Rows the feed keeps. */
const CAP = 150;
/** A connected feed that says nothing for this long is probably stalled. */
const STALL_MS = 45_000;
/** Held rows go back in one commit each, this far apart: every row lands as
 *  its own arrival and the rows under it take their own step. */
const DRAIN_STEP_MS = 60;
/** ...but a long pause does not trickle for seconds: whatever is held is in
 *  within this, the step shrinking as the queue grows. */
const DRAIN_MAX_MS = 1000;
/** The status line's window, and how often its clock moves. */
const RECENT_MS = 5 * 60_000;
const RECENT_TICK_MS = 30_000;

/** A menu card is on screen (a portal on <body>, kept through its exit). */
const menuOnScreen = () => document.querySelector(".menu-card") !== null;

type Conn = "connecting" | "live" | "disconnected";

/** The stream may grow a server sequence and a completion timestamp; use both
 *  when they are there and fall back to the stored event alone when not. */
type ExtraFields = RequestEvent & {
  seq?: number | string;
  id?: number | string;
  completed_at?: string;
};

/**
 * Use the same time+model+key identity for persisted and streamed rows.
 * The timestamp is normalized to milliseconds because the stream can send
 * finer precision than the store. Dedupe and React keys share this identity.
 */
function eventKey(e: RequestEvent): string {
  const ms = Date.parse(e.time);
  return `${Number.isFinite(ms) ? ms : e.time}|${e.model}|${e.key_name ?? ""}`;
}

/** The clock a row is ordered and stamped by: completion when the engine
 *  sends it (a request is only in the log once it finished), start otherwise. */
function eventClock(e: RequestEvent): string {
  const done = (e as ExtraFields).completed_at;
  return done && done !== "" ? done : e.time;
}

function eventMs(e: RequestEvent): number {
  const ms = Date.parse(eventClock(e));
  return Number.isFinite(ms) ? ms : 0;
}

/**
 * Dedupe, sort newest-first, cap. Pure, so it is safe inside a state updater;
 * incoming rows win over the copy already on screen.
 */
function mergeEvents(prev: readonly RequestEvent[], incoming: readonly RequestEvent[]): RequestEvent[] {
  const seen = new Set<string>();
  const out: RequestEvent[] = [];
  for (const e of [...incoming, ...prev]) {
    const k = eventKey(e);
    if (seen.has(k)) continue;
    seen.add(k);
    out.push(e);
  }
  out.sort((a, b) => eventMs(b) - eventMs(a));
  return out.slice(0, CAP);
}

/** The feed's stamp in the browser's timezone. */
function rowClock(e: RequestEvent): string {
  const d = new Date(eventClock(e));
  return Number.isNaN(d.getTime()) ? "—" : fmtClock(d);
}

const isFailure = (e: RequestEvent) => e.status !== 499 && e.error_kind !== "cancel" && (e.status >= 400 || !!e.error_kind);
const isCancel = (e: RequestEvent) => e.status === 499 || e.error_kind === "cancel";
const isFailureOrCancel = (e: RequestEvent) => isFailure(e) || isCancel(e);

/** The tower: every request the pool served, live. `onLamp` is handed the
 *  feed's state for the top bar's lamp; the stream itself is owned here. */
export default function TowerView({ onLamp, showLedger = true }: {
  onLamp?: (lamp: FeedLamp) => void;
  showLedger?: boolean;
}) {
  const [events, setEvents] = useState<RequestEvent[] | null>(null);
  const [conn, setConn] = useState<Conn>("connecting");
  const [stale, setStale] = useState(false);
  const [authNote, setAuthNote] = useState<string | null>(null);
  const [errorsOnly, setErrorsOnly] = useState(false);
  const [paused, setPaused] = useState(false);
  const [buffered, setBuffered] = useState(0);
  /** The feed renders a window; older rows load on demand. */
  const [rowLimit, setRowLimit] = useState(50);
  const [providerFilter, setProviderFilter] = useState<string | null>(null);
  /** The environment is the key a request came in on. */
  const [envFilter, setEnvFilter] = useState<string | null>(null);
  const [modelFilter, setModelFilter] = useState<string | null>(null);
  /** The filter row's right edge fades while more chips wait past it. */
  const filtersFade = useScrollFade<HTMLDivElement>();
  const [search, setSearch] = useState("");
  /** Bumped by Reconnect to tear down the old stream and open a fresh one. */
  const [attempt, setAttempt] = useState(0);

  const pausedRef = useRef(false);
  const liveRef = useRef(false);
  /** A menu card is on screen: the ledger holds still under it. */
  const menuRef = useRef(false);
  /** Rows received while held (paused, or under a menu), oldest first. */
  const queue = useRef<RequestEvent[]>([]);
  const drainTimer = useRef(0);
  const lastEvent = useRef(0);

  useEffect(() => {
    let dead = false;
    lastEvent.current = Date.now();

    const close = api.subscribeEvents(
      (e) => {
        if (dead) return;
        lastEvent.current = Date.now();
        liveRef.current = true;
        setStale(false);
        setConn("live");
        if (pausedRef.current || menuRef.current) {
          queue.current = [...queue.current, e].slice(-CAP);
          // a paused feed counts its held rows on the head; a menu owns the
          // screen, so that count waits for it to close
          if (pausedRef.current && !menuRef.current) setBuffered(queue.current.length);
          return;
        }
        setEvents((prev) => mergeEvents(prev ?? [], [e]));
      },
      (s) => {
        if (dead) return;
        if (s === "open") {
          liveRef.current = true;
          lastEvent.current = Date.now();
          setStale(false);
          setConn("live");
          setAuthNote(null);
          return;
        }
        liveRef.current = false;
        setConn("disconnected");
        // A closed stream is usually an expired session, not a bad network.
        api
          .authStatus()
          .then((st) => {
            if (dead) return;
            setAuthNote(
              st.authed || st.auth_mode === "gateway"
                ? null
                : "Session expired. Sign in again, then reconnect",
            );
          })
          .catch(() => {
            if (!dead) setAuthNote("The panel could not reach the engine");
          });
      },
      {
        onPing: () => { lastEvent.current = Date.now(); setStale(false); },
        onGap: () => {
          // Replay was incomplete; reconcile with the persisted recent log.
          api.eventsRecent(CAP).then((rows) => {
            if (!dead) setEvents((prev) => mergeEvents(prev ?? [], rows));
          }).catch(() => { if (!dead) setStale(true); });
        },
      },
    );

    const watchdog = window.setInterval(() => {
      if (dead || !liveRef.current) return;
      if (Date.now() - lastEvent.current > STALL_MS) setStale(true);
    }, 5_000);

    return () => {
      dead = true;
      liveRef.current = false;
      close();
      window.clearInterval(watchdog);
    };
  }, [attempt]);

  useEffect(() => {
    if (!showLedger) return;
    let dead = false;
    // The store answers oldest→newest; the feed reads newest-first, so the
    // backlog is reversed exactly once, then merged with anything already here.
    api
      .eventsRecent(CAP)
      .then((rows) => {
        if (dead) return;
        setEvents((prev) => mergeEvents(prev ?? [], [...rows].reverse()));
      })
      .catch(() => {
        // Keep the live rows if the stream already delivered some.
        if (!dead) setEvents((prev) => prev ?? []);
      });

    return () => { dead = true; };
  }, [showLedger, attempt]);

  /** Let the held rows in, one commit each. Stops the moment the feed is
   *  held again (Pause, a menu opening): what is left stays in the queue and
   *  the next release carries on from there. */
  const release = useCallback(() => {
    window.clearTimeout(drainTimer.current);
    const step = () => {
      if (pausedRef.current || menuRef.current || queue.current.length === 0) return;
      const [next, ...rest] = queue.current;
      queue.current = rest;
      setEvents((prev) => mergeEvents(prev ?? [], [next]));
      if (rest.length > 0) {
        drainTimer.current = window.setTimeout(step, Math.min(DRAIN_STEP_MS, Math.round(DRAIN_MAX_MS / (rest.length + 1))));
      }
    };
    step();
  }, []);
  // a release in progress outlives a reconnect (it is only commits), not the view
  useEffect(() => () => window.clearTimeout(drainTimer.current), []);

  // A menu card owns the screen, so the ledger does not re-render under it:
  // text changing under a composited overlay is what leaves stale tiles on
  // the owner's phone, and every row used to re-render the whole view. Rows
  // that land meanwhile are held and let in when the last card is gone (the
  // card is a direct child of <body> from its opening to the end of its exit).
  useEffect(() => {
    const sync = () => {
      const open = menuOnScreen();
      if (open === menuRef.current) return;
      menuRef.current = open;
      if (open) return;
      if (pausedRef.current) setBuffered(queue.current.length);
      else release();
    };
    sync();
    const observer = new MutationObserver(sync);
    observer.observe(document.body, { childList: true });
    return () => observer.disconnect();
  }, [release]);

  function togglePause() {
    if (pausedRef.current) {
      pausedRef.current = false;
      setPaused(false);
      setBuffered(0);
      release();
      return;
    }
    pausedRef.current = true;
    setPaused(true);
    // a release stopped mid-way: what is left is held again, and counted
    setBuffered(queue.current.length);
  }

  function reconnect() {
    liveRef.current = false;
    setConn("connecting");
    setStale(false);
    setAuthNote(null);
    lastEvent.current = Date.now();
    setAttempt((a) => a + 1);
  }

  // the top bar's lamp reads the feed's state from here; read through a ref
  // so the report never re-binds
  const lamp = useRef(onLamp);
  useLayoutEffect(() => {
    lamp.current = onLamp;
  });
  useEffect(() => {
    lamp.current?.({ conn, paused, buffered, stale });
  }, [conn, paused, buffered, stale]);

  const merged = showLedger ? events ?? [] : [];
  // Filter after the merge, cap after the filter: an Errors view is never
  // handed a pre-sliced list that happens to contain no failures.
  const filtered = merged.filter(
    (e) =>
      (!providerFilter || e.provider === providerFilter) &&
      (!envFilter || e.key_name === envFilter) &&
      (!modelFilter || e.model === modelFilter) &&
      (!search ||
        e.model.toLowerCase().includes(search.toLowerCase()) ||
        (e.key_name ?? "").toLowerCase().includes(search.toLowerCase())),
  );
  const shown = (errorsOnly ? filtered.filter(isFailureOrCancel) : filtered).slice(0, CAP);
  const providersInFeed = [...new Set(merged.map((e) => e.provider).filter(Boolean))];
  const envsInFeed = [...new Set(merged.map((e) => e.key_name).filter(Boolean))].sort();
  const modelsInFeed = [...new Set(merged.map((e) => e.model).filter(Boolean))].sort();

  // The ledger makes room: when a request lands, the rows under it have moved
  // by the time React commits, and this slides each one from where it was to
  // where it is now (a flip), instead of the whole list jumping.
  //
  // Where a row was is its layout offset at the last commit (up the offset
  // chain, so in document terms), read under the scroll offset the last
  // frame was painted with; where it is now is its settled screen position
  // in this commit's layout, scroll anchoring included. The difference is
  // exactly what moved on screen, which is the only thing worth animating: anchored rows (an arrival above the
  // viewport) did not move and stay dead still, a row below an arrival in
  // view slid a row down, and a user's scroll in between is neither (audit
  // 2026-11-29: comparing screen positions alone misread that scroll as
  // movement, and the offset alone re-moved what anchoring had already kept
  // still whenever the feed had been scrolled since the last commit).
  // Only a top row never seen before counts as an arrival (also at the row
  // cap, where the count does not change); a slide still running is
  // continued from its residual offset, not restarted from a whole step back.
  // A hidden view has no layout and resets.
  const feedRef = useRef<HTMLDivElement>(null);
  const places = useRef(new Map<string, number>());
  const slides = useRef(new WeakMap<Element, Animation>());
  const lastTopKey = useRef<string | null>(null);
  useLayoutEffect(() => {
    const feed = feedRef.current;
    if (!feed) return;
    if (feed.offsetParent === null) {
      places.current.clear();
      lastTopKey.current = null;
      return;
    }
    // first, before any rectangle forces the layout: the offset the previous frame was painted with
    const scroll = scrollAtLastPaint();
    // the feed's own place in the document (offsetTop is relative to it, and
    // transforms and scrolling are not in an offset chain)
    let origin = 0;
    for (let up: HTMLElement | null = feed; up; up = up.offsetParent as HTMLElement | null) origin += up.offsetTop;
    const rows = [...feed.querySelectorAll<HTMLElement>("[data-key]")];
    const topKey = rows[0]?.dataset.key ?? null;
    const arrived = lastTopKey.current !== null && topKey !== null && topKey !== lastTopKey.current && !places.current.has(topKey);
    lastTopKey.current = topKey;
    if (arrived && !reducedMotion()) {
      const row = rows[0];
      if (row && row.classList.contains("ledger-row") && row.getBoundingClientRect().bottom > 0) {
        row.animate([{ opacity: 0, transform: "translateY(-10px)" }, { opacity: 1, transform: "none" }], {
          duration: 320, easing: SNAPPY,
        });
        row.dataset.fresh = "";
        window.setTimeout(() => { delete row.dataset.fresh; }, 1200);
      }
    }
    const next = new Map<string, number>();
    for (const row of rows) {
      const key = row.dataset.key!;
      const layout = row.offsetTop;
      const running = slides.current.get(row);
      const residual = running?.playState === "running" ? currentTranslateY(row) : 0;
      const prev = places.current.get(key);
      next.set(key, layout);
      if (!arrived || prev === undefined || reducedMotion() || !canAnimate(row)) continue;
      if (layout + origin - window.scrollY > window.innerHeight + 60) continue;
      const moved = prev + origin - scroll - (row.getBoundingClientRect().top - residual);
      if (Math.abs(moved) < 1) continue; // it did not move on screen (anchoring kept it still)
      running?.cancel();
      const a = row.animate([{ transform: `translateY(${moved + residual}px)` }, { transform: "none" }], {
        duration: 320,
        easing: SNAPPY,
      });
      slides.current.set(row, a);
    }
    places.current = next;
    scrollSettled();
  });

  // The feed's banner comes and goes in the flow; the status line and the
  // ledger under it follow (useFlowPresence).
  const banner = conn === "disconnected" ? "bad" : stale ? "warn" : null;
  const [noticeIn, setNoticeIn] = useState(false);
  // no banner (gone, or on its way out): the next arrival reports again
  if (banner === null && noticeIn) setNoticeIn(false);
  const noticeEntered = useCallback(() => setNoticeIn(true), []);
  const notice = useFlowPresence(showLedger && banner !== null, { onEntered: noticeEntered });

  if (!showLedger) return null;

  return (
    <div className="view">
      <h1 className="sr-only">Live</h1>
      {/* the controls: a 320px search, All | Errors, the pause, then the
          three filters. One row on a wide desk; on a phone the search has
          the first row, All | Errors and the pause the second, the filters
          a chip row of their own (see .live-controls). */}
      <div className="live-controls">
        <SearchField
          value={search}
          onChange={setSearch}
          placeholder="Search"
          ariaLabel="Search model or environment"
          className="live-search"
        />
        <Segmented
          ariaLabel="Status"
          options={[
            { value: "all", label: "All" },
            { value: "errors", label: "Errors" },
          ]}
          value={errorsOnly ? "errors" : "all"}
          onChange={(v) => setErrorsOnly(v === "errors")}
        />
        <button
          onClick={togglePause}
          aria-pressed={paused}
          aria-label={paused ? `Resume${buffered > 0 ? ` · ${buffered} held` : ""}` : "Pause"}
          title={paused ? (buffered > 0 ? `Resume · ${buffered} held` : "Resume") : "Pause"}
          className="btn btn-secondary btn-icon"
        >
          <Glyph name={paused ? "play" : "pause"} />
        </button>

        {/* the three filters after the pause, one anatomy each: a label and
            a chevron. The label is the noun (Providers, Environments, Models)
            until that filter is set, then the value on show. The row is one
            line at every width and fades its right edge when it scrolls. */}
        <div className="live-filters" ref={filtersFade}>
          <MenuButton
            ariaLabel="Provider"
            faceLabel={providerFilter ? providerLabel(providerFilter) : "Providers"}
            items={[{ value: "", label: "All providers" }, ...providersInFeed.map((p) => ({ value: p, label: providerLabel(p) }))]}
            value={providerFilter ?? ""}
            onChange={(v) => setProviderFilter(v === "" ? null : v)}
          />
          <MenuButton
            ariaLabel="Environment"
            faceLabel={envFilter ? displayKeyName(envFilter) : "Environments"}
            width={230}
            items={[
              { value: "", label: "All environments" },
              ...envsInFeed.filter((a): a is string => Boolean(a)).map((a) => ({ value: a, label: displayKeyName(a) })),
            ]}
            value={envFilter ?? ""}
            onChange={(v) => setEnvFilter(v === "" ? null : v)}
          />
          <MenuButton
            ariaLabel="Model"
            faceLabel={modelFilter ? modelFilter : "Models"}
            width={260}
            items={[
              { value: "", label: "All models" },
              ...modelsInFeed.filter((m): m is string => Boolean(m)).map((m) => ({ value: m, label: m })),
            ]}
            value={modelFilter ?? ""}
            onChange={(v) => setModelFilter(v === "" ? null : v)}
          />
        </div>
      </div>

      {/* the status line belongs with the log under it: close below the
          controls and close above the card */}
      <RecentLine events={merged} />

      {notice.mounted && (
        <FeedBanner
          setNode={notice.setNode}
          leaving={notice.leaving}
          entered={noticeIn}
          tone={banner ?? "bad"}
          text={
            conn === "disconnected"
              ? authNote ?? "The feed disconnected, the stream stopped"
              : stale
                ? "No events for 45s, the stream may be stalled"
                : ""
          }
          action={<ReconnectButton onClick={reconnect} />}
        />
      )}

      {events === null ? (
        <div className="stack--tight flex flex-col gap-2">
          {Array.from({ length: 8 }, (_, i) => (
            <Skeleton key={i} rows={1} />
          ))}
        </div>
      ) : shown.length === 0 ? (
        <div className="card">
          <Empty
            note={
              errorsOnly
                ? (() => {
                    const cancels = merged.filter((e) => e.error_kind === "cancel" || e.status === 499).length;
                    return cancels > 0
                      ? `No server errors · ${fmtInt(cancels)} client cancels in the log`
                      : "No server errors in the log";
                  })()
                : "No traffic yet. The feed fills as requests arrive"
            }
          />
        </div>
      ) : (
        <div ref={feedRef} className="card list-cq" aria-live="polite" aria-relevant="additions">
          <div className="feed-grid feed-cols ledger-head" role="row">
            <span role="columnheader">Time</span>
            <span role="columnheader" className="min-w-0 text-left">Model</span>
            <span role="columnheader" className="min-w-0 text-left">Environment</span>
            <span role="columnheader" className="feed-num">Tokens</span>
            <span role="columnheader" className="feed-num">TTFT</span>
            <span role="columnheader" className="feed-num">Latency</span>
            <span role="columnheader" className="feed-status">Status</span>
          </div>
          {shown.slice(0, rowLimit).map((e, i) => {
            const prev = shown[i - 1];
            const sep =
              prev && Math.floor(eventMs(prev) / 300_000) !== Math.floor(eventMs(e) / 300_000)
                ? rowClock(e).slice(0, 5)
                : null;
            return (
              // Fragment: the sep and the row must be DIRECT children of the
              // feed so the hairline rule and row padding stay uniform — a
              // wrapper div here is what produced the phantom gaps.
              <Fragment key={eventKey(e)}>
                {sep && (
                  <div role="presentation" className="row ledger-sep" data-key={`sep:${eventKey(e)}`}>
                    <span>{sep}</span>
                  </div>
                )}
                <TowerRow e={e} />
              </Fragment>
            );
          })}
          {shown.length > rowLimit && (
            <button onClick={() => setRowLimit((n) => n + 50)} className="link-btn">
              Show 50 more of <MotionNumber value={shown.length} format={wholeNumber} />
            </button>
          )}
        </div>
      )}
    </div>
  );
}

/** One line of the feed's state when something is wrong: why, and the way
 *  out. It rises in and, on leaving, is pinned where it stood while it fades
 *  (useFlowPresence in lib/motion.ts); its place is decided by the caller. */
function FeedBanner({
  setNode,
  tone,
  text,
  leaving,
  entered,
  action,
}: {
  setNode: (node: HTMLDivElement | null) => void;
  tone: "bad" | "warn";
  text: string;
  /** On its way out: it keeps its last words and its height (the button
   *  stays drawn; the whole banner is inert, so it takes no taps). */
  leaving: boolean;
  /** The entrance is over (a banner that turned around on its way out
   *  arrives a second time). */
  entered: boolean;
  action: ReactNode;
}) {
  // Its words never change under a fade: text that changes in the frame an
  // opacity animation crosses shows old and new doubled on the owner's
  // phone. The stream closing is told at once, and the engine's answer as to
  // why (an expired session, no route) lands a moment later, while the
  // banner is still arriving: that swap waits for the entrance.
  const [words, setWords] = useState(text);
  if (entered && !leaving && text !== words) setWords(text);
  const [kind, setKind] = useState(tone);
  if (!leaving && tone !== kind) setKind(tone);
  return (
    <div ref={setNode} className={`banner banner--${kind} mb-3 mt-3`} role="status" data-leaving={leaving ? "" : undefined}>
      <Glyph name="alert" />
      <span className="flex-1 min-w-0">{words}</span>
      {action}
    </div>
  );
}

/** Failures and client cancels in the last five minutes. Its clock is a
 *  state that moves twice a minute, never a `Date.now()` read in a render:
 *  the line used to be recomputed from the clock on every row (and every
 *  keystroke), so its output depended on the time of day without anything
 *  subscribing to it. Events still reach it the moment they land, since a
 *  new failure is news; only the window's edge waits for the next tick. */
const RecentLine = memo(function RecentLine({ events }: { events: readonly RequestEvent[] }) {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = window.setInterval(() => {
      // a menu owns the screen: its beat can wait for the next one
      if (menuOnScreen()) return;
      setNow(Date.now());
    }, RECENT_TICK_MS);
    return () => window.clearInterval(id);
  }, []);
  let err = 0;
  let cancels = 0;
  // newest first: the first row outside the window ends it
  for (const e of events) {
    if (now - eventMs(e) >= RECENT_MS) break;
    if (isFailure(e)) err++;
    else if (isCancel(e)) cancels++;
  }
  return (
    <p
      className="text-footnote tnum mt-2"
      title="Failures and client cancels in the last five minutes"
      style={{ color: err + cancels > 0 ? "var(--color-warn)" : "var(--color-ink-3)" }}
    >
      <MotionNumber value={cancels} format={wholeNumber} /> cancels · <MotionNumber value={err} format={wholeNumber} /> {err === 1 ? "error" : "errors"} in the last 5 min
    </p>
  );
});

function ReconnectButton({ onClick }: { onClick: () => void }) {
  return (
    <button onClick={onClick} className="btn btn-secondary btn-sm">
      <Glyph name="retry" />
      Reconnect
    </button>
  );
}

/** The status pill's class of answer: a 2xx is quiet, a 4xx is worth a look,
 *  a 5xx (or any failure that is not a client cancel) is a fault, and a
 *  client cancel is muted: the client walked away, the pool did not fail. */
function pillTone(e: RequestEvent): "ok" | "warn" | "bad" | "mute" {
  if (e.status === 499 || e.error_kind === "cancel") return "mute";
  if (e.status >= 500) return "bad";
  if (e.status >= 400) return "warn";
  // a failure without a failing status (a stream that broke on a 200)
  if (e.error_kind) return "bad";
  return "ok";
}

/** One request: a single ledger line when the card is wide, two lines when
 *  it is not. The model is called by its tail code after its provider's dot
 *  (by its whole name on a phone's first line); the key it came in on is
 *  named. A plain answer (a 2xx) is plain text; anything else is a pill. */
const TowerRow = memo(function TowerRow({ e }: { e: RequestEvent }) {
  const bad = isFailure(e);
  const cancelled = e.error_kind === "cancel" || e.status === 499;
  const tokens = e.total_tokens || e.input_tokens + e.output_tokens;
  const tokenText = tokens > 0 ? fmtCompact(tokens) : "—";
  const ttft = e.stream && e.ttft_ms > 0 ? fmtMs(e.ttft_ms) : "—";
  const slow = e.latency_ms > 30_000;
  const provider = providerLabel(e.provider);
  const kind = e.error_kind || "";
  const statusText = kind && kind !== "cancel" ? `${e.status} ${kind}` : String(e.status);
  const tone = pillTone(e);
  const mark = useRef<HTMLDivElement>(null);
  const previous = useRef(statusText);
  useLayoutEffect(() => {
    const changed = previous.current !== statusText;
    previous.current = statusText;
    if (!changed || reducedMotion()) return;
    mark.current?.querySelectorAll(".feed-status").forEach((el) => {
      if (!el.getClientRects().length) return;
      const from = getComputedStyle(el).transform;
      el.getAnimations().forEach((animation) => animation.cancel());
      el.animate([{ transform: from }, { transform: "scale(1.08)", offset: 0.38 }, { transform: "none" }], {
        duration: 220, easing: SNAPPY,
      });
    });
  }, [statusText]);
  // a bordered "200" on every row was noise: only what wants a look is a pill
  const status =
    tone === "ok" ? (
      <span className="ledger-status">{statusText}</span>
    ) : (
      <span className={`pill pill--${tone}`}>{statusText}</span>
    );
  const dot = <Dot color={providerColor(e.provider)} />;
  const env = displayKeyName(e.key_name);
  const latency = (
    <span style={{ color: slow ? "var(--color-warn)" : undefined }}>{fmtMs(e.latency_ms)}</span>
  );

  return (
    <div
      ref={mark}
      className="row ledger-row"
      data-key={eventKey(e)}
      title={bad || cancelled ? e.error : undefined}
    >
      {/* wide: the ledger line */}
      <div role="row" className="feed-grid feed-cols w-full text-footnote tnum">
        <span role="cell" className="feed-time">{rowClock(e)}</span>
        <span role="cell" className="feed-model min-w-0 flex items-center gap-2">
          {dot}
          <TailCode>
            <span className="text-ink">{tailCode(e.model)}</span>
          </TailCode>
          <span className="text-ink-2 min-w-0" title={e.model}>
            {e.model}
          </span>
          <span className="sr-only">{provider}</span>
        </span>
        {/* a name is never cut: it wraps inside its column (40px rows hold
            every name the feed carries) */}
        <span role="cell" className="feed-env min-w-0 text-ink-2" title={env}>
          {env}
        </span>
        <span role="cell" className="feed-num text-ink-2">{tokenText}</span>
        <span role="cell" className="feed-num text-ink-3">{ttft}</span>
        <span role="cell" className="feed-num text-ink-2">{latency}</span>
        <span role="cell" className="feed-status">{status}</span>
      </div>

      {/* narrow: two lines — the time, the dot, the model and its status;
          then the tail code, the environment and the figures */}
      <div className="feed-compact w-full">
        <div className="feed-line">
          <span className="feed-time">{rowClock(e)}</span>
          {dot}
          <span className="feed-model" title={e.model}>
            {e.model}
            <span className="sr-only">{provider}</span>
          </span>
          <span className="feed-status">{status}</span>
        </div>
        <div className="feed-meta">
          <TailCode>{tailCode(e.model)}</TailCode>
          <span title={env}>{env}</span>
          <span>{tokenText} tok</span>
          <span>TTFT {ttft}</span>
          <span>{latency}</span>
        </div>
      </div>
    </div>
  );
});
