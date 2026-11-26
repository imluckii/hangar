import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { FROST30, FROST40 } from "../charts/theme";
import { providerColor, quotaLamp } from "../lib/palette";

/*
   SF-symbol-ish glyph set — one 24-grid vocabulary, rounded caps,
   inherited color. Icons whisper; the figures carry the screen.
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
  key: "M15.5 3.5a5.5 5.5 0 1 0-4.9 8L9.4 12.7H6.6V9.9L3.5 6.8 6.8 3.5l3.1 3.1a5.5 5.5 0 0 1 5.6-3.1Z M16.5 8m-.9 0a.9.9 0 1 0 1.8 0a.9.9 0 1 0-1.8 0",
  layers: "M12 3 3 8l9 5 9-5-9-5Z M3 13l9 5 9-5 M3 17.5l9 5 9-5",
  users: "M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2 M9 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8Z M22 21v-2a4 4 0 0 0-3-3.87 M16 3.13a4 4 0 0 1 0 7.75",
  gauge: "M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6Z M12 2a10 10 0 1 0 10 10 M12 12l3.5-4",
  shield: "M12 3l7 2.8v6.1c0 4.4-3 7.6-7 9.1-4-1.5-7-4.7-7-9.1V5.8Z",
  server: "M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z M3.3 7 12 12l8.7-5 M12 22V12",
  route: "M5 19m-1.8 0a1.8 1.8 0 1 0 3.6 0a1.8 1.8 0 1 0-3.6 0 M19 5m-1.8 0a1.8 1.8 0 1 0 3.6 0a1.8 1.8 0 1 0-3.6 0 M6.8 19H13a4 4 0 0 0 0-8H9a4 4 0 0 1 0-8h4.2",
  clock: "M12 3a9 9 0 1 0 0 18a9 9 0 1 0 0-18 M12 7.5V12l3 2",
  retry: "M3.5 12a8.5 8.5 0 1 0 2.5-6 M6 3v4h4",
  alert: "M12 4 2.8 20h18.4Z M12 10v4 M12 17.2v.3",
  wrench: "M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76Z",
  tower: "M5 21h14 M8 21V6l4-4 4 4v15 M11 10h2 M11 14h2",
  lock: "M7 11V8a5 5 0 0 1 10 0v3 M5.5 11h13v10h-13Z M12 15v2",
  copy: "M9 9h10v12H9Z M5 15H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v1",
} as const;

export type IconName = keyof typeof ICONS;

export function Glyph({ name, size = 16, strokeWidth = 1.8 }: { name: IconName; size?: number; strokeWidth?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor"
      strokeWidth={strokeWidth} strokeLinecap="round" strokeLinejoin="round" aria-hidden className="shrink-0">
      <path d={ICONS[name]} />
    </svg>
  );
}

/* ---------- provider marks ---------- */

/**
 * The pool providers as their own marks, not just hues: the shape names the
 * family at a glance and the hue still ties the row to the chart series.
 * Brand marks for the providers that ship one (OpenAI's knot for Codex,
 * the X mark for Grok, Z.ai's letter), a terminal prompt for OpenCode, a
 * sparkle for anything unknown. Reads at 12px.
 */
