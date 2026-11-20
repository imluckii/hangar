import { useLayoutEffect, useRef, useState } from "react";

/** Element width via ResizeObserver — charts redraw with the viewport. */
export function useMeasure<T extends HTMLElement>(): [React.RefObject<T | null>, number] {
  const ref = useRef<T | null>(null);
  const [width, setWidth] = useState(0);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    // seed before paint: ResizeObserver's first callback lands a frame late
    const seed = el.getBoundingClientRect().width;
    if (seed > 0) setWidth(Math.round(seed));
    const ro = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width ?? 0;
      setWidth(Math.round(w));
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return [ref, width];
}
