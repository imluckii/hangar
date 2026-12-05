/**
 * The scrub surface's gesture rules, shared by StackChart and LineChart.
 *
 * A chart has two zones. The plot (the hit rect) is a control: a drag on it
 * reads values off the graph, and that gesture must not turn into a scroll
 * halfway through. Everything around it (the axis labels, the gutter, the
 * band above the plot) is page: a swipe there scrolls the page like anywhere
 * else.
 */
import { useEffect, useRef, type PointerEvent as ReactPointerEvent, type RefObject } from "react";

/**
 * The plot keeps its touch. A scrub on a phone has to outlive its own
 * tooltip: Chrome's gesture detector starts tap/scroll disambiguation on
 * touchstart and cancels the active pointer once the tooltip renders (the
 * 2026-11-23 fix; `touch-action: pan-y` on the surface alone was not
 * enough). So the surface carries `touch-action: none` AND this non-passive
 * touchstart that prevents the default, the pair Chart.js and Plotly use to
 * keep Android drags alive.
 *
 * It belongs to the surface only. The wrapper is `pan-y pinch-zoom`, and
 * nothing prevents a touch that starts anywhere else in the chart: the
 * wrapper-level listener it replaces swallowed every one-finger swipe that
 * began on an axis label, in the gutter or on the band above the plot, so
 * the page would not scroll from a third of the chart card.
 */
export function useOwnedTouch(ref: RefObject<Element | null>, mounted: boolean): void {
  useEffect(() => {
    const el = ref.current;
    if (!mounted || !el) return;
    const own = (e: Event) => {
      if (e instanceof TouchEvent && e.touches.length === 1) e.preventDefault();
    };
    el.addEventListener("touchstart", own, { passive: false });
    return () => el.removeEventListener("touchstart", own);
  }, [ref, mounted]);
}

/** Queue pointer coordinates once per frame. React only receives an update
 * when the readout crosses a data bucket. The first pointerdown is immediate. */
export function useScrubPointer(band: number, count: number, signature: string, select: (index: number | null) => void) {
  const pointer = useRef<{ rect?: DOMRect; index: number | null; frame: number }>({ index: null, frame: 0 });
  useEffect(() => {
    const reset = () => { pointer.current.rect = undefined; };
    window.addEventListener("scroll", reset, { capture: true, passive: true });
    window.addEventListener("resize", reset);
    return () => {
      window.removeEventListener("scroll", reset, true);
      window.removeEventListener("resize", reset);
    };
  }, []);
  useEffect(() => {
    const state = pointer.current;
    state.rect = undefined;
    state.index = null;
    return () => cancelAnimationFrame(state.frame);
  }, [band, signature]);

  const pick = (event: ReactPointerEvent<SVGRectElement>, immediate = false) => {
    const state = pointer.current;
    const rect = immediate || !state.rect ? event.currentTarget.getBoundingClientRect() : state.rect;
    state.rect = rect;
    if (!band || !rect.width || !count) return;
    const next = Math.max(0, Math.min(count - 1, Math.round((event.clientX - rect.left) / band - 0.5)));
    if (state.index === next && !immediate) return;
    state.index = next;
    cancelAnimationFrame(state.frame);
    if (immediate) select(next);
    else state.frame = requestAnimationFrame(() => select(next));
  };
  const cancel = () => {
    cancelAnimationFrame(pointer.current.frame);
    pointer.current.rect = undefined;
    pointer.current.index = null;
    select(null);
  };
  return { pick, cancel };
}

/**
 * A tip stays only while the plot is the thing in hand.
 *
 * A touch lifts with the value pinned on purpose (a finger covers what it
 * reads), so nothing in the chart clears it; before this, the pin outlived
 * its gesture: it survived a tap anywhere else on the page, and because all
 * four views stay mounted it came back still pinned after a tab switch, as
 * if a finger were still on the graph. Two things end it: the next press
 * that lands off the plot, and the plot leaving the screen (scrolled away,
 * or its view hidden: a `display: none` box reports as not intersecting).
 *
 * `shown` is whether a tip is up; the listeners exist only while one is.
 */
export function useScrubDismiss(
  wrap: RefObject<Element | null>,
  hit: RefObject<Element | null>,
  shown: boolean,
  clear: () => void,
): void {
  useEffect(() => {
    if (!shown) return;
    const away = (e: PointerEvent) => {
      if (hit.current?.contains(e.target as Node)) return;
      clear();
    };
    document.addEventListener("pointerdown", away);
    return () => document.removeEventListener("pointerdown", away);
  }, [hit, shown, clear]);

  useEffect(() => {
    const el = wrap.current;
    if (!shown || !el || typeof IntersectionObserver === "undefined") return;
    const io = new IntersectionObserver((entries) => {
      if (entries.some((entry) => !entry.isIntersecting)) clear();
    });
    io.observe(el);
    return () => io.disconnect();
  }, [wrap, shown, clear]);
}