const PROVIDER_MARKS: Record<string, string> = {
  codex:
    "M22.2819 9.8211a5.9847 5.9847 0 0 0-.5157-4.9108 6.0462 6.0462 0 0 0-6.5098-2.9A6.0651 6.0651 0 0 0 4.9807 4.1818a5.9847 5.9847 0 0 0-3.9977 2.9 6.0462 6.0462 0 0 0 .7427 7.0966 5.98 5.98 0 0 0 .511 4.9107 6.051 6.051 0 0 0 6.5146 2.9001A5.9847 5.9847 0 0 0 13.2599 24a6.0557 6.0557 0 0 0 5.7718-4.2058 5.9894 5.9894 0 0 0 3.9977-2.9001 6.0557 6.0557 0 0 0-.7475-7.0729zm-9.022 12.6081a4.4755 4.4755 0 0 1-2.8764-1.0408l.1419-.0804 4.7783-2.7582a.7948.7948 0 0 0 .3927-.6813v-6.7369l2.02 1.1686a.071.071 0 0 1 .038.052v5.5826a4.504 4.504 0 0 1-4.4945 4.4944zm-9.6607-4.1254a4.4708 4.4708 0 0 1-.5346-3.0137l.142.0852 4.783 2.7582a.7712.7712 0 0 0 .7806 0l5.8428-3.3685v2.3324a.0804.0804 0 0 1-.0332.0615L9.74 19.9502a4.4992 4.4992 0 0 1-6.1408-1.6464zM2.3408 7.8956a4.485 4.485 0 0 1 2.3655-1.9728V11.6a.7664.7664 0 0 0 .3879.6765l5.8144 3.3543-2.0201 1.1685a.0757.0757 0 0 1-.071 0l-4.8303-2.7865A4.504 4.504 0 0 1 2.3408 7.872zm16.5963 3.8558L13.1038 8.364 15.1192 7.2a.0757.0757 0 0 1 .071 0l4.8303 2.7913a4.4944 4.4944 0 0 1-.6765 8.1042v-5.6772a.79.79 0 0 0-.407-.667zm2.0107-3.0231l-.142-.0852-4.7735-2.7818a.7759.7759 0 0 0-.7854 0L9.409 9.2297V6.8974a.0662.0662 0 0 1 .0284-.0615l4.8303-2.7866a4.4992 4.4992 0 0 1 6.6802 4.66zM8.3065 12.863l-2.02-1.1638a.0804.0804 0 0 1-.038-.0567V6.0742a4.4992 4.4992 0 0 1 7.3757-3.4537l-.142.0805L8.704 5.459a.7948.7948 0 0 0-.3927.6813zm1.0976-2.3654l2.602-1.4998 2.6069 1.4998v2.9994l-2.5974 1.4997-2.6067-1.4997Z",
  grok: "M18.901 1.153h3.68l-8.04 9.19L24 22.846h-7.406l-5.8-7.584-6.638 7.584H.474l8.6-9.83L0 1.154h7.594l5.243 6.932ZM17.61 20.644h2.039L6.486 3.24H4.298Z",
  zai: "M4.2 4H20v2.9L9.5 17.1H20V20H4.2v-2.9L14.7 6.9H4.2Z",
  other: "M12 2.4l2.4 7.2 7.2 2.4-7.2 2.4-2.4 7.2-2.4-7.2L2.4 12l7.2-2.4Z",
};

export function ProviderIcon({
  provider,
  size = 13,
  color,
}: {
  provider?: string;
  size?: number;
  /** Defaults to the provider's series hue. */
  color?: string;
}) {
  const id = provider ?? "other";
  const tone = color ?? providerColor(id);
  if (id === "opencode-go") {
    return (
      <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden className="shrink-0" style={{ color: tone }}>
        <path
          d="M5 6.8l5.2 5.2L5 17.2 M13.4 17.2h6"
          fill="none" stroke="currentColor" strokeWidth={2.6}
          strokeLinecap="round" strokeLinejoin="round"
        />
      </svg>
    );
  }
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden className="shrink-0" style={{ color: tone }}>
      <path d={PROVIDER_MARKS[id] ?? PROVIDER_MARKS.other} fill="currentColor" />
    </svg>
  );
}

/** The app mark — a small accent tile, the only branded pixel on the page. */
export function AppMark({ size = 28 }: { size?: number }) {
  return (
    <span
      aria-hidden
      className="flex items-center justify-center text-white"
      style={{ width: size, height: size, borderRadius: size * 0.29, background: "var(--color-accent)" }}
    >
      <Glyph name="tower" size={size * 0.62} strokeWidth={2} />
    </span>
  );
}

/* ---------- grouped list primitives ---------- */

