import { useCallback, useEffect, useId, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { providerColor, quotaLamp, lampBar, lampInk } from "../lib/palette";
import { Sparkline } from "../charts/Sparkline";
import { useNarrow } from "../useNarrow";
import { EASE_IN, EASE_OUT, FAST_MS, BASE_MS, DATA_MS, batchLayout, canAnimate, cancelScripts, currentPose, currentTranslateY, openPopover, reducedMotion, staggerItems, useFlipPosition, useSelectionThumb } from "../lib/motion";

/*
   One glyph vocabulary on a 24 grid, rounded caps, inherited color. Every
   icon is 16px at a 1.5 stroke and takes its row's text color; icons whisper
   and the figures carry the screen.
*/
const ICONS = {
  trend: "M3 20h18 M3 20V4 M6 15l4.5-5 3.5 3 5-6.5",
  live: "M12 12m-1.8 0a1.8 1.8 0 1 0 3.6 0a1.8 1.8 0 1 0 -3.6 0 M8.6 8.6a4.8 4.8 0 0 0 0 6.8 M15.4 8.6a4.8 4.8 0 0 1 0 6.8 M5.8 5.8a8.8 8.8 0 0 0 0 12.4 M18.2 5.8a8.8 8.8 0 0 1 0 12.4",
  gear: "M12 8.5a3.5 3.5 0 1 0 0 7a3.5 3.5 0 1 0 0-7 M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 0 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 0 1-2.83-2.83l.06-.06A1.65 1.65 0 0 0 4.6 15a1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 0 1 2.83-2.83l.06.06A1.65 1.65 0 0 0 9 4.6a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 0 1 2.83 2.83l-.06.06A1.65 1.65 0 0 0 19.4 9c.14.61.66 1.05 1.29 1.09H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1Z",
  chevron: "M6.5 9.5 12 15l5.5-5.5",
  chevrons: "M7.5 10.5 12 15l4.5-4.5 M7.5 13.5 12 9l4.5 4.5",
  check: "M5 12.5l4.5 4.5L19 7",
  search: "M10.5 3.5a7 7 0 1 0 0 14a7 7 0 1 0 0-14 M15.6 15.6 21 21",
  pause: "M8.5 5v14 M15.5 5v14",
  play: "M8 5.5v13l10.5-6.5Z",
  close: "M6.5 6.5l11 11 M17.5 6.5l-11 11",
  plus: "M12 5.5v13 M5.5 12h13",
  key: "M15.5 3.5a5.5 5.5 0 1 0-4.9 8L9.4 12.7H6.6V9.9L3.5 6.8 6.8 3.5l3.1 3.1a5.5 5.5 0 0 1 5.6-3.1Z M16.5 8m-.9 0a.9.9 0 1 0 1.8 0a.9.9 0 1 0 -1.8 0",
  layers: "M12 3 3 8l9 5 9-5-9-5Z M3 13l9 5 9-5 M3 17.5l9 5 9-5",
  users: "M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2 M9 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8Z M22 21v-2a4 4 0 0 0-3-3.87 M16 3.13a4 4 0 0 1 0 7.75",
  gauge: "M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6Z M12 2a10 10 0 1 0 10 10 M12 12l3.5-4",
  shield: "M12 3l7 2.8v6.1c0 4.4-3 7.6-7 9.1-4-1.5-7-4.7-7-9.1V5.8Z",
  server: "M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z M3.3 7 12 12l8.7-5 M12 22V12",
  route: "M5 19m-1.8 0a1.8 1.8 0 1 0 3.6 0a1.8 1.8 0 1 0 -3.6 0 M19 5m-1.8 0a1.8 1.8 0 1 0 3.6 0a1.8 1.8 0 1 0 -3.6 0 M6.8 19H13a4 4 0 0 0 0-8H9a4 4 0 0 1 0-8h4.2",
  clock: "M12 3a9 9 0 1 0 0 18a9 9 0 0 0 0-18 M12 7.5V12l3 2",
  retry: "M3.5 12a8.5 8.5 0 1 0 2.5-6 M6 3v4h4",
  alert: "M12 4 2.8 20h18.4Z M12 10v4 M12 17.2v.3",
  wrench: "M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76Z",
  tower: "M5 21h14 M8 21V6l4-4 4 4v15 M11 10h2 M11 14h2",
  lock: "M7 11V8a5 5 0 0 1 10 0v3 M5.5 11h13v10h-13Z M12 15v2",
  eye: "M2.06 12.35a1 1 0 0 1 0-.7 10.75 10.75 0 0 1 19.88 0 1 1 0 0 1 0 .7 10.75 10.75 0 0 1-19.88 0 M12 12m-3 0a3 3 0 1 0 6 0a3 3 0 1 0 -6 0",
  eyeOff: "M10.73 5.08a10.74 10.74 0 0 1 11.21 6.57 1 1 0 0 1 0 .7 10.75 10.75 0 0 1-1.44 2.49 M14.08 14.16a3 3 0 0 1-4.24-4.24 M17.48 17.5a10.75 10.75 0 0 1-15.42-5.15 1 1 0 0 1 0-.7 10.75 10.75 0 0 1 4.45-5.14 M2 2l20 20",
  grip: "M9 6h.01 M9 12h.01 M9 18h.01 M15 6h.01 M15 12h.01 M15 18h.01",
  copy: "M9 9h10v12H9Z M5 15H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v1",
  pin: "M9 4h6 M12 4v6 M8 10h8l-1 4v3l2 3H7l2-3v-3Z",
  external: "M7 17 17 7 M9.5 7H17v7.5",
  calendar: "M8 3.5v4 M16 3.5v4 M4.5 9.5h15 M7 5h10a3 3 0 0 1 3 3v9a3 3 0 0 1-3 3H7a3 3 0 0 1-3-3V8a3 3 0 0 1 3-3Z",
  select: "M8.5 9.5 12 6l3.5 3.5 M8.5 14.5 12 18l3.5-3.5",
  filter: "M4 5h16l-6 7v5.5l-4 2V12Z",
  arrowUpRight: "M6 18 18 6 M9 6h9v9",
  arrowDownRight: "M6 6l12 12 M18 9v9H9",
  // three dots: drawn with a heavy stroke they read solid (a "..." button)
  more: "M5.5 12m-1 0a1 1 0 1 0 2 0a1 1 0 1 0 -2 0 M12 12m-1 0a1 1 0 1 0 2 0a1 1 0 1 0 -2 0 M18.5 12m-1 0a1 1 0 1 0 2 0a1 1 0 1 0 -2 0",
  /* the four destinations. Usage: bars on a baseline. Insights: a radar
     sweep. Settings: sliders. Live: a pulse. */
  bars: "M4 20h16 M7.5 20v-6 M12 20V5.5 M16.5 20v-9",
  radar: "M12 12m-9 0a9 9 0 1 0 18 0a9 9 0 1 0 -18 0 M12 12l6.2-4.6 M12 12m-1.4 0a1.4 1.4 0 1 0 2.8 0a1.4 1.4 0 1 0 -2.8 0",
  sliders: "M4 7h8 M18 7h2 M4 17h5 M15 17h5 M15 7m-2.5 0a2.5 2.5 0 1 0 5 0a2.5 2.5 0 1 0 -5 0 M12 17m-2.5 0a2.5 2.5 0 1 0 5 0a2.5 2.5 0 1 0 -5 0",
  pulse: "M3 12h4l3-7 4 14 3-7h4",
} as const;

export type IconName = keyof typeof ICONS;

export function Glyph({ name, size = 16, strokeWidth = 1.5 }: { name: IconName; size?: number; strokeWidth?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor"
      strokeWidth={strokeWidth} strokeLinecap="round" strokeLinejoin="round" aria-hidden className="shrink-0">
      <path d={ICONS[name]} />
    </svg>
  );
}

/**
 * The product's own mark, redrawn from the favicon: a hangar with its door
 * slats, the lower one lit. Flat, two inks, no tile. The door light is the
 * one brand hue the shell ever wears.
 */
export function BrandMark({ size = 24 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.5}
      strokeLinecap="round" strokeLinejoin="round" aria-hidden className="shrink-0">
      <path d="M3 10.2 12 4l9 6.2V20H3Z" />
      <path d="M7 13h10" opacity={0.55} />
      {/* the door light: its length is normalized, so a style can draw it in */}
      <path d="M7 16.5h10" stroke="var(--color-brand)" pathLength={1} className="brand-door" />
    </svg>
  );
}

/** The lockup: the mark and the wordmark. */
export function Brand({ size = 24 }: { size?: number }) {
  return (
    <span className="brand">
      <BrandMark size={size} />
      <span className="brand-name">hangar</span>
    </span>
  );
}

/* ---------- marks and lamps ---------- */

/**
 * A provider as its mark: a short vertical bar in its own hue. One table
 * (lib/palette.ts) colors every chart series, legend, badge and row, so a
 * provider is the same hue wherever it appears. The bar is the rule: a
 * provider is a bar at the leading edge of what belongs to it, never a blob
 * (a round dot is a lamp, and says a state).
 */
