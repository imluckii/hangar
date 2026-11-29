import { Fragment, memo, useCallback, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { api } from "../api/client";
import type { RequestEvent } from "../api/types";
import { fmtClock, fmtCompact, fmtInt, fmtMs } from "../lib/format";
import { providerColor, providerLabel, tailCode } from "../lib/palette";
import { Empty, Glyph, MenuButton, ProviderIcon, SearchField, Segmented, Skeleton, TailCode } from "../components/ui";
import { displayKeyName } from "../lib/identity";
import { EASE_OUT, canAnimate, currentTranslateY, reducedMotion, scrollAtLastPaint, scrollSettled, useFlowPresence } from "../lib/motion";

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

/** The tower: every request the pool served, live. */
export default function TowerView() {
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
  const [search, setSearch] = useState("");
  /** The filter cluster hides behind one disclosure — the top row stays
     *  search + status + pause and nothing else. */
  const [filtersOpen, setFiltersOpen] = useState(false);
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

  const merged = events ?? [];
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
  const feedLabel =
    paused && buffered > 0
      ? `Paused, ${fmtInt(buffered)} held`
      : paused
        ? "Paused"
        : conn === "live"
          ? "Live"
          : conn === "disconnected"
            ? "Disconnected"
            : "Connecting";
  const connColor =
    paused || stale ? "var(--color-warn)" : conn === "live" ? "var(--color-ok)" : conn === "disconnected" ? "var(--color-bad)" : "var(--color-warn)";

  const activeFilterCount =
    (providerFilter ? 1 : 0) + (envFilter ? 1 : 0) + (modelFilter ? 1 : 0);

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
    const next = new Map<string, number>();
    for (const row of rows) {
      const key = row.dataset.key!;
      const layout = row.offsetTop;
      const running = slides.current.get(row);
      const residual = running ? currentTranslateY(row) : 0;
      const prev = places.current.get(key);
      next.set(key, layout);
      if (!arrived || prev === undefined || reducedMotion() || !canAnimate(row)) continue;
      const moved = prev + origin - scroll - (row.getBoundingClientRect().top - residual);
      if (Math.abs(moved) < 1) continue; // it did not move on screen (anchoring kept it still)
      running?.cancel();
      const a = row.animate([{ transform: `translateY(${moved + residual}px)` }, { transform: "none" }], {
        duration: running ? 220 : 340,
        easing: EASE_OUT,
      });
      slides.current.set(row, a);
    }
    places.current = next;
    scrollSettled();
  });

  // The Filters panel and the feed's banner come and go in the flow; the
  // status line and the ledger under them follow (useFlowPresence).
  const filters = useFlowPresence(filtersOpen, { exit: 120, rise: false });
  const banner = conn === "disconnected" ? "bad" : stale ? "warn" : null;
  const [noticeIn, setNoticeIn] = useState(false);
  // no banner (gone, or on its way out): the next arrival reports again
  if (banner === null && noticeIn) setNoticeIn(false);
  const noticeEntered = useCallback(() => setNoticeIn(true), []);
  const notice = useFlowPresence(banner !== null, { onEntered: noticeEntered });

  return (
    <div className="view">
      <div className="page-head mb-4">
        <h1 className="page-title">Live</h1>
        {/* the feed's state: a dot and a word, no pill */}
        <span className="head-meta flex items-center gap-2">
          <i className="dot" style={{ background: connColor }} />
          {feedLabel}
        </span>
      </div>

      {/* one light row: search, status, the transport control */}
      <div className="live-bar flex items-center gap-2">
        <SearchField
          value={search}
          onChange={setSearch}
          placeholder="Search"
          ariaLabel="Search model or environment"
          className="flex-1 min-w-0"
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
      </div>

      {/* the rest of the controls live behind one disclosure */}
      <button type="button" className="disclosure mt-1" aria-expanded={filtersOpen} onClick={() => setFiltersOpen((v) => !v)}>
        <Glyph name="chevron" />
        Filters
        {activeFilterCount > 0 && <span className="tnum text-ink-3">{activeFilterCount} active</span>}
      </button>
      {filters.mounted && (
        <FilterPanel setNode={filters.setNode}>
          <button className={`chip${providerFilter === null ? " on" : ""}`} aria-pressed={providerFilter === null} onClick={() => setProviderFilter(null)}>
            All providers
          </button>
          {providersInFeed.map((p) => (
            <button
              key={p}
              className={`chip${providerFilter === p ? " on" : ""}`}
              aria-pressed={providerFilter === p}
              onClick={() => setProviderFilter(providerFilter === p ? null : p)}
            >
              <ProviderIcon provider={p} size={12} color={providerColor(p)} />
              {providerLabel(p)}
            </button>
          ))}
          <MenuButton
            ariaLabel="Environment"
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
            width={260}
            items={[
              { value: "", label: "All models" },
              ...modelsInFeed.filter((m): m is string => Boolean(m)).map((m) => ({ value: m, label: m })),
            ]}
            value={modelFilter ?? ""}
            onChange={(v) => setModelFilter(v === "" ? null : v)}
          />
        </FilterPanel>
      )}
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
          {Array.from({ length: 8 }).map((_, i) => (
            <Skeleton key={i} h={36} />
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
            <span role="columnheader" className="min0">Model</span>
            <span role="columnheader" className="min0">Provider</span>
            <span role="columnheader" className="min0">Environment</span>
            <span role="columnheader" className="text-right">Tokens</span>
            <span role="columnheader" className="text-right">TTFT</span>
            <span role="columnheader" className="text-right">Latency</span>
            <span role="columnheader" className="text-right">Status</span>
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
              Show 50 more of {fmtInt(shown.length)}
            </button>
          )}
        </div>
      )}
    </div>
  );
}