/** One KPI figure block — Apple Health vocabulary: whisper label, bold figure. */
export function Figure({
  label,
  value,
  sub,
  big = true,
}: {
  label: ReactNode;
  value: ReactNode;
  sub?: ReactNode;
  big?: boolean;
}) {
  return (
    <div className="min-w-0 flex-1">
      <div className="text-footnote text-label2 truncate">{label}</div>
      <div
        className={`tnum font-semibold leading-none text-label mt-1.5 truncate ${big ? "text-[28px] md:text-[30px]" : "text-[20px]"}`}
      >
        {value}
      </div>
      {sub != null && <div className="text-footnote text-label2 mt-2 leading-snug">{sub}</div>}
    </div>
  );
}

/** Ranked row for the boards: dot/tail + name left, figure right, share bar
 *  under. Two idioms share one row: wide (single line) and narrow (iOS
 *  two-line row) — the .list-cq container picks by content width. With
 *  onPin, the row becomes an iOS checkmark row that pins the model into the
 *  latency chart. `className` is appended to the row (an indent for rows
 *  nested under a group header); `barColor` colors the share bar on its
 *  own, for a meter that is not a provider. */
export function RankRow({
  color,
  barColor,
  icon,
  title,
  meta,
  value,
  share,
  bar,
  pct,
  pinned,
  onPin,
  pinLabel,
  className = "",
}: {
  color?: string;
  barColor?: string;
  /** A provider id: renders its mark in place of the plain color dot. */
  icon?: string;
  title: ReactNode;
  meta?: ReactNode;
  value?: ReactNode;
  share: number;
  bar: boolean;
  pct?: number;
  pinned?: boolean;
  onPin?: (on: boolean) => void;
  pinLabel?: string;
  className?: string;
}) {
  const check = onPin ? (
    <span
      className={`flex-none flex items-center self-center ${pinned ? "text-accent" : "text-label3"}`}
      aria-hidden
    >
      <Glyph name="check" size={15} strokeWidth={2.4} />
    </span>
  ) : null;
  const shareBar = bar && (
    <div className="sharebar mt-2">
      <i style={{ transform: `scaleX(${Math.max(0, Math.min(share, 1))})`, background: barColor ?? color ?? "var(--color-label2)" }} />
    </div>
  );
  const mark = icon ? (
    <ProviderIcon provider={icon} size={13} />
  ) : color ? (
    <i className="dot !self-center" style={{ background: color }} />
  ) : null;
  const body = (
    <>
      <div className="rk-wide">
        <div className="flex items-baseline justify-between gap-3">
          <span className="flex items-baseline gap-2.5 min-w-0">
            {check}
            {mark && <span className="!self-center flex items-center">{mark}</span>}
            <span className="min-w-0 flex-1 rk-title">{title}</span>
            {meta && <span className="text-caption text-label2 shrink-0 tnum">{meta}</span>}
          </span>
          <span className="flex items-baseline gap-2.5 shrink-0">
            {pct != null && (
              <span className="text-caption text-label2 tnum">
                {pct > 0 && pct < 0.001 ? "<0.1" : (pct * 100).toFixed(pct < 0.1 ? 1 : 0)}%
              </span>
            )}
            {value != null && <span className="text-footnote text-label font-semibold tnum">{value}</span>}
          </span>
        </div>
        {shareBar}
      </div>
      <div className="rk-narrow">
        {/* iOS row: line 1 the identity, line 2 the numbers */}
        <div className="flex items-baseline justify-between gap-3">
          <span className="flex items-baseline gap-2.5 min-w-0 flex-1">
            {check}
            {mark && <span className="!self-center flex items-center">{mark}</span>}
            <span className="min-w-0 flex-1 rk-title">{title}</span>
          </span>
          {value != null && <span className="text-footnote text-label font-semibold tnum shrink-0">{value}</span>}
        </div>
        <div className="flex items-baseline gap-2.5 mt-1">
          {meta && <span className="text-caption text-label2 tnum">{meta}</span>}
          {pct != null && (
            <span className="text-caption text-label2 tnum">
              {pct > 0 && pct < 0.001 ? "<0.1" : (pct * 100).toFixed(pct < 0.1 ? 1 : 0)}%
            </span>
          )}
        </div>
        {shareBar}
      </div>
    </>
  );
  if (onPin) {
    return (
      <button
        type="button"
        role="switch"
        aria-checked={Boolean(pinned)}
        aria-label={`${pinned ? "Unpin" : "Pin"} ${pinLabel ?? ""} in the latency chart`}
        className={`row rank-row !block w-full text-left ${className}`}
        onClick={() => onPin(!pinned)}
      >
        {body}
      </button>
    );
  }
  return <div className={`row rank-row !block ${className}`}>{body}</div>;
}