export function Mark({ color, className = "" }: { color: string; className?: string }) {
  return <i className={`mark ${className}`} style={{ "--mark": color } as CSSProperties} aria-hidden="true" />;
}

/**
 * A lamp: a round dot that says a state — on, worth a look, off. Never a
 * provider (that is a `Mark`).
 */
export function Dot({ color, className = "" }: { color: string; className?: string }) {
  return <i className={`dot ${className}`} style={{ background: color }} aria-hidden="true" />;
}

/* ---------- type helpers ---------- */

/**
 * A model's tail code, the id compressed to its distinctive part
 * (gpt-6.1-sol -> 6.1 SOL). It is what a chart series or a ledger row calls
 * a model by when the full id does not fit; a plain label, never a pill.
 */
export function TailCode({ children, className = "" }: { children: ReactNode; className?: string }) {
  return <code className={`tail ${className}`}>{children}</code>;
}

/* ---------- grouped list primitives ---------- */

/** One figure: a quiet label, the number, and a line saying what it compares to. */
export function Figure({
  label,
  value,
  sub,
  big = true,
  className = "",
}: {
  label: ReactNode;
  value: ReactNode;
  sub?: ReactNode;
  big?: boolean;
  className?: string;
}) {
  return (
    <div className={`stat ${className}`}>
      <div className="stat-label">{label}</div>
      <div className={`stat-figure tnum ${big ? "stat-figure--hero" : ""}`}>
        {value}
      </div>
      {sub != null && <div className="stat-sub">{sub}</div>}
    </div>
  );
}

/**
 * One row of a bar list: the name on the left (it wraps, it is never cut),
 * its quiet detail, a 4px track whose fill is proportional to the value, and
 * the figure, right-aligned. The track is the accent — or the provider's own
 * color when the row is a provider.
 *
 * Two idioms share one row: wide (one line) and narrow (the identity and the
 * figure, then the detail, then the track) — the `.list-cq` container picks
 * by content width. `className` is appended to the row (an indent for rows
 * nested under a group header); `barColor` colors the track on its own, for
 * a meter that is not a provider. `meta` and `pct` are the quiet detail
 * beside the name; `sub` is a line written under it.
 */
export function RankRow({
  color,
  barColor,
  icon,
  title,
  sub,
  meta,
  value,
  share,
  bar,
  pct,
  className = "",
}: {
  color?: string;
  barColor?: string;
  /** A provider id: its dot leads the row, in its series color. */
  icon?: string;
  title: ReactNode;
  /** A line under the name. */
  sub?: ReactNode;
  meta?: ReactNode;
  value?: ReactNode;
  share: number;
  bar: boolean;
  pct?: number;
  className?: string;
}) {
  const row = useFlipPosition<HTMLDivElement>();
  // a zero share draws nothing: an empty rail under a row reads as a broken
  // chart, while no rail simply says this row has no share to show
  const track =
    bar &&
    share > 0 && (
      <span className="rk-track" aria-hidden>
        <i
          style={{
            transform: `scaleX(${Math.max(0, Math.min(share, 1))})`,
            background: barColor ?? color ?? "var(--color-ink-2)",
          }}
        />
      </span>
    );
  // a provider's mark leads its row, in its series color
  const mark =
    icon || color ? <Mark color={icon ? providerColor(icon) : (color as string)} /> : null;
  const pctText =
    pct != null ? (
      <span className="rk-pct tnum">{pct > 0 && pct < 0.001 ? "<0.1" : (pct * 100).toFixed(pct < 0.1 ? 1 : 0)}%</span>
    ) : null;
  const hasExtra = Boolean(meta) || pctText != null;
  const text = (
    <span className="rk-text">
      {title}
      {sub && <span className="rk-sub">{sub}</span>}
    </span>
  );
  return (
    <div ref={row} className={`row rank-row ${className}`}>
      <div className="rk-wide">
        <span className="rk-title">
          {mark}
          {text}
        </span>
        {hasExtra && (
          <span className="rk-extra">
            {meta && <span className="rk-meta">{meta}</span>}
            {pctText}
          </span>
        )}
        {track}
        {value != null && <span className="rk-value tnum">{value}</span>}
      </div>
      <div className="rk-narrow">
        <div className="rk-line">
          {mark}
          <span className="rk-title">{text}</span>
          {value != null && <span className="rk-value tnum">{value}</span>}
        </div>
        {hasExtra && (
          <div className="rk-line">
            {meta && <span className="rk-meta">{meta}</span>}
            {pctText}
          </div>
        )}
        {track}
      </div>
    </div>
  );
}

/* ---------- fold ---------- */

/**
 * A list's tail behind a fold, expanded in place: the Errors ledger's
 * collapse, shared with the Usage boards and the Insights lists. Collapsed,
 * the tail is inert, so its rows (the Models board's are pin switches) never
 * take focus while clipped away.
 *
 * What the collapsed fold keeps is either `collapsedPx` (a ledger: a row and
 * a fade over what follows) or `peekRows` (a board: that many WHOLE rows of
 * the tail, measured off the rows themselves, so nothing is ever cut in
 * half under the button).
 */
export function Fold({
  open,
  collapsedPx,
  peekRows,
  moreLabel,
  lessLabel,
  onToggle,
  children,
}: {
  open: boolean;
  /** Height the tail keeps while collapsed, under the fade. */
  collapsedPx?: number;
  /** Whole rows of the tail kept while collapsed (a board). */
  peekRows?: number;
  moreLabel: string;
  lessLabel: string;
  /** Omitted where the tail is never long enough to fold. */
  onToggle?: () => void;
  children: ReactNode;
}) {
  const foldRef = useRef<HTMLDivElement>(null);
  const toggleRef = useFlipPosition<HTMLButtonElement>();
  const lastHeight = useRef(0);
  const entrance = useRef<Animation | null>(null);
  const innerRef = useRef<HTMLDivElement>(null);
  /** The tail's natural height — what `open` animates to. */
  const [fullH, setFullH] = useState(0);
  /** The height of the first `peekRows` rows, as laid out right now. */
  const [peekH, setPeekH] = useState(0);

  // Read from the tail's own size, never on click: a refresh can add rows
  // and a resize can switch the row idiom while the fold is open. The
  // observer's first notice is the initial measurement.
  useEffect(() => {
    const el = innerRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const measure = () => batchLayout(() => {
      const height = Math.ceil(el.offsetHeight);
      let peek = 0;
      if (peekRows != null) {
        const rows = el.children;
        for (let i = 0; i < Math.min(peekRows, rows.length); i++) peek += (rows[i] as HTMLElement).offsetHeight;
      }
      return () => {
        setFullH(height);
        if (peekRows != null) setPeekH(peek);
      };
    });
    const ro = new ResizeObserver(measure);
    ro.observe(el);
    return () => ro.disconnect();
  }, [peekRows]);
  const whole = peekRows != null;

  useLayoutEffect(() => batchLayout(() => {
    const fold = foldRef.current;
    if (!fold) return;
    const before = lastHeight.current;
    const after = fold.offsetHeight;
    lastHeight.current = after;
    if (!open || !before || before === after || reducedMotion()) return;
    const current = entrance.current?.playState === "running" ? getComputedStyle(fold).clipPath : null;
    return () => {
      entrance.current?.cancel();
      entrance.current = fold.animate([
        { clipPath: current ?? `inset(0 0 ${Math.max(0, after - before)}px 0)` },
        { clipPath: "inset(0)" },
      ], { duration: BASE_MS, easing: EASE_OUT });
    };
  }), [open, fullH, peekH]);

  return (
    <>
      <div
        ref={foldRef}
        className={`expandable${open ? "" : " clamped"}${whole ? " expandable--whole" : ""}`}
        inert={!open}
        style={{ maxHeight: open ? fullH || undefined : whole ? peekH || undefined : collapsedPx }}
      >
        <div ref={innerRef}>{children}</div>
        {/* the fade over the tail's bottom edge (see .fold-fade) */}
        {!whole && <span className="fold-fade" aria-hidden />}
      </div>
      {onToggle && (
        <button ref={toggleRef} type="button" onClick={onToggle} aria-expanded={open} className="link-btn link-btn--quiet">
          {open ? lessLabel : moreLabel}
        </button>
      )}
    </>
  );
}

/* ---------- quota meter ---------- */

/** One quota window line — label, bar, percent, and when it resets. The
 *  Usage quota cards and the Plan limits windows share it, so both read as
 *  the same meter. `pct` is clamped to the meter's 0–100. */
