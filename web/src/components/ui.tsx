import type { ReactNode } from "react";

/* lucide path data — one set, 16px, 1.5 stroke, muted color */
const ICONS = {
  activity: "M22 12h-4l-3 9L9 3l-3 9H2",
  trend: "M3 3v18h18 M7 14l4-4 3 3 5-6",
  layers: "M12 2 2 7l10 5 10-5-10-5Z M2 17l10 5 10-5 M2 12l10 5 10-5",
  boxes: "M21 8a2 2 0 0 0-1-1.73l-7-4a2 2 0 0 0-2 0l-7 4A2 2 0 0 0 3 8v8a2 2 0 0 0 1 1.73l7 4a2 2 0 0 0 2 0l7-4A2 2 0 0 0 21 16Z",
  gauge: "M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6Z M12 2a10 10 0 1 0 10 10",
  users: "M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2 M9 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8Z M22 21v-2a4 4 0 0 0-3-3.87 M16 3.13a4 4 0 0 1 0 7.75",
  tower: "M5 22h14 M8 22V6l4-4 4 4v16 M11 10h2 M11 14h2",
  wrench: "M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76Z",
  sliders: "M4 21v-7 M4 10V3 M12 21v-9 M12 8V3 M20 21v-5 M20 12V3 M2 14h4 M10 8h4 M18 16h4",
} as const;

export type IconName = keyof typeof ICONS;

function Glyph({ name, size = 16 }: { name: IconName; size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor"
      strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden className="shrink-0">
      <path d={ICONS[name]} />
    </svg>
  );
}

export { Glyph };

/**
 * A section label that whispers: a small mono line, icon in the muted role.
 * The chrome stays quiet so the figures and the chart carry the screen.
 */
export function Section({
  icon,
  title,
  sub,
  right,
  className = "",
  children,
}: {
  icon: IconName;
  title: string;
  sub?: ReactNode;
  right?: ReactNode;
  className?: string;
  children: ReactNode;
}) {
  return (
    <section className={className}>
      <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2 mb-4">
        <div className="flex items-start gap-2.5 min-w-0">
          <span className="text-low mt-0.5 flex items-center"><Glyph name={icon} /></span>
          <div className="min-w-0">
            <h2 className="text-[20px] font-medium text-hi leading-tight">{title}</h2>
            {sub && <p className="font-mono text-tiny text-low mt-0.5">{sub}</p>}
          </div>
        </div>
        {right}
      </div>
      {children}
    </section>
  );
}

/**
 * One KPI card: label whispers, figure leads, one quiet annotation. A real
 * card surface — raised fill, hairline, fixed height so range switches
 * never move the row.
 */
export function Kpi({
  label,
  value,
  fmt,
  sub,
}: {
  label: string;
  value: number;
  fmt: (n: number) => string;
  sub?: ReactNode;
}) {
  const text = fmt(value);
  // A 7-digit figure with thousands separators is 9 characters, which clips
  // at 28px in a three-column phone card. Step down first.
  const size = text.length > 8 ? "text-[20px] md:text-[24px]" : "text-[26px] md:text-[28px]";
  return (
    <div className="kpi flex flex-col overflow-hidden">
      <div className="font-mono text-tiny text-low">{label}</div>
      <div className={`kpi-num font-mono ${size} leading-none text-hi tabular mt-2 truncate`}>{text}</div>
      <div className="font-mono text-tiny text-low mt-auto pt-1.5 leading-snug truncate">{sub ?? ""}</div>
    </div>
  );
}

/** Ledger cell whose headline is a short text (favourite model) not a number. */
export function KpiText({
  label,
  text,
  sub,
}: {
  label: string;
  text: string;
  sub?: ReactNode;
}) {
  return (
    <div className="kpi flex flex-col overflow-hidden">
      <div className="font-mono text-tiny text-low">{label}</div>
      <div className="kpi-num font-mono text-[20px] md:text-[22px] leading-none text-hi tabular mt-2 truncate">{text}</div>
      <div className="font-mono text-tiny text-low mt-auto pt-1.5 leading-snug truncate">{sub ?? ""}</div>
    </div>
  );
}

