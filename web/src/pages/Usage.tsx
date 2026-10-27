import { useEffect, useState } from "react";
import { api } from "../api/client";
import type { Usage, UsageRange } from "../api/types";
import { Page, PageLoading } from "../components/Page";
import { PageHeader, Panel } from "../components/Panel";
import { Segmented } from "../components/Segmented";
import { AreaChart } from "../components/charts/AreaChart";
import { HBars } from "../components/charts/HBars";
import { WindowRows } from "../components/WindowRows";
import { ProviderDot } from "../components/Status";
import { fmtInt, fmtLatency, fmtPct, fmtTok } from "../lib/format";

const RANGES: Array<{ value: UsageRange; label: string }> = [
  { value: "24h", label: "24 hours" },
  { value: "7d", label: "7 days" },
  { value: "30d", label: "30 days" },
];

export default function UsagePage() {
  const [range, setRange] = useState<UsageRange>("24h");
  const [data, setData] = useState<Usage | null>(null);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    let alive = true;
    setLoading(true);
    api.usage(range).then((u) => {
      if (!alive) return;
      setData(u);
      setLoading(false);
    });
    return () => {
      alive = false;
    };
  }, [range]);

  if (!data) return <PageLoading rows={4} />;

  const t = data.totals;
  const maxModelReq = Math.max(...data.byModel.map((m) => m.requests), 1);

  return (
    <Page>
      <PageHeader
        title="Usage"
        description="Burn rates by account and model across the quota windows."
        actions={<Segmented options={RANGES} value={range} onChange={setRange} />}
      />

      <div
        className={`grid grid-cols-2 gap-px overflow-hidden rounded-lg border border-line bg-line sm:grid-cols-3 lg:grid-cols-5 transition-opacity duration-200 ${loading ? "opacity-60" : ""}`}
      >
        {[
          { label: "Requests", value: fmtInt(t.requests) },
          { label: "Tokens in", value: fmtTok(t.tokensIn) },
          { label: "Tokens out", value: fmtTok(t.tokensOut) },
          { label: "Errors", value: fmtInt(t.errors) },
          { label: "Avg latency", value: fmtLatency(t.avgLatencyMs) },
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

      <Panel title="By model" className="mt-4" bodyClassName="p-0">
        <div className="overflow-x-auto">
          <table className="w-full text-[13px]">
          <thead>
            <tr className="border-b border-line text-left text-[11px] text-low">
              <th className="px-5 py-3 font-normal">Model</th>
              <th className="hidden px-5 py-3 font-normal sm:table-cell">Share</th>
              <th className="px-5 py-3 text-right font-normal">Requests</th>
              <th className="px-5 py-3 text-right font-normal">Tokens</th>
              <th className="hidden px-5 py-3 text-right font-normal md:table-cell">Avg latency</th>
              <th className="px-5 py-3 text-right font-normal">Errors</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {data.byModel.map((m) => (
              <tr key={m.model} className="transition-colors hover:bg-bg2/40">
                <td className="px-5 py-3 font-mono text-[12.5px] text-hi">{m.model}</td>
                <td className="hidden w-40 px-5 py-3 sm:table-cell">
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
                <td className="tnum hidden px-5 py-3 text-right font-mono text-[12.5px] text-mid md:table-cell">
                  {fmtLatency(m.avgLatencyMs)}
                </td>
                <td className="tnum px-5 py-3 text-right font-mono text-[12.5px] text-mid">
                  {fmtPct(m.errorPct)}
                </td>
              </tr>
            ))}
          </tbody>
          </table>
        </div>
      </Panel>

      <div className="mt-4 grid grid-cols-1 gap-4 xl:grid-cols-2">
        <Panel title="Share by account">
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
        <Panel title="Quota windows">
          <WindowRows rows={data.windows.map((w) => ({ ...w, id: w.accountId }))} />
        </Panel>
      </div>
    </Page>
  );
}
