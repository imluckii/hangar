import { useId, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import type { Account, ForecastWindow, PlanLimitCycle, PlanLimitEvent, PlanLimitWindow, PlanLimits } from "../../api/types";
import { displayAccountName } from "../../lib/identity";
import { matchForecast } from "../../lib/forecast";
import {
  cycleKey,
  describePlanEvent,
  groupCycles,
  groupWindows,
  toCount,
  tsMs,
  type CycleGroup,
  type PlanEventKind,
} from "../../lib/insights";
import { showMore } from "../../lib/fold";
import { forecastView } from "../../lib/forecast";
import { EASE_OUT, reducedMotion, useFlipPosition, useFlowPresence } from "../../lib/motion";
import { lampBar, lampInk, providerColor, quotaLamp } from "../../lib/palette";
import { fmtCompact, fmtDayTime, fmtInt, fmtSpan, fmtStamp, resetSpan } from "../../lib/format";
import { Dot, Empty, Fold, Glyph, RankRow } from "../../components/ui";
import { MotionNumber } from "../../components/MotionNumber";

/** Cycles on the first view of an opened window, then one block of
 *  CYCLE_STEP more per press; changes on the first view of the timeline fold. */
const CYCLE_SHOWN = 8;
const CYCLE_STEP = 50;
const EVENT_SHOWN = 6;
/** Collapsed, a folded list keeps one more row under the fade. */
const PEEK_PX = 44;

/** A phrase that must not break inside itself ("4h 55m", "Dec 5 06:07"). */
const nb = (text: string) => text.replace(/ /g, "\u00A0");
/** The engine's own cap on the changes it reports. */
const EVENT_CAP = 50;

/** A block of cycles. Its own hairline replaces the one `.row:not(:first-child)`
 *  draws, which the first row of a block no longer gets. */
const CYCLE_BLOCK =
  "relative before:absolute before:top-0 before:left-(--pad) before:right-0 before:h-px before:bg-(--color-line)";

/** The first `shown` cycles, in the blocks they mount by: the first view,
 *  then `CYCLE_STEP` per press. */
function cycleBlocks<T>(rows: readonly T[], shown: number): T[][] {
  const out: T[][] = [];
  for (let i = 0; i < rows.length && i < shown; ) {
    const end = Math.min(shown, i + (i === 0 ? CYCLE_SHOWN : CYCLE_STEP));
    out.push(rows.slice(i, end));
    i = end;
  }
  return out;
}

/**
 * One block of cycles. A block that arrives by a press fades in, opacity
 * only: an entrance that moves a transform (the panel's old `card-in`)
 * makes a block this tall a composited layer to raster (a 60-140ms task per
 * press in a headless measurement), and nothing that arrives has text
 * changing under it. No fill: nothing can hold the block at its first
 * keyframe.
 */
function CycleBlock({ index, children }: { index: number; children: ReactNode }) {
  const ref = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const el = ref.current;
    if (index === 0 || !el || reducedMotion() || typeof el.animate !== "function") return;
    el.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 180, easing: EASE_OUT });
  }, [index]);
  return (
    <div ref={ref} className={CYCLE_BLOCK}>
      {children}
    </div>
  );
}

const percent = (n: number) => `${Math.round(n)}%`;

/** The timeline's dots: a window appearing is a status, one leaving is an
 *  error-shaped loss, a length change is worth a look, and a rename changes
 *  nothing anyone routes on. */
const KIND_COLOR: Record<PlanEventKind, string> = {
  added: "var(--color-ok)",
  removed: "var(--color-bad)",
  length_changed: "var(--color-warn)",
  label_changed: "var(--color-ink-2)",
};

/**
 * Plan limits, always the last 30 days of polled quota windows: what each
 * window looks like now (and since when), what each completed cycle
 * delivered, and the audit trail of windows the providers added, removed or
 * resized. It reports what the providers publish — percent used, a length,
 * a reset — and never an allowance none of them states.
 */
