import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { Usage, UsageRange } from "../api/types";
import { Page, PageLoading, StatsSkeleton, Skeleton } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Segmented } from "../components/Segmented";
import { AreaChart } from "../components/charts/AreaChart";
import { HBars } from "../components/charts/HBars";
import { ProviderDot } from "../components/Status";
import { EmptyState } from "../components/EmptyState";
import { fmtInt, fmtTok } from "../lib/format";

const RANGES: Array<{ value: UsageRange; label: string }> = [
  { value: "24h", label: "24 hours" },
  { value: "7d", label: "7 days" },
  { value: "30d", label: "30 days" },
];

export default function UsagePage() {
  const [range, setRange] = useState<UsageRange>("24h");
  const [data, setData] = useState<Usage | null>(null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    let alive = true;
    api
      .usage(range)
      .then((u) => {
        if (!alive) return;
        setData(u);
        setFailed(false);
      })
      .catch(() => {
        if (alive) setFailed(true);
      });
    return () => {
      alive = false;
    };
  }, [range]);

  const loading = data === null || data.range !== range;
  if (data === null && loading)
    return (
      <div className="flex flex-col gap-4">
        <div className="h-8 w-52 animate-pulse rounded-md bg-bg2/60" />
        <StatsSkeleton />
        <div className="rounded-lg border border-line bg-bg1 p-4 sm:p-5">
          <Skeleton className="h-48 w-full" />
        </div>
      </div>
    );
  if (data === null && failed) {
    return (
      <Page>
        <PageHeader
          title="Usage"
          description="Burn rates by account and model, straight from the request log."
          actions={<Segmented options={RANGES} value={range} onChange={setRange} />}
        />
        <Panel bodyClassName="p-2">
          <EmptyState
            title="Could not load usage"
            body="The engine may not have a usage store configured. Try again."
          />
        </Panel>
      </Page>
    );
  }
  if (!data) return <PageLoading rows={4} />;

  const t = data.totals;
  const maxModelReq = Math.max(...data.byModel.map((m) => m.requests), 1);
  const empty = t.requests === 0;

  return (
    <Page>
      <PageHeader
        title="Usage"
        description="Burn rates by account and model, straight from the request log."
        actions={<Segmented options={RANGES} value={range} onChange={setRange} />}
      />

      {empty ? (
        <Panel bodyClassName="p-2">
          <EmptyState
            title="No requests in this window"
            body="Once traffic rides the proxy every served request lands here — per model, per account."
          />
        </Panel>
      ) : (
        <>
          <div
            className={`grid grid-cols-2 gap-px overflow-hidden rounded-lg border border-line bg-line sm:grid-cols-4 transition-opacity duration-200 ${loading ? "opacity-60" : ""}`}
          >
            {[
              { label: "Requests", value: fmtInt(t.requests) },
              { label: "Tokens in", value: fmtTok(t.tokensIn) },
              { label: "Tokens out", value: fmtTok(t.tokensOut) },
              { label: "Errors", value: fmtInt(t.errors) },
            ].map((s) => (
              <div key={s.label} className="bg-bg1 px-5 py-4">
                <p className="text-[12px] text-mid">{s.label}</p>
                <p className="tnum mt-1 font-mono text-[19px] font-medium text-hi">{s.value}</p>
              </div>
            ))}
          </div>

          <Panel title="Requests over time" className="mt-4">
            <AreaChart
              points={data.series.map((b) => ({ t: b.t, v: b.requests }))}
              secondary={data.series.map((b) => ({ t: b.t, v: b.errors }))}
              primaryLabel="requests"
              secondaryLabel="errors"
              formatValue={fmtInt}
            />
          </Panel>

          {data.byModel.length > 0 && (
            <Panel title="By model" className="mt-4" bodyClassName="p-0">
              {/* phones: compact card per model */}
              <ul className="divide-y divide-line sm:hidden">
                {data.byModel.map((m) => (
                  <li key={m.model} className="px-4 py-3.5">
                    <div className="flex items-baseline justify-between gap-3">
                      <span className="min-w-0 truncate font-mono text-[12.5px] text-hi">
                        {m.model}
                      </span>
                      <span className="tnum shrink-0 font-mono text-[12.5px] text-mid">
                        {fmtInt(m.requests)}
                      </span>
                    </div>
                    <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-bg3">
                      <div
                        className="h-full rounded-full bg-accent/70"
                        style={{ width: `${(m.requests / maxModelReq) * 100}%` }}
                      />
                    </div>
                    <div className="tnum mt-1.5 flex justify-between font-mono text-[11px] text-low">
                      <span>{fmtTok(m.tokensIn + m.tokensOut)} tokens</span>
                      <span>{m.errors > 0 ? `${fmtInt(m.errors)} err` : "clean"}</span>
                    </div>
                  </li>
                ))}
              </ul>

              {/* sm and up: the table */}
              <div className="hidden overflow-x-auto sm:block">
                <table className="w-full text-[13px]">
                  <thead>
                    <tr className="border-b border-line text-left text-[11px] text-low">
                      <th className="px-5 py-3 font-normal">Model</th>
                      <th className="px-5 py-3 font-normal">Share</th>
                      <th className="px-5 py-3 text-right font-normal">Requests</th>
                      <th className="px-5 py-3 text-right font-normal">Tokens</th>
                      <th className="px-5 py-3 text-right font-normal">Errors</th>
                    </tr>
                  </thead>
                  <tbody className="divide-y divide-line">
                    {data.byModel.map((m) => (
                      <tr key={m.model} className="transition-colors hover:bg-bg2/40">
                        <td className="px-5 py-3 font-mono text-[12.5px] text-hi">{m.model}</td>
                        <td className="w-40 px-5 py-3">
                          <div className="h-1.5 w-full overflow-hidden rounded-full bg-bg3">
                            <div
                              className="h-full rounded-full bg-accent/70"
                              style={{ width: `${(m.requests / maxModelReq) * 100}%` }}
                            />
                          </div>
                        </td>
                        <td className="tnum px-5 py-3 text-right font-mono text-[12.5px] text-mid">
                          {fmtInt(m.requests)}
                        </td>
                        <td className="tnum px-5 py-3 text-right font-mono text-[12.5px] text-mid">
                          {fmtTok(m.tokensIn + m.tokensOut)}
                        </td>
                        <td className="tnum px-5 py-3 text-right font-mono text-[12.5px] text-mid">
                          {fmtInt(m.errors)}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            </Panel>
          )}

          {data.byAccount.length > 0 && (
            <Panel title="Share by account" className="mt-4">
              <HBars
                rows={data.byAccount.map((a) => ({
                  label: (
                    <span className="flex items-center gap-2">
                      <ProviderDot provider={a.provider} />
                      {a.label}
                    </span>
                  ),
                  value: a.requests,
                }))}
                formatValue={fmtInt}
              />
            </Panel>
          )}
        </>
      )}
    </Page>
  );
}