/* ---------- fold ---------- */

/**
 * A list's tail behind a blur fade, expanded in place: the Errors ledger's
 * collapse, shared with the Usage boards and the Insights lists. The height
 * animates; the numbers themselves never tween. Collapsed, the tail is
 * inert, so its rows (the Models board's are pin switches) never take focus
 * while clipped away. `board` is the one-row peek (lib/fold's
 * BOARD_PEEK_PX) a ranked list opens on.
 */
export function Fold({
  open,
  collapsedPx,
  moreLabel,
  lessLabel,
  onToggle,
  board,
  children,
}: {
  open: boolean;
  /** Height the tail keeps while collapsed, under the fade. */
  collapsedPx: number;
  moreLabel: string;
  lessLabel: string;
  /** Omitted where the tail is never long enough to fold. */
  onToggle?: () => void;
  /** A one-row peek under a top-to-bottom fade, opened on a row's hairline. */
  board?: boolean;
  children: ReactNode;
}) {
  const innerRef = useRef<HTMLDivElement>(null);
  /** The tail's natural height — what `open` animates to. */
  const [fullH, setFullH] = useState(0);

  // Read from the tail's own size, never on click: a refresh can add rows
  // and a resize can switch the row idiom while the fold is open. The
  // observer's first notice is the initial measurement.
  useEffect(() => {
    const el = innerRef.current;
    if (!el || typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(() => setFullH(Math.ceil(el.getBoundingClientRect().height)));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  return (
    <>
      <div
        className={`expandable${open ? "" : " clamped"}${board ? " board-fold" : ""}`}
        inert={!open}
        style={{ maxHeight: open ? fullH || undefined : collapsedPx }}
      >
        <div ref={innerRef}>{children}</div>
        {/* the blur fade over the tail's bottom edge (see .fold-fade) */}
        <span className="fold-fade" aria-hidden />
      </div>
      {onToggle && (
        <button
          type="button"
          onClick={onToggle}
          aria-expanded={open}
          className="link-btn !min-h-[44px] border-t border-sep"
        >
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
        <i style={{ transform: `scaleX(${fill / 100})`, background: lamp }} />
      </span>
      <span className="quota-pct" style={{ color: lamp }}>{Math.round(fill)}%</span>
      <span className="quota-row-reset tnum">{reset}</span>
    </div>
  );
}

export function Empty({ note, action }: { note: string; action?: ReactNode }) {
  return (
    <div className="flex flex-col items-center justify-center gap-3 py-12 px-4 text-center">
      <p className="text-footnote text-label2 leading-relaxed max-w-[280px]">{note}</p>
      {action}
    </div>
  );
}

export function Skeleton({ h = 250 }: { h?: number }) {
  return <div className="skeleton w-full" style={{ height: h }} />;
}

/** Status word with its iOS semantic color. */
export function statusColor(state: string): string {
  switch (state) {
    case "active":
      return "var(--color-green)";
    case "paused":
      return "var(--color-orange)";
    case "cooldown":
      return "var(--color-teal)";
    case "error":
      return "var(--color-red)";
    default:
      return "var(--color-label2)";
  }
}

/* ---------- stat strip ---------- */

/** A quiet strip of figures under one label — Apple Health vocabulary: a
 *  whisper caption over a row of bold, tabular numbers. */
export function StatStrip({
  label,
  cells,
}: {
  label: ReactNode;
  cells: { label: string; value: ReactNode; tone?: string }[];
}) {
  return (
    <div className="card">
      <div className="row !min-h-0 !py-2.5 text-caption text-label2">{label}</div>
      <div className="grid grid-cols-4 gap-2 px-4 pb-3.5">
        {cells.map((c) => (
          <div key={c.label} className="min-w-0">
            <div className="text-[20px] font-bold text-label tnum leading-none truncate" style={c.tone ? { color: c.tone } : undefined}>
              {c.value}
            </div>
            <div className="text-caption text-label2 mt-1.5 truncate">{c.label}</div>
          </div>
        ))}
      </div>
    </div>
  );
}

/* ---------- controls ---------- */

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
}: {
  options: { value: T; label: string }[];
  value: T;
  onChange: (v: T) => void;
  ariaLabel: string;
}) {
  return (
    <nav className="seg" aria-label={ariaLabel} onKeyDown={segArrowNav}>
      {options.map((o) => (
        <button key={o.value} type="button" aria-pressed={value === o.value} onClick={() => onChange(o.value)}>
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
      className="ioswitch"
      onClick={() => onChange(!checked)}
    >
      <span className="track" aria-hidden>
        <span className="knob" />
      </span>
    </button>
  );
}

/* ---------- iOS context menu ---------- */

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
 * The pull-down menu: a quiet trigger, an elevated frosted card with a
 * checkmark on the selected row. The card is position:fixed off the
 * trigger's rect, so cards with overflow:hidden never clip it.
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
}) {
  const [open, setOpen] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);
  const btnRef = useRef<HTMLButtonElement>(null);
  const cardRef = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null);

  const place = () => {
    const btn = btnRef.current;
    if (!btn) return;
    const r = btn.getBoundingClientRect();
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    const w = Math.max(210, width ?? 0, r.width);
    const estH = items.length * 42 + 16;
    let left = align === "right" ? r.right - w : r.left;
    left = Math.min(Math.max(8, left), vw - w - 8);
    let top = r.bottom + 6;
    if (top + Math.min(estH, 380) > vh - 8) top = Math.max(8, r.top - Math.min(estH, 380) - 6);
    setPos({ left, top });
  };

  useLayoutEffect(() => {
    if (!open) {
      setPos(null);
      return;
    }
    place();
    const dismiss = () => setOpen(false);
    window.addEventListener("resize", dismiss);
    window.addEventListener("scroll", dismiss, { passive: true });
    return () => {
      window.removeEventListener("resize", dismiss);
      window.removeEventListener("scroll", dismiss);
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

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
  }, [open, pos]);

  useEffect(() => {
    if (!open) return;
    const away = (e: PointerEvent) => {
      const target = e.target as Node;
      if (rootRef.current?.contains(target) || cardRef.current?.contains(target)) return;
      setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "Escape") {
        setOpen(false);
        btnRef.current?.focus();
      }
    };
    document.addEventListener("pointerdown", away);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", away);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  const rove = (dir: 1 | -1) => {
    const els = [...(cardRef.current?.querySelectorAll<HTMLButtonElement>(".menu-item") ?? [])];
    if (els.length === 0) return;
    const i = els.indexOf(document.activeElement as HTMLButtonElement);
    els[Math.min(els.length - 1, Math.max(0, i < 0 ? 0 : i + dir))].focus();
  };

  const current = items.find((i) => i.value === value);

  return (
    <>
      <div ref={rootRef} className={className}>
      <button
        ref={btnRef}
        type="button"
        className="menu-btn"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={ariaLabel}
        disabled={disabled}
        onClick={() => setOpen((v) => !v)}
        onKeyDown={(e) => {
          if (e.key === "ArrowDown" && open) {
            e.preventDefault();
            rove(1);
          }
        }}
      >
        <span className="truncate">{faceLabel ?? current?.label ?? value}</span>
        <span className="text-label2 flex" aria-hidden>
          <Glyph name="chevron" size={13} strokeWidth={2.2} />
        </span>
      </button>
      </div>
      {open && pos && createPortal(
        <div
          ref={cardRef}
          className="menu-card"
          role="menu"
          aria-label={ariaLabel}
          style={{ left: pos.left, top: pos.top, ...FROST30 }}
          onKeyDown={(e) => {
            if (e.key === "ArrowDown") {
              e.preventDefault();
              rove(1);
            } else if (e.key === "ArrowUp") {
              e.preventDefault();
              rove(-1);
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
                setOpen(false);
              }}
            >
              <span className="mi-check">
                <Glyph name="check" size={14} strokeWidth={2.4} />
              </span>
              {it.icon && <Glyph name={it.icon} size={15} />}
              <span className="min-w-0 truncate">{it.label}</span>
              {it.note && <span className="mi-note shrink-0">{it.note}</span>}
              {it.sepAfter && <span className="menu-sep absolute left-2.5 right-2.5 -bottom-[6px]" aria-hidden />}
            </button>
          ))}
        </div>,
        document.body,
      )}
    </>
  );
}

/* ---------- sheet: bottom sheet on phone, centered popover on desktop ---------- */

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
}: {
  title: string;
  sub?: ReactNode;
  onClose: () => void;
  children: ReactNode;
  footer?: ReactNode;
  wide?: boolean;
  label?: string;
  /** Left text button (defaults to "Cancel"); pass "" to hide. */
  closeLabel?: string;
  /** Right text button — the sheet's primary verb, 17px accent. */
  action?: { label: string; onClick: () => void; disabled?: boolean; tone?: "accent" | "red" };
  /** Intercept Escape (e.g. to confirm discarding a draft). */
  onEscapeKey?: () => void;
}) {
  const panelRef = useRef<HTMLDivElement>(null);
  const escapeKeyRef = useRef(onEscapeKey);
  const onCloseRef = useRef(onClose);
  useEffect(() => {
    escapeKeyRef.current = onEscapeKey;
    onCloseRef.current = onClose;
  });

  // The page behind a sheet must not scroll (iOS locks it), and the sheet's
  // own scroll area never chains to the page.
  useEffect(() => lockPageScroll(), []);

  // Escape closes (every sheet must be dismissable); a caller needing a
  // confirm-first policy (unsaved drafts) intercepts via onEscapeKey.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      const sheets = document.querySelectorAll(".sheet-panel");
      if (sheets[sheets.length - 1] !== panelRef.current) return;
      e.stopPropagation();
      if (escapeKeyRef.current) escapeKeyRef.current();
      else onCloseRef.current();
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

  // phone drag-to-dismiss from the grabber
  const dragRef = useRef<{ y0: number; dy: number } | null>(null);
  const onGrabPointerDown = (e: React.PointerEvent) => {
    dragRef.current = { y0: e.clientY, dy: 0 };
    (e.target as HTMLElement).setPointerCapture(e.pointerId);
  };
  const onGrabPointerMove = (e: React.PointerEvent) => {
    const d = dragRef.current;
    if (!d) return;
    d.dy = Math.max(0, e.clientY - d.y0);
    if (panelRef.current) panelRef.current.style.transform = `translateY(${d.dy}px)`;
  };
  const onGrabPointerUp = () => {
    const d = dragRef.current;
    dragRef.current = null;
    if (panelRef.current) panelRef.current.style.transform = "";
    if (d && d.dy > 110) onClose();
  };

  // Entrance via Web Animations, cancelled a tick after it should end. The
  // old CSS animation (fill both) froze at its first keyframe on some
  // compositor paths — the panel sat stuck at translateY(60%) over the page
  // (reported from a phone). WAAPI plus an explicit cancel can never leave
  // the panel off-position or invisible.
  useEffect(() => {
    const panel = panelRef.current;
    if (!panel) return;
    const desktop = window.matchMedia("(min-width: 768px)").matches;
    const anim = desktop
      ? panel.animate([{ opacity: 0 }, { opacity: 1 }], { duration: 200, easing: "ease-out" })
      : panel.animate([{ transform: "translateY(60%)" }, { transform: "translateY(0)" }], {
          duration: 280,
          easing: "cubic-bezier(0.32, 0.72, 0, 1)",
        });
    const fail = setTimeout(() => anim.cancel(), 600);
    return () => {
      clearTimeout(fail);
      if (anim.playState !== "finished") anim.cancel();
    };
  }, []);

  return createPortal(
    <div role="dialog" aria-modal="true" aria-label={label ?? title}>
      <div className="sheet-backdrop" onClick={onClose} aria-hidden />
      <div ref={panelRef} className={`sheet-panel${wide ? " wide" : ""}`} tabIndex={-1} style={FROST40}>
        <div
          className="grabber cursor-grab"
          onPointerDown={onGrabPointerDown}
          onPointerMove={onGrabPointerMove}
          onPointerUp={onGrabPointerUp}
          onPointerCancel={onGrabPointerUp}
          aria-hidden
        />
        <div className="sheet-head">
          {closeLabel !== "" && (
            <button type="button" className="sheet-x" onClick={onClose}>
              {closeLabel}
            </button>
          )}
          <div className="flex-1 min-w-0 text-center">
            <p className="text-[17px] font-semibold text-label leading-tight truncate">{title}</p>
            {sub != null && <p className="text-caption text-label2 mt-0.5 truncate">{sub}</p>}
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
            <span className="w-[64px] flex-none" aria-hidden />
          )}
        </div>
        <div className="flex-1 min-h-0 overflow-y-auto sheet-body-scroll px-4 pb-4 md:px-5">{children}</div>
        {footer && (
          <div className="border-t border-sep px-4 py-3 md:px-5 flex flex-col gap-2 md:flex-row md:justify-end md:reverse">
            {footer}
          </div>
        )}
      </div>
    </div>,
    document.body,
  );
}