export function PlansSection({
  plan,
  accounts,
  forecast,
  now,
}: {
  plan: PlanLimits;
  /** The configured accounts: their display names, their card order, and
   *  the provider's own window order. Null when that read failed. */
  accounts: Account[] | null;
  /** The engine's quota forecast; the projection line rides each window
   *  it can see. Null when that read failed — windows still render. */
  forecast: ForecastWindow[] | null;
  /** The page clock, epoch ms — the reset countdowns age against it. */
  now: number;
}) {
  const [eventsOpen, setEventsOpen] = useState(false);
  const list = accounts ?? [];
  // the same order the Usage quota cards read in: accounts as configured,
  // each account's windows as its provider lists them; anything unknown
  // (a removed account, a window the report dropped) follows
  const accountRank = (id: string) => {
    const i = list.findIndex((a) => a.id === id);
    return i === -1 ? list.length : i;
  };
  const windowRank = (w: PlanLimitWindow) => {
    const reported = list.find((a) => a.id === w.account_id);
    const keys = (reported?.quota?.windows ?? reported?.limits?.windows ?? []).map((x) => x.key);
    const i = keys.indexOf(w.window_key);
    return i === -1 ? keys.length : i;
  };
  // an account's configured label, else its provider's name — never its id
  const accountName = (id: string, provider: string) =>
    displayAccountName(list.find((a) => a.id === id)?.label, provider);
  const groups = groupWindows(plan.windows, accountRank, windowRank);
  const cycles = groupCycles(plan.cycles);
  const labels = new Map(plan.windows.map((w) => [`${w.account_id}\x00${w.window_key}`, w.window_label]));

  const eventRow = (ev: PlanLimitEvent, i: number) => {
    const text = describePlanEvent(ev, (accountId, key) => labels.get(`${accountId}\x00${key}`));
    const at = tsMs(ev.ts);
    const detail = `${accountName(ev.account_id, ev.provider)} · ${text.window}`;
    return (
      <li key={`${ev.ts}-${i}`}>
        <span className="text-caption tnum text-ink-3 whitespace-nowrap" title={Number.isFinite(at) ? fmtDayTime(new Date(at)) : undefined}>
          {Number.isFinite(at) ? fmtStamp(new Date(at)) : "—"}
        </span>
        <span className="tl-rail" aria-hidden>
          <i className="tl-dot" style={{ background: text.kind ? KIND_COLOR[text.kind] : "var(--color-ink-3)" }} />
        </span>
        <span className="min-w-0">
          <span className="block text-footnote text-ink">{text.title}</span>
          {/* wraps rather than truncates: an account label can be long, and
              a phone has no hover to reveal what an ellipsis hid */}
          <span className="block text-caption text-ink-3 break-words">{detail}</span>
        </span>
      </li>
    );
  };

  const events = plan.events;

  return (
    <>
      {groups.length === 0 ? (
        <div className="card">
          <Empty note="No polled quota windows in the last 30 days" />
        </div>
      ) : (
        <div className="plan-grid">
          {groups.map((g) => {
            const name = accountName(g.account_id, g.provider);
            // this account's projections, keyed to its windows
            const frows = (forecast ?? []).filter((f) => f.account_id === g.account_id);
            return (
              <div key={`${g.account_id}\x00${g.provider}`} className="card quota-card">
                <div className="quota-card-head">
                  <span className="quota-card-title">
                    <Dot color={providerColor(g.provider)} />
                    <span className="quota-card-name" title={name}>{name}</span>
                  </span>
                </div>
                {g.windows.map((w) => (
                  <PlanWindow
                    key={w.window_key}
                    window={w}
                    cycles={cycles.get(cycleKey(w))}
                    forecast={matchForecast([{ key: w.window_key, label: w.window_label }], frows).get(w.window_key)}
                    now={now}
                  />
                ))}
              </div>
            );
          })}
        </div>
      )}

      {/* the audit trail: what the pollers saw change, newest first */}
      {(forecast ?? []).length > 0 && (
        <p className="text-caption text-ink-3 mt-3">
          Forecast lines are estimates: each window’s burn over its current cycle, from the last 48 hours
        </p>
      )}
      <div className="card mt-3">
        <div className="list-head">
          <span>Changes</span>
          <span className="list-head-meta">Newest first</span>
        </div>
        {events.length === 0 ? (
          <p className="row text-footnote text-ink-2">No plan changes recorded in the last 30 days</p>
        ) : (
          <>
            <ol className="timeline" aria-label="Plan-limit changes, newest first">
              {events.slice(0, EVENT_SHOWN).map(eventRow)}
            </ol>
            {events.length > EVENT_SHOWN && (
              <Fold
                open={eventsOpen}
                collapsedPx={PEEK_PX}
                moreLabel={showMore(events.length - EVENT_SHOWN, "change")}
                lessLabel="Show fewer"
                onToggle={() => setEventsOpen((v) => !v)}
              >
                <ol className="timeline" aria-label="Older plan-limit changes">
                  {events.slice(EVENT_SHOWN).map(eventRow)}
                </ol>
              </Fold>
            )}
            {events.length >= EVENT_CAP && (
              <p className="list-foot list-foot--line">The engine keeps the latest {fmtInt(EVENT_CAP)} changes</p>
            )}
          </>
        )}
      </div>
    </>
  );
}

