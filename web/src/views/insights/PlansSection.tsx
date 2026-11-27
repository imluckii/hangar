import { useId, useState } from "react";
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
import { quotaLamp } from "../../lib/palette";
import { fmtCompact, fmtDayTime, fmtInt, fmtSpan, fmtStamp, resetSpan } from "../../lib/format";
import { Empty, Fold, Glyph, ProviderIcon, QuotaWindowRow, RankRow } from "../../components/ui";
import { ForecastLine } from "../../components/ForecastLine";

/** Cycles on the first view of an opened window, changes on the first view
 *  of the timeline; the rest folds. */
const CYCLE_SHOWN = 8;
const EVENT_SHOWN = 6;
/** Collapsed, a folded list keeps one more row under the fade. */
const PEEK_PX = 44;
/** The engine's own cap on the changes it reports. */
const EVENT_CAP = 50;

/** The timeline's dots in the iOS semantic colors: a window appearing is a
 *  status, one leaving is an error-shaped loss, a length change is worth a
 *  look, and a rename changes nothing anyone routes on. */
const KIND_COLOR: Record<PlanEventKind, string> = {
  added: "var(--color-green)",
  removed: "var(--color-red)",
  length_changed: "var(--color-orange)",
  label_changed: "var(--color-label2)",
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
        <span className="text-caption text-label2 tnum whitespace-nowrap" title={Number.isFinite(at) ? fmtDayTime(new Date(at)) : undefined}>
          {Number.isFinite(at) ? fmtStamp(new Date(at)) : "—"}
        </span>
        <span className="tl-rail" aria-hidden>
          <i className="tl-dot" style={{ background: text.kind ? KIND_COLOR[text.kind] : "var(--color-label3)" }} />
        </span>
        <span className="min-w-0">
          <span className="block text-footnote text-label">{text.title}</span>
          {/* wraps rather than truncates: an account label can be long, and
              a phone has no hover to reveal what an ellipsis hid */}
          <span className="block text-caption text-label2 break-words">{detail}</span>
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
        <div className="quota-grid">
          {groups.map((g) => {
            const name = accountName(g.account_id, g.provider);
            const hasReset = g.windows.some((w) => Number.isFinite(tsMs(w.resets_at)));
            // this account's projections, keyed to its windows
            const frows = (forecast ?? []).filter((f) => f.account_id === g.account_id);
            return (
              <div key={`${g.account_id}\x00${g.provider}`} className="card quota-card">
                <div className="quota-card-head">
                  <span className="quota-card-title">
                    <ProviderIcon provider={g.provider} size={13} />
                    <span className="quota-card-name" title={name}>{name}</span>
                  </span>
                  {hasReset && <span className="quota-reset-hint">resets in</span>}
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
        <p className="text-caption text-label2 px-4 mt-2.5">
          forecast lines are estimates: each window’s burn over its current cycle, from the last 48 hours
        </p>
      )}
      <div className="card mt-3">
        <div className="row !min-h-[44px] !py-2.5">
          <span className="text-footnote font-semibold text-label">Changes</span>
          <span className="ml-auto text-caption text-label2">newest first</span>
        </div>
        {events.length === 0 ? (
          <p className="row !min-h-0 !py-2.5 text-footnote text-label2">No plan changes recorded in the last 30 days</p>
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
              <p className="row !min-h-0 !py-2.5 text-caption text-label2">the engine keeps the latest {fmtInt(EVENT_CAP)} changes</p>
            )}
          </>
        )}
      </div>
    </>
  );
}

/** One window as it stands — the same meter the Usage quota cards draw —
 *  with when its cycle began and how many samples back it, and (when the
 *  engine can see it) the forecast of where this cycle's burn lands. Its
 *  completed cycles open in place: a 5-hour window holds well over a
 *  hundred in 30 days, so they are never dumped on the page. */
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
  const [foldOpen, setFoldOpen] = useState(false);
  const id = useId();
  const since = tsMs(w.since_ts);
  const resetAt = tsMs(w.resets_at);
  const reset = Number.isFinite(resetAt) ? resetSpan((resetAt - now) / 1000) : "";
  const rows = cycles?.cycles ?? [];

  const cycleRow = (c: PlanLimitCycle) => {
    const from = tsMs(c.start_ts);
    const to = tsMs(c.end_ts);
    const peak = Math.max(0, Math.min(100, toCount(c.peak_percent)));
    const lamp = quotaLamp(peak);
    const span = Number.isFinite(from) && Number.isFinite(to) ? fmtSpan(new Date(from), new Date(to)) : "—";
    return (
      <RankRow
        key={`${c.start_ts}\x00${c.end_ts}`}
        barColor={lamp}
        title={
          <span title={Number.isFinite(from) ? `${fmtDayTime(new Date(from))} → ${fmtDayTime(new Date(to))}` : undefined}>
            {span}
          </span>
        }
        meta={`${fmtInt(toCount(c.requests))} req · ${fmtCompact(toCount(c.input_tokens))} in · ${fmtCompact(toCount(c.output_tokens))} out`}
        value={<span style={{ color: lamp }}>{Math.round(peak)}%</span>}
        share={peak / 100}
        bar
      />
    );
  };

  return (
    <div>
      <QuotaWindowRow label={w.window_label || w.window_key} pct={toCount(w.percent_used)} reset={reset} />
      {forecast && <ForecastLine forecast={forecast} now={now} />}
      <p className="plan-since">
        cycle began {Number.isFinite(since) ? fmtDayTime(new Date(since)) : "—"} · {fmtInt(toCount(w.observations))}{" "}
        {toCount(w.observations) === 1 ? "check" : "checks"}
      </p>
      {rows.length === 0 ? (
        <p className="plan-since !pt-0">no completed cycle yet</p>
      ) : (
        <>
          <button
            type="button"
            className="disclosure !px-0 w-full"
            aria-expanded={open}
            aria-controls={open ? id : undefined}
            onClick={() => setOpen((v) => !v)}
          >
            <Glyph name="chevron" size={13} strokeWidth={2.2} />
            <span>{fmtInt(rows.length)} completed cycles</span>
            {cycles?.peak != null && <span className="tnum">· busiest {Math.round(cycles.peak)}%</span>}
          </button>
          {open && (
            <div id={id} className="hairtop -mx-4 mt-1">
              <p className="px-4 pb-1 text-caption text-label2">newest first · peak fill, and the traffic inside each cycle</p>
              {rows.slice(0, CYCLE_SHOWN).map(cycleRow)}
              {rows.length > CYCLE_SHOWN && (
                <Fold
                  open={foldOpen}
                  collapsedPx={PEEK_PX}
                  moreLabel={showMore(rows.length - CYCLE_SHOWN, "cycle")}
                  lessLabel="Show fewer"
                  onToggle={() => setFoldOpen((v) => !v)}
                >
                  {rows.slice(CYCLE_SHOWN).map(cycleRow)}
                </Fold>
              )}
            </div>
          )}
        </>
      )}
    </div>
  );
}