/** The quiet-destructive confirm: stacked buttons, red only in here. */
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
  onConfirm: () => void;
  onClose: () => void;
}) {
  return (
    <Sheet
      title={title}
      onClose={busy ? () => undefined : onClose}
      label={title}
      closeLabel=""
      footer={
        <>
          <button type="button" className="btn btn-secondary btn-full md:!w-44" onClick={onClose} disabled={busy}>
            Cancel
          </button>
          <button
            type="button"
            className={`btn btn-full md:!w-44 ${destructive ? "btn-confirm-danger" : "btn-primary"}`}
            onClick={onConfirm}
            disabled={busy}
          >
            {busy && busyLabel ? busyLabel : confirmLabel}
          </button>
        </>
      }
    >
      <p className="text-footnote text-label2 leading-relaxed py-1">{message}</p>
    </Sheet>
  );
}

/** iOS search field: gray fill, magnifier, clear when typing. */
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
    <div className={`relative flex items-center min-w-0 ${className}`}>
      <span className="absolute left-2.5 text-label2 flex" aria-hidden>
        <Glyph name="search" size={14} strokeWidth={2.2} />
      </span>
      <input
        type="search"
        value={value}
        onChange={(e) => onChange(e.target.value)}
        placeholder={placeholder}
        aria-label={ariaLabel}
        className="field !pl-8 w-full !rounded-[10px]"
      />
      {value !== "" && (
        <button
          type="button"
          aria-label="Clear search"
          onClick={() => onChange("")}
          className="absolute right-1.5 w-7 h-7 flex items-center justify-center rounded-full text-label2 hover:text-label"
        >
          <Glyph name="close" size={12} strokeWidth={2.4} />
        </button>
      )}
    </div>
  );
}
