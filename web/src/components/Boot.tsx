import { Skeleton } from "./ui";
import { useNarrow } from "../useNarrow";

/*
   What a page looks like while its first read is out: the shape of what is
   coming, at the height it will have, so nothing moves when it arrives.
   Shared by the shell's boot view (before a view's own code has loaded) and
   by the view itself (between its reads).
*/

/** One line where a legend or a title is still arriving. */
export function SkLine({ wide = false }: { wide?: boolean }) {
  return <span className={`skeleton sk-text sk-text--loose${wide ? " sk-text--wide" : ""}`} aria-hidden="true" />;
}

/** The plot's placeholder: a ghost of the chart it becomes — a rule, a
 *  baseline and a row of faint bars — breathing while the read is out. */
const GHOST = [9, 13, 11, 17, 14, 20, 16, 22, 18, 25, 21, 27, 19, 24, 22, 28, 20, 26, 23, 29, 21, 25, 24, 27];
export function SkLines({ tall = false }: { tall?: boolean }) {
  return (
    <div className={`sk sk--flush${tall ? "" : " sk--flush--sm"}`} aria-hidden="true">
      <svg className="sk-plot" viewBox="0 0 100 40" preserveAspectRatio="none">
        <line className="sk-ghost" x1="8" x2="8" y1="3" y2="33" vectorEffect="non-scaling-stroke" />
        <line className="sk-ghost" x1="8" x2="99" y1="33" y2="33" vectorEffect="non-scaling-stroke" />
        {GHOST.map((h, i) => (
          <rect key={i} className="sk-ghost" x={10.5 + i * 3.7} y={33 - h} width="2.4" height={h} rx="0.6" />
        ))}
      </svg>
    </div>
  );
}

/** A chart panel's head while its title, controls and key are still coming:
 *  a title line and a control's box, then the key, then (where the chart
 *  writes one) its definition line — the rows, at the height, the head will
 *  have. */
export function SkChartHead({ note = false }: { note?: boolean }) {
  return (
    <div className="chart-head" aria-hidden="true">
      <div className="chart-head-row">
        <SkLine />
        <span className="skeleton sk-ctrl" />
      </div>
      <div className="sk-key"><SkLine wide /></div>
      {note && <SkLine wide />}
    </div>
  );
}

/** A chart panel still loading: the head above the ghost of its plot, at
 *  the height the chart will take. */
export function ChartSkeleton({ note = false, tall = true }: { note?: boolean; tall?: boolean }) {
  return (
    <div className="card chart-card" aria-hidden="true">
      <SkChartHead note={note} />
      <SkLines tall={tall} />
    </div>
  );
}

/** The figure band while its read is out: five cells, the first a hero. */
export function KpiBandSkeleton({ labels }: { labels: string[] }) {
  return (
    <div className="kpi-grid" aria-hidden="true">
      {labels.map((label, index) => (
        <div key={label} className={`card kpi sk${index === 0 ? " kpi--lead" : ""}`} data-kpi={label}>
          <span className="skeleton sk-text" />
          <span className="skeleton sk-bar" />
        </div>
      ))}
    </div>
  );
}

/** Usage before its first read answers: the page as it will stand. */
export function UsageSkeleton() {
  const narrow = useNarrow();
  return (
    <>
      <div className="sec-head">
        <h2 className="sec-title">Overview</h2>
      </div>
      <KpiBandSkeleton labels={["Tokens", "Requests", "Response time", "Models", "Failures"]} />
      <div className="card chart-card chart-panel mt-4" data-main-chart="">
        <div className="chart-head">
          <div className="chart-head-row">
            <SkLine />
            <span className="skeleton sk-ctrl" />
          </div>
          {/* a phone's chart head has two more rows: Group by with the key,
              and the range with the Cumulative switch */}
          {narrow && (
            <>
              <div className="chart-head-row">
                <span className="skeleton sk-ctrl sk-ctrl--sm" />
                <SkLine wide />
              </div>
              <div className="chart-head-row chart-head-row--sub"><SkLine /></div>
            </>
          )}
          {!narrow && <div className="sk-key"><SkLine wide /></div>}
        </div>
        <SkLines tall />
      </div>
      <div className="duo">
        <section className="sec span-7">
          <div className="sec-head"><SkLine /></div>
          <ChartSkeleton note />
        </section>
        <section className="sec span-5">
          <div className="sec-head"><SkLine /></div>
          <Skeleton rows={4} />
        </section>
      </div>
    </>
  );
}

/** The strip board while its first rows are on their way. */
export function LiveSkeleton() {
  return (
    <div className="view boot" aria-busy="true">
      <div className="sk sk--bar" aria-hidden="true">
        <span className="skeleton sk-ctrl sk-ctrl--grow" />
        <span className="skeleton sk-ctrl sk-ctrl--sm" />
        <span className="skeleton sk-ctrl sk-ctrl--sm" />
      </div>
      <div className="stack--tight flex flex-col gap-2">
        {Array.from({ length: 9 }, (_, i) => <Skeleton key={i} rows={1} />)}
      </div>
    </div>
  );
}

/** A section's head while its title and its action are still coming. */
function SkSecHead({ action = false }: { action?: boolean }) {
  return (
    <div className="sec-head" aria-hidden="true">
      <SkLine />
      {action && <span className="skeleton sk-ctrl sk-ctrl--btn" />}
    </div>
  );
}

/** Insights before its first read answers: the reading line, then the plan
 *  limits list at the height its four tall rows will have. (The summary
 *  between them is written from the readings and has no height until they
 *  are in.) */
export function InsightsSkeleton() {
  return (
    <div className="view insights boot" aria-busy="true">
      <header className="ins-head">
        <span className="skeleton sk-text sk-text--loose sk-text--wide" />
      </header>
      <section className="ins-sec">
        <div className="ins-sec-head"><SkLine /></div>
        <p className="ins-gloss"><SkLine wide /></p>
        <div className="card sk ins-sk ins-sk--tall">
          {Array.from({ length: 4 }, (_, i) => (
            <div key={i} className="sk-row ins-sk-row">
              <span className="skeleton sk-dot" />
              <span className="skeleton sk-text" />
              <span className="skeleton sk-text sk-text--end" />
            </div>
          ))}
        </div>
      </section>
    </div>
  );
}

/** Settings before its first reads answer: the same grid of panels, each
 *  at the height its loading state keeps. */
export function SettingsSkeleton() {
  return (
    <div className="view view--settings boot" aria-busy="true">
      <div className="duo settings-grid">
        <section className="sec span-7"><SkSecHead action /><Skeleton h={160} /></section>
        <section className="sec span-5"><SkSecHead action /><Skeleton h={80} /></section>
        <section className="sec span-6">
          <SkSecHead action />
          <p className="sec-intro"><SkLine wide /></p>
          <Skeleton h={140} />
        </section>
        <section className="sec span-6"><SkSecHead action /><Skeleton h={100} /></section>
        <section className="sec span-12"><SkSecHead action /><Skeleton h={100} /></section>
        <section className="sec span-5"><SkSecHead /><Skeleton h={80} /></section>
        <section className="sec span-7"><SkSecHead action /><Skeleton h={160} /></section>
      </div>
    </div>
  );
}
