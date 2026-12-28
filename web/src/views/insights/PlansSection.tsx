import { useId, useState, type CSSProperties, type ReactNode } from "react";
import type { Account } from "../../api/types";
import type { PlanEvent, QuotaCycle } from "../../lib/insightsClient";
import { lampBar, lampInk, providerColor, quotaLamp } from "../../lib/palette";
import {
  accountLabel,
  cycleHistory,
  describePlanEvent,
  eventNamesWindow,
  fmtAgoSince,
  fmtFull,
  fmtInstant,
  planEvents,
  providerName,
  resetText,
  type CycleRow,
  type ForecastState,
  type PlanEventKind,
  type QuotaRow,
} from "../../lib/insights";
import { fmtCompact, fmtDayTime, fmtInt, fmtRate, fmtSpan } from "../../lib/format";
import { Empty, Glyph } from "../../components/ui";

/** Cycles on the first view of an opened window, then this many more per press. */
const CYCLES_SHOWN = 6;
const CYCLES_STEP = 24;
/** Changes on the first view of the disclosure; the rest stay one press away. */
const CHANGES_SHOWN = 2;

/** The change timeline's dots: a window appearing is a status, one leaving
 *  an error-shaped loss, a length change is worth a look, and a rename
 *  changes nothing anyone routes on. */
const KIND_COLOR: Record<PlanEventKind, string> = {
  added: "var(--color-ok)",
  removed: "var(--color-bad)",
  length_changed: "var(--color-warn)",
  label_changed: "var(--color-ink-3)",
};

/**
 * Plan limits: which account window is likely to run out, and when it
 * recovers. Every window on one list, the most urgent first whatever
 * account it belongs to, each with its status in words beside its percent.
 * It reports what the providers publish (percent used, a reset) and never
 * an allowance none of them states.
 *
 * A row opens on its evidence: how many checks back it and when the latest
 * landed, what the estimate rests on, and the window's completed cycles.
 * The changes the pollers saw sit in one disclosure at the foot.
 */
export function PlansSection({
  rows,
  accounts,
  forecastState,
  cycles,
  events,
  cyclesTruncated,
  now,
}: {
  /** The windows, already ranked by urgency. */
  rows: QuotaRow[];
  /** The configured accounts, for their labels; null until they arrive or
   *  when that read failed. A window never waits on them. */
  accounts: Account[] | null;
  forecastState: ForecastState;
  /** The reply's cycle list; null when the history is missing or invalid. */
  cycles: QuotaCycle[] | null;
  events: PlanEvent[];
  cyclesTruncated: boolean;
  /** The page clock, epoch ms. */
  now: number;
}) {
  const [expanded, setExpanded] = useState(false);
  // Keep all urgent windows in view, even on a large fleet.
  const limit = Math.max(4, rows.filter((r) => r.group !== "fine" && r.group !== "unsettled").length);
  const hidden = rows.length - limit;
  const [changesOpen, setChangesOpen] = useState(false);
  const [changesShown, setChangesShown] = useState(CHANGES_SHOWN);
  const changesId = useId();
  const nameOf = (row: QuotaRow) => accountLabel(accounts, row.accountId, row.provider);
  const changes = planEvents(events);
  const labels = new Map(rows.map((r) => [`${r.accountId}\x00${r.windowKey}`, r.windowLabel]));
  // the estimate is explained where a verdict is actually on screen
  const verdict = rows.some((r) => r.group === "may-fill" || r.status === "Resets before full");

  if (rows.length === 0) {
    return (
      <div className="card">
        <Empty note="No quota readings in the last 30 days. Quota appears after the first check" />
      </div>
    );
  }

  const eventRow = (ev: PlanEvent, index: number) => {
    const text = describePlanEvent(
      ev,
      (accountId, key) => labels.get(`${accountId}\x00${key}`),
      typeof ev.account_id === "string" ? ev.account_id : "",
    );
    const at = Date.parse(ev.ts);
    const who = accountLabel(accounts, typeof ev.account_id === "string" ? ev.account_id : "", typeof ev.provider === "string" ? ev.provider : "");
    return (
      <li key={`${ev.ts}-${index}`} className="ins-ev">
        <time className="ins-ev-when" dateTime={new Date(at).toISOString()} title={fmtFull(at)}>
          {fmtDayTime(new Date(at))}
        </time>
        <span className="ins-ev-dot" style={{ background: text.kind ? KIND_COLOR[text.kind] : "var(--color-ink-3)" }} aria-hidden="true" />
        <span className="ins-ev-body">
          <span className="ins-ev-title">{text.title}</span>
          {/* the window is said once: by the change itself where its kind
              names it, otherwise on the line under it */}
          <span className="ins-ev-account">
            {who}
            {eventNamesWindow(text.kind) ? "" : ` · ${text.window}`}
          </span>
        </span>
      </li>
    );
  };

  const hiddenChanges = changes.length - Math.min(changesShown, changes.length);

  return (
    <>
      <div className="card ins-list">
        <div className="ins-cols ins-qw-cols" aria-hidden="true">
          <span>Account</span>
          <span>Window</span>
          <span>Used</span>
          <span>Resets</span>
          <span>Outlook</span>
          <span />
        </div>
        <ul className="ins-rows">
          {(expanded ? rows : rows.slice(0, limit)).map((row) => (
            <QuotaItem
              key={row.key}
              row={row}
              name={nameOf(row)}
              now={now}
              forecastState={forecastState}
              history={cycleHistory(cycles, row.key)}
              cyclesTruncated={cyclesTruncated}
            />
          ))}
        </ul>

        {hidden > 0 && (
          <button type="button" className="link-btn" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
            {expanded ? "Show fewer limits" : `Show ${hidden} more ${hidden === 1 ? "limit" : "limits"}`}
          </button>
        )}
        {changes.length === 0 ? (
          <p className="ins-pad ins-note">No plan changes in the last 30 days</p>
        ) : (
          <>
            <button
              type="button"
              className="ins-toggle ins-toggle--foot"
              aria-expanded={changesOpen}
              aria-controls={changesOpen ? changesId : undefined}
              onClick={() => setChangesOpen((v) => !v)}
            >
              <span className="ins-chev" aria-hidden="true">
                <Glyph name="chevron" />
              </span>
              {changesOpen ? "Hide" : "Show"} changes ({changes.length})
            </button>
            {changesOpen && <ol id={changesId} className="ins-changes">{changes.slice(0, changesShown).map(eventRow)}</ol>}
            {changesOpen && hiddenChanges > 0 && (
              <button type="button" className="ins-toggle ins-toggle--more" onClick={() => setChangesShown(changes.length)}>
                Show {hiddenChanges} more changes
              </button>
            )}
          </>
        )}
      </div>
      {verdict && (
        <p className="ins-gloss">Fill estimates use up to 48 hours of checks since the last reset</p>
      )}
    </>
  );
}

