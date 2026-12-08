/** Number and date formatting — every figure on the panel goes through here. */

const englishNumber = new Intl.NumberFormat("en-US");
export function fmtInt(n: number): string {
  return englishNumber.format(n);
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

/** A measured rate — burn per hour, tokens per second — with only the
 *  decimals that carry information: 128.4 → "128", 41.739 → "41.7",
 *  3.216 → "3.22". Anything under 0.01 reads as such, never as "0". A
 *  thousand and up is grouped the way every other figure on the panel is
 *  ("36,301", beside "Today 1,204"). */
export function fmtRate(n: number): string {
  if (!Number.isFinite(n)) return "—";
  const abs = Math.abs(n);
  if (abs === 0) return "0";
  if (abs < 0.01) return "<0.01";
  if (abs >= 100) return fmtInt(Math.round(n));
  if (abs >= 10) return String(Math.round(n * 10) / 10);
  return String(Math.round(n * 100) / 100);
}

const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
const WEEKDAYS = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];

const p2 = (n: number) => String(n).padStart(2, "0");
const hhmm = (d: Date) => `${p2(d.getHours())}:${p2(d.getMinutes())}`;

/** The browser's timezone label — "IST", "CET", "GMT+5:30" — for meta lines. */
export function tzLabel(): string {
  try {
    const parts = Intl.DateTimeFormat(undefined, { timeZoneName: "short" }).formatToParts(new Date());
    return parts.find((p) => p.type === "timeZoneName")?.value ?? "local time";
  } catch {
    return "local time";
  }
}

/** Local calendar day key, "2026-11-22" — the bucket key for chart series. */
export function localDayKey(d: Date): string {
  const m = String(d.getMonth() + 1).padStart(2, "0");
  const day = String(d.getDate()).padStart(2, "0");
  return `${d.getFullYear()}-${m}-${day}`;
}

/** Midnight in the browser's timezone — the boundary between local days. */
export function localMidnight(d: Date): Date {
  const x = new Date(d);
  x.setHours(0, 0, 0, 0);
  return x;
}

/** "Nov 22" in the browser's timezone. */
export function fmtDay(d: Date): string {
  return `${MONTHS[d.getMonth()]} ${d.getDate()}`;
}

/** "Nov 22 20:55" local — a day stamp that keeps the hour: when a quota
 *  cycle began, or when a plan change landed. */
export function fmtDayTime(d: Date): string {
  return `${fmtDay(d)} ${hhmm(d)}`;
}

/** A future instant in the shortest form that still reads: "20:55" today,
 *  "Thu 20:55" this week, "Nov 30" beyond. A past instant keeps its day
 *  ("Nov 24 20:55") so it can never pass for one still ahead. */
export function fmtWhen(d: Date, now: Date): string {
  if (localDayKey(d) === localDayKey(now)) return d.getTime() < now.getTime() ? fmtDayTime(d) : hhmm(d);
  const days = Math.round((localMidnight(d).getTime() - localMidnight(now).getTime()) / 86400_000);
  if (days > 0 && days < 7) return `${WEEKDAYS[d.getDay()]} ${hhmm(d)}`;
  return fmtDay(d);
}

/** One span between two instants, in the shortest honest form: the times
 *  alone inside a day, days alone from 48h out, both in between. */
export function fmtSpan(from: Date, to: Date): string {
  if (localDayKey(from) === localDayKey(to)) return `${fmtDay(from)} · ${hhmm(from)} → ${hhmm(to)}`;
  if (to.getTime() - from.getTime() >= 48 * 3600_000) return `${fmtDay(from)} → ${fmtDay(to)}`;
  return `${fmtDayTime(from)} → ${fmtDayTime(to)}`;
}

/** "20:55:54" local wall clock — the live feed's stamp. */
export function fmtClock(d: Date): string {
  const p = (n: number) => String(n).padStart(2, "0");
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

/** "11-22 20:55" local — compact row stamp for keys, machines, sessions. */
export function fmtStamp(d: Date): string {
  const p = (n: number) => String(n).padStart(2, "0");
  return `${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`;
}

/** Monday 00:00 UTC of the week containing d. */
export function isoMonday(d: Date): Date {
  const day = (d.getUTCDay() + 6) % 7;
  return new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth(), d.getUTCDate() - day));
}

export function addDays(d: Date, n: number): Date {
  return new Date(d.getTime() + n * 86400_000);
}

/** Whole hour containing d — the 24h range aligns to it (no 25-bar days). */
export function startOfHour(d: Date): Date {
  return new Date(Math.floor(d.getTime() / 3600_000) * 3600_000);
}

/** Freshness, in the smallest honest form: "now", "42s", "3m", "2h". */
export function fmtAgo(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  if (s < 5) return "now";
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m`;
  return `${Math.floor(m / 60)}h`;
}

export function shortDuration(seconds: number): string {
  if (seconds <= 0) return "now";
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  if (d > 0) return `${d}d`;
  if (h > 0) return `${h}h`;
  return `${m}m`;
}

/** Time until a window resets, as a short span: "1h 34m" / "54m" / "1d 0h" /
 *  "6d 12h". Days take over from 24h out, so a reset a day away always
 *  carries its day. Under a day the span keeps hours and minutes; at two
 *  days and beyond the minutes go — "156h 24m" is a number to decode, not a
 *  time to read. */
export function resetSpan(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  const d = Math.floor(s / 86400);
  const h = Math.floor((s % 86400) / 3600);
  const m = Math.floor((s % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return m > 0 ? `${h}h ${m}m` : `${h}h`;
  return `${m}m`;
}
