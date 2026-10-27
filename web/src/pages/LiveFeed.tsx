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
const ROW_H_MOBILE = 52;
const MAX_ROWS = 200;

type StatusFilter = "all" | "ok" | "err";
type ProviderFilter = "all" | Provider;

function statusTone(status: number): string {
  if (status < 300) return "text-ok";
  if (status === 429) return "text-warn";
  return "text-err";
}

/** One feed row. Phones get a compact two-line layout, sm+ the full grid. */
function FeedRow({ e, label }: { e: RequestEvent; label: string | undefined }) {
  return (
    <motion.div
      initial={{ opacity: 0, y: -12 }}
      animate={{ opacity: 1, y: 0 }}
      transition={{ duration: 0.2, ease: "easeOut" }}
      className="border-b border-line/60 font-mono text-[11.5px] hover:bg-bg2/40"
    >
      {/* phone: two compact lines */}
      <div className="flex min-h-[44px] flex-col justify-center gap-0.5 px-4 py-1.5 sm:hidden">
        <div className="flex items-center gap-2">
          <span className={cn("tnum w-7 shrink-0 font-medium", statusTone(e.status))}>
            {e.status}
          </span>
          <span className="min-w-0 flex-1 truncate text-hi" title={e.errorKind ?? e.model}>
            {e.model}
          </span>
          <span
            className={cn(
              "tnum shrink-0",
              e.latencyMs > 2500 ? "text-warn" : "text-mid",
            )}
          >
            {fmtLatency(e.latencyMs)}
          </span>
        </div>
        <div className="flex min-w-0 items-center gap-2 text-[10.5px] text-low">
          <span className="tnum shrink-0">{fmtClock(e.ts)}</span>
          <span className="flex min-w-0 shrink items-center gap-1.5">
            <ProviderDot provider={e.provider} />
            <span className="truncate" title={e.accountId}>
              {label ?? e.accountId}
            </span>
          </span>
          <span className="tnum ml-auto shrink-0">
            {e.status < 400 ? `${fmtTok(e.tokensIn)} / ${fmtTok(e.tokensOut)}` : "—"}
          </span>
        </div>
      </div>

      {/* sm and up: single line */}
      <div
        className="hidden items-center gap-3 px-5 sm:flex"
        style={{ height: ROW_H }}
      >
        <span className="tnum w-[58px] shrink-0 text-low">{fmtClock(e.ts)}</span>
        <span className={cn("tnum w-8 shrink-0 font-medium", statusTone(e.status))}>
          {e.status}
        </span>
        <span className="flex w-[130px] shrink-0 items-center gap-1.5 text-mid">
          <ProviderDot provider={e.provider} />
          <span className="truncate" title={e.accountId}>
            {label ?? e.accountId}
          </span>
        </span>
        <span className="min-w-0 flex-1 truncate text-hi" title={e.errorKind ?? undefined}>
          {e.model}
        </span>
        <span
          className="hidden w-[150px] shrink-0 truncate text-low lg:block"
          title={e.keyName ? `key: ${e.keyName}` : undefined}
        >
          {e.endpoint}
          {e.keyName ? ` · ${e.keyName}` : ""}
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
      </div>
    </motion.div>
  );
}

export default function LiveFeedPage() {
  const [events, setEvents] = useState<RequestEvent[]>([]);
  const [paused, setPaused] = useState(false);
  const [pending, setPending] = useState<RequestEvent[]>([]);
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [providerFilter, setProviderFilter] = useState<ProviderFilter>("all");
  const [connected, setConnected] = useState(false);
  const [labels, setLabels] = useState<Record<string, string>>({});

  const pausedRef = useRef(paused);
  useEffect(() => {
    pausedRef.current = paused;
  }, [paused]);
  const listRef = useRef<HTMLDivElement | null>(null);
  const prevLen = useRef(events.length);

  // Backlog for instant history + account labels.
  useEffect(() => {
    let alive = true;
    api.events
      .recent(60)
      .then((evts) => alive && setEvents((list) => [...evts.slice(-60), ...list].slice(0, MAX_ROWS)))
      .catch(() => {});
    api.accounts
      .list()
      .then((accs) => {
        if (!alive) return;
        const map: Record<string, string> = {};
        for (const a of accs) map[a.id] = a.label;
        setLabels(map);
      })
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, []);

  // Live stream (SSE; EventSource reconnects on its own).
  useEffect(() => {
    return api.events.stream(
      (e) => {
        if (pausedRef.current) {
          setPending((p) => [e, ...p].slice(0, MAX_ROWS));
        } else {
          setEvents((list) => [e, ...list].slice(0, MAX_ROWS));
        }
      },
      {
        onOpen: () => setConnected(true),
        onError: () => setConnected(false),
      },
    );
  }, []);

  // keep reading position stable while new rows land on top
  useLayoutEffect(() => {
    const el = listRef.current;
    if (!el) return;
    const delta = events.length - prevLen.current;
    prevLen.current = events.length;
    const rowH = window.matchMedia("(min-width: 640px)").matches ? ROW_H : ROW_H_MOBILE;
    if (delta > 0 && el.scrollTop > 8) {
      el.scrollTop += delta * rowH;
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
          <div className="flex w-full flex-wrap items-center gap-2">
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
            <div className="ml-auto sm:ml-0">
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
          </div>
        }
      />

      <div className="overflow-hidden rounded-lg border border-line bg-bg1">
        <div className="flex h-11 items-center justify-between border-b border-line px-4 sm:px-5">
          <span className="flex items-center gap-2 text-[12px] text-mid">
            <motion.span
              className={cn("size-1.5 rounded-full", connected ? "bg-ok" : "bg-warn")}
              animate={{ scale: [1, 1.5, 1], opacity: [1, 0.55, 1] }}
              transition={{ duration: 2, repeat: Infinity, ease: "easeInOut" }}
            />
            {paused ? "Paused" : connected ? "Connected" : "Reconnecting"}
            <span className="hidden font-mono text-[11px] text-low md:inline">
              /api/admin/events/stream
            </span>
          </span>
          <span className="tnum font-mono text-[11px] text-low">{shown.length} events</span>
        </div>

        <div
          ref={listRef}
          className="h-[calc(100dvh-400px)] min-h-[320px] overflow-y-auto overscroll-contain sm:h-[calc(100dvh-340px)] sm:min-h-[420px] lg:h-[calc(100vh-300px)]"
          role="log"
          aria-live="off"
          aria-label="Request stream"
        >
          {shown.length === 0 ? (
            <div className="p-6 sm:p-8">
              <EmptyState
                title={events.length === 0 ? "Waiting for the first request" : "No events match this filter"}
                body={
                  events.length === 0
                    ? "Point a client at /v1/chat/completions or /v1/messages — every served request lands here in real time."
                    : "Loosen the status or provider filter, or wait for the next request."
                }
              />
            </div>
          ) : (
            shown.map((e) => <FeedRow key={e.id} e={e} label={labels[e.accountId]} />)
          )}
        </div>
      </div>
    </Page>
  );
}
