import { preferences } from "../lib/storage";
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
import { StatStrip, TweenNumber } from "../components/Stats";
import { ProviderDot, ProviderTag } from "../components/Status";
import type { Provider } from "../api/types";
const ranges = [
  { value: "24h" as const, label: "24 hours" },
  { value: "7d" as const, label: "7 days" },
  { value: "30d" as const, label: "30 days" },
];
export default function UsagePage() {
  const [metric, setMetric] = useState<"requests" | "tokens">("requests");
  const [range, setRange] = useState<UsageRange>(() => {
      const saved = preferences.getItem("hangar-usage-range");
      return saved === "24h" || saved === "7d" || saved === "30d"
        ? saved
        : "24h";
    }),
    [data, setData] = useState<Usage | null>(null),
    [error, setError] = useState<string | null>(null),
    [busy, setBusy] = useState(false);
  const current = useRef(range);
  useEffect(() => {
    current.current = range;
    preferences.setItem("hangar-usage-range", range);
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
  const formatMetric = metric === "requests" ? fmtInt : fmtTok;
  const providerTotals = new Map<Provider | null, number>();
  for (const a of data.byAccount)
    providerTotals.set(
      a.provider,
      (providerTotals.get(a.provider) ?? 0) +
        (metric === "requests" ? a.requests : a.tokens),
    );
  const attributed = [...providerTotals.values()].reduce((a, b) => a + b, 0);
  return (
    <Page>
      <PageHeader
        title="Usage"
        description="Review request volume, tokens and errors across the pool."
      />
      <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
        <div className="flex flex-wrap items-center gap-3">
          <Segmented
            ariaLabel="Usage metric"
            value={metric}
            onChange={setMetric}
            options={[
              { value: "requests", label: "Requests" },
              { value: "tokens", label: "Tokens" },
            ]}
          />
          <Segmented
            ariaLabel="Usage time range"
            options={ranges}
            value={range}
            onChange={setRange}
          />
        </div>
        <Button
          variant="ghost"
          className="ml-auto"
          disabled={busy}
          onClick={() => void load()}
        >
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
              {metric === "requests" ? "Requests" : "Tokens"} in the last{" "}
              {label}
            </p>
            <p className="metric mt-2 text-accent">
              <TweenNumber
                value={
                  metric === "requests" ? t.requests : t.tokensIn + t.tokensOut
                }
                format={formatMetric}
              />
            </p>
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
              points={data.series.map((b) => ({
                t: b.t,
                v: metric === "requests" ? b.requests : b.tokens,
              }))}
              secondary={
                metric === "requests"
                  ? data.series.map((b) => ({ t: b.t, v: b.errors }))
                  : undefined
              }
              primaryLabel={metric === "requests" ? "Requests" : "Tokens"}
              secondaryLabel={metric === "requests" ? "Errors" : undefined}
              label={`${metric === "requests" ? "Requests and errors" : "Tokens"} in the last ${label}`}
              revealKey={`${range}-${metric}`}
              formatValue={formatMetric}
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
      <div className="mt-3">
        <StatStrip
          items={[
            {
              value: <TweenNumber value={t.tokensOut} format={fmtTok} />,
              label: "Output tokens",
              detail: `${fmtTok(t.tokensIn)} input tokens`,
            },
            {
              value: t.requests ? fmtPct((t.errors / t.requests) * 100) : "—",
              label: "Error rate",
              detail: `${fmtInt(t.errors)} ${t.errors === 1 ? "request" : "requests"} failed`,
            },
            {
              value: t.tokensIn
                ? fmtPct((t.cached / t.tokensIn) * 100, 0)
                : "—",
              label: "Input cached",
              detail: `${fmtTok(t.cached)} cached tokens`,
            },
            {
              value: (
                <TweenNumber
                  value={
                    metric === "requests"
                      ? t.tokensIn + t.tokensOut
                      : t.requests
                  }
                  format={metric === "requests" ? fmtTok : fmtInt}
                />
              ),
              label: metric === "requests" ? "Tokens processed" : "Requests",
              detail:
                metric === "requests"
                  ? `${fmtTok(t.tokensIn)} in / ${fmtTok(t.tokensOut)} out`
                  : `In the last ${label}`,
            },
          ]}
        />
      </div>
      {attributed > 0 && (
        <section className="mt-6">
          <h2 className="mb-3 text-lead font-medium">By provider</h2>
          <Panel>
            <div className="flex flex-col gap-4">
              {[...providerTotals]
                .sort((a, b) => b[1] - a[1])
                .map(([provider, value]) => (
                  <div key={provider}>
                    <div className="mb-2 flex items-center justify-between gap-3 text-caption">
                      <span className="flex items-center gap-2">
                        {provider && <ProviderDot provider={provider} />}
                        {provider ? (
                          <ProviderTag provider={provider} />
                        ) : (
                          "Unattributed"
                        )}
                      </span>
                      <span className="tnum text-mid">
                        {formatMetric(value)} /{" "}
                        {fmtPct((value / attributed) * 100, 0)}
                      </span>
                    </div>
                    <div className="h-1 overflow-hidden rounded-full bg-bg3">
                      <div
                        className="h-full rounded-full"
                        style={{
                          width: `${(value / attributed) * 100}%`,
                          background: `var(--color-${provider === "opencode-go" ? "opencode" : (provider ?? "mid")})`,
                        }}
                      />
                    </div>
                  </div>
                ))}
            </div>
          </Panel>
        </section>
      )}
      {t.requests > 0 && (
        <section className="mt-6">
          <h2 className="mb-3 text-lead font-medium">
            {metric === "requests" ? "Tokens over time" : "Requests over time"}
          </h2>
          <Panel>
            <AreaChart
              points={data.series.map((b) => ({
                t: b.t,
                v: metric === "requests" ? b.tokens : b.requests,
              }))}
              label={
                metric === "requests"
                  ? "Token volume over time"
                  : "Request volume over time"
              }
              primaryLabel={metric === "requests" ? "Tokens" : "Requests"}
              formatValue={metric === "requests" ? fmtTok : fmtInt}
              height={248}
              mobileHeight={192}
              revealKey={range + metric}
            />
          </Panel>
        </section>
      )}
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
                    <span className="text-low">
                      {m.requests === 1 ? "request" : "requests"}
                    </span>
                  </p>
                </div>
                <p className="mt-3 text-caption text-low">
                  {fmtTok(m.tokensIn)} tokens in / {fmtTok(m.tokensOut)} out
                  {m.errors
                    ? ` / ${fmtInt(m.errors)} ${m.errors === 1 ? "error" : "errors"}`
                    : ""}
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
                  <p className="mt-2 text-caption text-low">
                    {a.provider ?? "Account no longer in pool"}
                  </p>
                </div>
                <p className="text-right text-small tnum">
                  {fmtInt(a.requests)}{" "}
                  {a.requests === 1 ? "request" : "requests"}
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
