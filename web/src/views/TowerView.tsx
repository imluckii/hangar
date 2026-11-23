import { useEffect, useRef, useState, type ReactNode } from "react";
import { api } from "../api/client";
import type { RequestEvent } from "../api/types";
import { fmtClock, fmtCompact, fmtInt, fmtMs } from "../lib/format";
import { providerColor, tailCode } from "../lib/palette";
import { Empty, Skeleton, segArrowNav } from "../components/ui";
import { Dropdown } from "../components/Dropdown";

/** Rows the feed keeps. */
const CAP = 150;
/** A connected feed that says nothing for this long is probably stalled. */
const STALL_MS = 45_000;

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
  const [accountFilter, setAccountFilter] = useState<string | null>(null);
  const [modelFilter, setModelFilter] = useState<string | null>(null);
  const [search, setSearch] = useState("");
  const [compact, setCompact] = useState(false);
  /** Bumped by Reconnect to tear down the old stream and open a fresh one. */
  const [attempt, setAttempt] = useState(0);

  const pausedRef = useRef(false);
  const liveRef = useRef(false);
  const queue = useRef<RequestEvent[]>([]);
  const lastEvent = useRef(Date.now());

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
        if (pausedRef.current) {
          queue.current = [...queue.current, e].slice(-CAP);
          setBuffered(queue.current.length);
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
                : "session expired — sign in again, then reconnect",
            );
          })
          .catch(() => {
            if (!dead) setAuthNote("the panel could not reach the engine");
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

  function togglePause() {
    if (pausedRef.current) {
      pausedRef.current = false;
      setPaused(false);
      const queued = queue.current;
      queue.current = [];
      setBuffered(0);
      if (queued.length) setEvents((prev) => mergeEvents(prev ?? [], queued));
      return;
    }
    pausedRef.current = true;
    setPaused(true);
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
      (!accountFilter || e.key_name === accountFilter) &&
      (!modelFilter || e.model === modelFilter) &&
      (!search ||
        e.model.toLowerCase().includes(search.toLowerCase()) ||
        (e.key_name ?? "").toLowerCase().includes(search.toLowerCase())),
  );
  const shown = (errorsOnly ? filtered.filter(isFailureOrCancel) : filtered).slice(0, CAP);
  const providersInFeed = [...new Set(merged.map((e) => e.provider).filter(Boolean))];
  const accountsInFeed = [...new Set(merged.map((e) => e.key_name).filter(Boolean))].sort();
  const modelsInFeed = [...new Set(merged.map((e) => e.model).filter(Boolean))].sort();
  const recent = merged.filter((e) => Date.now() - eventMs(e) < 5 * 60_000);
  const recentErr = recent.filter(isFailure).length;
  const recentCancels = recent.filter((e) => !isFailure(e) && isCancel(e)).length;

  const connLabel = conn === "live" ? "live" : conn === "disconnected" ? "disconnected" : "connecting";
  const feedLabel =
    paused && buffered > 0
      ? `paused · ${buffered} held`
      : paused
        ? "paused"
        : connLabel;
  const connColor =
    conn === "live" ? "var(--color-ok)" : conn === "disconnected" ? "var(--color-err)" : "var(--color-warn)";

  return (
    <div className="px-4 md:px-7 pt-5 md:pt-7 pb-24 md:pb-12 max-w-[1400px] mx-auto rise">
      <div className="flex flex-wrap items-center justify-between gap-3 mb-4">
        <div className="flex items-center gap-3 min-w-0">
          <h1 className="text-lead font-medium tracking-normal leading-none">Live</h1>
          {/* the feed's state, impossible to miss: a pill, not a dot. Hidden
              from the accessibility tree — the h1 already names the view. */}
          <span
            aria-hidden="true"
            className="flex items-center gap-1.5 font-mono text-tiny border rounded-full px-2.5 py-1"
            style={{ color: connColor, borderColor: `${connColor}55`, background: `${connColor}14` }}
          >
            <i
              className={`w-[7px] h-[7px] rounded-full ${!paused && conn === "live" ? "beacon" : ""}`}
              style={paused || conn !== "live" ? { background: connColor } : undefined}
            />
            {feedLabel}
          </span>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <nav className="seg" aria-label="Row density" onKeyDown={segArrowNav}>
            <button aria-pressed={!compact} onClick={() => setCompact(false)}>
              Comfortable
            </button>
            <button aria-pressed={compact} onClick={() => setCompact(true)}>
              Compact
            </button>
          </nav>
          <nav className="seg" aria-label="Status" onKeyDown={segArrowNav}>
            <button aria-pressed={!errorsOnly} onClick={() => setErrorsOnly(false)}>
              All
            </button>
            <button aria-pressed={errorsOnly} onClick={() => setErrorsOnly(true)}>
              Errors
            </button>
          </nav>
          {/* pause is a transport control, not a filter — last and distinct */}
          <button
            onClick={togglePause}
            aria-pressed={paused}
            className="opbtn rounded-ctrl border font-medium ml-2"
          >
            {paused ? (buffered > 0 ? `Resume · ${buffered}` : "Resume") : "Pause"}
          </button>
        </div>
      </div>

      {/* filter row: provider chips, client dropdown, live in the window */}
        {/* filter bar — single-line scroller on phones, wraps on desktop */}
        <div className="flex flex-nowrap md:flex-wrap items-center gap-x-2 gap-y-2 mb-4 overflow-x-auto md:overflow-visible pb-1 md:pb-0">
        <span className="font-mono text-tiny text-low mr-1 shrink-0">filter</span>
        <button
          className={`chip-btn shrink-0${providerFilter === null ? " on" : ""}`}
          aria-pressed={providerFilter === null}
          onClick={() => setProviderFilter(null)}
        >
          all providers
        </button>
        {providersInFeed.map((p) => (
          <button
            key={p}
            className={`chip-btn shrink-0${providerFilter === p ? " on" : ""}`}
            aria-pressed={providerFilter === p}
            onClick={() => setProviderFilter(providerFilter === p ? null : p)}
          >
            <i className="w-[7px] h-[7px] rounded-full" style={{ background: providerColor(p) }} />
            {p}
          </button>
        ))}
        <Dropdown
          ariaLabel="Client"
          className="w-44 shrink-0"
          items={[
            { value: "", label: "All clients" },
            ...accountsInFeed.filter((a): a is string => Boolean(a)).map((a) => ({ value: a, label: a })),
          ]}
          value={accountFilter ?? ""}
          onChange={(v) => setAccountFilter(v === "" ? null : v)}
        />
        <Dropdown
          ariaLabel="Model"
          className="w-52 shrink-0"
          items={[
            { value: "", label: "All models" },
            ...modelsInFeed.filter((m): m is string => Boolean(m)).map((m) => ({ value: m, label: m })),
          ]}
          value={modelFilter ?? ""}
          onChange={(v) => setModelFilter(v === "" ? null : v)}
        />
        <input
          value={search}
          onChange={(e) => setSearch(e.target.value)}
          placeholder="search"
          aria-label="Search model or client"
          className="bg-bg1 border border-line rounded-ctrl px-2.5 py-1.5 font-mono text-tiny text-hi md:min-h-[34px] min-h-[44px] w-40 shrink-0"
        />
        <span
          className="ml-auto font-mono text-[12px] tabular shrink-0"
          title="Failures and client cancels in the last five minutes"
          style={{ color: recentErr + recentCancels > 0 ? "var(--color-warn)" : "var(--color-low)" }}
        >
          {recentCancels} cancels · {recentErr} err / 5m
        </span>
      </div>

      {conn === "disconnected" ? (
        <FeedBanner
          tone="err"
          text={authNote ?? "feed disconnected — the stream stopped"}
          action={<ReconnectButton onClick={reconnect} />}
        />
      ) : stale ? (
        <FeedBanner
          tone="warn"
          text="no events for 45s — the stream may be stalled"
          action={<ReconnectButton onClick={reconnect} />}
        />
      ) : null}

      {events === null ? (
        <div className="space-y-2">
          {Array.from({ length: 8 }).map((_, i) => (
            <Skeleton key={i} h={40} />
          ))}
        </div>
      ) : shown.length === 0 ? (
        <Empty
          note={
            errorsOnly
              ? (() => {
                  const cancels = merged.filter((e) => e.error_kind === "cancel" || e.status === 499).length;
                  return cancels > 0
                    ? `No server errors · ${fmtInt(cancels)} client cancels in the log`
                    : "No server errors in the log";
                })()
              : "No traffic yet — the feed fills as requests arrive"
          }
        />
      ) : (
        <div className="ledger" aria-live="polite" aria-relevant="additions">
          <div className="hidden md:grid grid-cols-[76px_minmax(0,1fr)_minmax(0,220px)_84px_84px_96px_64px] gap-4 py-2 border-b border-line font-mono text-tiny text-low sticky top-12 md:top-0 z-10 bg-bg0" role="row">
            <span role="columnheader">Time</span>
            <span role="columnheader">Model</span>
            <span role="columnheader">Client</span>
            <span role="columnheader" className="text-right">Tokens</span>
            <span role="columnheader" className="text-right">TTFT</span>
            <span role="columnheader" className="text-right">Latency</span>
            <span role="columnheader" className="text-right">Status</span>
          </div>
          {shown.slice(0, rowLimit).map((e) => (
            <TowerRow key={eventKey(e)} e={e} compact={compact} />
          ))}
          {shown.length > rowLimit && (
            <button
              onClick={() => setRowLimit((n) => n + 50)}
              className="font-mono text-tiny text-low hover:text-hi transition-colors w-full py-3"
            >
              Show 50 more of {fmtInt(shown.length)}
            </button>
          )}
        </div>
      )}
    </div>
  );
}

function FeedBanner({ tone, text, action }: { tone: "err" | "warn"; text: string; action?: ReactNode }) {
  const color = tone === "err" ? "var(--color-err)" : "var(--color-warn)";
  const edge = tone === "err" ? "rgb(238 106 96 / 0.4)" : "rgb(229 184 103 / 0.4)";
  const wash = tone === "err" ? "rgb(238 106 96 / 0.08)" : "rgb(229 184 103 / 0.08)";
  return (
    <div
      role="status"
      className="flex flex-wrap items-center gap-3 rounded-[10px] border px-3.5 py-2.5 mb-4"
      style={{ borderColor: edge, background: wash }}
    >
      <span className="text-caption" style={{ color }}>
        {text}
      </span>
      {action}
    </div>
  );
}

function ReconnectButton({ onClick }: { onClick: () => void }) {
  return (
    <button
      onClick={onClick}
      className="opbtn rounded-ctrl border ml-auto px-3 py-1.5 text-caption font-medium text-hi min-h-[44px] sm:min-h-0"
    >
      Reconnect
    </button>
  );
}

function TowerRow({ e, compact }: { e: RequestEvent; compact: boolean }) {
  const bad = isFailure(e);
  const cancelled = e.error_kind === "cancel" || e.status === 499;
  const tokens = e.total_tokens || e.input_tokens + e.output_tokens;
  const tokenText = tokens > 0 ? fmtCompact(tokens) : "—";
  const ttft = e.stream && e.ttft_ms > 0 ? fmtMs(e.ttft_ms) : "—";
  const slow = e.latency_ms > 30_000;
  const statusColor = bad ? "var(--color-err)" : cancelled ? "var(--color-warn)" : "var(--color-low)";
  const failText = e.error_kind || String(e.status);

  return (
    <div className={`feed-row border-b border-line hover:bg-bg1 ${e.seq != null ? "feed-arrival" : ""}`}>
      {/* md+: the ledger line */}
      <div role="row" className={`hidden md:grid grid-cols-[76px_minmax(0,1fr)_minmax(0,220px)_84px_84px_96px_64px] gap-4 items-center ${compact ? "py-1" : "py-2"} font-mono text-[13px]`}>
        <span role="cell" className="text-low tabular">{rowClock(e)}</span>
        <span role="cell" className="flex items-center gap-2 min-w-0">
          <i className="w-[7px] h-[7px] rounded-full shrink-0" style={{ background: providerColor(e.provider) }} />
          <span className="tail shrink-0" title={e.model}>{tailCode(e.model)}</span>
          {(bad || cancelled) && (
            <span className="truncate" style={{ color: bad ? "var(--color-err)" : "var(--color-warn)" }} title={e.error}>
              {failText}
            </span>
          )}
        </span>
        <span role="cell" className="text-mid truncate">{e.key_name}</span>
        <span role="cell" className="text-right text-mid tabular">{tokenText}</span>
        <span role="cell" className="text-right text-mid tabular">{ttft}</span>
        <span role="cell" className="text-right tabular" style={{ color: slow ? "var(--color-warn)" : "var(--color-mid)" }}>
          {fmtMs(e.latency_ms)}
        </span>
        <span role="cell" className="text-right tabular" style={{ color: statusColor }}>
          {e.status}
        </span>
      </div>

      {/* <md: two lines — model + client, then every number the phone needs */}
      <div className={`md:hidden ${compact ? "py-1" : "py-2.5"}`}>
        <div className="flex items-center gap-2 min-w-0">
          <span className="font-mono text-tiny text-low tabular shrink-0">{rowClock(e)}</span>
          <i className="w-[7px] h-[7px] rounded-full shrink-0" style={{ background: providerColor(e.provider) }} />
          <span className="tail shrink-0">{tailCode(e.model)}</span>
          <span className="font-mono text-tiny text-mid truncate">{e.model}</span>
          <span
            className="ml-auto pl-2 shrink-0 font-mono text-tiny tabular"
            style={{ color: statusColor }}
          >
            {e.status}
          </span>
        </div>
        <div className="flex items-center gap-x-3 flex-wrap gap-y-0.5 mt-1 font-mono text-tiny text-low tabular min-w-0">
          <span className="truncate">{e.key_name}</span>
          <span className="shrink-0">{tokenText} tok</span>
          <span className="shrink-0">{fmtMs(e.latency_ms)}</span>
          <span className="shrink-0">TTFT {ttft}</span>
          {(bad || cancelled) && (
            <span className="truncate" style={{ color: bad ? "var(--color-err)" : "var(--color-warn)" }} title={e.error}>
              {failText}
            </span>
          )}
        </div>
      </div>
    </div>
  );
}
