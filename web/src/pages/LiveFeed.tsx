import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { motion } from "framer-motion";
import { Pause, Play } from "lucide-react";
import { api } from "../api/client";
import type { Provider, RequestEvent } from "../api/types";
import { Page } from "../components/Page";
import { PageHeader } from "../components/Panel";
import { Button } from "../components/Button";
import { Segmented } from "../components/Segmented";
import { EmptyState } from "../components/EmptyState";
import { ProviderDot } from "../components/Status";
import { fmtClock, fmtLatency, fmtTok } from "../lib/format";
import { cn } from "../lib/cn";

const ROW_H = 36;
const MAX_ROWS = 200;

type StatusFilter = "all" | "ok" | "err";
type ProviderFilter = "all" | Provider;

function statusTone(status: number): string {
  if (status < 300) return "text-ok";
  if (status === 429) return "text-warn";
  return "text-err";
}

export default function LiveFeedPage() {
  const [events, setEvents] = useState<RequestEvent[]>(() => api.events.recent(60));
  const [paused, setPaused] = useState(false);
  const [pending, setPending] = useState<RequestEvent[]>([]);
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [providerFilter, setProviderFilter] = useState<ProviderFilter>("all");

  const pausedRef = useRef(paused);
  useEffect(() => {
    pausedRef.current = paused;
  }, [paused]);
  const listRef = useRef<HTMLDivElement | null>(null);
  const prevLen = useRef(events.length);

  // websocket stand-in
  useEffect(() => {
    return api.events.stream((e) => {
      if (pausedRef.current) {
        setPending((p) => [e, ...p].slice(0, MAX_ROWS));
      } else {
        setEvents((list) => [e, ...list].slice(0, MAX_ROWS));
      }
    });
  }, []);

  // keep reading position stable while new rows land on top
  useLayoutEffect(() => {
    const el = listRef.current;
    if (!el) return;
    const delta = events.length - prevLen.current;
    prevLen.current = events.length;
    if (delta > 0 && el.scrollTop > 8) {
      el.scrollTop += delta * ROW_H;
    }
  }, [events.length]);

  const resume = () => {
    setEvents((list) => [...pending, ...list].slice(0, MAX_ROWS));
    setPending([]);
    setPaused(false);
    requestAnimationFrame(() => listRef.current?.scrollTo({ top: 0, behavior: "smooth" }));
  };

  const shown = events.filter((e) => {
    if (statusFilter === "ok" && e.status >= 400) return false;
    if (statusFilter === "err" && e.status < 400) return false;
    if (providerFilter !== "all" && e.provider !== providerFilter) return false;
    return true;
  });

  return (
    <Page>
      <PageHeader
        title="Live feed"
        description="Every request as it lands — which account served it, what it cost."
        actions={
          <div className="flex flex-wrap items-center gap-2">
            <Segmented
              size="sm"
              options={[
                { value: "all", label: "All" },
                { value: "ok", label: "OK" },
                { value: "err", label: "Errors" },
              ]}
              value={statusFilter}
              onChange={setStatusFilter}
            />
            <Segmented
              size="sm"
              options={[
                { value: "all", label: "All" },
                { value: "codex", label: "Codex" },
                { value: "claude", label: "Claude" },
              ]}
              value={providerFilter}
              onChange={setProviderFilter}
            />
            {paused ? (
              <Button variant="default" size="sm" onClick={resume}>
                <Play size={12} />
                Resume
                {pending.length > 0 && (
                  <span className="tnum ml-1 rounded-full bg-accent/15 px-1.5 py-px font-mono text-[11px] text-accent">
                    {pending.length} new
                  </span>
                )}
              </Button>
            ) : (
              <Button variant="ghost" size="sm" onClick={() => setPaused(true)}>
                <Pause size={12} />
                Pause
              </Button>
            )}
          </div>
        }
      />

      <div className="overflow-hidden rounded-lg border border-line bg-bg1">
        <div className="flex h-11 items-center justify-between border-b border-line px-5">
          <span className="flex items-center gap-2 text-[12px] text-mid">
            <motion.span
              className="size-1.5 rounded-full bg-ok"
              animate={{ scale: [1, 1.5, 1], opacity: [1, 0.55, 1] }}
              transition={{ duration: 2, repeat: Infinity, ease: "easeInOut" }}
            />
            {paused ? "Paused" : "Connected"}
            <span className="hidden font-mono text-[11px] text-low md:inline">
              /api/admin/events/stream
            </span>
          </span>
          <span className="tnum font-mono text-[11px] text-low">{shown.length} events</span>
        </div>

        <div
          ref={listRef}
          className="h-[calc(100vh-300px)] min-h-[420px] overflow-y-auto"
          role="log"
          aria-live="off"
          aria-label="Request stream"
        >
          {shown.length === 0 ? (
            <div className="p-8">
              <EmptyState
                title="No events match this filter"
                body="Loosen the status or provider filter, or wait — the pool is always moving."
              />
            </div>
          ) : (
            shown.map((e) => (
              <motion.div
                key={e.id}
                initial={{ opacity: 0, y: -12 }}
                animate={{ opacity: 1, y: 0 }}
                transition={{ duration: 0.2, ease: "easeOut" }}
                style={{ height: ROW_H }}
                className="flex items-center gap-3 border-b border-line/60 px-5 font-mono text-[11.5px] hover:bg-bg2/40"
              >
                <span className="tnum w-[58px] shrink-0 text-low">{fmtClock(e.ts)}</span>
                <span className={cn("tnum w-8 shrink-0 font-medium", statusTone(e.status))}>
                  {e.status}
                </span>
                <span className="flex w-[100px] shrink-0 items-center gap-1.5 text-mid">
                  <ProviderDot provider={e.provider} />
                  <span className="truncate">{e.accountLabel}</span>
                </span>
                <span className="min-w-0 flex-1 truncate text-hi">{e.model}</span>
                <span className="hidden w-[172px] shrink-0 truncate text-low 2xl:block">
                  {e.endpoint}
                </span>
                <span className="tnum hidden w-[112px] shrink-0 text-right text-mid sm:block">
                  {e.status < 400 ? `${fmtTok(e.tokensIn)} / ${fmtTok(e.tokensOut)}` : "—"}
                </span>
                <span
                  className={cn(
                    "tnum w-[60px] shrink-0 text-right",
                    e.latencyMs > 2500 ? "text-warn" : "text-mid",
                  )}
                >
                  {fmtLatency(e.latencyMs)}
                </span>
              </motion.div>
            ))
          )}
        </div>
      </div>
    </Page>
  );
}