export function QuotaWindowRow({
  label,
  pct,
  reset,
}: {
  label: string;
  /** Percent of the window used. */
  pct: number;
  /** The reset countdown ("2d 3h"), or empty when the provider reports none. */
  reset: string;
}) {
  const fill = Math.max(0, Math.min(100, Number.isFinite(pct) ? pct : 0));
  const lamp = quotaLamp(fill);
  return (
    <div className="quota-row">
      <span className="quota-row-label" title={label}>{label}</span>
      <span className="pctbar" title={`${Math.round(fill)}% of the ${label} used`}>
        <i style={{ transform: `scaleX(${fill / 100})`, background: lampBar[lamp] }} />
      </span>
      <span className="quota-pct" style={{ color: lampInk[lamp] }}>{Math.round(fill)}%</span>
      <span className="quota-row-reset">{reset}</span>
    </div>
  );
}

export function Empty({ note, action }: { note: ReactNode; action?: ReactNode }) {
  return (
    <div className="empty">
      <p>{note}</p>
      {action}
    </div>
  );
}

/**
 * A card still loading, the way its content will stand: a short text line
 * where the first words go and a 60% bar where the figure will; a list
 * (`rows`) gets one line per row. A gentle pulse, none under reduced
 * motion. Never a plain dark rectangle.
 */
export function Skeleton({ h, rows = 0, className = "" }: { h?: number; rows?: number; className?: string }) {
  return (
    <div className={`card sk ${className}`} style={h ? { minHeight: h } : undefined} aria-hidden="true">
      {rows > 0
        ? Array.from({ length: rows }, (_, i) => (
            <div key={i} className="sk-row">
              <span className="skeleton sk-dot" />
              <span className="skeleton sk-text" />
              <span className="skeleton sk-text sk-text--end" />
            </div>
          ))
        : (
          <>
            <span className="skeleton sk-text" />
            <span className="skeleton sk-bar" />
          </>
        )}
    </div>
  );
}

/**
 * A section whose data did not arrive. Its card keeps the place the content
 * would have taken, says so in one quiet line under a red leading edge, and
 * offers the retry; every other section on the page keeps what it has. A
 * failed read never blanks a view.
 */
export function Failed({ note, onRetry, className = "" }: { note: ReactNode; onRetry?: () => void; className?: string }) {
  return (
    <div className={`card fail ${className}`} data-failed role="status">
      <i className="edge" aria-hidden="true" />
      <Glyph name="alert" />
      <span className="min-w-0">{note}</span>
      {onRetry && (
        <button type="button" className="fail-retry" onClick={onRetry}>
          <Glyph name="retry" />
          Retry
        </button>
      )}
    </div>
  );
}

/**
 * A quiet notice above a view's first section: what happened, and the way
 * back as a text action. One line of the secondary ink; a warning tints its
 * glyph, never the words.
 */
export function Notice({
  children,
  action,
  warn = false,
  fallback = false,
  className = "",
}: {
  children: ReactNode;
  action?: { label: string; onClick: () => void };
  warn?: boolean;
  /** Marks the notice that says a narrower window is on screen. */
  fallback?: boolean;
  className?: string;
}) {
  return (
    <div className={`notice-line${warn ? " notice-line--warn" : ""}${className ? ` ${className}` : ""}`} role="status" data-fallback={fallback || undefined}>
      <Glyph name={warn ? "alert" : "clock"} />
      <span className="min-w-0">{children}</span>
      {action && (
        <button type="button" className="notice-act" onClick={action.onClick}>
          {action.label}
        </button>
      )}
    </div>
  );
}

/** Status word with its meaning: on / attention / failure. */
export function statusColor(state: string): string {
  switch (state) {
    case "active":
      return "var(--color-ok)";
    case "paused":
      return "var(--color-warn)";
    case "cooldown":
      return "var(--color-ink-2)";
    case "error":
      return "var(--color-bad)";
    default:
      return "var(--color-ink-3)";
  }
}

/* ---------- stat strip ---------- */

/** A labelled row of figures, each on its own card: "Tool calls" over four
 *  numbers. No sparkline: these are totals, not series. */
export function StatStrip({
  label,
  cells,
}: {
  label: ReactNode;
  cells: { label: string; value: ReactNode; tone?: string }[];
}) {
  return (
    <div className="stat-strip">
      <div className="stat-strip-label">{label}</div>
      {/* four cards that fill their row, never a fifth column left empty */}
      <div className="kpi-grid kpi-grid--even">
        {cells.map((c) => (
          <div key={c.label} className="card kpi kpi--bare">
            <div className="kpi-label">{c.label}</div>
            <div className="kpi-line">
              <div className="kpi-figure" style={c.tone ? { color: c.tone } : undefined}>
                {c.value}
              </div>
            </div>
          </div>
        ))}
      </div>
    </div>
  );
}

/* ---------- KPI card ---------- */

/**
 * One KPI, the signature of the Usage page: a label, the figure with its
 * delta beside it, a line of quiet facts, and the metric's own series as a
 * sparkline along the card's bottom edge.
 *
 * The card is a small state machine: while its own data is still loading it
 * is a skeleton in the same place; when the read failed it keeps its label
 * over a dash and says "Unavailable" to a screen reader (the card never
 * says why or offers a retry itself: a failed read has one Retry, where the
 * read's own failure is worded); the view around it is never blanked.
 */
export function KpiCard({
  label,
  figure,
  delta,
  caption,
  series,
  partial = 0,
  tone,
  lead = false,
  state = "ready",
  onRetry,
  about,
}: {
  label: string;
  figure: ReactNode;
  /** The change against the previous equal window: the share on show with
   *  the few words that say what it compares against (`vs`), the whole of
   *  it as the tooltip. Absent when there is nothing real to compare with. */
  delta?: { pct: number; text: string; vs?: string } | null;
  /** Quiet facts under the figure, in the muted ink. */
  caption?: ReactNode;
  /** The metric's own series over the range; a card without it has no
   *  sparkline. */
  series?: (number | null)[];
  /** How many of the trailing buckets are still filling in (0 or 1). */
  partial?: number;
  tone?: string;
  /** The lead card spans the full row of a phone's two-column grid. */
  lead?: boolean;
  /** Where the card's own data is: still loading, not arrived (the card
   *  keeps its label over a dash), or on screen. */
  state?: "ready" | "loading" | "failed";
  onRetry?: () => void;
  /** How the figure is measured, in a sentence: the card's tooltip opens
   *  with it, before its caption lines. */
  about?: string;
}) {
  const place = lead ? " kpi--lead" : "";
  if (state === "loading") {
    return (
      <div className={`card kpi sk${place}`} data-kpi={label} aria-hidden="true">
        <span className="skeleton sk-text" />
        <span className="skeleton sk-bar" />
      </div>
    );
  }
  if (state === "failed") {
    return (
      <div className={`card kpi kpi--failed${place}`} data-kpi={label} data-failed>
        <div className="kpi-body">
          <div className="kpi-label">{label}</div>
          <div className="kpi-line">
            <div className="kpi-figure" aria-hidden="true">—</div>
          </div>
        </div>
        <span className="sr-only">Unavailable</span>
        {onRetry && (
          <button type="button" className="fail-retry kpi-retry" onClick={onRetry}>
            <Glyph name="retry" />
            Retry
          </button>
        )}
      </div>
    );
  }
  return (
    <KpiReady label={label} figure={figure} delta={delta} caption={caption} series={series} partial={partial} tone={tone} place={place} about={about} />
  );
}

function KpiReady({
  label,
  figure,
  delta,
  caption,
  series,
  partial,
  tone,
  place,
  about,
}: {
  label: string;
  figure: ReactNode;
  delta?: { pct: number; text: string; vs?: string } | null;
  caption?: ReactNode;
  series?: (number | null)[];
  partial: number;
  tone?: string;
  place: string;
  about?: string;
}) {
  return (
    <div className={`card kpi${place}${series ? "" : " kpi--bare"}`} data-kpi={label}>
      <div className="kpi-body">
        <div className="kpi-label">{label}</div>
        <div className="kpi-line">
          <div className="kpi-figure tnum" style={tone ? { color: tone } : undefined}>
            {figure}
          </div>
          {delta && (
            <span className="kpi-delta" title={delta.text}>
              {delta.pct > 0 ? (
                <Glyph name="arrowUpRight" />
              ) : delta.pct < 0 ? (
                <Glyph name="arrowDownRight" />
              ) : null}
              {Math.abs(delta.pct)}%
              {/* said on show wherever the cell has the room (a desk's, a
                  tablet's); a phone keeps it in the tooltip */}
              {delta.vs && <span className="kpi-delta-vs"> vs {delta.vs}</span>}
            </span>
          )}
        </div>
        {caption && <KpiCaption label={label} lines={place ? 2 : 1} about={about}>{caption}</KpiCaption>}
      </div>
      {series && <Sparkline values={series} partial={partial} />}
    </div>
  );
}

/**
 * A KPI card's caption: its quiet lines under the figure. The card's
 * tooltip carries every line, so each is readable without the room to
 * stand.
 *
 * On a phone a card is one caption line tall (the hero: two). When the
 * lines would need more than that, the secondary ones go first, those
 * marked `data-secondary` (the "Today ..." lines). A line that qualifies
 * the figure never drops: it stays, and the card grows a line if it must.
 * Anywhere else a caption wraps as it pleases and nothing drops.
 */
