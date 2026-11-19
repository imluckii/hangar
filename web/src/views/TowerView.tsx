import { useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import type { RequestEvent } from "../api/types";
import { fmtCompact, fmtMs, timeOfDay } from "../lib/format";
import { providerColor, tailCode } from "../lib/palette";
import { Empty, Skeleton } from "../components/ui";

/** The tower: every request the pool served, live. */
export default function TowerView() {
  const [events, setEvents] = useState<RequestEvent[] | null>(null);
  const [live, setLive] = useState(false);
  const [errorsOnly, setErrorsOnly] = useState(false);
  const seen = useRef(new Set<string>());

  useEffect(() => {
    let dead = false;
    api.eventsRecent(80).then((rows) => {
      if (!dead) setEvents(rows);
    });
    const close = api.subscribeEvents(
      (e) => {
        if (dead) return;
        const key = `${e.time}-${e.model}-${e.key_name}-${e.latency_ms}`;
        if (seen.current.has(key)) return;
        seen.current.add(key);
        setEvents((prev) => [e, ...(prev ?? [])].slice(0, 150));
      },
      (s) => setLive(s === "open"),
    );
    return () => {
      dead = true;
      close();
    };
  }, []);

  const shown = (events ?? []).filter((e) => !errorsOnly || e.status >= 400 || e.error_kind);

  return (
    <div className="px-4 md:px-7 pt-5 md:pt-7 pb-24 md:pb-12 max-w-[1400px] mx-auto rise">
      <div className="flex items-center justify-between gap-4 mb-5">
        <div className="flex items-center gap-2.5">
          <h1 className="text-lead font-semibold tracking-tight leading-none">Tower</h1>
          <span
            className="font-mono text-tiny flex items-center gap-1.5"
            style={{ color: live ? "var(--color-ok)" : "var(--color-low)" }}
          >
            <i
              className="w-[7px] h-[7px] rounded-full"
              style={{ background: live ? "var(--color-ok)" : "var(--color-low)" }}
            />
            {live ? "live" : "connecting"}
          </span>
        </div>
        <nav className="seg" aria-label="Filter">
          <button aria-pressed={!errorsOnly} onClick={() => setErrorsOnly(false)}>
            All
          </button>
          <button aria-pressed={errorsOnly} onClick={() => setErrorsOnly(true)}>
            Errors
          </button>
        </nav>
      </div>

      {events === null ? (
        <div className="space-y-2">
          {Array.from({ length: 8 }).map((_, i) => (
            <Skeleton key={i} h={40} />
          ))}
        </div>
      ) : shown.length === 0 ? (
        <Empty note={errorsOnly ? "No failed requests in the log" : "No traffic yet — the feed fills as requests arrive"} />
      ) : (
        <div className="ledger">
          <div className="hidden md:grid grid-cols-[72px_1fr_140px_130px_110px_80px] gap-4 py-2 border-b border-line font-mono text-tiny text-low">
            <span>Time</span>
            <span>Model</span>
            <span>Client</span>
            <span className="text-right">Tokens</span>
            <span className="text-right">Latency</span>
            <span className="text-right">Status</span>
          </div>
          {shown.map((e, i) => (
            <TowerRow key={`${e.time}-${i}-${e.model}`} e={e} />
          ))}
        </div>
      )}
    </div>
  );
}

function TowerRow({ e }: { e: RequestEvent }) {
  const bad = e.status >= 400 || !!e.error_kind;
  return (
    <div className="grid grid-cols-[64px_1fr_70px] md:grid-cols-[72px_1fr_140px_130px_110px_80px] gap-x-4 gap-y-0.5 md:gap-4 items-center py-2.5 border-b border-line hover:bg-bg1 transition-colors duration-100">
      <span className="font-mono text-tiny text-low tabular">{timeOfDay(e.time)}</span>
      <span className="flex items-center gap-2 min-w-0">
        <i className="w-[7px] h-[7px] rounded-full shrink-0" style={{ background: providerColor(e.provider) }} />
        <span className="tail shrink-0">{tailCode(e.model)}</span>
        <span className="font-mono text-tiny text-mid truncate">{e.model}</span>
        {bad && (
          <span className="font-mono text-tiny truncate" style={{ color: "var(--color-err)" }} title={e.error}>
            {e.error_kind}
          </span>
        )}
      </span>
      <span className="hidden md:block font-mono text-tiny text-mid truncate">{e.key_name}</span>
      <span className="hidden md:block text-right font-mono text-tiny text-mid tabular">
        {e.input_tokens + e.output_tokens > 0 ? fmtCompact(e.input_tokens + e.output_tokens) : "—"}
      </span>
      <span className="hidden md:block text-right font-mono text-tiny text-mid tabular">{fmtMs(e.latency_ms)}</span>
      <span
        className="text-right font-mono text-tiny tabular md:text-[13px]"
        style={{ color: bad ? "var(--color-err)" : "var(--color-low)" }}
      >
        {e.status}
      </span>
    </div>
  );
}