/** Ranked row: name on the left, figure right, share bar underneath. Rows are
 *  read-only — nothing here is tappable, the height just keeps the row calm. */
export function RankRow({
  color,
  title,
  meta,
  value,
  share,
  bar,
  pct,
}: {
  color?: string;
  title: ReactNode;
  meta?: ReactNode;
  value?: ReactNode;
  share: number;
  bar: boolean;
  pct?: number;
}) {
  return (
    <div className="rank-row py-[12px] border-b border-line last:border-0 min-h-[44px]">
      <div className="flex items-baseline justify-between gap-4">
        <span className="flex items-center gap-2.5 min-w-0">
          {color && <i className="w-[7px] h-[7px] rounded-full shrink-0" style={{ background: color }} />}
          <span className="truncate text-[15px] text-hi">{title}</span>
          {/* request counts stay readable on phones — they are the point of the row */}
          {meta && <span className="font-mono text-tiny text-low shrink-0">{meta}</span>}
        </span>
        <span className="flex items-baseline gap-2.5 shrink-0">
          {pct != null && <span className="font-mono text-tiny text-low tabular">{pct > 0 && pct < 0.001 ? "<0.1" : (pct * 100).toFixed(pct < 0.1 ? 1 : 0)}%</span>}
          {value != null && <span className="font-mono text-[13px] text-hi tabular">{value}</span>}
        </span>
      </div>
      {bar && (
        <div className="sharebar mt-2">
          <i style={{ transform: `scaleX(${Math.max(0, Math.min(share, 1))})`, background: color ?? "var(--color-mid)" }} />
        </div>
      )}
    </div>
  );
}

export function Empty({ note, action }: { note: string; action?: ReactNode }) {
  return (
    <div className="flex flex-col items-center justify-center gap-3 py-14 px-4 text-center">
      <p className="text-caption text-low leading-relaxed max-w-xs">{note}</p>
      {action}
    </div>
  );
}

export function Skeleton({ h = 250 }: { h?: number }) {
  return <div className="skeleton w-full" style={{ height: h }} />;
}

/** Segmented controls: arrow keys rove inside the group, Tab stays free. */
export function segArrowNav(e: React.KeyboardEvent<HTMLElement>) {
  if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") return;
  const btns = [...e.currentTarget.querySelectorAll<HTMLButtonElement>("button")];
  const i = btns.indexOf(document.activeElement as HTMLButtonElement);
  if (i < 0) return;
  e.preventDefault();
  const next = e.key === "ArrowRight" ? (i + 1) % btns.length : (i + btns.length - 1) % btns.length;
  btns[next].focus();
}

/**
 * The one quiet action button — Settings rows, section headers, retries.
 * Hover steps the surface, press scales, focus ring comes from the base rule.
 */
export function OpButton({
  children,
  onClick,
  danger,
  disabled,
  className = "",
}: {
  children: ReactNode;
  onClick?: () => void;
  danger?: boolean;
  disabled?: boolean;
  className?: string;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      disabled={disabled}
      className={`opbtn${danger ? " danger" : ""} rounded-ctrl border text-[12px] font-medium shrink-0 disabled:opacity-40 disabled:cursor-not-allowed min-h-11 md:min-h-[34px] ${className}`}
    >
      {children}
    </button>
  );
}

/** Status word with its lamp color. */
export function statusColor(state: string): string {
  switch (state) {
    case "active":
      return "var(--color-ok)";
    case "paused":
      return "var(--color-warn)";
    case "cooldown":
      return "var(--color-grok)";
    case "error":
      return "var(--color-err)";
    default:
      return "var(--color-low)";
  }
}