function KpiCaption({ children, lines, label, about }: { children: ReactNode; lines: number; label: string; about?: string }) {
  const ref = useRef<HTMLDivElement>(null);
  const narrow = useNarrow();
  const fit = useCallback(() => batchLayout(() => {
    const el = ref.current;
    const own = el?.closest<HTMLElement>(".kpi");
    if (!el || !own) return;
    const items = [...el.children] as HTMLElement[];
    const text = items.map((item) => item.textContent?.trim()).filter(Boolean).join(" · ");
    const secondary = items.filter((item) => item.hasAttribute("data-secondary"));
    const gap = Number.parseFloat(getComputedStyle(el).columnGap) || 0;
    const width = el.clientWidth;
    let used = 1;
    let line = 0;
    for (const item of items) {
      const w = item.offsetWidth;
      if (line && line + gap + w > width) {
        used++;
        line = 0;
      }
      line += (line ? gap : 0) + w;
    }
    const hide = narrow && width > 0 && used > lines;
    return () => {
      own.title = about
        ? `${label}: ${about}${text ? ` · ${text}` : ""}`
        : text ? `${label} · ${text}` : label;
      el.setAttribute("data-caption-fit", "");
      for (const item of secondary) item.toggleAttribute("data-caption-hidden", hide);
    };
  }), [label, lines, narrow, about]);
  useLayoutEffect(fit);
  useEffect(() => {
    const el = ref.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(fit);
    ro.observe(el);
    return () => ro.disconnect();
  }, [fit]);
  return (
    <div ref={ref} className={label === "Response time" ? "kpi-cap kpi-cap--response" : "kpi-cap"}>
      {children}
    </div>
  );
}

/* ---------- controls ---------- */

/**
 * Focus the element a Tab (or Shift+Tab) away from `from` would reach: the
 * next (or previous) focusable thing in the document, skipping what is
 * disabled, hidden or inert. A portalled card sits at the end of `<body>`,
 * so a Tab inside it would wrap to the top of the page; closing the card
 * and stepping on from its trigger keeps the order the reader expects.
 */
function focusSibling(from: HTMLElement | null, dir: 1 | -1): void {
  if (!from) return;
  const els = [...document.querySelectorAll<HTMLElement>('a[href], button, input, select, textarea, [tabindex]:not([tabindex="-1"])')].filter(
    (el) => !el.hasAttribute("disabled") && el.tabIndex >= 0 && !el.closest("[inert]") && el.getClientRects().length > 0,
  );
  const i = els.indexOf(from);
  if (i < 0) return;
  const next = dir > 0 ? els[i + 1] ?? els[0] : els[i - 1] ?? els[els.length - 1];
  next?.focus();
}

/** Segmented control: arrow keys rove inside the group, Tab stays free. */
export function segArrowNav(e: React.KeyboardEvent<HTMLElement>) {
  if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
  const btns = [...e.currentTarget.querySelectorAll<HTMLButtonElement>("button")];
  const i = btns.indexOf(document.activeElement as HTMLButtonElement);
  if (i < 0) return;
  e.preventDefault();
  const next = e.key === "ArrowRight" ? (i + 1) % btns.length : (i + btns.length - 1) % btns.length;
  btns[next].focus();
}

export function Segmented<T extends string>({
  options,
  value,
  onChange,
  ariaLabel,
  wrap = false,
}: {
  options: { value: T; label: string }[];
  value: T;
  onChange: (v: T) => void;
  ariaLabel: string;
  /** The options are whole names ("Time to first token"): where the row has
   *  no room for them on one line, the words wrap inside their option
   *  instead of the control running past the card. */
  wrap?: boolean;
}) {
  const { groupRef, thumb } = useSelectionThumb(value);
  return (
    <nav ref={groupRef} className={`seg${wrap ? " seg--wrap" : ""}`} aria-label={ariaLabel} onKeyDown={segArrowNav}>
      <span ref={thumb} className="seg-thumb" aria-hidden />
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          aria-pressed={value === o.value}
          onClick={() => onChange(o.value)}
        >
          {o.label}
        </button>
      ))}
    </nav>
  );
}

export function Switch({
  checked,
  onChange,
  disabled,
  label,
}: {
  checked: boolean;
  onChange: (v: boolean) => void;
  disabled?: boolean;
  label: string;
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={disabled}
      className="switch"
      onClick={() => onChange(!checked)}
    >
      <span className="track" aria-hidden>
        <span className="knob" />
      </span>
    </button>
  );
}

/* ---------- menu ---------- */

export interface MenuItem {
  value: string;
  label: string;
  note?: string;
  icon?: IconName;
  disabled?: boolean;
  /** starts a separated group below this item */
  sepAfter?: boolean;
}

/**
 * The pull-down menu: a quiet trigger, a floating card with a checkmark on
 * the selected row. The card is position:fixed off the trigger's rect, so
 * cards with overflow:hidden never clip it.
 *
 * It opens from the corner of its trigger and closes back into it; every
 * way of closing (pick, Escape, outside press, scroll, resize) runs the same
 * exit, and a trigger pressed again mid-exit turns the card around where it
 * stands instead of remounting it.
 */