/** One window as it stands — the same meter the Usage quota cards draw —
 *  read top down: its name and its percent (the one bright figure), the
 *  meter, one line of status ("resets in 2d 3h", "full now" in red, or
 *  where the projection lands), then two quiet lines at most: how far to
 *  trust the projection, and when its cycle began. Its completed cycles
 *  open in place: a 5-hour window holds well over a hundred in 30 days, so
 *  they are never dumped on the page. The first view mounts a handful; each
 *  press mounts one more block, whole, with a short entrance and no height
 *  animation (527 rows once unfolded 36,000px of max-height, a long task
 *  per frame on a phone). */
function PlanWindow({
  window: w,
  cycles,
  forecast,
  now,
}: {
  window: PlanLimitWindow;
  cycles?: CycleGroup;
  forecast?: ForecastWindow;
  now: number;
}) {
  const [open, setOpen] = useState(false);
  /** How many cycles are mounted. */
  const [shown, setShown] = useState(CYCLE_SHOWN);
  const id = useId();
  const windowRef = useFlipPosition<HTMLDivElement>();
  const disclosure = useFlowPresence(open, { enter: 240, exit: 150, follow: 320 });
  const since = tsMs(w.since_ts);
  const resetAt = tsMs(w.resets_at);
  const reset = Number.isFinite(resetAt) ? resetSpan((resetAt - now) / 1000) : "";
  const rows = cycles?.cycles ?? [];
  const allShown = shown >= rows.length;
  const toggleCycles = () => {
    setOpen((v) => !v);
    setShown(CYCLE_SHOWN); // every opening starts from the first view
  };

  // the meter, and the projection when the engine has one for this window
  const fill = Math.max(0, Math.min(100, toCount(w.percent_used)));
  const meterLamp = quotaLamp(fill);
  const label = w.window_label || w.window_key;
  const v = forecast ? forecastView(forecast, now) : null;
  // a projection is an estimate (a window already full is a reading)
  const estimate = v?.state === "draining" || v?.state === "resets";
  // "full now" in red is the forecast's own verdict, or the meter's: 100%
  const fullNow = v?.state === "full" || (!v && fill >= 100);
  const tone = fullNow ? "bad" : v?.tone === "green" ? "ok" : v?.state === "draining" ? "ink" : null;

  const cycleRow = (c: PlanLimitCycle) => {
    const from = tsMs(c.start_ts);
    const to = tsMs(c.end_ts);
    const peak = Math.max(0, Math.min(100, toCount(c.peak_percent)));
    const lamp = quotaLamp(peak);
    const span = Number.isFinite(from) && Number.isFinite(to) ? fmtSpan(new Date(from), new Date(to)) : "—";
    return (
      <RankRow
        key={`${c.start_ts}\x00${c.end_ts}`}
        barColor={lampBar[lamp]}
        title={
          <span className="tnum" title={Number.isFinite(from) ? `${fmtDayTime(new Date(from))} → ${fmtDayTime(new Date(to))}` : undefined}>
            {span}
          </span>
        }
        meta={`${fmtInt(toCount(c.requests))} req · ${fmtCompact(toCount(c.input_tokens))} in · ${fmtCompact(toCount(c.output_tokens))} out`}
        value={<span style={{ color: lampInk[lamp] }}>{Math.round(peak)}%</span>}
        share={peak / 100}
        bar
      />
    );
  };

  // The status line: the verdict first when there is one ("full now" in
  // red, where the cycle lands, or that it resets first), then the
  // countdown. Its two parts are units: in a narrow card the countdown
  // drops to its own line whole, never a dangling separator.
  const countdown = reset
    ? v?.state === "resets"
      ? nb(`in ${reset}`)
      : nb(`resets in ${reset}`)
    : "";
  const verdict = fullNow ? "full now" : v ? v.headline : null;
  // The quiet lines are runs of units too: every unit after the first
  // carries its own separator, so a wrapped line never ends in a lone "·".
  const quiet: ReactNode[] = [];
  if (v) {
    const units = (
      [
        v.rate,
        estimate ? "estimate" : null,
        `${v.confidence} confidence`,
        v.confidence === "low" && v.samples > 0 ? `${fmtInt(v.samples)} ${v.samples === 1 ? "sample" : "samples"}` : null,
      ] as (string | null)[]
    ).filter((text): text is string => Boolean(text));
    quiet.push(
      <p key="fc" className="plan-quiet">
        {units.map((text, i) => (text ? <span key={i}>{i ? `· ${text}` : text}</span> : null))}
        <span className={v.stale ? "plan-quiet--stale" : undefined}>· {v.seen}</span>
      </p>,
    );
  }
  const checks = fmtInt(toCount(w.observations));
  quiet.push(
    <p key="since" className="plan-quiet">
      <span>cycle began {Number.isFinite(since) ? nb(fmtDayTime(new Date(since))) : "—"}</span>
      <span>
        · {checks} {toCount(w.observations) === 1 ? "check" : "checks"}
      </span>
    </p>,
  );

  return (
    <div ref={windowRef} className="plan-window">
      <div className="plan-window-head">
        <span className="plan-window-name" title={label}>
          {label}
        </span>
        <span className="plan-window-pct" style={{ color: lampInk[meterLamp] }}>
          <MotionNumber value={fill} format={percent} countIn />
        </span>
      </div>
      <span className="pctbar" title={`${Math.round(fill)}% of the ${label} used`}>
        <i style={{ transform: `scaleX(${fill / 100})`, background: lampBar[meterLamp] }} />
      </span>
      {(verdict || countdown) && (
        <p className="plan-status">
          {verdict && <span className={`plan-tone${tone ? ` plan-tone--${tone}` : ""}`}>{verdict}</span>}
          {verdict && countdown && <span aria-hidden>·</span>}
          {countdown}
        </p>
      )}
      {quiet}
      {rows.length === 0 ? (
        <p className="plan-quiet">No completed cycle yet</p>
      ) : (
        <>
          <button
            type="button"
            className="disclosure px-0! w-full"
            aria-expanded={open}
            aria-controls={open ? id : undefined}
            onClick={toggleCycles}
          >
            <Glyph name="chevron" />
            {/* each phrase a unit: a narrow card wraps the second whole under the first */}
            <span className="whitespace-nowrap">{fmtInt(rows.length)} completed cycles</span>
            {cycles?.peak != null && <span className="tnum whitespace-nowrap">· busiest {Math.round(cycles.peak)}%</span>}
          </button>
          {disclosure.mounted && (
            <div id={id} ref={disclosure.setNode} className="hairtop bleed mt-1">
              <p className="px-pad pb-2 text-caption text-ink-3">Newest first · peak fill, and the traffic inside each cycle</p>
              {cycleBlocks(rows, shown).map((block, bi) => (
                <CycleBlock key={bi} index={bi}>
                  {block.map(cycleRow)}
                </CycleBlock>
              ))}
              {rows.length > CYCLE_SHOWN && (
                <button
                  type="button"
                  className="link-btn"
                  aria-expanded={allShown}
                  onClick={() => setShown((n) => (n >= rows.length ? CYCLE_SHOWN : Math.min(rows.length, n + CYCLE_STEP)))}
                >
                  {allShown ? "Show fewer" : showMore(Math.min(CYCLE_STEP, rows.length - shown), "cycle")}
                </button>
              )}
            </div>
          )}
        </>
      )}
    </div>
  );
}
