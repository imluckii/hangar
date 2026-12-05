import { useLayoutEffect, useRef, useState } from "react";
import type { CSSProperties, KeyboardEvent as ReactKeyboardEvent } from "react";
import {
  clampDay,
  dayLabel,
  monthGrid,
  monthLabel,
  spanDays,
  stepDay,
  stepMonth,
  weekIndex,
} from "../lib/calendar";
import { EASE_OUT, SNAPPY, reducedMotion } from "../lib/motion";
import { fmtDay } from "../lib/format";
import { parseDay } from "../lib/ranges";
import { Glyph } from "./ui";

const WEEKDAYS = ["M", "T", "W", "T", "F", "S", "S"];

/**
 * The custom span, chosen the way the old usage site chose it: a month grid
 * where the first click opens the range and the second closes it. The grid is
 * a roving-tabindex set of day buttons, so arrows, Home/End and PageUp/Down
 * all move the selection without a pointer.
 */
export function RangeCalendar({
  from,
  to,
  min,
  max,
  onApply,
}: {
  /** the span on screen, already clamped to [min, max] by the caller */
  from: string;
  to: string;
  min: string;
  max: string;
  onApply: (from: string, to: string) => void;
}) {
  const [start, setStart] = useState(() => clampDay(from, min, max));
  const [end, setEnd] = useState<string | null>(() => clampDay(to, min, max));
  const [hover, setHover] = useState<string | null>(null);
  const [sweep, setSweep] = useState(false);
  const [view, setView] = useState(() => {
    const d = parseDay(clampDay(from, min, max));
    return { y: d.getFullYear(), m: d.getMonth() };
  });
  const [focusKey, setFocusKey] = useState(() => clampDay(from, min, max));
  const pendingFocus = useRef<string | null>(null);
  const gridRef = useRef<HTMLDivElement>(null);

  const maskRef = useRef<HTMLDivElement>(null);
  const leaving = useRef<HTMLElement | null>(null);
  const motion = useRef<Animation | null>(null);
  const pendingSlide = useRef<{ node: HTMLElement; direction: number; from: number; width: number } | null>(null);

  const setMonth = (next: { y: number; m: number }) => {
    const direction = Math.sign((next.y - view.y) * 12 + next.m - view.m);
    const el = gridRef.current;
    if (el && direction && !reducedMotion()) {
      const pose = getComputedStyle(el).transform;
      const from = pose === "none" ? 0 : new DOMMatrixReadOnly(pose).m41;
      pendingSlide.current = { node: el.cloneNode(true) as HTMLElement, direction, from, width: el.offsetWidth };
    }
    setView(next);
  };
  useLayoutEffect(() => {
    const grid = gridRef.current;
    const mask = maskRef.current;
    const job = pendingSlide.current;
    pendingSlide.current = null;
    if (!job || !grid || !mask) return;
    leaving.current?.remove();
    const old = job.node;
    old.removeAttribute("role");
    old.setAttribute("aria-hidden", "true");
    old.inert = true;
    old.classList.add("rcal-month-exit");
    mask.append(old);
    leaving.current = old;
    const travel = job.width * 0.32 * job.direction;
    const exit = old.animate([
      { transform: `translateX(${job.from}px)`, opacity: 1 },
      { transform: `translateX(${-travel}px)`, opacity: 0 },
    ], { duration: 230, easing: EASE_OUT, fill: "forwards" });
    exit.onfinish = () => old.remove();
    motion.current?.cancel();
    motion.current = grid.animate([{ transform: `translateX(${travel}px)` }, { transform: "none" }], {
      duration: 260, easing: SNAPPY,
    });
  }, [view]);

  useLayoutEffect(() => {
    const key = pendingFocus.current;
    if (!key) return;
    pendingFocus.current = null;
    gridRef.current?.querySelector<HTMLButtonElement>(`[data-key="${key}"]`)?.focus({ preventScroll: true });
  }, [focusKey, view]);

  const grid = monthGrid(view.y, view.m);
  const prevOff = stepDay(`${view.y}-${String(view.m + 1).padStart(2, "0")}-01`, -1) < min;
  const nextOff = stepDay(`${view.y}-${String(view.m + 1).padStart(2, "0")}-01`, grid.days) > max;

  // while the end is still open, the pointer previews the span it would make
  const preview = end || !hover ? null : hover < start ? [hover, start] : [start, hover];
  const rangeStart = end ? start : (preview?.[0] ?? start);
  const rangeEnd = end ?? preview?.[1] ?? start;

  const pick = (key: string) => {
    if (key < min || key > max) return;
    if (end) {
      setStart(key);
      setEnd(null);
      setSweep(false);
      return;
    }
    if (key >= start) {
      setEnd(key);
      setSweep(true);
      onApply(start, key);
      return;
    }
    setStart(key);
  };

  const moveTo = (key: string) => {
    const next = clampDay(key, min, max);
    const d = parseDay(next);
    setMonth({ y: d.getFullYear(), m: d.getMonth() });
    setFocusKey(next);
    pendingFocus.current = next;
  };

  const goMonth = (delta: number) => {
    const first = `${view.y}-${String(view.m + 1).padStart(2, "0")}-01`;
    const target = stepMonth(first, delta);
    const d = parseDay(target);
    setMonth({ y: d.getFullYear(), m: d.getMonth() });
    setFocusKey(clampDay(target, min, max));
  };

  const onDaysKey = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    const el = (e.target as HTMLElement).closest<HTMLButtonElement>(".rcal-day");
    if (!el?.dataset.key) return;
    const key = el.dataset.key;
    const week = weekIndex(key);
    let next: string;
    switch (e.key) {
      case "ArrowLeft":
        next = stepDay(key, -1);
        break;
      case "ArrowRight":
        next = stepDay(key, 1);
        break;
      case "ArrowUp":
        next = stepDay(key, -7);
        break;
      case "ArrowDown":
        next = stepDay(key, 7);
        break;
      case "Home":
        next = stepDay(key, -week);
        break;
      case "End":
        next = stepDay(key, 6 - week);
        break;
      case "PageUp":
        next = stepMonth(key, -1);
        break;
      case "PageDown":
        next = stepMonth(key, 1);
        break;
      default:
        return;
    }
    e.preventDefault();
    moveTo(next);
  };

  const monthName = monthLabel(view.y, view.m);
  const complete = Boolean(end);
  const summary = complete
    ? `${fmtDay(parseDay(start))} → ${fmtDay(parseDay(end as string))}`
    : `${fmtDay(parseDay(start))} → …`;
  const count = complete ? spanDays(start, end as string) : 0;

  const cells: (string | null)[] = [
    ...Array.from({ length: grid.lead }, () => null),
    ...Array.from({ length: grid.days }, (_, i) => {
      const day = String(i + 1).padStart(2, "0");
      return `${view.y}-${String(view.m + 1).padStart(2, "0")}-${day}`;
    }),
  ];

  return (
    <div className="rcal">
      <div className="rcal-head">
        <button
          type="button"
          className="rcal-nav"
          aria-label="Previous month"
          disabled={prevOff}
          onClick={() => goMonth(-1)}
        >
          <span className="rcal-caret rcal-caret--prev">
            <Glyph name="chevron" size={14} />
          </span>
        </button>
        <span className="rcal-month" aria-live="polite">
          {monthName}
        </span>
        <button
          type="button"
          className="rcal-nav"
          aria-label="Next month"
          disabled={nextOff}
          onClick={() => goMonth(1)}
        >
          <span className="rcal-caret rcal-caret--next">
            <Glyph name="chevron" size={14} />
          </span>
        </button>
      </div>
      <div className="rcal-grid rcal-wd" aria-hidden>
        {WEEKDAYS.map((d, i) => (
          <span key={i}>{d}</span>
        ))}
      </div>
      <div className="rcal-days-window" ref={maskRef}>
        <div
          ref={gridRef}
          className={`rcal-grid rcal-days${sweep ? " rcal-sweep" : ""}`}
          role="group"
          aria-label="Days"
          onKeyDown={onDaysKey}
          onMouseLeave={() => setHover(null)}
        >
          {cells.map((key, i) => {
            if (!key) return <span key={`pad-${i}`} className="rcal-pad" aria-hidden />;
            const outside = key < min || key > max;
            const isStart = key === rangeStart;
            const isEnd = key === rangeEnd;
            const inRange = key > rangeStart && key < rangeEnd;
            const cls = [
              "rcal-day",
              inRange ? "is-in" : "",
              isStart ? "is-start" : "",
              isEnd ? "is-end" : "",
            ]
              .filter(Boolean)
              .join(" ");
            return (
              <button
                key={key}
                type="button"
                className={cls}
                data-key={key}
                style={sweep ? { "--day-index": i } as CSSProperties : undefined}
                tabIndex={key === focusKey ? 0 : -1}
                disabled={outside}
                aria-label={dayLabel(key)}
                onMouseEnter={() => {
                  setFocusKey(key);
                  if (!end) setHover(key);
                }}
                onClick={() => pick(key)}
              >
                <span>{Number(key.slice(-2))}</span>
              </button>
            );
          })}
        </div>
      </div>
      <div className="rcal-foot">
        <span className="rcal-span tnum">{summary}</span>
        <span className="rcal-count tnum">{complete ? `${count} ${count === 1 ? "day" : "days"}` : "pick an end day"}</span>
      </div>
    </div>
  );
}
