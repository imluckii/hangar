const nf = new Intl.NumberFormat("en-US");

export function fmtInt(n: number): string {
  return nf.format(Math.round(n));
}

/** Compact token counts: 842 / 12.4k / 3.1M */
export function fmtTok(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}M`;
  if (n >= 10_000) return `${Math.round(n / 1000)}k`;
  if (n >= 1_000) return `${(n / 1000).toFixed(1)}k`;
  return fmtInt(n);
}

export function fmtPct(x: number, digits = 1): string {
  return `${x.toFixed(digits)}%`;
}

export function fmtLatency(ms: number): string {
  return ms < 1000 ? `${Math.round(ms)}ms` : `${(ms / 1000).toFixed(2)}s`;
}

function parts(deltaSec: number): Array<[number, string]> {
  const s = Math.abs(Math.round(deltaSec));
  const d = Math.floor(s / 86400);
  const h = Math.floor((s % 86400) / 3600);
  const m = Math.floor((s % 3600) / 60);
  const sec = s % 60;
  const out: Array<[number, string]> = [
    [d, "d"],
    [h, "h"],
    [m, "m"],
  ];
  if (d === 0 && sec > 0 && h === 0 && m < 5) out.push([sec, "s"]);
  return out.filter(([v]) => v > 0);
}

/** Relative time, past or future: "just now", "4m ago", "in 2h 14m".
 *  Pass `now` (ms) to pin the clock so callers can tick it. */
export function relTime(iso: string | null | undefined, now?: number): string {
  if (!iso) return "never";
  const deltaSec = (new Date(iso).getTime() - (now ?? Date.now())) / 1000;
  const p = parts(deltaSec);
  if (p.length === 0) return "just now";
  const top = p.map(([v, u]) => `${v}${u}`).slice(0, 2).join(" ");
  return deltaSec < 0 ? `${top} ago` : `in ${top}`;
}

/** Wall clock for log rows: 14:32:05 */
export function fmtClock(iso: string): string {
  const d = new Date(iso);
  return [d.getHours(), d.getMinutes(), d.getSeconds()]
    .map((n) => String(n).padStart(2, "0"))
    .join(":");
}

/** Axis label: time of day for short spans, weekday+time for long ones. */
export function fmtAxis(iso: string, longSpan: boolean): string {
  const d = new Date(iso);
  const hm = `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
  if (!longSpan) return hm;
  const day = d.toLocaleDateString("en-US", { weekday: "short" });
  return `${day} ${hm}`;
}

/** Crosshair label: "Wed 12:45 AM" — weekday + 12h clock, like the ref. */
export function fmtDayTime(iso: string): string {
  const d = new Date(iso);
  return `${d.toLocaleDateString("en-US", { weekday: "short" })} ${d.toLocaleTimeString("en-US", {
    hour: "numeric",
    minute: "2-digit",
  })}`;
}

/** Stamp for reset targets: "10/31, 21:58". */
export function fmtStamp(iso: string | number | Date): string {
  const d = new Date(iso);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getMonth() + 1}/${d.getDate()}, ${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** Whole percents, no decimals: 68.5 -> "68%". */
export function fmtPctInt(x: number): string {
  return `${Math.round(x)}%`;
}

/** Rates: one decimal under 100, plain integers above ("5.2", "11,200"). */
export function fmtRate(n: number): string {
  return Math.abs(n) >= 100 ? fmtInt(n) : n.toFixed(1);
}

export function fmtUptime(seconds: number): string {
  const p = parts(seconds);
  return p.length ? p.map(([v, u]) => `${v}${u}`).join(" ") : "0m";
}
