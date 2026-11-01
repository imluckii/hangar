import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { ChevronDown, Pause, Play } from "lucide-react";
import { api } from "../api/client";
import type { Provider, RequestEvent } from "../api/types";
import { Page } from "../components/Page";
import { PageHeader } from "../components/Panel";
import { Button } from "../components/Button";
import { Segmented } from "../components/Segmented";
import { EmptyState } from "../components/EmptyState";
import { ProviderDot } from "../components/Status";
import { fmtClock, fmtLatency, fmtTok, plural } from "../lib/format";
import { cn } from "../lib/cn";

const ROW_H = 36;
const ROW_H_MOBILE = 52;
const MAX_ROWS = 200;
/** LLM streams legitimately run for seconds; only flag real outliers. */
const SLOW_MS = 10_000;

type StatusFilter = "all" | "ok" | "err";
type ProviderFilter = "all" | Provider;

/** Status chip: tinted background + the number itself, readable at a glance. */
function StatusChip({ status }: { status: number }) {
  return (
    <span
      className={cn(
        "tnum inline-flex h-[18px] w-9 shrink-0 items-center justify-center rounded-sm text-micro font-medium",
        status < 300
          ? "bg-ok/10 text-ok"
          : status === 429
            ? "bg-warn/10 text-warn"
            : "bg-err/10 text-err",
      )}
    >
      {status}
    </span>
  );
}

/** One feed row. Phones get a compact two-line layout, sm+ the full grid. */
function FeedRow({ e, label }: { e: RequestEvent; label: string | undefined }) {
  return (
    <div className="border-b border-line/60 font-mono text-fine hover:bg-bg2/40">
      {/* phone: two compact lines */}
      <div className="flex min-h-[44px] flex-col justify-center gap-0.5 px-4 py-1.5 sm:hidden">
        <div className="flex items-center gap-2">
          <StatusChip status={e.status} />
          <span className="min-w-0 flex-1 truncate text-hi" title={e.errorKind ?? e.model}>
            {e.model}
          </span>
          <span className={cn("tnum shrink-0", e.latencyMs > SLOW_MS ? "text-warn" : "text-mid")}>
            {fmtLatency(e.latencyMs)}
          </span>
        </div>
        <div className="flex min-w-0 items-center gap-2 text-micro text-low">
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
      <div className="hidden items-center gap-3 px-5 sm:flex" style={{ height: ROW_H }}>
        <span className="tnum w-[58px] shrink-0 text-low">{fmtClock(e.ts)}</span>
        <StatusChip status={e.status} />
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
            e.latencyMs > SLOW_MS ? "text-warn" : "text-mid",
          )}
        >
          {fmtLatency(e.latencyMs)}
        </span>
      </div>
    </div>
  );
}

function FilterSelect({
  label,
  value,
  onChange,
  options,
}: {
  label: string;
  value: string;
  onChange: (v: string) => void;
  options: Array<{ value: string; label: string }>;
}) {
  return (
    <select
      aria-label={label}
      value={value}
      onChange={(e) => onChange(e.target.value)}
      // 16px on phones: iOS zooms any smaller focused form control
      className="hit h-11 max-w-56 cursor-pointer rounded-md border border-line bg-bg0 px-2.5 text-base text-mid sm:h-8 sm:max-w-none sm:text-caption"
    >
      {options.map((o) => (
        <option key={o.value} value={o.value}>
          {o.label}
        </option>
      ))}
    </select>
  );
}