/** The Filters disclosure's panel: one wrapper so it can rise in (`card-in`,
 *  once per opening) and be held for its exit (useFlowPresence). */
function FilterPanel({ setNode, children }: { setNode: (node: HTMLDivElement | null) => void; children: ReactNode }) {
  return (
    <div ref={setNode} className="card-in flex flex-wrap items-center gap-2 mt-1 mb-3">
      {children}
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
  // why (an expired session, no route) lands a moment later, while the banner
  // is still arriving: that swap waits for the entrance.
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
      className="text-footnote tnum mt-1"
      title="Failures and client cancels in the last five minutes"
      style={{ color: err + cancels > 0 ? "var(--color-warn)" : "var(--color-ink-3)" }}
    >
      {cancels} cancels · {err} {err === 1 ? "error" : "errors"} in the last 5 min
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

/** One request. Always the compact row: a single ledger line when the
 *  column is wide, two lines on a phone. The model is called by its tail
 *  code; the provider by its mark and name. */
function TowerRow({ e }: { e: RequestEvent }) {
  const bad = isFailure(e);
  const cancelled = e.error_kind === "cancel" || e.status === 499;
  const tokens = e.total_tokens || e.input_tokens + e.output_tokens;
  const tokenText = tokens > 0 ? fmtCompact(tokens) : "—";
  const ttft = e.stream && e.ttft_ms > 0 ? fmtMs(e.ttft_ms) : "—";
  const slow = e.latency_ms > 30_000;
  const statusTone = bad ? "var(--color-bad-ink)" : cancelled ? "var(--color-warn)" : "var(--color-ink-3)";
  const kind = e.error_kind || "";
  const statusText = kind && kind !== "cancel" ? `${e.status} ${kind}` : String(e.status);
  const provider = providerLabel(e.provider);

  return (
    <div
      className={`row ledger-row ${e.seq != null ? "feed-arrival" : ""}`}
      data-key={eventKey(e)}
      title={bad || cancelled ? e.error : undefined}
    >
      {/* wide: the ledger line */}
      <div role="row" className="feed-grid feed-cols w-full text-footnote tnum">
        <span role="cell" className="mono text-caption text-ink-3">{rowClock(e)}</span>
        <span role="cell" className="min0 flex items-baseline gap-2">
          <TailCode>
            <span style={{ color: providerColor(e.provider) }}>{tailCode(e.model)}</span>
          </TailCode>
          <span className="truncate text-ink min-w-0" title={e.model}>{e.model}</span>
        </span>
        <span role="cell" className="min0 flex items-center gap-2 text-ink-2" title={provider}>
          <ProviderIcon provider={e.provider} size={12} color={providerColor(e.provider)} />
          <span className="truncate">{provider}</span>
        </span>
        <span role="cell" className="min0 truncate text-ink-2">{displayKeyName(e.key_name)}</span>
        <span role="cell" className="text-right text-ink-2">{tokenText}</span>
        <span role="cell" className="text-right text-ink-3">{ttft}</span>
        <span role="cell" className="text-right" style={{ color: slow ? "var(--color-warn)" : "var(--color-ink-2)" }}>
          {fmtMs(e.latency_ms)}
        </span>
        <span role="cell" className="text-right" style={{ color: statusTone }}>
          {statusText}
        </span>
      </div>

      {/* narrow: two lines — the model and its status, then the rest */}
      <div className="feed-compact w-full min-w-0">
        <div className="flex items-center gap-2 min-w-0">
          <span className="mono text-caption text-ink-3 shrink-0">{rowClock(e)}</span>
          <ProviderIcon provider={e.provider} size={12} color={providerColor(e.provider)} />
          <TailCode>
            <span style={{ color: providerColor(e.provider) }}>{tailCode(e.model)}</span>
          </TailCode>
          <span className="text-caption text-ink-2 truncate min-w-0">{e.model}</span>
          <span className="ml-auto pl-2 shrink-0 text-caption tnum" style={{ color: statusTone }}>
            {statusText}
          </span>
        </div>
        <div className="flex items-center gap-x-3 flex-wrap gap-y-0.5 mt-0.5 text-caption text-ink-3 tnum min-w-0">
          <span className="shrink-0">{provider}</span>
          <span className="truncate text-ink-2">{displayKeyName(e.key_name)}</span>
          <span className="shrink-0">{tokenText} tok</span>
          <span className="shrink-0">{fmtMs(e.latency_ms)}</span>
          <span className="shrink-0">TTFT {ttft}</span>
        </div>
      </div>
    </div>
  );
}