export function MenuButton({
  items,
  value,
  onChange,
  ariaLabel,
  faceLabel,
  disabled,
  className = "",
  align = "left",
  width,
  lead,
  caret = "chevron",
}: {
  items: MenuItem[];
  value: string;
  onChange: (v: string) => void;
  ariaLabel: string;
  faceLabel?: string;
  disabled?: boolean;
  className?: string;
  align?: "left" | "right";
  width?: number;
  /** Something before the label: an icon, a provider's dot. */
  lead?: ReactNode;
  /** `chevron` flips while open; `select` is the two-way caret of a
   *  "Group by" box, which stays as it is. */
  caret?: "chevron" | "select";
}) {
  /** The card is mounted while `open`; a closing card stays mounted for its exit. */
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const btnRef = useRef<HTMLButtonElement>(null);
  const cardRef = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null);
  const closing = useRef(false);
  const entered = useRef(false);
  const exitTimer = useRef(0);
  /** Opened from the keyboard (Enter, Space, an arrow): its selected item,
   *  or the first one, takes the focus. A pointer leaves it on the trigger. */
  const keyboard = useRef(false);
  /** The focus has landed inside the card for this opening. */
  const landed = useRef(false);
  /** A Tab is closing the menu and moving the focus on: its direction. */
  const tabbed = useRef<0 | 1 | -1>(0);

  const place = () => {
    const btn = btnRef.current;
    if (!btn) return;
    const r = btn.getBoundingClientRect();
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    const w = Math.max(210, width ?? 0, r.width);
    const estH = items.length * 40 + 16;
    let left = align === "right" ? r.right - w : r.left;
    left = Math.min(Math.max(8, left), vw - w - 8);
    let top = r.bottom + 6;
    if (top + Math.min(estH, 380) > vh - 8) top = Math.max(8, r.top - Math.min(estH, 380) - 6);
    setPos({ left, top });
  };

  const close = useCallback(() => {
    const card = cardRef.current;
    if (!card || reducedMotion() || !canAnimate(card)) {
      setOpen(false);
      return;
    }
    if (closing.current) return;
    closing.current = true;
    // a ghost takes no focus and no taps from the first frame of its exit
    card.inert = true;
    card.setAttribute("aria-hidden", "true");
    // from wherever the card is now (it may still be arriving)
    const { transform: pose } = currentPose(card);
    cancelScripts(card);
    const anim = card.animate([{ transform: pose }, { transform: "translateY(5px) scale(.96)" }], {
      duration: FAST_MS,
      easing: EASE_IN,
      fill: "forwards",
    });
    anim.onfinish = () => {
      if (closing.current) setOpen(false);
    };
    // a hidden tab can hold the animation's finish; the card still goes
    window.clearTimeout(exitTimer.current);
    exitTimer.current = window.setTimeout(() => {
      if (closing.current) setOpen(false);
    }, 1000);
  }, []);

  const openMenu = () => {
    if (!closing.current) {
      setOpen(true);
      return;
    }
    // reopened during its exit: the card is still on screen, so it turns
    // around where it is
    closing.current = false;
    window.clearTimeout(exitTimer.current);
    const card = cardRef.current;
    if (!card) return;
    // the pose is read BEFORE the exit is cancelled: cancelling first drops
    // the card to its base styles, and the turn-around then snapped from
    // half-faded to full instead of continuing from where it was
    const { transform: pose } = currentPose(card);
    cancelScripts(card);
    card.inert = false;
    card.removeAttribute("aria-hidden");
    if (canAnimate(card)) {
      card.animate([{ transform: pose }, { transform: "none" }], { duration: BASE_MS, easing: EASE_OUT });
    }
    // turned around from the keyboard (Escape, then Enter at once): the
    // focus goes back in with the card, where a fresh opening puts it
    if (keyboard.current) land();
  };

  /** The card's items that can take the focus. */
  const itemsOf = () => [...(cardRef.current?.querySelectorAll<HTMLButtonElement>(".menu-item:not([aria-disabled='true'])") ?? [])];

  /** Where the focus goes when the card opens from the keyboard, or when an
   *  arrow enters it from the trigger: the selected item, else the first
   *  (the last, for an arrow up). */
  const land = (last = false) => {
    const els = itemsOf();
    if (els.length === 0) return;
    const selected = els.find((el) => el.getAttribute("aria-checked") === "true");
    (selected ?? (last ? els[els.length - 1] : els[0])).focus({ preventScroll: true });
  };

  /** Arrows walk the items, wrapping at either end. */
  const rove = (dir: 1 | -1) => {
    const els = itemsOf();
    if (els.length === 0) return;
    const i = els.indexOf(document.activeElement as HTMLButtonElement);
    els[i < 0 ? (dir > 0 ? 0 : els.length - 1) : (i + dir + els.length) % els.length].focus({ preventScroll: true });
  };

  // the next mount is a fresh entrance
  useEffect(() => {
    if (!open) {
      entered.current = false;
      closing.current = false;
      landed.current = false;
    }
  }, [open]);

  useLayoutEffect(() => {
    if (!open) {
      setPos(null);
      return;
    }
    place();
    const dismiss = () => close();
    window.addEventListener("resize", dismiss);
    window.addEventListener("scroll", dismiss, { passive: true });
    return () => {
      window.removeEventListener("resize", dismiss);
      window.removeEventListener("scroll", dismiss);
      window.clearTimeout(exitTimer.current);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, close]);

  useLayoutEffect(() => {
    if (!open || !pos || !cardRef.current || !btnRef.current) return;
    const card = cardRef.current;
    const trigger = btnRef.current.getBoundingClientRect();
    const vw = document.documentElement.clientWidth;
    const vh = window.innerHeight;
    const gap = 6;
    const margin = 8;
    const below = Math.max(0, vh - trigger.bottom - gap - margin);
    const above = Math.max(0, trigger.top - gap - margin);
    card.style.maxHeight = `${Math.max(80, Math.min(vh - margin * 2, Math.max(above, below)))}px`;
    card.style.overflowY = "auto";
    const w = card.offsetWidth;
    const h = card.offsetHeight;
    const left = Math.min(Math.max(margin, pos.left), Math.max(margin, vw - w - margin));
    const top = Math.min(
      Math.max(margin, below >= h + gap ? trigger.bottom + gap : trigger.top - h - gap),
      Math.max(margin, vh - h - margin),
    );
    if (Math.abs(left - pos.left) > 0.5 || Math.abs(top - pos.top) > 0.5) setPos({ left, top });
    // the card unfolds from the corner of its trigger: a top corner when it
    // opens below the trigger, a bottom corner when it had to open above
    card.style.transformOrigin = `${align === "right" ? "right" : "left"} ${below >= h + gap ? "top" : "bottom"}`;
    // opened from the keyboard: the focus goes in with the card, once it is
    // placed, so Enter finds an item under it and the arrows work at once
    if (keyboard.current && !landed.current) {
      landed.current = true;
      land();
    }
    if (entered.current || reducedMotion() || !canAnimate(card)) return;
    entered.current = true;
    cancelScripts(card);
    openPopover(card, ".menu-item");
  }, [open, pos, align]);

  useEffect(() => {
    if (!open) return;
    const away = (e: PointerEvent) => {
      const target = e.target as Node;
      if (rootRef.current?.contains(target) || cardRef.current?.contains(target)) return;
      close();
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        close();
        btnRef.current?.focus();
      }
    };
    document.addEventListener("pointerdown", away);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", away);
      document.removeEventListener("keydown", onKey);
    };
  }, [open, close]);

  /** A Tab out of the menu: the card goes at once (no card left pending
   *  behind the reader) and the focus steps on from the trigger, in the
   *  document's own order, once the card is gone. */
  const tabOut = (backward: boolean) => {
    tabbed.current = backward ? -1 : 1;
    closing.current = false;
    window.clearTimeout(exitTimer.current);
    setOpen(false);
  };
  useLayoutEffect(() => {
    if (open || !tabbed.current) return;
    const dir = tabbed.current;
    tabbed.current = 0;
    focusSibling(btnRef.current, dir);
  }, [open]);

  /** The focus left the menu for somewhere that is neither the card nor
   *  its trigger: the menu has lost its reader and closes the way an
   *  outside press closes it. */
  const onBlur = (e: React.FocusEvent<HTMLElement>) => {
    if (!open || closing.current || tabbed.current) return;
    const to = e.relatedTarget as Node | null;
    if (to && (cardRef.current?.contains(to) || rootRef.current?.contains(to))) return;
    close();
  };

  const current = items.find((i) => i.value === value);

  return (
    <>
      <div ref={rootRef} className={className} onBlur={onBlur}>
        <button
          ref={btnRef}
          type="button"
          className="menu-btn"
          aria-haspopup="menu"
          aria-expanded={open}
          aria-label={ariaLabel}
          disabled={disabled}
          onClick={() => (open && !closing.current ? close() : openMenu())}
          onPointerDown={() => {
            keyboard.current = false;
          }}
          onKeyDown={(e) => {
            if (e.key === "Enter" || e.key === " " || e.key === "ArrowDown" || e.key === "ArrowUp") keyboard.current = true;
            if (e.key === "ArrowDown" && open) {
              e.preventDefault();
              land();
            } else if (e.key === "ArrowUp" && open) {
              e.preventDefault();
              land(true);
            } else if (e.key === "Tab" && open) {
              // the browser's own Tab moves the focus on from here
              tabbed.current = 0;
              closing.current = false;
              window.clearTimeout(exitTimer.current);
              setOpen(false);
            }
          }}
        >
          {lead}
          <span className="min-w-0">{faceLabel ?? current?.label ?? value}</span>
          <span className="text-ink-3 flex mi-caret" aria-hidden>
            <Glyph name={caret === "select" ? "select" : "chevron"} />
          </span>
        </button>
      </div>
      {open && pos && createPortal(
        <div
          ref={cardRef}
          className="menu-card"
          role="menu"
          aria-label={ariaLabel}
          style={{ left: pos.left, top: pos.top }}
          onBlur={onBlur}
          onKeyDown={(e) => {
            if (e.key === "ArrowDown") {
              e.preventDefault();
              rove(1);
            } else if (e.key === "ArrowUp") {
              e.preventDefault();
              rove(-1);
            } else if (e.key === "Tab") {
              e.preventDefault();
              tabOut(e.shiftKey);
            }
          }}
        >
          {items.map((it) => (
            <button
              key={it.value}
              type="button"
              role="menuitemradio"
              aria-checked={it.value === value}
              aria-selected={it.value === value}
              aria-disabled={it.disabled || undefined}
              className="menu-item"
              onClick={() => {
                if (it.disabled) return;
                onChange(it.value);
                close();
                // the item that was pressed goes with the card: without this
                // the focus fell to <body>, for a pointer pick as for Enter
                btnRef.current?.focus({ preventScroll: true });
              }}
            >
              <span className="mi-check">
                <Glyph name="check" />
              </span>
              {it.icon && <Glyph name={it.icon} />}
              <span className="min-w-0">{it.label}</span>
              {it.note && <span className="mi-note shrink-0">{it.note}</span>}
              {it.sepAfter && <span className="menu-sep absolute left-2 right-2 -bottom-[5px]" aria-hidden />}
            </button>
          ))}
        </div>,
        document.body,
      )}
    </>
  );
}
/**
 * A square "..." button that opens a small card from its own corner and
 * STAYS open while its controls are used (the strip's Cumulative toggle). The
 * card is placed, enters and leaves exactly like MenuButton's: fixed off the
 * trigger's rect, every way of closing runs the same exit from wherever the
 * card is, and a press on the trigger mid-exit turns it around in place.
 */
