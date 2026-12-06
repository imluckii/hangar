import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import type { KeyboardEvent as ReactKeyboardEvent } from "react";
import { createPortal } from "react-dom";
import { EASE_IN, SNAPPY, canAnimate, cancelScripts, currentPose, openPopover, reducedMotion } from "../lib/motion";
import { RETAINED_DAYS, daysAgo, spanDays } from "../lib/calendar";
import {
  RANGES,
  isAll,
  presetRange,
  rangeLabel,
  resolveWindow,
  windowDays,
  type RangePresentation,
  type CustomRange,
  type Range,
  type RangeId,
} from "../lib/ranges";
import { localDayKey } from "../lib/format";
import { RangeCalendar } from "./RangeCalendar";
import { Glyph, Sheet } from "./ui";

/** Under this width the picker is one bottom sheet, not a card under the
 * trigger (the trigger is a 44px glyph at the strip's right edge there). */
const SHEET_BELOW = "(max-width: 639px)";

/**
 * The time filter: a view's presets and a custom day span.
 *
 * Each view passes its own `presets`: Usage its four calendar windows,
 * Insights its three elapsed ones. The custom calendar is shared.
 *
 * On a desk it is one card opened from the bordered trigger in the tab
 * strip, position:fixed off the trigger's rect (like MenuButton), so cards
 * with overflow:hidden never clip it. Every way of closing (preset,
 * calendar span, Escape, outside press, scroll, resize) runs the same exit.
 *
 * On a phone (under 640px) it is one bottom sheet: the presets on top, the
 * calendar below them, the exact days and the day count at the foot. The
 * Sheet gives it the slide, the backdrop, the drag to dismiss and the
 * history entry every phone sheet has.
 */
