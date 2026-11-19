/** Number and date formatting — every figure on the panel goes through here. */

export function fmtInt(n: number): string {
  return new Intl.NumberFormat("en-US").format(n);
}

/** 961M, 1.7B, 455k — one decimal only when it carries information. */
export function fmtCompact(n: number): string {
  if (!isFinite(n)) return "—";
  const abs = Math.abs(n);
  if (abs >= 1e12) return trim(n / 1e12) + "T";
  if (abs >= 1e9) return trim(n / 1e9) + "B";
  if (abs >= 1e6) return trim(n / 1e6) + "M";
  if (abs >= 1e4) return trim(n / 1e3) + "k";
  return fmtInt(Math.round(n));
}

function trim(v: number): string {
  const s = v >= 100 ? v.toFixed(0) : v >= 10 ? v.toFixed(1) : v.toFixed(2);
  return s.replace(/\.0+$/, "").replace(/(\.\d*[1-9])0+$/, "$1");
}

/** Latency: 820ms under a second, 1.42s / 12.4s above. */
export function fmtMs(ms: number): string {
  if (!isFinite(ms) || ms <= 0) return "—";
  if (ms < 1000) return Math.round(ms) + "ms";
  const s = ms / 1000;
  return (s >= 10 ? s.toFixed(1) : s.toFixed(2)) + "s";
}

export function fmtPct(part: number, whole: number, digits = 1): string {
  if (!whole) return "0%";
  return ((part / whole) * 100).toFixed(digits).replace(/\.0$/, "") + "%";
}

const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

export function fmtDay(d: Date): string {
  return `${MONTHS[d.getUTCMonth()]} ${d.getUTCDate()}`;
}

export function fmtMonth(d: Date): string {
  return `${MONTHS[d.getUTCMonth()]} ${d.getUTCFullYear()}`;
}

export function fmtDayHour(d: Date): string {
  return `${fmtDay(d)} ${String(d.getUTCHours()).padStart(2, "0")}:00`;
}

/** ISO date (UTC) — matches the engine's day buckets. */
export function isoDay(d: Date): string {
  return d.toISOString().slice(0, 10);
}

/** Monday 00:00 UTC of the week containing d. */
export function isoMonday(d: Date): Date {
  const day = (d.getUTCDay() + 6) % 7;
  return new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate() - day));
}

export function utcMidnight(d: Date): Date {
  return new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate()));
}

export function firstOfMonth(d: Date): Date {
  return new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), 1));
}

export function addMonths(d: Date, n: number): Date {
  return new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + n, 1));
}

export function addDays(d: Date, n: number): Date {
  return new Date(d.getTime() + n * 86400_000);
}

/** Date input value (yyyy-mm-dd, UTC) and back. */
export function toDateInput(d: Date): string {
  return isoDay(d);
}

export function fromDateInput(s: string): Date {
  const [y, m, d] = s.split("-").map(Number);
  return new Date(Date.UTC(y, m - 1, d));
}

/** datetime-local strings, interpreted as UTC to match the panel's clock. */
export function toDateTimeInput(d: Date): string {
  return d.toISOString().slice(0, 16);
}

export function fromDateTimeInput(s: string): Date {
  if (s.length <= 10) return fromDateInput(s);
  return new Date(s + (s.length === 16 ? ":00" : "") + "Z");
}

export function shortDuration(seconds: number): string {
  if (seconds <= 0) return "now";
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  return `${m}m`;
}

export function timeOfDay(iso: string): string {
  const d = new Date(iso);
  return d.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit", second: "2-digit" });
}
