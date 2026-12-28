import { useId, useState } from "react";
import {
  MIN_MEASURED_STREAMS,
  fmtGapMs,
  fmtSpeed,
  fmtStallPct,
  stallCounts,
  type StreamRanking,
  type StreamSeries,
} from "../../lib/insights";
import { fmtInt } from "../../lib/format";
import { Empty, Glyph } from "../../components/ui";
import { ModelTitle, ProviderName } from "./ModelTitle";

/**
 * Streaming quality: which model and provider stalled, and how fast it
 * wrote. One readable row per provider/model series, the well-sampled rows
 * ranked by the share of replies that stalled. Every figure is printed
 * with its evidence beside it and nothing is a bar: a speed or a gap has
 * no honest shared scale (one outlier once flattened every other row).
 *
 * Rows under the sample floor are not compared with the rest: they sit in
 * "Few measurements" with their counts. A measured zero prints "0 ms"; no
 * measurement prints "No gap measured".
 */
export function StreamSection({ ranking }: { ranking: StreamRanking }) {
  const [samples, setSamples] = useState(false);
  const [toggled, setToggled] = useState<boolean | null>(null);
  const id = useId();
  // with nothing well-sampled the small rows are the section: shown open
  const fewOpen = toggled ?? ranking.lead.length === 0;

  if (ranking.lead.length === 0 && ranking.few.length === 0) {
    return (
      <div className="card">
        <Empty note="No streamed replies in this range" />
      </div>
    );
  }

  /** One figure with its evidence: "11%", then "21 of 187 replies". */
  const cell = (label: string, fig: string, note?: string) => (
    <div className="ins-sr-cell">
      <span className="ins-sr-label">{label}</span>
      <span className="ins-sr-fig">
        {fig}
        {samples && note && <span className="ins-sr-note">{note}</span>}
      </span>
    </div>
  );

  const pauses = (s: StreamSeries) => (s.stalls === 1 ? "1 pause" : `${fmtInt(s.stalls)} pauses`);

  const row = (s: StreamSeries) => (
    <li key={s.key} className="ins-sr">
      <div className="ins-sr-model">
        <ModelTitle model={s.model} provider={s.provider} />
        <ProviderName id={s.provider} />
      </div>
      {cell(
        "Stalled replies",
        s.stallRate === null ? "No gap measured" : fmtStallPct(s.stallRate * 100),
        s.stallRate === null ? undefined : ` · ${stallCounts(s)}`,
      )}
      {cell("Longest pause", fmtGapMs(s.gapP95Ms), ` · ${pauses(s)}`)}
      {cell(
        "Output speed",
        s.speed === null ? "Not enough speed measurements" : fmtSpeed(s.speed),
        s.speed === null ? undefined : ` · ${fmtInt(s.speedSamples)} samples`,
      )}
    </li>
  );

  // a row under the floor: its counts, and no share to compare
  const fewRow = (s: StreamSeries) => (
    <li key={s.key} className="ins-sr ins-sr--few">
      <div className="ins-sr-model">
        <ModelTitle model={s.model} provider={s.provider} />
        <ProviderName id={s.provider} />
      </div>
      {cell("Stalled replies", `${stallCounts(s)} replies stalled`)}
      {cell("Longest pause", fmtGapMs(s.gapP95Ms), ` · ${pauses(s)}`)}
      {cell(
        "Output speed",
        s.speed === null ? "Not enough speed measurements" : fmtSpeed(s.speed),
        s.speed === null ? undefined : ` · ${fmtInt(s.speedSamples)} samples`,
      )}
    </li>
  );

  return (
    <div className="card ins-list">
      {ranking.lead.length > 0 ? (
        <>
          <div className="ins-cols ins-sr-cols" aria-hidden="true">
            <span>Model</span>
            <span>Provider</span>
            <span>Stalled replies</span>
            <span>Longest pause</span>
            <span>Output speed</span>
          </div>
          <ul className="ins-rows">{ranking.lead.map(row)}</ul>
        </>
      ) : (
        <p className="ins-pad ins-note">
          No model has {MIN_MEASURED_STREAMS} measured replies in this range; none is ranked
        </p>
      )}
      <button type="button" className="ins-toggle ins-toggle--foot" aria-pressed={samples} onClick={() => setSamples(!samples)}>
        <Glyph name="bars" />
        {samples ? "Hide sample counts" : "Show sample counts"}
      </button>
      {ranking.few.length > 0 && (
        <>
          <button
            type="button"
            className="ins-toggle ins-toggle--foot"
            aria-expanded={fewOpen}
            aria-controls={fewOpen ? id : undefined}
            onClick={() => setToggled(!fewOpen)}
          >
            <span className="ins-chev" aria-hidden="true">
              <Glyph name="chevron" />
            </span>
            {fewOpen ? "Hide" : "Show"} {ranking.few.length} models with few measurements
          </button>
          {fewOpen && <ul id={id} className="ins-rows ins-rows--few">{ranking.few.map(fewRow)}</ul>}
        </>
      )}
    </div>
  );
}
