import { useState, type CSSProperties } from "react";
import type { StreamInsight } from "../../api/types";
import { axisMax } from "../../charts/scale";
import { providerColor } from "../../lib/palette";
import { speedRange, streamTotals, toCount } from "../../lib/insights";
import { fmtInt, fmtMs, fmtPct, fmtRate } from "../../lib/format";
import { BOARD_PEEK_PX, showMore } from "../../lib/fold";
import { Empty, Figure, Fold, RankRow } from "../../components/ui";
import { ModelTitle } from "./ModelTitle";

/** Models on the first view of each streaming card; the rest folds. */
const SHOWN = 6;

/**
 * Streaming quality: the gap chart leads (it is the section's primary
 * chart, and the first card on the page), then what the gaps added up to,
 * then each model's speed and stalls. The bars are not a table: every model
 * shares one scale, so a longer bar is a rougher stream at a glance, and
 * the figures sit on the row so nothing has to be read off an axis.
 */
export function StreamSection({ streams }: { streams: StreamInsight[] }) {
  const [gapsOpen, setGapsOpen] = useState(false);
  const [speedOpen, setSpeedOpen] = useState(false);
  const totals = streamTotals(streams);
  const speed = speedRange(streams);
  // one scale for every bar: the widest p95, snapped nice like the charts
  const scale = axisMax(streams.map((s) => s.gap_p95_ms));
  const bySpeed = [...streams].sort(
    (a, b) => toCount(b.tps_p50) - toCount(a.tps_p50) || toCount(b.streams) - toCount(a.streams),
  );
  const fastest = bySpeed[0] ? toCount(bySpeed[0].tps_p50) : 0;

  if (streams.length === 0) {
    return (
      <div className="card">
        <Empty note="No streamed replies with a gap to measure in this range — a one-token reply has none" />
      </div>
    );
  }

  const gapRow = (s: StreamInsight) => {
    const color = providerColor(s.provider);
    const p50 = Math.max(0, toCount(s.gap_p50_ms));
    const p95 = Math.max(p50, toCount(s.gap_p95_ms));
    return (
      <div key={`${s.provider}/${s.model}`} className="row rank-row !block !py-2.5">
        <div className="flex items-baseline justify-between gap-3">
          <ModelTitle model={s.model} provider={s.provider} grow />
          <span className="tnum text-footnote text-label shrink-0 whitespace-nowrap" title="median gap → 95th-percentile gap">
            {fmtMs(p50)} <span className="text-label3" aria-hidden>→</span> {fmtMs(p95)}
          </span>
        </div>
        <div className="gapbar mt-2" style={{ "--bar": color } as CSSProperties} aria-hidden>
          <i className="p95" style={{ transform: `scaleX(${p95 / scale})` }} />
          <i className="p50" style={{ transform: `scaleX(${p50 / scale})` }} />
        </div>
      </div>
    );
  };

  const stalled = totals.stalled > 0;
  // the title carries the provider dot; the bar takes the provider color alone
  const speedRow = (s: StreamInsight) => (
    <RankRow
      key={`${s.provider}/${s.model}`}
      barColor={providerColor(s.provider)}
      title={<ModelTitle model={s.model} provider={s.provider} />}
      value={`${fmtRate(s.tps_p50)} tok/s`}
      meta={
        <span style={s.stall_requests > 0 ? { color: "var(--color-orange)" } : undefined}>
          {fmtInt(toCount(s.streams))} streams ·{" "}
          {s.stall_requests > 0
            ? `${fmtInt(toCount(s.stall_requests))} stalled · ${fmtInt(toCount(s.stalls))} stalls`
            : "no stalls"}
        </span>
      }
      share={fastest > 0 ? s.tps_p50 / fastest : 0}
      bar
    />
  );

  return (
    <div className="space-y-3">
      {/* the chart: each model's gap, p50 solid and p95 light, on one scale */}
      <div className="card list-cq">
        <div className="row !min-h-0 !py-2.5">
          <span className="text-footnote font-semibold text-label">Gap between tokens</span>
          <span className="ml-auto flex items-center gap-3 text-caption text-label2 tnum">
            <span className="flex items-center gap-1.5"><i className="swatch" aria-hidden />p50</span>
            <span className="flex items-center gap-1.5"><i className="swatch light" aria-hidden />p95</span>
          </span>
        </div>
        {streams.slice(0, SHOWN).map(gapRow)}
        {streams.length > SHOWN && (
          <Fold
            open={gapsOpen}
            collapsedPx={BOARD_PEEK_PX}
            board
            moreLabel={showMore(streams.length - SHOWN, "model")}
            lessLabel="Show fewer"
            onToggle={() => setGapsOpen((v) => !v)}
          >
            {streams.slice(SHOWN).map(gapRow)}
          </Fold>
        )}
      </div>

      {/* what the gaps added up to over the whole range */}
      <div className="card">
        <div className="grid grid-cols-2 gap-4 p-4">
          <Figure label="Streams measured" value={fmtInt(totals.streams)} sub="streamed replies with a gap" />
          <Figure
            label="Stalled"
            value={<span style={stalled ? { color: "var(--color-orange)" } : undefined}>{fmtInt(totals.stalled)}</span>}
            sub={stalled ? `${fmtPct(totals.stalled, totals.streams, 0)} of streams` : "none in this range"}
          />
          <Figure
            label="Stalls"
            value={fmtInt(totals.stalls)}
            sub="a gap over 2s between tokens"
          />
          <Figure
            label="Output speed"
            value={speed ? (speed.min === speed.max ? fmtRate(speed.max) : `${fmtRate(speed.min)}–${fmtRate(speed.max)}`) : "—"}
            sub="tok/s · each model’s median"
          />
        </div>
      </div>

      {/* speed and stalls, model by model: the fastest sets the bar */}
      <div className="card list-cq">
        <div className="row !min-h-0 !py-2.5">
          <span className="text-footnote font-semibold text-label">Output speed</span>
          <span className="ml-auto text-caption text-label2 tnum">tok/s · median per model</span>
        </div>
        {bySpeed.slice(0, SHOWN).map(speedRow)}
        {bySpeed.length > SHOWN && (
          <Fold
            open={speedOpen}
            collapsedPx={BOARD_PEEK_PX}
            board
            moreLabel={showMore(bySpeed.length - SHOWN, "model")}
            lessLabel="Show fewer"
            onToggle={() => setSpeedOpen((v) => !v)}
          >
            {bySpeed.slice(SHOWN).map(speedRow)}
          </Fold>
        )}
      </div>
    </div>
  );
}