export function KebabMenu({ label, children }: { label: string; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const btnRef = useRef<HTMLButtonElement>(null);
  const cardRef = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null);
  const closing = useRef(false);
  const entered = useRef(false);
  const exitTimer = useRef(0);
  const id = useId();

  const close = useCallback(() => {
    const card = cardRef.current;
    if (!card || reducedMotion() || !canAnimate(card)) {
      setOpen(false);
      return;
    }
    if (closing.current) return;
    closing.current = true;
    // a ghost takes no focus and no taps from the first frame of its exit
    card.inert = true;
    card.setAttribute("aria-hidden", "true");
    const { transform: pose } = currentPose(card);
    cancelScripts(card);
    const anim = card.animate([{ transform: pose }, { transform: "translateY(5px) scale(.96)" }], {
      duration: FAST_MS,
      easing: EASE_IN,
      fill: "forwards",
    });
    anim.onfinish = () => {
      if (closing.current) setOpen(false);
    };
    window.clearTimeout(exitTimer.current);
    exitTimer.current = window.setTimeout(() => {
      if (closing.current) setOpen(false);
    }, 1000);
  }, []);

  const openCard = () => {
    if (!closing.current) {
      setOpen(true);
      return;
    }
    // reopened during its exit: the card turns around where it is
    closing.current = false;
    window.clearTimeout(exitTimer.current);
    const card = cardRef.current;
    if (!card) return;
    const { transform: pose } = currentPose(card);
    cancelScripts(card);
    card.inert = false;
    card.removeAttribute("aria-hidden");
    if (canAnimate(card)) {
      card.animate([{ transform: pose }, { transform: "none" }], { duration: BASE_MS, easing: EASE_OUT });
    }
  };

  // the next mount is a fresh entrance
  useEffect(() => {
    if (!open) {
      entered.current = false;
      closing.current = false;
    }
  }, [open]);

  useLayoutEffect(() => {
    if (!open) {
      setPos(null);
      return;
    }
    const btn = btnRef.current;
    if (btn) {
      const r = btn.getBoundingClientRect();
      const vw = window.innerWidth;
      const vh = window.innerHeight;
      const w = Math.max(220, r.width);
      const left = Math.min(Math.max(8, r.right - w), vw - w - 8);
      let top = r.bottom + 6;
      if (top + 120 > vh - 8) top = Math.max(8, r.top - 120 - 6);
      setPos({ left, top });
    }
    const dismiss = () => close();
    window.addEventListener("resize", dismiss);
    window.addEventListener("scroll", dismiss, { passive: true });
    return () => {
      window.removeEventListener("resize", dismiss);
      window.removeEventListener("scroll", dismiss);
      window.clearTimeout(exitTimer.current);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, close]);

  // once measured, keep the card inside the viewport and unfold it from the
  // trigger's corner; focus lands on its first control
  useLayoutEffect(() => {
    if (!open || !pos || !cardRef.current || !btnRef.current) return;
    const card = cardRef.current;
    const trigger = btnRef.current.getBoundingClientRect();
    const vw = document.documentElement.clientWidth;
    const vh = window.innerHeight;
    const gap = 6;
    const margin = 8;
    const below = Math.max(0, vh - trigger.bottom - gap - margin);
    const w = card.offsetWidth;
    const h = card.offsetHeight;
    const left = Math.min(Math.max(margin, pos.left), Math.max(margin, vw - w - margin));
    const top = Math.min(
      Math.max(margin, below >= h + gap ? trigger.bottom + gap : trigger.top - h - gap),
      Math.max(margin, vh - h - margin),
    );
    if (Math.abs(left - pos.left) > 0.5 || Math.abs(top - pos.top) > 0.5) setPos({ left, top });
    card.style.transformOrigin = `right ${below >= h + gap ? "top" : "bottom"}`;
    // the keyboard lands on the card's first control the moment it is there
    card.querySelector<HTMLElement>("button, input, select, textarea, [tabindex]")?.focus({ preventScroll: true });
    if (entered.current || reducedMotion() || !canAnimate(card)) return;
    entered.current = true;
    cancelScripts(card);
    openPopover(card, ".kebab-row");
  }, [open, pos]);

  useEffect(() => {
    if (!open) return;
    const away = (e: PointerEvent) => {
      const target = e.target as Node;
      if (rootRef.current?.contains(target) || cardRef.current?.contains(target)) return;
      close();
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        close();
        btnRef.current?.focus();
      }
    };
    document.addEventListener("pointerdown", away);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", away);
      document.removeEventListener("keydown", onKey);
    };
  }, [open, close]);

  return (
    <>
      <div ref={rootRef}>
        <button
          ref={btnRef}
          type="button"
          className="menu-btn strip-btn strip-btn--icon"
          aria-haspopup="dialog"
          aria-expanded={open}
          aria-controls={open ? id : undefined}
          aria-label={label}
          title={label}
          onClick={() => (open && !closing.current ? close() : openCard())}
        >
          <Glyph name="more" strokeWidth={2.5} />
        </button>
      </div>
      {open &&
        pos &&
        createPortal(
          <div ref={cardRef} id={id} className="menu-card kebab-card" role="group" aria-label={label} style={{ left: pos.left, top: pos.top }}>
            {children}
          </div>,
          document.body,
        )}
    </>
  );
}

/* ---------- sheet: bottom sheet on phone, dialog on desktop ---------- */

let activeSheetLocks = 0;
let savedScrollStyles: { overflow: string; overscrollBehavior: string } | null = null;

function lockPageScroll() {
  const html = document.documentElement;
  if (activeSheetLocks === 0) {
    savedScrollStyles = { overflow: html.style.overflow, overscrollBehavior: html.style.overscrollBehavior };
    html.style.overflow = "hidden";
    html.style.overscrollBehavior = "contain";
  }
  activeSheetLocks += 1;

  return () => {
    activeSheetLocks = Math.max(0, activeSheetLocks - 1);
    if (activeSheetLocks !== 0 || !savedScrollStyles) return;
    html.style.overflow = savedScrollStyles.overflow;
    html.style.overscrollBehavior = savedScrollStyles.overscrollBehavior;
    savedScrollStyles = null;
  };
}

/**
 * What a modal sheet takes from the page while it is on screen: everything
 * outside the sheet layer is inert and hidden from assistive technology, so
 * a reader cannot browse or a pointer cannot reach the view behind it (the
 * focus trap already kept the keyboard inside; this closes the rest).
 *
 * Menus stay live: a menu card is portalled beside the sheets and opens
 * from inside one (the add-account flow). Another sheet in the stack is
 * left to the stack itself, which makes the lower ones inert. The first
 * sheet to mount takes the page; the last one to leave gives it back, with
 * whatever `inert` and `aria-hidden` each element had before.
 */
let sheetLocks = 0;
let pageBefore: [HTMLElement, string | null, string | null][] = [];

function lockPage(host: Element | null): () => void {
  if (sheetLocks === 0) {
    pageBefore = [];
    for (const node of document.body.children) {
      if (!(node instanceof HTMLElement) || node === host) continue;
      if (node.matches("script, style, link, noscript, template, meta, .menu-card, .exit-ghost") || node.querySelector(".sheet-panel")) continue;
      pageBefore.push([node, node.getAttribute("inert"), node.getAttribute("aria-hidden")]);
      node.setAttribute("inert", "");
      node.setAttribute("aria-hidden", "true");
    }
  }
  sheetLocks += 1;

  return () => {
    sheetLocks = Math.max(0, sheetLocks - 1);
    if (sheetLocks !== 0) return;
    for (const [node, inert, hidden] of pageBefore) {
      if (inert === null) node.removeAttribute("inert");
      else node.setAttribute("inert", inert);
      if (hidden === null) node.removeAttribute("aria-hidden");
      else node.setAttribute("aria-hidden", hidden);
    }
    pageBefore = [];
  };
}

/** The one curve, for the Web Animations the sheet runs. */
const EASE = EASE_OUT;

/**
 * The sheet stack: every panel on screen but the top one steps back (the
 * `.under` class, animated in CSS) and leaves the focus order. Called when a
 * sheet mounts, when one starts leaving (so the one under it returns while
 * the top one is still on its way out), and when one unmounts outright.
 */
function restackSheets() {
  const panels = [...document.querySelectorAll<HTMLElement>(".sheet-panel")].filter(
    (p) => p.isConnected && !p.hasAttribute("data-leaving"),
  );
  panels.forEach((p, i) => {
    const under = i < panels.length - 1;
    p.classList.toggle("under", under);
    p.inert = under;
    if (under) p.setAttribute("aria-hidden", "true");
    else p.removeAttribute("aria-hidden");
  });
}

/** A centered desktop panel changes size in layout once. Its surface follows
 * with a transform from its last visual height. The phone stays docked. */
function followHeight(panel: HTMLElement): () => void {
  if (!window.matchMedia("(min-width: 768px)").matches) return () => {};
  let height = panel.offsetHeight;
  let flight: Animation | null = null;
  let startScale = 1;
  const observer = new ResizeObserver(() => {
    const next = panel.offsetHeight;
    if (Math.abs(next - height) < 2) return;
    const running = flight?.effect?.getComputedTiming().progress;
    const from = height * (running == null ? 1 : startScale + (1 - startScale) * running);
    height = next;
    flight?.cancel();
    if (reducedMotion() || !canAnimate(panel) || !next) return;
    startScale = from / next;
    flight = panel.animate([{ transform: `scaleY(${startScale})` }, { transform: "scaleY(1)" }], {
      duration: BASE_MS, easing: EASE_OUT, composite: "add",
    });
  });
  observer.observe(panel);
  return () => {
    observer.disconnect();
    flight?.cancel();
  };
}