/** One window as it stands. The row's leading edge is its provider's mark.
 *  The whole row is the control that opens its evidence, so the target is
 *  as wide as the row on a phone. */
function QuotaItem({
  row,
  name,
  now,
  forecastState,
  history,
  cyclesTruncated,
}: {
  row: QuotaRow;
  name: string;
  now: number;
  forecastState: ForecastState;
  history: { withTraffic: CycleRow[]; idle: CycleRow[] } | null;
  cyclesTruncated: boolean;
}) {
  const [open, setOpen] = useState(false);
  /** How many cycles with traffic are mounted. */
  const [shown, setShown] = useState(CYCLES_SHOWN);
  const [idleOpen, setIdleOpen] = useState(false);
  const id = useId();
  const lamp = quotaLamp(row.percent);
  // a reading that cannot vouch for itself is drawn in the quiet ink: no
  // level is claimed for it
  const unsure = row.stale || !row.known;
  const pctInk = !row.known ? "var(--color-ink-3)" : row.stale ? "var(--color-ink-2)" : lampInk[lamp];
  const reset = resetText(row, now);
  // an account's own name usually says its provider ("Grok Heavy", "Codex
  // Plus"): the provider is not then repeated in small type beside it
  const prov = providerName(row.provider);
  const showProvider = name !== prov && !name.toLowerCase().includes(prov.toLowerCase());
  const shownCycles = history?.withTraffic.slice(0, shown) ?? [];
  const hiddenCycles = (history?.withTraffic.length ?? 0) - shownCycles.length;
  const f = row.forecast;

  /** What the estimate rests on, as one line of facts in the row's own
   *  words (its rate, its verdict, its confidence and samples): the status
   *  column has already said the verdict in three words. */
  const estimate: ReactNode = (() => {
    if (f == null && forecastState === "failed") return "Forecast unavailable";
    if (f == null) return null;
    const slope = Number.isFinite(f.slope_per_hour) ? f.slope_per_hour : 0;
    const rate = slope > 0 ? `Rising ${fmtRate(slope)}% an hour` : "Not rising";
    const trust = `${f.confidence === "high" ? "high" : "low"} confidence, ${fmtInt(f.samples)} samples`;
    const verdict =
      f.projection_status === "resets_before_full"
        ? "resets before full"
        : row.fillsAt !== null
          ? "fills before its reset"
          : row.lowConfidenceAt !== null
            ? `may fill ${fmtInstant(row.lowConfidenceAt, now)}`
            : f.projection_status === "insufficient"
              ? "too little use to estimate a fill time"
              : null;
    return [rate, verdict, trust].filter(Boolean).join(" · ");
  })();

  const cycleRow = (c: CycleRow) => (
    <div key={`${c.start}-${c.end}`} className="ins-cy">
      <span className="ins-cy-span" title={`${fmtFull(c.start)} to ${fmtFull(c.end)}`}>
        {fmtSpan(new Date(c.start), new Date(c.end))}
      </span>
      <span className="ins-cy-peak">
        {Math.round(c.peak)}% <span className="ins-cy-peak-word">peak</span>
      </span>
      <span className="ins-cy-traffic">
        {fmtInt(c.requests)} requests{c.cancelled > 0 ? ` (${fmtInt(c.cancelled)} cancelled)` : ""}
        {" · "}
        {fmtCompact(c.input)} in · {fmtCompact(c.output)} out
      </span>
    </div>
  );

  const cyclesBlock: ReactNode = (() => {
    if (history === null) return <p className="ins-note">Cycle history unavailable</p>;
    const total = history.withTraffic.length + history.idle.length;
    if (total === 0) return <p className="ins-note">No completed cycle yet</p>;
    return (
      <>
        {history.withTraffic.length === 0 && <p className="ins-note">No cycle with traffic yet</p>}
        {shownCycles.map(cycleRow)}
        {hiddenCycles > 0 && (
          <button
            type="button"
            className="ins-toggle ins-toggle--more"
            onClick={() => setShown((n) => Math.min(history.withTraffic.length, n + CYCLES_STEP))}
          >
            Show {Math.min(CYCLES_STEP, hiddenCycles)} more {hiddenCycles === 1 ? "cycle" : "cycles"}
          </button>
        )}
        {history.idle.length > 0 && (
          <>
            <button
              type="button"
              className="ins-toggle ins-toggle--more"
              aria-expanded={idleOpen}
              onClick={() => setIdleOpen((v) => !v)}
            >
              <span className="ins-chev" aria-hidden="true">
                <Glyph name="chevron" />
              </span>
              {idleOpen ? "Hide" : "Show"} idle cycles ({history.idle.length})
            </button>
            {idleOpen && history.idle.map(cycleRow)}
          </>
        )}
        {cyclesTruncated && <p className="ins-note">Some older cycles are not listed</p>}
      </>
    );
  })();

  return (
    <li className="ins-qw">
      <button
        type="button"
        className="ins-qw-row"
        style={{ "--mark": providerColor(row.provider) } as CSSProperties}
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        onClick={() => setOpen((v) => !v)}
      >
        <span className="ins-qw-who">
          <span className="ins-qw-account">{name}</span>
          {showProvider && <span className="ins-qw-provider">{prov}</span>}
        </span>
        <span className="ins-qw-window">{row.windowLabel}</span>
        <span className="ins-qw-pct" style={{ color: pctInk }}>{row.known ? `${Math.round(row.percent)}%` : "—"}</span>
        <span className="pctbar ins-qw-meter" aria-hidden="true">
          <i style={{ transform: `scaleX(${row.percent / 100})`, background: unsure ? "var(--color-ink-3)" : lampBar[lamp] }} />
        </span>
        <span className="ins-qw-state">
          <span className={`ins-qw-outlook${row.tone ? ` ins-tone--${row.tone}` : ""}`}>{row.status}</span>
          <span className="ins-qw-reset">
            {row.resetsAt !== null ? (
              <time dateTime={new Date(row.resetsAt).toISOString()} title={fmtFull(row.resetsAt)}>
                {reset}
              </time>
            ) : (
              reset
            )}
          </span>
        </span>
        <span className="ins-qw-chev ins-chev" aria-hidden="true">
          <Glyph name="chevron" />
        </span>
      </button>
      {open && (
        <div id={id} className="ins-qw-detail">
          <p className="ins-qw-fact">
            {fmtInt(row.observations)} quota {row.observations === 1 ? "check" : "checks"}
            {row.since !== null ? ` since ${fmtDayTime(new Date(row.since))}` : ""}
            {row.lastSeen !== null ? `, the latest ${fmtAgoSince(row.lastSeen, now)}` : ""}
          </p>
          {estimate && <p className="ins-qw-fact">{estimate}</p>}
          <p className="ins-qw-fact ins-qw-fact--head">
            Completed cycles <span className="ins-note">(a cycle is the time between two quota resets)</span>
          </p>
          {cyclesBlock}
        </div>
      )}
    </li>
  );
}
