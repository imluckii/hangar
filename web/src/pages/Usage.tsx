import { useEffect, useRef, useState } from "react";
import { api } from "../api/client";
import type { Usage, UsageRange } from "../api/types";
import { Page, PageError, PageLoading, LoadError } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Button } from "../components/Button";
import { Segmented } from "../components/Segmented";
import { AreaChart } from "../components/charts/AreaChart";
import { fmtInt, fmtPct, fmtTok } from "../lib/format";
import { useInterval } from "../lib/hooks";
const ranges = [
  { value: "24h" as const, label: "24 hours" },
  { value: "7d" as const, label: "7 days" },
  { value: "30d" as const, label: "30 days" },
];
export default function UsagePage() {
  const [range, setRange] = useState<UsageRange>("24h"),
    [data, setData] = useState<Usage | null>(null),
    [error, setError] = useState<string | null>(null),
    [busy, setBusy] = useState(false);
  const current = useRef(range);
  useEffect(() => {
    current.current = range;
  }, [range]);
  const sequence = useRef(0);
  const load = async () => {
    const r = current.current,
      id = ++sequence.current;
    setBusy(true);
    try {
      const result = await api.usage(r);
      if (id === sequence.current && r === current.current) {
        setData(result);
        setError(null);
      }
    } catch (e) {
      if (id === sequence.current)
        setError(
          e instanceof Error ? e.message : "Couldn’t load usage. Try again.",
        );
    } finally {
      if (id === sequence.current) setBusy(false);
    }
  };
  useEffect(() => {
    void load();
    return () => {
      sequence.current++;
    };
  }, [range]);
  useInterval(() => void load(), 60000);
  if (!data)
    return error ? (
      <PageError title="Usage" message={error} onRetry={() => void load()} />
    ) : (
      <PageLoading />
    );
  const label = ranges.find((r) => r.value === data.range)?.label;
  const t = data.totals;
  const pending = data.range !== range;
  return (
    <Page>
      <PageHeader
        title="Usage"
        description="Understand traffic, token use and errors across the pool."
      />
      <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
        <Segmented
          ariaLabel="Usage time range"
          options={ranges}
          value={range}
          onChange={setRange}
        />
        <Button disabled={busy} onClick={() => void load()}>
          {busy ? "Refreshing" : "Refresh"}
        </Button>
      </div>
      {error && <LoadError message={error} onRetry={() => void load()} />}
      {pending && (
        <p role="status" className="mb-3 text-small text-mid">
          {error
            ? `Showing the last ${label}.`
            : `Loading ${ranges.find((r) => r.value === range)?.label}…`}
        </p>
      )}
      <Panel>
        <div className="flex flex-wrap items-end justify-between gap-4">
          <div>
            <p className="text-caption text-mid">
              Requests in the last {label}
            </p>
            <p className="metric mt-2">{fmtInt(t.requests)}</p>
          </div>
          <div className="text-small leading-6 text-mid">
            <p>
              {fmtTok(t.tokensIn)} tokens in / {fmtTok(t.tokensOut)} out
            </p>
            <p>
              {t.requests
                ? `${fmtPct((t.errors / t.requests) * 100)} errors`
                : "No requests yet"}
              {t.tokensIn > 0
                ? ` / ${fmtPct((t.cached / t.tokensIn) * 100, 0)} input cached`
                : ""}
            </p>
          </div>
        </div>
        <div className="mt-5">
          {t.requests ? (
            <AreaChart
              points={data.series.map((b) => ({ t: b.t, v: b.requests }))}
              secondary={data.series.map((b) => ({ t: b.t, v: b.errors }))}
              primaryLabel="Requests"
              secondaryLabel="Errors"
              label={`Requests and errors in the last ${label}`}
              formatValue={fmtInt}
              height={248}
              mobileHeight={192}
            />
          ) : (
            <p className="py-6 text-small text-mid">
              No traffic in this range. Point a client at the proxy to start
              recording usage.
            </p>
          )}
        </div>
      </Panel>
      {data.byModel.length > 0 && (
        <section className="mt-6">
          <h2 className="mb-3 text-lead font-medium">By model</h2>
          <div className="work-list">
            {data.byModel.map((m) => (
              <article key={m.model} className="p-4 md:p-5">
                <div className="flex items-start justify-between gap-3">
                  <p
                    className="min-w-0 truncate font-mono text-small"
                    title={m.model}
                  >
                    {m.model}
                  </p>
                  <p className="shrink-0 text-small tnum">
                    {fmtInt(m.requests)}{" "}
                    <span className="text-low">requests</span>
                  </p>
                </div>
                <div className="mt-3 h-1 overflow-hidden rounded-full bg-bg3">
                  <div
                    className="h-full bg-accent/70"
                    style={{
                      width: `${Math.max(1, (m.requests / Math.max(t.requests, 1)) * 100)}%`,
                    }}
                  />
                </div>
                <p className="mt-3 text-caption text-low">
                  {fmtTok(m.tokensIn)} in / {fmtTok(m.tokensOut)} out
                  {m.errors ? ` / ${fmtInt(m.errors)} errors` : ""}
                </p>
              </article>
            ))}
          </div>
        </section>
      )}
      {data.byAccount.length > 0 && (
        <section className="mt-6">
          <h2 className="mb-3 text-lead font-medium">By account</h2>
          <div className="work-list">
            {data.byAccount.map((a) => (
              <article
                key={a.accountId}
                className="flex items-center justify-between gap-3 p-4 md:p-5"
              >
                <div className="min-w-0">
                  <p className="truncate text-small" title={a.label}>
                    {a.label}
                  </p>
                  <p className="mt-2 text-caption text-low">{a.provider}</p>
                </div>
                <p className="text-right text-small tnum">
                  {fmtInt(a.requests)} requests
                  <span className="mt-2 block text-caption text-low">
                    {fmtTok(a.tokens)} tokens
                  </span>
                </p>
              </article>
            ))}
          </div>
        </section>
      )}
    </Page>
  );
}