export function Sheet({
  title,
  sub,
  onClose,
  children,
  footer,
  wide,
  label,
  closeLabel = "Cancel",
  action,
  onEscapeKey,
  beforeClose,
  closeRequest,
  dismissible = true,
}: {
  title: string;
  sub?: ReactNode;
  onClose: () => void;
  children: ReactNode;
  /** The sheet's controls. A function receives the animated close, so a
   *  footer button that dismisses (Cancel) leaves the way the X and Escape
   *  do instead of popping out. */
  footer?: ReactNode | ((close: () => void) => ReactNode);
  wide?: boolean;
  label?: string;
  /** Left text button (defaults to "Cancel"); pass "" to hide. */
  closeLabel?: string;
  /** Right text button — the sheet's primary verb. */
  action?: { label: string; onClick: () => void; disabled?: boolean; tone?: "accent" | "red" };
  /** Intercept Escape (e.g. to confirm discarding a draft). */
  onEscapeKey?: () => void;
  /** A veto, checked BEFORE any close gesture starts its exit (X, backdrop,
   *  Escape, drag, a route change). Return false to keep the sheet exactly as
   *  it is - typically to open a confirm over it. The Models drawer used to
   *  pass a maybe-close as `onClose`: the exit ran first, then the app asked
   *  "discard?", and the filled, inert panel trapped the screen for good. */
  beforeClose?: () => boolean;
  /** The caller's own close, at a moment it chooses: increment it and the
   *  sheet runs the same exit a gesture gets, then `onClose`. It is not a
   *  gesture, so the busy lock (`dismissible`) does not hold it back - an
   *  action that has just finished may still have its busy flag up for a
   *  render - but `beforeClose` can still veto it. */
  closeRequest?: number;
  /** False while an action is in flight: backdrop, X, Escape and drag no
   *  longer close it (a close that the caller would refuse left an invisible,
   *  inert sheet over the page until the action ended). */
  dismissible?: boolean;
}) {
  const panelRef = useRef<HTMLDivElement>(null);
  const escapeKeyRef = useRef(onEscapeKey);
  const onCloseRef = useRef(onClose);
  const dismissibleRef = useRef(dismissible ?? true);
  const beforeCloseRef = useRef(beforeClose);
  useEffect(() => {
    escapeKeyRef.current = onEscapeKey;
    onCloseRef.current = onClose;
    dismissibleRef.current = dismissible ?? true;
    beforeCloseRef.current = beforeClose;
  });

  // The page behind a sheet must not scroll (iOS locks it), and the sheet's
  // own scroll area never chains to the page.
  useEffect(() => lockPageScroll(), []);

  // The page behind a modal sheet is inert, and hidden from assistive
  // technology, for as long as any sheet is on screen (see lockPage). Its
  // cleanup is a layout effect's, so it runs before the focus trap's own
  // cleanup puts the focus back on the page.
  useLayoutEffect(() => lockPage(panelRef.current?.parentElement ?? null), []);

  // Where this sheet stands in the stack: under whatever came after it. The
  // cleanup runs in both phases: a raw close (a finished action) must let
  // the sheet under it return in the same frame the DOM node goes away.
  useLayoutEffect(() => {
    restackSheets();
    return () => restackSheets();
  }, []);
  useEffect(() => () => restackSheets(), []);

  // The height follows the content (see followHeight).
  useEffect(() => {
    const panel = panelRef.current;
    if (!panel) return;
    return followHeight(panel);
  }, []);

  // Escape closes (every sheet must be dismissable); a caller needing a
  // confirm-first policy (unsaved drafts) intercepts via onEscapeKey.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      const sheets = document.querySelectorAll(".sheet-panel");
      if (sheets[sheets.length - 1] !== panelRef.current) return;
      e.stopPropagation();
      if (escapeKeyRef.current) escapeKeyRef.current();
      else requestClose();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);

  // focus lands inside; Tab stays inside.
  useEffect(() => {
    const panel = panelRef.current;
    if (!panel) return;
    const previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    panel.focus({ preventScroll: true });
    const onKey = (e: KeyboardEvent) => {
      const sheets = document.querySelectorAll(".sheet-panel");
      if (sheets[sheets.length - 1] !== panel) return;
      if (e.key === "Tab") {
        const els = [...panel.querySelectorAll<HTMLElement>('button, [href], input, select, textarea, [tabindex]:not([tabindex="-1"])')].filter(
          (el) => !el.hasAttribute("disabled") && el.offsetParent !== null,
        );
        if (els.length === 0) return;
        const first = els[0];
        const last = els[els.length - 1];
        if (e.shiftKey && document.activeElement === first) {
          e.preventDefault();
          last.focus();
        } else if (!e.shiftKey && document.activeElement === last) {
          e.preventDefault();
          first.focus();
        } else if (!panel.contains(document.activeElement) || document.activeElement === panel) {
          e.preventDefault();
          first.focus();
        }
      }
    };
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("keydown", onKey);
      const sheets = document.querySelectorAll<HTMLElement>(".sheet-panel");
      const parent = sheets[sheets.length - 1];
      if (parent) parent.focus({ preventScroll: true });
      else if (previousFocus?.isConnected) previousFocus.focus({ preventScroll: true });
    };
  }, []);

  // Every close runs the exit animation first, then unmounts: the gestures
  // (backdrop, X, Escape, drag, a route change) and the caller's own
  // `closeRequest`. A caller that drops its state directly still closes in a
  // pop, and the affirmative button of a confirm used to: an action that
  // went through is as good a reason to leave as a gesture, and it leaves
  // the same way.
  const closingRef = useRef(false);
  /** The exit itself, from wherever the panel is; `onClose` runs once it has
   *  finished. The checks a close answers to are made before this (see
   *  requestClose). */
  const leave = useCallback(() => {
    closingRef.current = true;
    const panel = panelRef.current;
    const host = panel?.parentElement;
    const backdrop = host?.querySelector<HTMLElement>(".sheet-backdrop") ?? null;
    if (!panel || reducedMotion() || !canAnimate(panel)) {
      onCloseRef.current();
      return;
    }
    // from the moment it starts leaving, the panel is a ghost: out of the
    // stack (the sheet under it returns to full size now), untouchable, and
    // out of the focus order
    panel.setAttribute("data-leaving", "");
    panel.inert = true;
    panel.setAttribute("aria-hidden", "true");
    restackSheets();
    const desktop = window.matchMedia("(min-width: 768px)").matches;
    const dur = desktop ? 160 : 260;
    // the exit starts wherever the panel is: settled, still arriving, or
    // held by a finger a hundred pixels down the screen
    const from = currentPose(panel);
    const backdropFrom = backdrop ? getComputedStyle(backdrop).opacity : "1";
    cancelScripts(panel);
    if (backdrop) cancelScripts(backdrop);
    const out = desktop
      ? [{ transform: from.transform }, { transform: "scale(0.97) translateY(8px)" }]
      : [{ transform: from.transform }, { transform: "translateY(100%)" }];
    const anim = panel.animate(out, { duration: dur, easing: EASE_IN, fill: "forwards" });
    backdrop?.animate([{ opacity: backdropFrom }, { opacity: 0 }], { duration: dur, easing: "linear" });
    let done = false;
    const finish = () => {
      if (done) return;
      done = true;
      onCloseRef.current();
    };
    anim.addEventListener("finish", finish, { once: true });
    // the animation's own end is the path; the timer only rescues a sheet
    // whose animation never reports finishing (a hidden tab), and it must
    // never win against an exit that is merely slow
    setTimeout(
      () => {
        anim.cancel();
        finish();
      },
      Math.max(dur + 150, 1200),
    );
  }, []);

  /** A gesture asking to close (backdrop, X, Escape, drag, a route change).
   *  False when it was refused - the sheet is busy, or `beforeClose` vetoed
   *  it - and the sheet is untouched, so a drag that asked must settle back
   *  instead. */
  const requestClose = useCallback((): boolean => {
    if (closingRef.current || !dismissibleRef.current) return false;
    if (beforeCloseRef.current && beforeCloseRef.current() === false) return false;
    leave();
    return true;
  }, [leave]);

  // The caller's close (see `closeRequest`): not a gesture, so the busy lock
  // does not hold it back; the veto still can.
  const seenCloseRequest = useRef(closeRequest);
  useEffect(() => {
    if (closeRequest === undefined || closeRequest === seenCloseRequest.current) return;
    seenCloseRequest.current = closeRequest;
    if (closingRef.current) return;
    if (beforeCloseRef.current && beforeCloseRef.current() === false) return;
    leave();
  }, [closeRequest, leave]);

  // A route change (the phone's back gesture, a hash link) closes the top
  // sheet the way Escape does; sheets live outside the router, so without
  // this the sheet of a view that just got hidden floated over the next one
  // until Escape (audit 2026-11-29). The veto and the busy lock still apply.
  useEffect(() => {
    const onHash = () => {
      const sheets = document.querySelectorAll(".sheet-panel");
      if (sheets[sheets.length - 1] !== panelRef.current) return;
      requestClose();
    };
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, [requestClose]);

  // phone drag-to-dismiss from the grip: the grabber and the header row
  // around it, never its buttons (their click would be lost to the capture).
  // The panel follows the finger with no lag, the dimming leaves with it, a
  // short drag settles back where it was, a long one keeps going out.
  const drag = useRef<{ y0: number; base: number; dy: number } | null>(null);
  const returning = useRef<Animation | null>(null);
  const onGrabPointerDown = (e: React.PointerEvent) => {
    if (window.matchMedia("(min-width: 768px)").matches) return;
    if ((e.target as HTMLElement).closest("button, a, input")) return;
    const panel = panelRef.current;
    if (!panel) return;
    // a new grab interrupts a settle-back in flight, from the offset it reached
    returning.current?.cancel();
    returning.current = null;
    const base = currentTranslateY(panel);
    drag.current = { y0: e.clientY, base, dy: base };
    panel.classList.add("dragging");
    (e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
  };
  const onGrabPointerMove = (e: React.PointerEvent) => {
    const d = drag.current;
    const panel = panelRef.current;
    if (!d || !panel) return;
    d.dy = Math.max(0, d.base + e.clientY - d.y0);
    panel.style.transform = `translateY(${d.dy}px)`;
    const backdrop = panel.parentElement?.querySelector<HTMLElement>(".sheet-backdrop");
    if (backdrop) backdrop.style.opacity = String(1 - Math.min(d.dy / 420, 0.55));
  };
  const onGrabPointerUp = () => {
    const d = drag.current;
    drag.current = null;
    const panel = panelRef.current;
    if (!d || !panel) return;
    panel.classList.remove("dragging");
    const backdrop = panel.parentElement?.querySelector<HTMLElement>(".sheet-backdrop") ?? null;
    if (d.dy > 110 && requestClose()) return;
    if (d.dy === 0) {
      panel.style.transform = "";
      if (backdrop) backdrop.style.opacity = "";
      return;
    }
    if (reducedMotion() || !canAnimate(panel)) {
      panel.style.transform = "";
      if (backdrop) backdrop.style.opacity = "";
      return;
    }
    const back = panel.animate([{ transform: `translateY(${d.dy}px)` }, { transform: "none" }], { duration: DATA_MS, easing: EASE_OUT });
    returning.current = back;
    back.onfinish = () => {
      panel.style.transform = "";
      returning.current = null;
    };
    if (backdrop) {
      const from = getComputedStyle(backdrop).opacity;
      const b = backdrop.animate([{ opacity: from }, { opacity: 1 }], { duration: DATA_MS, easing: EASE_OUT });
      b.onfinish = () => {
        backdrop.style.opacity = "";
      };
    }
  };

  // Entrance via Web Animations, cancelled a tick after it should end. A CSS
  // animation (fill both) once froze at its first keyframe on some compositor
  // paths; WAAPI plus an explicit cancel can never leave the panel
  // off-position or invisible. The panel rises with a touch of scale on
  // desktop and slides the full way on phones; reduced motion skips it. The
  // backdrop fades in the same way (never a filled CSS animation), so a drag
  // can take its opacity over and the exit can start from that value.
  useEffect(() => {
    const panel = panelRef.current;
    const backdrop = panel?.parentElement?.querySelector<HTMLElement>(".sheet-backdrop") ?? null;
    if (!panel) return;
    if (reducedMotion() || !canAnimate(panel)) return;
    const desktop = window.matchMedia("(min-width: 768px)").matches;
    const anim = desktop
      ? panel.animate(
          [{ transform: "translateY(8px) scale(.96)" }, { transform: "none" }],
          { duration: BASE_MS, easing: EASE_OUT },
        )
      : panel.animate(
          [{ transform: "translateY(100%)" }, { transform: "none" }],
          { duration: DATA_MS, easing: EASE_OUT },
        );
    staggerItems(panel, ".range-option, .row-btn, .sheet-body > .field");
    const fade = canAnimate(backdrop) ? backdrop.animate([{ opacity: 0 }, { opacity: 1 }], { duration: BASE_MS, easing: EASE }) : null;
    const fail = setTimeout(() => {
      anim.cancel();
      fade?.cancel();
    }, 1000);
    return () => {
      clearTimeout(fail);
      if (anim.playState !== "finished") anim.cancel();
      if (fade && fade.playState !== "finished") fade.cancel();
    };
  }, []);

  return createPortal(
    <div role="dialog" aria-modal="true" aria-label={label ?? title}>
      <div className="sheet-backdrop" onClick={requestClose} aria-hidden />
      <div ref={panelRef} className={`sheet-panel${wide ? " wide" : ""}`} tabIndex={-1}>
        <div
          className="sheet-grip"
          onPointerDown={onGrabPointerDown}
          onPointerMove={onGrabPointerMove}
          onPointerUp={onGrabPointerUp}
          onPointerCancel={onGrabPointerUp}
        >
          <div className="grabber" aria-hidden />
          <div className="sheet-head">
            {closeLabel !== "" && (
              <button type="button" className="sheet-x" onClick={requestClose} disabled={!dismissible}>
                {closeLabel}
              </button>
            )}
            <div className="flex-1 min-w-0 text-center">
              <p className="sheet-title">{title}</p>
              {sub != null && <p className="sheet-sub">{sub}</p>}
            </div>
            {action ? (
              <button
                type="button"
                className={`sheet-act${action.tone === "red" ? " danger" : ""}`}
                onClick={action.onClick}
                disabled={action.disabled}
              >
                {action.label}
              </button>
            ) : (
              <span style={{ width: 52 }} className="flex-none" aria-hidden />
            )}
          </div>
        </div>
        <div className="sheet-body">{children}</div>
        {footer && <div className="sheet-foot">{typeof footer === "function" ? footer(requestClose) : footer}</div>}
      </div>
    </div>,
    document.body,
  );
}
/** A confirm: the question, what it means, and the one destructive button
 *  this whole panel allows to be red. */
export function ConfirmSheet({
  title,
  message,
  confirmLabel,
  busyLabel,
  busy,
  destructive = true,
  onConfirm,
  onClose,
}: {
  title: string;
  message: ReactNode;
  confirmLabel: string;
  busyLabel?: string;
  busy?: boolean;
  destructive?: boolean;
  /** The decision. It may return a promise, which the sheet waits for (the
   *  button shows its busy label meanwhile). `false`, or a rejection, means
   *  "not done": the sheet stays open and the caller has already said why (a
   *  toast). Anything else sends the sheet out through its exit, the one way
   *  this panel ever leaves - the button used to drop it in a pop while its
   *  own Cancel slid away. */
  onConfirm: () => void | boolean | Promise<unknown>;
  onClose: () => void;
}) {
  /** The decision is still being carried out (its promise has not settled). */
  const [pending, setPending] = useState(false);
  /** A decision that did not go through: the button takes the focus back. */
  const [refused, setRefused] = useState(0);
  /** Bumped to send the sheet out through Sheet's own exit. */
  const [leave, setLeave] = useState(0);
  const confirmRef = useRef<HTMLButtonElement>(null);
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  });
  // a button that was disabled while busy drops the focus to <body>; a sheet
  // that stays open must not leave the keyboard nowhere
  useEffect(() => {
    if (refused) confirmRef.current?.focus({ preventScroll: true });
  }, [refused, busy]);

  const confirm = () => {
    const outcome = onConfirm();
    if (typeof outcome === "object" && outcome !== null && typeof outcome.then === "function") {
      setPending(true);
      outcome.then(
        (value: unknown) => {
          if (!mounted.current) return;
          setPending(false);
          if (value === false) setRefused((n) => n + 1);
          else setLeave((n) => n + 1);
        },
        () => {
          if (!mounted.current) return;
          setPending(false);
          setRefused((n) => n + 1);
        },
      );
      return;
    }
    if (outcome === false) setRefused((n) => n + 1);
    else setLeave((n) => n + 1);
  };

  return (
    <Sheet
      title={title}
      onClose={onClose}
      dismissible={!busy && !pending}
      closeRequest={leave}
      label={title}
      closeLabel=""
      footer={(close) => (
        <>
          <button type="button" className="btn btn-secondary btn-full" onClick={close} disabled={busy || pending}>
            Cancel
          </button>
          <button
            ref={confirmRef}
            type="button"
            className={`btn btn-full ${destructive ? "btn-confirm-danger" : "btn-primary"}`}
            onClick={confirm}
            disabled={busy || pending}
          >
            {busy || pending ? busyLabel ?? confirmLabel : confirmLabel}
          </button>
        </>
      )}
    >
      <p className="text-footnote text-ink-2 leading-5 py-2">{message}</p>
    </Sheet>
  );
}

/** Search field: a quiet track, the magnifier, a clear button while typing. */
export function SearchField({
  value,
  onChange,
  placeholder,
  ariaLabel,
  className = "",
}: {
  value: string;
  onChange: (v: string) => void;
  placeholder: string;
  ariaLabel: string;
  className?: string;
}) {
  return (
    <div className={`search ${className}`}>
      <Glyph name="search" />
      <input
        type="search"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder}
        aria-label={ariaLabel}
        className="field w-full"
      />
      {value !== "" && (
        <button type="button" aria-label="Clear search" onClick={() => onChange("")} className="search-clear">
          <Glyph name="close" />
        </button>
      )}
    </div>
  );
}