export default function LiveFeedPage() {
  const [events, setEvents] = useState<RequestEvent[]>([]);
  const [paused, setPaused] = useState(false);
  const [pending, setPending] = useState<RequestEvent[]>([]);
  const [statusFilter, setStatusFilter] = useState<StatusFilter>("all");
  const [providerFilter, setProviderFilter] = useState<ProviderFilter>("all");
  const [accountFilter, setAccountFilter] = useState("all");
  const [modelFilter, setModelFilter] = useState("all");
  const [connected, setConnected] = useState(false);
  const [labels, setLabels] = useState<Record<string, string>>({});
  const [filtersOpen, setFiltersOpen] = useState(false);

  const pausedRef = useRef(paused);
  useEffect(() => {
    pausedRef.current = paused;
  }, [paused]);
  const listRef = useRef<HTMLDivElement | null>(null);
  const prevLen = useRef(events.length);

  // Backlog for instant history + account labels. The backlog order is not
  // guaranteed; sort so the newest request is always the first row.
  useEffect(() => {
    let alive = true;
    api.events
      .recent(60)
      .then((evts) =>
        alive &&
        setEvents((list) => {
          const asc = [...evts].sort((a, b) => +new Date(a.ts) - +new Date(b.ts));
          return [...asc.reverse().slice(0, 60), ...list].slice(0, MAX_ROWS);
        }),
      )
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
    requestAnimationFrame(() => listRef.current?.scrollTo({ top: 0 }));
  };

  const models = [...new Set(events.map((e) => e.model))].sort();
  const accountOptions = [
    { value: "all", label: "Account: all" },
    ...Object.entries(labels).map(([id, name]) => ({ value: id, label: `Account: ${name}` })),
  ];
  const modelOptions = [
    { value: "all", label: "Model: all" },
    ...models.map((m) => ({ value: m, label: `Model: ${m}` })),
  ];

  const shown = events.filter((e) => {
    if (statusFilter === "ok" && e.status >= 400) return false;
    if (statusFilter === "err" && e.status < 400) return false;
    if (providerFilter !== "all" && e.provider !== providerFilter) return false;
    if (accountFilter !== "all" && e.accountId !== accountFilter) return false;
    if (modelFilter !== "all" && e.model !== modelFilter) return false;
    return true;
  });

  const extraFilters =
    (providerFilter !== "all" ? 1 : 0) +
    (accountFilter !== "all" ? 1 : 0) +
    (modelFilter !== "all" ? 1 : 0);

  return (
    <Page>
      <PageHeader
        title="Live feed"
        description="Every request as it lands, newest first."
        actions={
          <Segmented
            size="sm"
            ariaLabel="Filter by status"
            options={[
              { value: "all", label: "All" },
              { value: "ok", label: "OK" },
              { value: "err", label: "Errors" },
            ]}
            value={statusFilter}
            onChange={setStatusFilter}
          />
        }
      />

      {/* Status line + the feed's one control (pause), then filters collapsed. */}
      <div className="overflow-hidden rounded-lg border border-line bg-bg1">
        <div className="flex h-11 items-center justify-between gap-3 border-b border-line px-4 sm:px-5">
          <span className="flex items-center gap-2 text-caption text-mid">
            <span
              className={cn(
                "size-1.5 rounded-full",
                paused ? "bg-low" : connected ? "bg-ok" : "bg-warn",
              )}
            />
            {paused ? "Paused" : connected ? "Live" : "Reconnecting"}
          </span>
          <span className="flex items-center gap-3">
            <span className="tnum font-mono text-fine text-low">{plural(shown.length, "event")}</span>
            <button
              type="button"
              onClick={() => setFiltersOpen((v) => !v)}
              aria-expanded={filtersOpen}
              className="hit inline-flex min-h-11 cursor-pointer items-center gap-1 rounded-md px-2 text-caption text-mid transition-colors duration-150 hover:bg-bg2 hover:text-hi sm:min-h-0 sm:py-1"
            >
              Filters
              {extraFilters > 0 && (
                <span className="tnum rounded-full bg-accent/15 px-1.5 py-px font-mono text-fine text-accent">
                  {extraFilters}
                </span>
              )}
              <ChevronDown
                size={13}
                className={cn("transition-transform duration-150", filtersOpen ? "" : "-rotate-90")}
              />
            </button>
            {paused ? (
              <Button
                variant="default"
                size="sm"
                title="Resume — flush the held events into the feed and keep streaming"
                onClick={resume}
              >
                <Play size={12} />
                Resume
                {pending.length > 0 && (
                  <span className="tnum ml-1 rounded-full bg-accent/15 px-1.5 py-px font-mono text-fine text-accent">
                    {pending.length} new
                  </span>
                )}
              </Button>
            ) : (
              <Button
                variant="ghost"
                size="sm"
                title="Pause — holds new events so the list stops moving; nothing is lost"
                onClick={() => setPaused(true)}
              >
                <Pause size={12} />
                Pause
              </Button>
            )}
          </span>
        </div>

        {filtersOpen && (
          <div className="flex flex-wrap items-center gap-2 border-b border-line px-4 py-3 sm:px-5">
            <Segmented
              size="sm"
              ariaLabel="Filter by provider"
              options={[
                { value: "all", label: "All" },
                { value: "codex", label: "Codex" },
                { value: "claude", label: "Claude" },
              ]}
              value={providerFilter}
              onChange={setProviderFilter}
            />
            <FilterSelect
              label="Filter by account"
              value={accountFilter}
              onChange={setAccountFilter}
              options={accountOptions}
            />
            <FilterSelect
              label="Filter by model"
              value={modelFilter}
              onChange={setModelFilter}
              options={modelOptions}
            />
            {extraFilters > 0 && (
              <Button
                variant="ghost"
                size="sm"
                onClick={() => {
                  setProviderFilter("all");
                  setAccountFilter("all");
                  setModelFilter("all");
                }}
              >
                Clear
              </Button>
            )}
          </div>
        )}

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
                title={
                  events.length === 0
                    ? "Waiting for the first request"
                    : "No events match this filter"
                }
                body={
                  events.length === 0
                    ? "Point a client at /v1/chat/completions or /v1/messages — every served request lands here in real time."
                    : "Loosen the filters above, or wait for the next request."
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
