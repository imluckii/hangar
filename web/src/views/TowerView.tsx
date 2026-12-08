import { Fragment, memo, useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { MotionNumber, wholeNumber } from "../components/MotionNumber";
import { api } from "../api/client";
import type { Account } from "../api/types";
import { fmtClock, fmtCompact, fmtInt, fmtMs } from "../lib/format";
import { providerColor, providerLabel, tailCode } from "../lib/palette";
import { Empty, Glyph, MenuButton, SearchField, Segmented, Skeleton, TailCode } from "../components/ui";
import { displayAccountName, displayKeyName } from "../lib/identity";
import { useScrollFade } from "../useScrollFade";
import { useOverlayInterval } from "../charts/overlay";
import { EASE_OUT, BASE_MS, DATA_MS, canAnimate, currentTranslateY, reducedMotion, scrollAtLastPaint, scrollSettled, useFlowPresence } from "../lib/motion";
import type { FeedLamp } from "../App";
import {
  FEED_START,
  attemptsOf,
  eventClock,
  eventId,
  eventKey,
  eventMs,
  failureClass,
  failureReason,
  firstTokenMs,
  isCancel,
  isFailure,
  isFailureOrCancel,
  mergeEvents,
  nextConn,
  openLiveStream,
  pillTone,
  reportedTokens,
  retriesOf,
  statusWord,
  type FeedConn,
  type FeedSignal,
  type LiveEvent,
} from "../lib/live-events";

/** Rows the feed keeps. */
const CAP = 150;
/** A connected feed that says nothing for this long is probably stalled. */
const STALL_MS = 45_000;
/** A stream the browser is still reconnecting is a blip for this long
 *  before the feed says it is reconnecting (LOG-10). */
const RECONNECT_GRACE_MS = 2_000;
/** Held rows go back in one commit each, this far apart: every row lands as
 *  its own arrival and the rows under it take their own step. */
const DRAIN_STEP_MS = 60;
/** ...but a long pause does not trickle for seconds: whatever is held is in
 *  within this, the step shrinking as the queue grows. */
const DRAIN_MAX_MS = 1000;

/** A menu card is on screen (a portal on <body>, kept through its exit). */
const menuOnScreen = () => document.querySelector(".menu-card") !== null;

/** The engine's request ID, as the logging contract spells it. */
const REQUEST_ID = /^req_[0-9a-f]{32}$/;

/**
 * The tower: every request the pool served, live. `onLamp` is handed the
 * feed's state for the top bar's lamp; the stream itself is owned here.
 */
export default function TowerView({ onLamp, showLedger = true, active = true }: {
  onLamp?: (lamp: FeedLamp) => void;
  showLedger?: boolean;
  /** False while another view is shown: the view stays mounted, but its
   *  status line must not announce the feed under a different page. */
  active?: boolean;
}) {
  const [events, setEvents] = useState<LiveEvent[] | null>(null);
  /** The connection, as the stream's signals make it (lib/live-events.ts). */
  const [conn, setConn] = useState<FeedConn>(FEED_START);
  /** A reconnecting stream that has been down past its grace. */
  const [graceOver, setGraceOver] = useState(false);
  const [stale, setStale] = useState(false);
  /** What the one auth probe of this outage found: the session stands
   *  (true), is gone (false), or could not be read (null). */
  const [authed, setAuthed] = useState<boolean | null>(null);
  const [errorsOnly, setErrorsOnly] = useState(false);
  const [paused, setPaused] = useState(false);
  const [buffered, setBuffered] = useState(0);
  /** The feed renders a window; older rows load on demand. */
  const [rowLimit, setRowLimit] = useState(50);
  const [providerFilter, setProviderFilter] = useState<string | null>(null);
  /** The environment is the key a request came in on. */
  const [envFilter, setEnvFilter] = useState<string | null>(null);
  const [modelFilter, setModelFilter] = useState<string | null>(null);
  /** The account that served (or last tried) a request. */
  const [accountFilter, setAccountFilter] = useState<string | null>(null);
  /** Rows whose failure details are open. */
  const [openRows, setOpenRows] = useState<ReadonlySet<string>>(() => new Set());
  /** The pool's accounts, for an account's name and its filter. */
  const [accounts, setAccounts] = useState<Account[] | null>(null);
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
  const queue = useRef<LiveEvent[]>([]);
  const drainTimer = useRef(0);
  const lastEvent = useRef(0);
  /** The auth probe this outage has run (see FeedConn.probe). */
  const probed = useRef(0);

  useEffect(() => {
    let dead = false;
    lastEvent.current = Date.now();

    const signal = (s: FeedSignal) => {
      if (dead) return;
      liveRef.current = s !== "retry" && s !== "closed" && s !== "reset";
      setConn((c) => nextConn(c, s));
    };

    const close = openLiveStream({
      onSignal: signal,
      onEvent: (e) => {
        if (dead) return;
        lastEvent.current = Date.now();
        setStale(false);
        signal("event");
        if (pausedRef.current || menuRef.current) {
          queue.current = [...queue.current, e].slice(-CAP);
          // a paused feed counts its held rows on the head; a menu owns the
          // screen, so that count waits for it to close
          if (pausedRef.current && !menuRef.current) setBuffered(queue.current.length);
          return;
        }
        setEvents((prev) => mergeEvents(prev ?? [], [e], CAP));
      },
      onGap: () => {
        // Replay was incomplete (a slow consumer, a server restart): reconcile with the persisted recent log.
        api.eventsRecent(CAP).then((rows) => {
          if (!dead) setEvents((prev) => mergeEvents(prev ?? [], rows as LiveEvent[], CAP));
        }).catch(() => { if (!dead) setStale(true); });
      },
    });
    signal("reset");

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

  // A stream the browser is reconnecting on its own is not news yet: it
  // is news once it has lasted two seconds.
  useEffect(() => {
    if (conn.phase !== "retrying") return;
    const timer = window.setTimeout(() => setGraceOver(true), RECONNECT_GRACE_MS);
    return () => window.clearTimeout(timer);
  }, [conn.phase]);
  if (conn.phase !== "retrying" && graceOver) setGraceOver(false);

  // The one auth probe of an outage (at closed, or the third retry with no
  // recovery): a closed stream is usually an expired session, and the
  // banner says which it was.
  useEffect(() => {
    if (conn.probe === probed.current) return;
    probed.current = conn.probe;
    let dead = false;
    api
      .authStatus()
      .then((st) => {
        if (!dead) setAuthed(st.authed || st.auth_mode === "gateway");
      })
      .catch(() => {
        if (!dead) setAuthed(null);
      });
    return () => {
      dead = true;
    };
  }, [conn.probe]);

  useEffect(() => {
    if (!showLedger) return;
    let dead = false;
    // The store answers oldest→newest; the feed reads newest-first, so the
    // backlog is reversed exactly once, then merged with anything already here.
    api
      .eventsRecent(CAP)
      .then((rows) => {
        if (dead) return;
        setEvents((prev) => mergeEvents(prev ?? [], [...rows].reverse() as LiveEvent[], CAP));
      })
      .catch(() => {
        // Keep the live rows if the stream already delivered some.
        if (!dead) setEvents((prev) => prev ?? []);
      });
    return () => { dead = true; };
  }, [showLedger, attempt]);

  // An account's name comes from the pool's account list (its label, or
  // its provider's name); the feed never prints an account's internal id.
  const loadAccounts = useCallback(
    () =>
      api
        .accounts()
        .then((r) => setAccounts(r.accounts))
        .catch(() => {
          /* the rows fall back to each account's provider name */
        }),
    [],
  );
  useEffect(() => {
    if (!showLedger) return;
    void loadAccounts();
  }, [showLedger, attempt, loadAccounts]);
  useOverlayInterval(() => {
    if (showLedger) void loadAccounts();
  }, 60_000);

  /** Let the held rows in, one commit each. Stops the moment the feed is
   *  held again (Pause, a menu opening): what is left stays in the queue and
   *  the next release carries on from there. */
  const release = useCallback(() => {
    window.clearTimeout(drainTimer.current);
    const step = () => {
      if (pausedRef.current || menuRef.current || queue.current.length === 0) return;
      const [next, ...rest] = queue.current;
      queue.current = rest;
      setEvents((prev) => mergeEvents(prev ?? [], [next], CAP));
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
    setConn(FEED_START);
    setGraceOver(false);
    setStale(false);
    setAuthed(null);
    lastEvent.current = Date.now();
    setAttempt((a) => a + 1);
  }

  // the top bar's lamp reads the feed's state from here; read through a ref
  // so the report never re-binds
  const lamp = useRef(onLamp);
  useLayoutEffect(() => {
    lamp.current = onLamp;
  });
  // Within its grace a reconnecting stream is not the lamp's news: the
  // lamp says "connecting" once the feed says "Reconnecting".
  const lampConn = conn.phase === "live" || (conn.phase === "retrying" && !graceOver)
    ? "live"
    : conn.phase === "closed"
      ? "disconnected"
      : "connecting";
  useEffect(() => {
    lamp.current?.({ conn: lampConn, paused, buffered, stale });
  }, [lampConn, paused, buffered, stale]);

  const merged = showLedger ? events ?? [] : [];
  const accountById = new Map((accounts ?? []).map((a) => [a.id, a]));
  /** An account as the feed names it: its label, else its provider's name;
   *  never its internal id (the ids carry people's names). */
  const accountLabel = (id: string | undefined, provider?: string): string => {
    if (!id) return "";
    const own = accountById.get(id);
    return displayAccountName(own?.label, own?.provider ?? provider);
  };
  // Filter after the merge, cap after the filter: an Errors view is never
  // handed a pre-sliced list that happens to contain no failures.
  const filtered = merged.filter(
    (e) =>
      (!providerFilter || e.provider === providerFilter) &&
      (!envFilter || e.key_name === envFilter) &&
      (!modelFilter || e.model === modelFilter) &&
      (!accountFilter || e.account_id === accountFilter) &&
      (!search ||
        e.model.toLowerCase().includes(search.toLowerCase()) ||
        (e.key_name ?? "").toLowerCase().includes(search.toLowerCase()) ||
        accountLabel(e.account_id, e.provider).toLowerCase().includes(search.toLowerCase())),
  );
  const shown = (errorsOnly ? filtered.filter(isFailureOrCancel) : filtered).slice(0, CAP);
  const providersInFeed = [...new Set(merged.map((e) => e.provider).filter(Boolean))];
  const envsInFeed = [...new Set(merged.map((e) => e.key_name).filter(Boolean))].sort();
  const modelsInFeed = [...new Set(merged.map((e) => e.model).filter(Boolean))].sort();
  const accountsInFeed = [...new Set(merged.map((e) => e.account_id).filter(Boolean))]
    .sort((a, b) => accountLabel(a).localeCompare(accountLabel(b)) || a.localeCompare(b));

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
          duration: DATA_MS, easing: EASE_OUT,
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
        duration: DATA_MS,
        easing: EASE_OUT,
      });
      slides.current.set(row, a);
    }
    places.current = next;
    scrollSettled();
  });

  const toggleRow = useCallback((key: string) => {
    setOpenRows((prev) => {
      const next = new Set(prev);
      if (next.has(key)) next.delete(key);
      else next.add(key);
      return next;
    });
  }, []);

  // The feed's banner comes and goes in the flow; the status line and the
  // ledger under it follow (useFlowPresence).
  const retrying = conn.phase === "retrying" && graceOver;
  const banner = conn.phase === "closed" ? "bad" : retrying || stale ? "warn" : null;
  const [noticeIn, setNoticeIn] = useState(false);
  // no banner (gone, or on its way out): the next arrival reports again
  if (banner === null && noticeIn) setNoticeIn(false);
  const noticeEntered = useCallback(() => setNoticeIn(true), []);
  const notice = useFlowPresence(showLedger && banner !== null, { onEntered: noticeEntered });

  // One polite status for the feed (BOTH-06): the ledger itself is quiet,
  // and this one line changes only when the connection does.
  const announce = paused
    ? `Feed paused${buffered > 0 ? `, ${fmtInt(buffered)} rows held` : ""}.`
    : conn.phase === "closed"
      ? authed === false
        ? "Live feed disconnected. The session expired."
        : "Live feed disconnected."
      : retrying
        ? "Live feed reconnecting."
        : stale
          ? "No events for 45 seconds, the feed may be stalled."
          : conn.phase === "live"
            ? "Live feed connected."
            : "Live feed connecting.";
  const status = active
    ? <p role="status" className="sr-only" data-feed-status>{announce}</p>
    : null;

  if (!showLedger) return status;

  return (
    <div className="view">
      <h1 className="sr-only">Live</h1>
      {status}
      {/* the controls: a 320px search, All | Errors, the pause, then the
          four filters. One row on a wide desk; on a phone the search has
          the first row, All | Errors and the pause the second, the filters
          a chip row of their own (see .live-controls). */}
      <div className="live-controls">
        <SearchField
          value={search}
          onChange={setSearch}
          placeholder="Search"
          ariaLabel="Search model, environment or account"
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

        {/* the four filters after the pause, one anatomy each: a label and
            a chevron. The label is the noun (Providers, Environments,
            Accounts, Models) until that filter is set, then the value on
            show. The row is one line at every width and fades its right
            edge when it scrolls. */}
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
            ariaLabel="Account"
            faceLabel={accountFilter ? accountLabel(accountFilter) : "Accounts"}
            width={230}
            items={[
              { value: "", label: "All accounts" },
              ...accountsInFeed.filter((a): a is string => Boolean(a)).map((a) => ({ value: a, label: accountLabel(a) })),
            ]}
            value={accountFilter ?? ""}
            onChange={(v) => setAccountFilter(v === "" ? null : v)}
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
            conn.phase === "closed"
              ? authed === false
                ? "Session expired. Sign in again, then reconnect"
                : authed === null
                  ? "The feed disconnected, and the panel could not reach the engine"
                  : "The feed disconnected, the stream stopped"
              : retrying
                ? "Reconnecting to the live feed"
                : stale
                  ? "No events for 45s, the stream may be stalled"
                  : ""
          }
          action={
            <>
              {conn.phase === "closed" && authed === false && (
                <button type="button" className="btn btn-secondary btn-sm" onClick={() => window.location.reload()}>
                  Sign in
                </button>
              )}
              <ReconnectButton onClick={reconnect} />
            </>
          }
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
                    const cancels = merged.filter((e) => isCancel(e)).length;
                    return cancels > 0
                      ? `No server errors · ${fmtInt(cancels)} client cancels in the log`
                      : "No server errors in the log";
                  })()
                : "No traffic yet. The feed fills as requests arrive"
            }
          />
        </div>
      ) : (
        <div ref={feedRef} className="card list-cq ledger">
          <div className="feed-grid feed-cols ledger-head" role="row">
            <span role="columnheader">Time</span>
            <span role="columnheader" className="min-w-0 text-left">Model</span>
            <span role="columnheader" className="min-w-0 text-left">Environment</span>
            <span role="columnheader" className="min-w-0 text-left">Account</span>
            <span role="columnheader" className="feed-num">Tokens</span>
            <span role="columnheader" className="feed-num">Time to first token</span>
            <span role="columnheader" className="feed-num">Response time</span>
            <span role="columnheader" className="feed-status">Status</span>
            <span role="columnheader" className="feed-more-head">Details</span>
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
                <TowerRow
                  e={e}
                  account={accountLabel(e.account_id, e.provider)}
                  open={openRows.has(eventKey(e))}
                  onToggle={() => toggleRow(eventKey(e))}
                />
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
 *  (useFlowPresence in lib/motion.ts); its place is decided by the caller.
 *  It is not itself a live region: the view's one status line (above) is
 *  what a screen reader hears. */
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
    <div ref={setNode} className={`banner banner--${kind} mb-3 mt-3`} data-leaving={leaving ? "" : undefined}>
      <Glyph name="alert" />
      <span className="flex-1 min-w-0">{words}</span>
      {action}
    </div>
  );
}

