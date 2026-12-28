/**
 * The scrub surface's gesture rules, shared by StackChart and LineChart.
 *
 * A chart has two zones. The plot (the hit rect) is a control: a drag on it
 * reads values off the graph, and that gesture must not turn into a scroll
 * halfway through. Everything around it (the axis labels, the gutter, the
 * band above the plot) is page: a swipe there scrolls the page like anywhere
 * else.
 */
import { useCallback, useEffect, useLayoutEffect, useRef, type KeyboardEvent, type PointerEvent as ReactPointerEvent, type RefObject } from "react";
import { onFrame } from "../lib/frame";
import { tipPlacement } from "./theme";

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

interface Readout {
  label: string;
  total?: string;
  rows: { label: string; color: string; value: string }[];
  dots: { color: string; y: number }[];
  empty?: boolean;
}

const svgNS = "http://www.w3.org/2000/svg";

function span(text: string, classes: string) {
  const node = document.createElement("span");
  node.className = classes;
  node.textContent = text;
  return node;
}

/** A scrub is DOM-owned from the first press through the last bucket. React
 * supplies the chart data and retains ownership of the static hit surface. */
export function useChartScrub(
  wrap: RefObject<HTMLElement | null>, hit: RefObject<SVGRectElement | null>,
  width: number, left: number, band: number, count: number, signature: string,
  read: (index: number) => Readout, dotRing: string, radius: number,
) {
  const cursor = useRef<SVGGElement>(null);
  const dots = useRef<SVGGElement>(null);
  const tip = useRef<HTMLDivElement>(null);
  const current = useRef<number | null>(null);
  const activeBar = useRef<Element | null>(null);
  const rect = useRef<DOMRect | undefined>(undefined);
  const pending = useRef<(() => void) | undefined>(undefined);

  const hide = useCallback(() => {
    pending.current?.();
    pending.current = undefined;
    current.current = null;
    activeBar.current?.removeAttribute("data-scrub-current");
    activeBar.current = null;
    rect.current = undefined;
    cursor.current?.setAttribute("display", "none");
    if (tip.current) {
      tip.current.hidden = true;
      tip.current.classList.remove("tip");
    }
    cursor.current?.closest("[data-scrubbing]")?.removeAttribute("data-scrubbing");
  }, []);
  useLayoutEffect(() => hide(), [hide, signature, width, left, band]);
  useEffect(() => {
    const invalidate = () => { rect.current = undefined; };
    const away = (event: PointerEvent) => {
      if (current.current !== null && !hit.current?.contains(event.target as Node)) hide();
    };
    const observer = new IntersectionObserver(([entry]) => { if (!entry?.isIntersecting) hide(); });
    if (wrap.current) observer.observe(wrap.current);
    document.addEventListener("pointerdown", away);
    window.addEventListener("scroll", invalidate, { capture: true, passive: true });
    window.addEventListener("resize", invalidate);
    return () => {
      observer.disconnect();
      document.removeEventListener("pointerdown", away);
      window.removeEventListener("scroll", invalidate, true);
      window.removeEventListener("resize", invalidate);
      pending.current?.();
    };
  }, [hit, wrap, hide]);

  function select(index: number) {
    const crosshair = cursor.current;
    const tooltip = tip.current;
    if (!crosshair || !tooltip || !dots.current || index === current.current) return;
    const first = current.current === null;
    current.current = index;
    const value = read(index);
    const x = left + band * (index + 0.5);
    const placement = tipPlacement(x, width);
    const values: HTMLElement[] = value.rows.map(({ color, label, value }) => {
      const row = document.createElement("div");
      row.className = "flex items-center justify-between gap-5 leading-5";
      const name = span("", "flex items-center gap-2 text-footnote text-ink-2 min-w-0");
      // a series is named by its mark: the bar in its own color
      const mark = span("", "mark mark--s");
      mark.style.setProperty("--mark", color);
      mark.setAttribute("aria-hidden", "true");
      name.append(mark, span(label, "min-w-0"));
      row.append(name, span(value, "tnum font-medium text-footnote text-ink shrink-0"));
      return row;
    });
    const head = document.createElement("div");
    head.className = "flex items-baseline justify-between gap-5 mb-1";
    head.append(span(value.label, "text-caption text-ink-3"));
    if (value.total !== undefined) head.append(span(value.total, "tnum font-medium text-footnote text-ink"));
    if (value.empty) values.push(span("No data", "text-footnote text-ink-2 leading-5"));
    tooltip.replaceChildren(head, ...values);
    tooltip.setAttribute("aria-label", `Scrubbing ${value.label}${value.total !== undefined ? `: total ${value.total}` : `: ${value.rows.map((row) => `${row.label} ${row.value}`).join(", ") || "no data"}`}`);
    tooltip.style.width = tooltip.style.maxWidth = `${placement.width}px`;
    tooltip.style.transform = `translateX(${placement.x}px)`;
    crosshair.style.transform = `translateX(${x}px)`;
    const circles = value.dots.map(({ y, color }) => {
      const dot = document.createElementNS(svgNS, "circle");
      dot.setAttribute("cy", String(y));
      dot.setAttribute("r", String(radius));
      dot.setAttribute("fill", color);
      dot.setAttribute("stroke", dotRing);
      dot.setAttribute("stroke-width", "2");
      if (first) dot.classList.add("chart-cursor-dot");
      return dot;
    });
    dots.current.replaceChildren(...circles);
    tooltip.classList.add("tip");
    tooltip.hidden = false;
    crosshair.removeAttribute("display");
    activeBar.current?.removeAttribute("data-scrub-current");
    activeBar.current = wrap.current?.querySelector(`[data-scrub-bucket="${index}"]`) ?? null;
    activeBar.current?.setAttribute("data-scrub-current", "");
    wrap.current?.setAttribute("data-scrubbing", "");
  }

  function pick(event: ReactPointerEvent<SVGRectElement>, immediate = false) {
    const target = event.currentTarget;
    const x = event.clientX;
    pending.current?.();
    const update = () => {
      const box = rect.current ??= target.getBoundingClientRect();
      if (band && box.width && count) select(Math.max(0, Math.min(count - 1, Math.floor((x - box.left) / band))));
      return false;
    };
    if (immediate) update();
    else pending.current = onFrame(update);
  }

  function onKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (!count) return;
    const index = current.current ?? -1;
    switch (event.key) {
      case "ArrowRight":
      case "ArrowDown": select(Math.min(count - 1, index + 1)); break;
      case "ArrowLeft":
      case "ArrowUp": select(index < 0 ? count - 1 : Math.max(0, index - 1)); break;
      case "Home": select(0); break;
      case "End": select(count - 1); break;
      case "Escape": hide(); return;
      default: return;
    }
    event.preventDefault();
  }

  return { cursor, dots, tip, pick, cancel: hide, onKeyDown };
}
