import { preferences } from "../lib/storage";
import { useLayoutEffect, useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import type { Provider, RequestEvent } from "../api/types";
import { Page, LoadError, RowsSkeleton } from "../components/Page";
import { PageHeader } from "../components/Panel";
import { Button } from "../components/Button";
import { Segmented } from "../components/Segmented";
import { fmtLatency, fmtTok, relTime } from "../lib/format";
import { useNow } from "../lib/hooks";
type Connection = "connecting" | "live" | "reconnecting" | "disconnected";
const cap = 200;
const merge = (a: RequestEvent[], b: RequestEvent[]) => {
  const seen = new Set<string>();
  return [...a, ...b]
    .filter((e) => {
      if (seen.has(e.id)) return false;
      seen.add(e.id);
      return true;
    })
    .sort((x, y) => +new Date(y.ts) - +new Date(x.ts))
    .slice(0, cap);
};
export default function LiveFeedPage() {
  const [events, setEvents] = useState<RequestEvent[]>([]),
    [pending, setPending] = useState<RequestEvent[]>([]),
    [paused, setPaused] = useState(false),
    [status, setStatus] = useState(
      () => preferences.getItem("hangar-feed-status") ?? "all",
    ),
    [provider, setProvider] = useState<Provider | "all">(
      () =>
        (preferences.getItem("hangar-feed-provider") as Provider | "all") ??
        "all",
    ),
    [account, setAccount] = useState(
      () => preferences.getItem("hangar-feed-account") ?? "all",
    ),
    [model, setModel] = useState(
      () => preferences.getItem("hangar-feed-model") ?? "all",
    ),
    [connection, setConnection] = useState<Connection>("connecting"),
    [attempt, setAttempt] = useState(0),
    [filters, setFilters] = useState(false),
    [loading, setLoading] = useState(true),
    [labels, setLabels] = useState<Record<string, string>>({}),
    [error, setError] = useState<string | null>(null);
  useEffect(() => {
    preferences.setItem("hangar-feed-status", status);
    preferences.setItem("hangar-feed-provider", provider);
    preferences.setItem("hangar-feed-account", account);
    preferences.setItem("hangar-feed-model", model);
  }, [status, provider, account, model]);
  const held = useRef(false);
  const [streamed, setStreamed] = useState(new Set<string>());
  const now = useNow(15000);
  // New rows land at the top; keep the reader's place when scrolled away.
  const logRef = useRef<HTMLDivElement | null>(null);
  const scrollMemo = useRef({ height: 0, top: 0 });
  useLayoutEffect(() => {
    const el = logRef.current;
    if (!el) return;
    const prev = scrollMemo.current;
    const grew = el.scrollHeight - prev.height;
    if (prev.height > 0 && grew > 0 && prev.top > 0)
      el.scrollTop = prev.top + grew;
    scrollMemo.current = { height: el.scrollHeight, top: el.scrollTop };
  });
  const [copiedId, setCopiedId] = useState<string | null>(null);
  const copyId = async (id: string) => {
    try {
      await navigator.clipboard.writeText(id);
      setCopiedId(id);
      setTimeout(
        () => setCopiedId((current) => (current === id ? null : current)),
        1200,
      );
    } catch {
      /* clipboard unavailable; the id stays visible in the row */
    }
  };
  const backlog = () => {
    setLoading(true);
    return api.events
      .recent(cap)
      .then((e) => {
        setEvents((list) => merge(list, e));
        setError(null);
      })
      .catch((e) => setError(e.message))
      .finally(() => setLoading(false));
  };
  useEffect(() => {
    void backlog();
    api.accounts
      .list()
      .then((a) => setLabels(Object.fromEntries(a.map((v) => [v.id, v.label]))))
      .catch(() => {});
  }, []);
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout>;
    setConnection("connecting");
    const stop = api.events.stream(
      (e) => {
        if (held.current) setPending((p) => merge([e], p));
        else {
          setStreamed(
            (previous) => new Set([...previous].slice(-(cap - 1)).concat(e.id)),
          );
          setEvents((list) => merge([e], list));
        }
      },
      {
        onOpen: () => {
          clearTimeout(timer);
          setConnection("live");
        },
        onError: (closed) => {
          setConnection(closed ? "disconnected" : "reconnecting");
          clearTimeout(timer);
          timer = setTimeout(() => setConnection("disconnected"), 15000);
        },
      },
    );
    return () => {
      clearTimeout(timer);
      stop();
    };
  }, [attempt]);
  const shown = events.filter(
    (e) =>
      (status === "all" ||
        (status === "ok" ? e.status < 400 : e.status >= 400)) &&
      (provider === "all" || e.provider === provider) &&
      (account === "all" || e.accountId === account) &&
      (model === "all" || e.model === model),
  );
  const filterCount = [status, provider, account, model].filter(
    (value) => value !== "all",
  ).length;
  const clearFilters = () => {
    setStatus("all");
    setProvider("all");
    setAccount("all");
    setModel("all");
  };
  const togglePause = () => {
    if (paused) {
      setEvents((list) => merge(pending, list));
      setPending([]);
    }
    held.current = !paused;
    setPaused(!paused);
  };
  return (
    <Page>
      <PageHeader
        title="Live feed"
        description="Inspect completed requests as they arrive."
        actions={
          <Segmented
            ariaLabel="Filter by status"
            options={[
              { value: "all", label: "All" },
              { value: "ok", label: "Successful" },
              { value: "err", label: "Errors" },
            ]}
            value={status}
            onChange={setStatus}
          />
        }
      />
      {error && <LoadError message={error} onRetry={() => void backlog()} />}
      <section className="card overflow-hidden">
        <div className="flex flex-wrap items-center justify-between gap-3 p-4 md:p-5">
          <div className="flex items-center gap-2 text-small">
            <span
              className={`size-2 rounded-full ${connection === "live" && !paused ? "bg-ok live-dot" : "bg-warn"}`}
            />
            <span role="status">
              {paused
                ? "Paused"
                : connection === "live"
                  ? "Connected"
                  : connection === "connecting"
                    ? "Connecting"
                    : connection === "reconnecting"
                      ? "Reconnecting"
                      : "Disconnected"}
            </span>
            {paused && <span className="text-low">Display paused</span>}
          </div>
          <div className="flex flex-wrap gap-2">
            {connection === "disconnected" && (
              <Button size="sm" onClick={() => setAttempt((n) => n + 1)}>
                Reconnect
              </Button>
            )}
            <Button
              size="sm"
              variant="ghost"
              aria-expanded={filters}
              onClick={() => setFilters(!filters)}
            >
              Filters{filterCount ? ` (${filterCount})` : ""}
            </Button>
            <Button size="sm" onClick={togglePause}>
              {paused
                ? `Resume${pending.length ? ` (${pending.length} new)` : ""}`
                : "Pause"}
            </Button>
          </div>
        </div>
        {connection === "disconnected" && (
          <p className="px-4 pb-4 text-small text-warn md:px-5">
            The live connection is down. Reconnect to receive new requests.
          </p>
        )}
        {filters && (
          <div className="grid grid-cols-1 gap-3 border-t border-line p-4 sm:grid-cols-3 md:p-5">
            {[
              {
                label: "Provider",
                value: provider,
                change: (v: string) => setProvider(v as Provider | "all"),
                options: [...new Set(events.map((e) => e.provider))]
                  .sort()
                  .map((v) => [v, v]),
              },
              {
                label: "Account",
                value: account,
                change: setAccount,
                options: [
                  ...new Set([
                    ...Object.keys(labels),
                    ...events.map((e) => e.accountId),
                  ]),
                ].map((id) => [id, labels[id] ?? id]),
              },
              {
                label: "Model",
                value: model,
                change: setModel,
                options: [...new Set(events.map((e) => e.model))]
                  .sort()
                  .map((id) => [id, id]),
              },
            ].map((f) => (
              <label key={f.label} className="min-w-0 text-caption text-mid">
                {f.label}
                <select
                  aria-label={f.label}
                  value={f.value}
                  onChange={(e) => f.change(e.target.value)}
                  className="mt-1.5 h-11 w-full rounded-md border border-line2 bg-bg0 px-3 text-base"
                >
                  <option value="all">All</option>
                  {f.options.map(([value, label]) => (
                    <option key={value} value={value}>
                      {label}
                    </option>
                  ))}
                </select>
              </label>
            ))}
            <Button size="sm" variant="ghost" onClick={clearFilters}>
              Clear filters
            </Button>
          </div>
        )}
        <div
          ref={logRef}
          role="log"
          aria-label="Request stream"
          aria-live="off"
          className="max-h-[650px] min-h-64 overflow-y-auto border-t border-line"
        >
          {shown.map((e) => (
            <button
              type="button"
              key={e.id}
              aria-label={`Copy request id for ${e.model}, status ${e.status}`}
              onClick={() => void copyId(e.id)}
              title={`Click to copy request id ${e.id}`}
              className={`block w-full cursor-pointer border-b border-line px-4 py-3 text-left select-none last:border-0 hover:bg-bg2/40 md:px-5 ${streamed.has(e.id) ? "feed-enter" : ""}`}
            >
              <div className="flex items-center gap-3">
                <span
                  className={`w-9 shrink-0 text-small tnum ${e.status < 400 ? "text-ok" : e.status === 429 ? "text-warn" : "text-err"}`}
                >
                  {e.status}
                </span>
                {copiedId === e.id && (
                  <span className="shrink-0 text-caption font-medium text-ok">
                    Request id copied
                  </span>
                )}
                <p
                  className="min-w-0 flex-1 truncate font-mono text-caption"
                  title={e.model}
                >
                  {e.model}
                </p>
                <span className="shrink-0 text-caption text-mid tnum">
                  {fmtLatency(e.latencyMs)}
                </span>
              </div>
              <div className="mt-2 flex min-w-0 flex-wrap items-center justify-between gap-x-3 gap-y-2 text-caption text-low">
                <p
                  className="min-w-0 truncate"
                  title={`${e.accountId} / ${e.endpoint}${e.keyName ? ` / ${e.keyName}` : ""}`}
                >
                  {relTime(e.ts, now)} <span className="mx-2">/</span>
                  {labels[e.accountId] ?? e.accountId}
                </p>
                <p className="shrink-0 tnum">
                  {fmtTok(e.tokensIn)} tokens in / {fmtTok(e.tokensOut)} out
                </p>
              </div>
              <p className="mt-2 truncate text-fine text-low">
                {e.endpoint}
                {e.keyName ? ` / ${e.keyName}` : ""}
                {e.errorKind ? ` / ${e.errorKind}` : ""}
              </p>
            </button>
          ))}
          {loading && events.length === 0 && (
            <div
              className="p-4 md:p-5"
              role="status"
              aria-label="Loading requests"
            >
              <RowsSkeleton rows={4} />
            </div>
          )}
          {!loading && !error && shown.length === 0 && (
            <div className="p-5">
              <p className="text-body">
                {filterCount ? "No matching requests" : "No requests yet"}
              </p>
              <p className="mt-2 text-small leading-6 text-mid">
                {filterCount
                  ? "Clear the filters to see recent requests."
                  : "Send a request through the proxy. Completed requests will appear here."}
              </p>
              {filterCount > 0 && (
                <Button className="mt-3" onClick={clearFilters}>
                  Clear filters
                </Button>
              )}
            </div>
          )}
        </div>
      </section>
      <p className="mt-3 text-caption text-low">
        {loading
          ? "Loading recent requests… "
          : `Showing ${shown.length} ${shown.length === 1 ? "request" : "requests"}. `}
        The feed keeps the last {cap}; pausing holds up to {cap} new requests.
      </p>
    </Page>
  );
}