/** Failures and client cancels among the rows the feed has loaded. The
 *  label says exactly that (LOG-21): the feed keeps 150 rows, which at a
 *  busy hour is less than five minutes, so "the last 5 min" undercounted.
 *  Its clock is a state that moves twice a minute, never a `Date.now()` read
 *  in a render: the line used to be recomputed from the clock on every row
 *  (and every keystroke), so its output depended on the time of day without
 *  anything subscribing to it. Events still reach it the moment they land,
 *  since a new failure is news. */
const RecentLine = memo(function RecentLine({ events }: { events: readonly LiveEvent[] }) {
  if (events.length === 0) return null;
  let err = 0;
  let cancels = 0;
  for (const e of events) {
    if (isFailure(e)) err++;
    else if (isCancel(e)) cancels++;
  }
  const loaded = `${fmtInt(events.length)} loaded ${events.length === 1 ? "row" : "rows"}`;
  const text = err + cancels === 0
    ? `No errors or cancels in ${loaded}`
    : [
        err > 0 ? `${fmtInt(err)} ${err === 1 ? "error" : "errors"}` : "",
        cancels > 0 ? `${fmtInt(cancels)} ${cancels === 1 ? "cancel" : "cancels"}` : "",
      ].filter(Boolean).join(" · ") + ` in ${loaded}`;
  return (
    <p
      className="text-footnote tnum mt-2"
      title="Errors and client cancels among the rows this feed has loaded (it keeps the latest 150)"
      style={{ color: err + cancels > 0 ? "var(--color-warn)" : "var(--color-ink-3)" }}
    >
      {text}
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

/** The feed's stamp in the browser's timezone. */
function rowClock(e: LiveEvent): string {
  const d = new Date(eventClock(e));
  return Number.isNaN(d.getTime()) ? "—" : fmtClock(d);
}

/** One request: a single ledger line when the card is wide, three lines when
 *  it is not. The model is called by its tail code after its provider's dot
 *  (by its whole name on a phone's first line); the account that served it
 *  and the key it came in on are named. A plain answer (a 2xx) is plain
 *  text; anything else is a pill, and a request that did not answer cleanly
 *  has its details behind a real button. */
const TowerRow = memo(function TowerRow({ e, account, open, onToggle }: {
  e: LiveEvent;
  /** The account as the feed names it ("" when the request reached none). */
  account: string;
  open: boolean;
  onToggle: () => void;
}) {
  const detail = isFailureOrCancel(e);
  const tokens = reportedTokens(e);
  const ttft = firstTokenMs(e);
  const retries = retriesOf(e);
  const slow = e.latency_ms > 30_000;
  const provider = providerLabel(e.provider);
  const statusText = (() => {
    const word = statusWord(e);
    return word ? `${e.status} ${word}` : String(e.status);
  })();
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
        duration: BASE_MS, easing: EASE_OUT,
      });
    });
  }, [statusText]);
  // a bordered "200" on every row was noise: only what wants a look is a pill
  const status = tone === "ok" ? (
    <span className="ledger-status">{statusText}</span>
  ) : (
    <span className={`pill pill--${tone}`}>{statusText}</span>
  );
  const env = displayKeyName(e.key_name);
  const latency = (
    <span style={{ color: slow ? "var(--color-warn)" : undefined }}>{fmtMs(e.latency_ms)}</span>
  );
  const tokenText = tokens === null ? (e.usage_state === "unknown" ? "Not reported" : "—") : fmtCompact(tokens);
  const ttftText = ttft === null ? "—" : fmtMs(ttft);
  const retryTag = retries ? (
    <span className="ledger-retries">
      <span aria-hidden="true">×{retries}</span>
      <span className="sr-only">{retries} attempts</span>
    </span>
  ) : null;
  const panelId = useId();
  /** The detail's two buttons, one per idiom: only the one on screen can take the focus back. */
  const wideButton = useRef<HTMLButtonElement>(null);
  const textButton = useRef<HTMLButtonElement>(null);
  const moreProps = {
    "aria-expanded": open,
    "aria-controls": panelId,
  };
  /** Escape in the open details closes them and leaves the focus on the button that opened them. */
  const closeFromDetail = () => {
    onToggle();
    const onScreen = [textButton.current, wideButton.current].find((el) => el && el.getClientRects().length > 0);
    onScreen?.focus({ preventScroll: true });
  };

  return (
    <div
      ref={mark}
      className={`row ledger-row${open ? " ledger-row--open" : ""}`}
      data-key={eventKey(e)}
      // the strip's leading edge is its provider's mark
      style={{ "--edge": providerColor(e.provider) } as CSSProperties}
      // Escape closes open details from anywhere in the row: its button is
      // outside the details, and a reader who opened them by Enter is on it
      onKeyDown={open ? (ev) => {
        if (ev.key !== "Escape") return;
        ev.stopPropagation();
        closeFromDetail();
      } : undefined}
    >
      {/* wide: the ledger line */}
      <div role="row" className="feed-grid feed-cols w-full text-footnote tnum">
        <span role="cell" className="feed-time">{rowClock(e)}</span>
        <span role="cell" className="feed-model min-w-0 flex items-center gap-2">
          <TailCode>
            <span className="text-ink">{tailCode(e.model)}</span>
          </TailCode>
          <span className="text-ink-2 min-w-0" title={e.model}>
            {e.model}
          </span>
          <span className="sr-only">{provider}</span>
        </span>
        {/* a name is never cut: it wraps inside its column */}
        <span role="cell" className="feed-env min-w-0 text-ink-2" title={env}>
          {env}
        </span>
        <span role="cell" className="feed-account min-w-0 text-ink-2" title={account || undefined}>
          {account}
        </span>
        <span role="cell" className="feed-num text-ink-2">{tokenText}</span>
        <span role="cell" className="feed-num text-ink-3">{ttftText}</span>
        <span role="cell" className="feed-num text-ink-2">{latency}</span>
        <span role="cell" className="feed-status">
          {status}
          {retryTag}
        </span>
        <span role="cell" className="feed-more">
          {detail && (
            <button
              ref={wideButton}
              type="button"
              className="ledger-more ledger-more--icon"
              aria-label={open ? "Hide failure details" : "Show failure details"}
              onClick={onToggle}
              {...moreProps}
            >
              <Glyph name="chevron" />
            </button>
          )}
        </span>
      </div>

      {/* narrow: three lines — the time, the dot, the model and its status;
          then the environment, the account and the tokens; then the two
          timings, each under its own name */}
      <div className="feed-compact w-full">
        <div className="feed-line">
          <span className="feed-time">{rowClock(e)}</span>
          <span className="feed-model" title={e.model}>
            {e.model}
            <span className="sr-only">{provider}</span>
          </span>
          <span className="feed-status">
            {status}
            {retryTag}
          </span>
        </div>
        <div className="feed-meta">
          {env && <span title={env}>{env}</span>}
          {account && <span>{account}</span>}
          <span>{tokens === null ? tokenText.toLowerCase() : `${tokenText} tok`}</span>
          <span>time to first token {ttftText}</span>
          <span>response time {latency}</span>
        </div>
        {detail && (
          <button
            ref={textButton}
            type="button"
            className="ledger-more ledger-more--text"
            aria-label={open ? "Hide failure details" : "Show failure details"}
            onClick={onToggle}
            {...moreProps}
          >
            <Glyph name="chevron" />
            {open ? "Hide failure details" : "Show failure details"}
          </button>
        )}
      </div>

      {/* the failure's details, under either idiom: the fixed reason, what
          the request was, and its ID to copy into a journal search */}
      {detail && open && (
        <div
          id={panelId}
          className="ledger-detail"
        >
          <FailureFacts e={e} account={account} env={env} />
        </div>
      )}
    </div>
  );
});

