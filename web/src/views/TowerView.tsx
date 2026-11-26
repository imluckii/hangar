import { useEffect, useRef, useState, type ReactNode } from "react";
import { api } from "../api/client";
import type { RequestEvent } from "../api/types";
import { fmtClock, fmtCompact, fmtInt, fmtMs } from "../lib/format";
import { providerColor, providerLabel, tailCode } from "../lib/palette";
import { ProviderIcon } from "../components/ui";
import { displayKeyName } from "../lib/identity";
import { Empty, Glyph, MenuButton, SearchField, Segmented, Skeleton } from "../components/ui";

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
  const recent = merged.filter((e) => Date.now() - eventMs(e) < 5 * 60_000);
  const recentErr = recent.filter(isFailure).length;
  const recentCancels = recent.filter((e) => !isFailure(e) && isCancel(e)).length;

  const connLabel = conn === "live" ? "live" : conn === "disconnected" ? "disconnected" : "connecting";
  const activeFilterCount =
    (providerFilter ? 1 : 0) + (envFilter ? 1 : 0) + (modelFilter ? 1 : 0);
  const feedLabel =
    paused && buffered > 0
      ? `paused · ${buffered} held`
      : paused
        ? "paused"
        : connLabel;
  const connColor =
    conn === "live" ? "var(--color-green)" : conn === "disconnected" ? "var(--color-red)" : "var(--color-orange)";

  return (
    <div className="rise mx-auto w-full max-w-[880px] px-4 md:px-8 pt-[max(10px,env(safe-area-inset-top,0px))] md:pt-5 pb-[calc(112px+env(safe-area-inset-bottom,0px))] md:pb-14">
      <div className="flex items-center justify-between gap-3">
        <h1 className="large-title">Live</h1>
        {/* the feed's state: a quiet dot + word, no tinted pill */}
        <span className="flex items-center gap-1.5 text-footnote text-label2" aria-hidden="true">
          <i className="dot !w-2 !h-2" style={{ background: connColor }} />
          {feedLabel}
        </span>
      </div>

      {/* one light row: search + status + the transport control */}
      <div className="flex items-center gap-2 mt-3">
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
          className="btn btn-secondary !px-3"
        >
          <Glyph name={paused ? "play" : "pause"} size={14} strokeWidth={2.2} />
          {paused && buffered > 0 && <span className="tnum">{buffered}</span>}
        </button>
      </div>

      {/* the rest of the controls live behind one disclosure */}
      <button
        type="button"
        className="disclosure mt-1"
        aria-expanded={filtersOpen}
        onClick={() => setFiltersOpen((v) => !v)}
      >
        <Glyph name="chevron" size={13} strokeWidth={2.2} />
        Filters
        {activeFilterCount > 0 && (
          <span className="text-caption tnum text-label2">{activeFilterCount} active</span>
        )}
      </button>
      {filtersOpen && (
        <div className="rise flex flex-wrap items-center gap-2 mb-3">
          <button
            className={`chip${providerFilter === null ? " on" : ""}`}
            aria-pressed={providerFilter === null}
            onClick={() => setProviderFilter(null)}
          >
            All providers
          </button>
          {providersInFeed.map((p) => (
            <button
              key={p}
              className={`chip${providerFilter === p ? " on" : ""}`}
              aria-pressed={providerFilter === p}
              onClick={() => setProviderFilter(providerFilter === p ? null : p)}
            >
              <span className="flex items-center">
                <ProviderIcon provider={p} size={12} color={providerColor(p)} />
              </span>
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
        </div>
      )}
      <p
        className="text-footnote tnum mb-3"
        title="Failures and client cancels in the last five minutes"
        style={{ color: recentErr + recentCancels > 0 ? "var(--color-orange)" : "var(--color-label2)" }}
      >
        {recentCancels} cancels · {recentErr} err / 5m
      </p>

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
            <Skeleton key={i} h={44} />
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
                : "No traffic yet — the feed fills as requests arrive"
            }
          />
        </div>
      ) : (
        <div className="card list-cq" aria-live="polite" aria-relevant="additions">
          <div
            className="feed-grid feed-cols px-4 py-2 text-caption text-label2 bg-card tnum"
            role="row"
          >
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
              <div key={eventKey(e)}>
                {sep && (
                  <div role="presentation" className="row !min-h-[30px] !py-1.5 justify-center">
                    <span className="text-caption text-label2 tnum">{sep}</span>
                  </div>
                )}
                <TowerRow e={e} />
              </div>
            );
          })}
          {shown.length > rowLimit && (
            <button
              onClick={() => setRowLimit((n) => n + 50)}
              className="link-btn !min-h-[44px] border-t border-sep"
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
  const color = tone === "err" ? "var(--color-red)" : "var(--color-orange)";
  return (
    <div
      role="status"
      className="flex flex-wrap items-center gap-3 rounded-[13px] px-3.5 py-2.5 mb-3"
      style={{ background: `${color}14`, color }}
    >
      <Glyph name="alert" size={15} strokeWidth={2} />
      <span className="text-footnote">{text}</span>
      {action}
    </div>
  );
}

function ReconnectButton({ onClick }: { onClick: () => void }) {
  return (
    <button
      onClick={onClick}
      className="btn btn-secondary btn-sm ml-auto"
    >
      <Glyph name="retry" size={13} strokeWidth={2.2} />
      Reconnect
    </button>
  );
}

/** One request. Always the compact row: a single ledger line when the
 *  column is wide, two lines on a phone. The provider is named on both. */
function TowerRow({ e }: { e: RequestEvent }) {
  const bad = isFailure(e);
  const cancelled = e.error_kind === "cancel" || e.status === 499;
  const tokens = e.total_tokens || e.input_tokens + e.output_tokens;
  const tokenText = tokens > 0 ? fmtCompact(tokens) : "—";
  const ttft = e.stream && e.ttft_ms > 0 ? fmtMs(e.ttft_ms) : "—";
  const slow = e.latency_ms > 30_000;
  const statusColor = bad ? "var(--color-red)" : cancelled ? "var(--color-orange)" : "var(--color-label2)";
  const failText = e.error_kind || String(e.status);
  const provider = providerLabel(e.provider);

  return (
    <div className={`row !py-1.5 ${e.seq != null ? "feed-arrival" : ""}`}>
      {/* wide: the ledger line — tag plus the full id, truncated in its own
          track. The provider's dot sits in its own column here. */}
      <div role="row" className="feed-grid feed-cols w-full text-footnote tnum">
        <span role="cell" className="text-label2">{rowClock(e)}</span>
        <span role="cell" className="min0 flex items-baseline gap-2">
          <span className="tailcode shrink-0" style={{ color: providerColor(e.provider) }}>{tailCode(e.model)}</span>
          <span className="truncate text-label2 min-w-0" title={e.model}>{e.model}</span>
          {(bad || cancelled) && (
            <span className="truncate" style={{ color: bad ? "var(--color-red)" : "var(--color-orange)" }} title={e.error}>
              {failText}
            </span>
          )}
        </span>
        <span role="cell" className="min0 flex items-center gap-1.5 text-label2" title={provider}>
          <span className="flex items-center">
            <ProviderIcon provider={e.provider} size={12} color={providerColor(e.provider)} />
          </span>
          <span className="truncate">{provider}</span>
        </span>
        <span role="cell" className="min0 truncate text-label2">{displayKeyName(e.key_name)}</span>
        <span role="cell" className="text-right text-label2">{tokenText}</span>
        <span role="cell" className="text-right text-label2">{ttft}</span>
        <span role="cell" className="text-right" style={{ color: slow ? "var(--color-orange)" : "var(--color-label2)" }}>
          {fmtMs(e.latency_ms)}
        </span>
        <span role="cell" className="text-right font-medium" style={{ color: statusColor }}>
          {e.status}
        </span>
      </div>

      {/* narrow: two lines — model, then the provider, the environment and
          every number the phone needs */}
      <div className="feed-compact w-full min-w-0">
        <div className="flex items-center gap-2 min-w-0">
          <span className="text-caption text-label2 tnum shrink-0">{rowClock(e)}</span>
          <span className="flex items-center">
            <ProviderIcon provider={e.provider} size={12} color={providerColor(e.provider)} />
          </span>
          <span className="tailcode shrink-0" style={{ color: providerColor(e.provider) }}>{tailCode(e.model)}</span>
          <span className="text-caption text-label2 truncate min-w-0">{e.model}</span>
          <span
            className="ml-auto pl-2 shrink-0 text-caption font-medium tnum"
            style={{ color: statusColor }}
          >
            {e.status}
          </span>
        </div>
        <div className="flex items-center gap-x-3 flex-wrap gap-y-0.5 mt-1 text-caption text-label2 tnum min-w-0">
          <span className="shrink-0">{provider}</span>
          <span className="truncate">{displayKeyName(e.key_name)}</span>
          <span className="shrink-0">{tokenText} tok</span>
          <span className="shrink-0">{fmtMs(e.latency_ms)}</span>
          <span className="shrink-0">TTFT {ttft}</span>
          {(bad || cancelled) && (
            <span className="truncate" style={{ color: bad ? "var(--color-red)" : "var(--color-orange)" }} title={e.error}>
              {failText}
            </span>
          )}
        </div>
      </div>
    </div>
  );
}