export function RangePicker({ range, presentation, onChange, presets = RANGES }: {
  range: Range;
  presentation?: RangePresentation;
  onChange: (r: Range) => void;
  /** The presets this view can pick, in order. */
  presets?: readonly { id: RangeId; label: string; note: string }[];
}) {
  const [open, setOpen] = useState(false);
  /** The phone sheet is up. */
  const [sheet, setSheet] = useState(false);
  const [sheetClose, setSheetClose] = useState(0);
  const rootRef = useRef<HTMLDivElement>(null);
  const btnRef = useRef<HTMLButtonElement>(null);
  const cardRef = useRef<HTMLDivElement>(null);
  const [pos, setPos] = useState<{ left: number; top: number } | null>(null);
  const [pane, setPane] = useState<"presets" | "calendar">("presets");
  const listRef = useRef<HTMLDivElement>(null);
  const customRef = useRef<HTMLButtonElement>(null);
  const paneFocus = useRef<"day" | "custom" | null>(null);
  const seededFocus = useRef(false);
  const closing = useRef(false);
  const entered = useRef(false);
  const exitTimer = useRef(0);

  const now = new Date();
  const today = localDayKey(now);
  // the calendar offers exactly what the engine keeps: 30 whole days
  const earliest = daysAgo(RETAINED_DAYS - 1, now);

  // The summary names the window already on the chart.
  const win = resolveWindow(range, now);
  const applied = presentation?.applied ?? range;
  const days = windowDays(presentation?.window ?? resolveWindow(applied, now), " → ");
  const summary = isAll(applied) ? `${days} · kept 30 days` : days;
  // the calendar opens on the live window, whatever kind of range that is
  const seed =
    range.kind === "custom"
      ? range
      : { from: localDayKey(win.from), to: localDayKey(win.to) };

  const place = () => {
    const btn = btnRef.current;
    if (!btn) return;
    const r = btn.getBoundingClientRect();
    const vw = window.innerWidth;
    const vh = window.innerHeight;
    const w = Math.min(344, vw - 16);
    let left = r.right - w;
    left = Math.min(Math.max(8, left), vw - w - 8);
    let top = r.bottom + 6;
    if (top + 470 > vh - 8) top = Math.max(8, r.top - 470 - 6);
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
    card.inert = true;
    card.setAttribute("aria-hidden", "true");
    const { transform: pose } = currentPose(card);
    cancelScripts(card);
    const anim = card.animate([{ transform: pose }, { transform: "translateY(5px) scale(.96)" }], {
      duration: 140,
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

  const openPanel = () => {
    if (!closing.current) {
      if (window.matchMedia(SHEET_BELOW).matches) setSheet(true);
      else setOpen(true);
      return;
    }
    closing.current = false;
    window.clearTimeout(exitTimer.current);
    const card = cardRef.current;
    if (!card) return;
    const { transform: pose } = currentPose(card);
    cancelScripts(card);
    card.inert = false;
    card.removeAttribute("aria-hidden");
    if (canAnimate(card)) {
      card.animate([{ transform: pose }, { transform: "none" }], { duration: 260, easing: SNAPPY });
    }
  };

  useEffect(() => {
    if (!open) {
      entered.current = false;
      closing.current = false;
      seededFocus.current = false;
      setPane("presets");
    }
  }, [open]);

  // land on the active preset, so the keyboard starts where the eye is
  useEffect(() => {
    if (!open || !pos || seededFocus.current || !cardRef.current) return;
    seededFocus.current = true;
    cardRef.current
      .querySelector<HTMLButtonElement>(".range-option[aria-pressed=\"true\"]")
      ?.focus({ preventScroll: true });
  }, [open, pos]);

  /** The presets read as one set: arrows walk it, Enter applies. */
  const onListKey = (e: ReactKeyboardEvent<HTMLDivElement>) => {
    const items = Array.from(listRef.current?.querySelectorAll<HTMLButtonElement>(".range-option") ?? []);
    if (items.length === 0) return;
    const at = items.indexOf(document.activeElement as HTMLButtonElement);
    let next = -1;
    if (e.key === "ArrowDown") next = at < 0 ? 0 : (at + 1) % items.length;
    else if (e.key === "ArrowUp") next = at <= 0 ? items.length - 1 : at - 1;
    else if (e.key === "Home") next = 0;
    else if (e.key === "End") next = items.length - 1;
    if (next < 0) return;
    e.preventDefault();
    items[next].focus();
  };

  // a pane swap moves focus with it: into the calendar, then back to its row
  useLayoutEffect(() => {
    if (!open || !paneFocus.current) return;
    const target = paneFocus.current;
    paneFocus.current = null;
    if (target === "day") {
      cardRef.current?.querySelector<HTMLButtonElement>('.rcal-day[tabindex="0"]')?.focus({ preventScroll: true });
    } else {
      customRef.current?.focus({ preventScroll: true });
    }
  }, [pane, open]);

  const showCalendar = () => {
    paneFocus.current = "day";
    setPane("calendar");
  };

  const showPresets = () => {
    paneFocus.current = "custom";
    setPane("presets");
  };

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

  // once measured, keep the card inside the viewport and unfold it from the
  // trigger's corner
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
    card.style.transformOrigin = `right ${below >= h + gap ? "top" : "bottom"}`;
    if (entered.current || reducedMotion() || !canAnimate(card)) return;
    entered.current = true;
    cancelScripts(card);
    openPopover(card, ".range-option");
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
        if (pane === "calendar") {
          showPresets();
          return;
        }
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
  }, [open, close, pane]);

  const pick = (id: RangeId) => {
    onChange(presetRange(id));
    close();
    btnRef.current?.focus({ preventScroll: true });
  };
  /** A preset picked in the phone sheet: the sheet's own exit puts the focus
   *  back on the trigger. */
  const pickSheet = (id: RangeId) => {
    onChange(presetRange(id));
    setSheetClose((n) => n + 1);
  };

  const applySpan = (from: string, to: string) => {
    const next: CustomRange = { kind: "custom", from, to };
    onChange(next);
    close();
    btnRef.current?.focus({ preventScroll: true });
  };

  return (
    <>
      <div ref={rootRef}>
        <button
          ref={btnRef}
          type="button"
          className="menu-btn strip-btn range-btn"
          aria-haspopup="dialog"
          aria-expanded={open || sheet}
          aria-label="Time range"
          // the exact days the card is reading, for whoever hovers the label
          title={summary}
          onClick={() => (open && !closing.current ? close() : openPanel())}
        >
          <span className="range-glyph" aria-hidden>
            <Glyph name="calendar" />
          </span>
          {/* on a phone the label gives way to the glyph: the range reads
              as a caption under the main chart's title instead */}
          <span className="range-label min-w-0">{rangeLabel(range)}</span>
        </button>
      </div>
      {sheet && (
        <Sheet
          title="Time range"
          sub={<span className="range-note tnum">{summary}</span>}
          onClose={() => setSheet(false)}
          closeRequest={sheetClose}
          label="Time range"
        >
          <div ref={listRef} className="range-list" role="group" aria-label="Ranges" onKeyDown={onListKey}>
            {presets.map((r) => {
              const on = range.kind === "preset" && range.id === r.id;
              return (
                <button key={r.id} type="button" className="range-option" aria-pressed={on} onClick={() => pickSheet(r.id)}>
                  <span className="mi-check" aria-hidden>
                    <Glyph name="check" />
                  </span>
                  <span className="range-name min-w-0 flex-1">{r.label}</span>
                  <span className="mi-note shrink-0">{r.note}</span>
                </button>
              );
            })}
          </div>
          <RangeCalendar
            from={seed.from}
            to={seed.to}
            min={earliest}
            max={today}
            onApply={(from, to) => {
              onChange({ kind: "custom", from, to });
              setSheetClose((n) => n + 1);
            }}
          />
        </Sheet>
      )}
      {open && pos &&
        createPortal(
          <div
            ref={cardRef}
            className="menu-card range-card"
            role="dialog"
            aria-label="Time range"
            style={{ left: pos.left, top: pos.top }}
          >
            {pane === "calendar" ? (
              <div className="range-pane" key="calendar">
                <div className="range-head range-head--pick">
                  <span className="range-title">Custom range</span>
                  <button type="button" className="range-back" onClick={showPresets}>
                    <span className="rcal-caret rcal-caret--prev">
                      <Glyph name="chevron" size={13} />
                    </span>
                    Back
                  </button>
                </div>
                <RangeCalendar
                  from={seed.from}
                  to={seed.to}
                  min={earliest}
                  max={today}
                  onApply={applySpan}
                />
              </div>
            ) : (
              <div className="range-pane" key="presets">
                <div className="range-head">
                  <span className="range-title">Time range</span>
                  <span className="range-note tnum">{summary}</span>
                </div>
                <div
                  ref={listRef}
                  className="range-list"
                  role="group"
                  aria-label="Ranges"
                  onKeyDown={onListKey}
                >
                  {presets.map((r) => {
                    const on = range.kind === "preset" && range.id === r.id;
                    return (
                      <button
                        key={r.id}
                        type="button"
                        className="range-option"
                        aria-pressed={on}
                        onClick={() => pick(r.id)}
                      >
                        <span className="mi-check" aria-hidden>
                          <Glyph name="check" />
                        </span>
                        <span className="range-name min-w-0 flex-1 truncate">{r.label}</span>
                        <span className="mi-note shrink-0">{r.note}</span>
                      </button>
                    );
                  })}
                  <div className="range-sep" aria-hidden />
                  <button
                    ref={customRef}
                    type="button"
                    className="range-option range-option--custom"
                    aria-current={range.kind === "custom" ? "true" : undefined}
                    onClick={showCalendar}
                  >
                    <span className="mi-check" aria-hidden>
                      <Glyph name="check" />
                    </span>
                    <span className="range-name min-w-0 flex-1 truncate">Custom range</span>
                    <span className="mi-note shrink-0">
                      {range.kind === "custom" ? `${spanDays(range.from, range.to)} days` : "pick dates"}
                    </span>
                    <span className="range-go" aria-hidden>
                      <Glyph name="chevron" size={14} />
                    </span>
                  </button>
                </div>
              </div>
            )}
          </div>,
          document.body,
        )}
    </>
  );
}