/** Why a request did not answer cleanly, and what it was: fixed words only.
 *  The upstream's own error text never reaches this block. */
function FailureFacts({ e, account, env }: { e: LiveEvent; account: string; env: string }) {
  const reason = failureReason(e) ?? "Failure details unavailable";
  const tone = isCancel(e) ? "mute" : pillTone(e) === "bad" ? "bad" : "warn";
  const attempts = attemptsOf(e);
  const tokens = reportedTokens(e);
  const requestId = typeof e.request_id === "string" && REQUEST_ID.test(e.request_id) ? e.request_id : null;
  const stored = eventId(e);
  const ttft = firstTokenMs(e);
  return (
    <div className={`ledger-facts ledger-facts--${tone}`}>
      <p className="ledger-reason">
        {!isCancel(e) && <Glyph name="alert" />}
        <span>{reason}</span>
      </p>
      <dl className="ledger-facts-list">
        <dt>Status</dt>
        <dd>{failureClass(e)}</dd>
        {attempts !== null && (
          <>
            <dt>Attempts</dt>
            <dd>{attempts === 0 ? "None, refused before an account ran it" : `${fmtInt(attempts)} ${attempts === 1 ? "attempt" : "attempts"}`}</dd>
          </>
        )}
        {account && (
          <>
            <dt>Account</dt>
            <dd>{account}</dd>
          </>
        )}
        {env && (
          <>
            <dt>Environment</dt>
            <dd>{env}</dd>
          </>
        )}
        <dt>Route</dt>
        <dd>{e.face || "—"}{e.stream ? ", streamed" : ""}{ttft !== null ? `, first token ${fmtMs(ttft)}` : ""}</dd>
        {e.usage_state !== "not_applicable" && (
          <>
            <dt>Tokens</dt>
            <dd>{tokens === null ? (e.usage_state === "unknown" ? "Not reported by the provider" : "None recorded") : `${fmtInt(tokens)} tokens`}</dd>
          </>
        )}
        {requestId && (
          <>
            <dt>Request ID</dt>
            <dd><CopyId id={requestId} /></dd>
          </>
        )}
        {stored && (
          <>
            <dt>Stored as</dt>
            <dd><code className="ledger-id-text">{stored}</code></dd>
          </>
        )}
      </dl>
    </div>
  );
}

/** A request ID with the one action it is for: copied, to paste into a
 *  journal search. Where the page has no clipboard (a plain-http LAN
 *  address), the ID is selected for the system's own copy instead. */
function CopyId({ id }: { id: string }) {
  const [done, setDone] = useState<"copied" | "selected" | null>(null);
  const code = useRef<HTMLElement>(null);
  const timer = useRef(0);
  useEffect(() => () => window.clearTimeout(timer.current), []);
  const copy = async () => {
    let copied = false;
    try {
      await navigator.clipboard.writeText(id);
      copied = true;
    } catch {
      /* selected below */
    }
    if (!copied && code.current) {
      const range = document.createRange();
      range.selectNodeContents(code.current);
      const selection = window.getSelection();
      selection?.removeAllRanges();
      selection?.addRange(range);
    }
    setDone(copied ? "copied" : "selected");
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setDone(null), 1600);
  };
  return (
    <span className="ledger-id">
      <code ref={code} className="ledger-id-text">{id}</code>
      <button type="button" className="ledger-copy" aria-label="Copy request ID" onClick={() => void copy()}>
        <Glyph name="copy" />
        {done === "copied" ? "Copied" : done === "selected" ? "Selected" : "Copy"}
      </button>
    </span>
  );
}
