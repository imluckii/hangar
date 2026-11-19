import type { ReactNode } from "react";
import { useTween } from "../charts/useTween";
import { tailCode, providerColor } from "../lib/palette";

/** A KPI figure: label, big mono number, quiet sub-line. */
export function Stat({
  label,
  value,
  fmt,
  sub,
  align = "left",
}: {
  label: string;
  value: number;
  fmt: (n: number) => string;
  sub?: ReactNode;
  align?: "left" | "right";
}) {
  const v = useTween(value);
  return (
    <div className={align === "right" ? "text-right" : ""}>
      <div className="text-tiny font-mono text-low mb-1">{label}</div>
      <div className="font-mono text-kpi leading-none text-hi tabular tracking-tight">{fmt(v)}</div>
      {sub != null && <div className="mt-1.5 text-tiny font-mono text-mid">{sub}</div>}
    </div>
  );
}

/** Model registration mark. */
export function Tail({ model, color }: { model: string; color?: string }) {
  return (
    <span className="tail" style={color ? { color, borderColor: `${color}44` } : undefined}>
      {tailCode(model)}
    </span>
  );
}

/** Ranked row: name on the left, figures right, share bar underneath. */
export function RankRow({
  color,
  title,
  meta,
  value,
  share,
  bar,
  onClick,
  active,
}: {
  color?: string;
  title: ReactNode;
  meta?: ReactNode;
  value?: ReactNode;
  share: number;
  bar: boolean;
  onClick?: () => void;
  active?: boolean;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={`w-full text-left px-3 -mx-3 rounded-lg transition-colors duration-150 ${
        onClick ? "hover:bg-bg2 cursor-pointer" : "cursor-default"
      } ${active ? "bg-bg2" : ""}`}
    >
      <div className="flex items-baseline justify-between gap-4 py-[7px]">
        <span className="flex items-center gap-2 min-w-0">
          {color && <i className="w-[7px] h-[7px] rounded-full shrink-0" style={{ background: color }} />}
          <span className="truncate text-small text-hi">{title}</span>
          {meta && <span className="font-mono text-tiny text-low shrink-0">{meta}</span>}
        </span>
        {value != null && <span className="font-mono text-[13px] text-mid tabular shrink-0">{value}</span>}
      </div>
      {bar && (
        <div className="sharebar mb-2">
          <i style={{ width: `${Math.max(share * 100, 1.5)}%`, background: color ?? "var(--color-mid)" }} />
        </div>
      )}
    </button>
  );
}

export function SectionHead({ title, right }: { title: string; right?: ReactNode }) {
  return (
    <div className="flex items-center justify-between mb-3">
      <h2 className="text-caption font-medium text-mid">{title}</h2>
      {right}
    </div>
  );
}

export function Empty({ note }: { note: string }) {
  return (
    <div className="flex items-center justify-center py-16">
      <p className="text-caption text-low">{note}</p>
    </div>
  );
}

export function Skeleton({ h = 250 }: { h?: number }) {
  return <div className="skeleton w-full" style={{ height: h }} />;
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

export { providerColor };
