import { useLayoutEffect, useRef, useState } from "react";

function useSize<T extends HTMLElement>(): [React.RefObject<T | null>, number, number] {
  const ref = useRef<T | null>(null);
  const [size, setSize] = useState({ w: 0, h: 0 });
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    // seed before paint: ResizeObserver's first callback lands a frame late
    const seed = el.getBoundingClientRect();
    if (seed.width > 0) setSize({ w: Math.round(seed.width), h: Math.round(seed.height) });
    const ro = new ResizeObserver((entries) => {
      const r = entries[0]?.contentRect;
      if (r) setSize({ w: Math.round(r.width), h: Math.round(r.height) });
    });
    ro.observe(el);
    return () => ro.disconnect();
  }, []);
  return [ref, size.w, size.h];
}

/** Element width via ResizeObserver — charts redraw with the viewport. */
export function useMeasure<T extends HTMLElement>(): [React.RefObject<T | null>, number] {
  const [ref, width] = useSize<T>();
  return [ref, width];
}

/** Element width and height. The height is whatever CSS gave the box (a
 *  ratio on a narrow view, the room beside a taller neighbour on a wide
 *  one), so a chart can fill it exactly. */
export function useBox<T extends HTMLElement>(): { ref: React.RefObject<T | null>; width: number; height: number } {
  const [ref, width, height] = useSize<T>();
  return { ref, width, height };
}
