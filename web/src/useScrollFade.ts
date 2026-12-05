import { useEffect, useRef, type RefObject } from "react";

/**
 * A row that scrolls sideways, marked with how much of it is out of view.
 *
 * While more of the row waits past the right edge the element carries
 * `data-more-right`, and the stylesheet fades that edge, so a chip cut by
 * the edge reads as "more" instead of as a broken label. At the end of the
 * row the mark leaves and nothing fades. The element is marked
 * `data-scroll-fade` from the start, which is what the stylesheet and the
 * responsive check look for.
 *
 * The mark is read again after every render (the chips may have changed),
 * on the row's own scroll, and on a resize.
 */
export function useScrollFade<T extends HTMLElement>(): RefObject<T | null> {
  const ref = useRef<T>(null);
  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const update = () => {
      const canScroll = ["auto", "scroll"].includes(getComputedStyle(el).overflowX);
      el.toggleAttribute("data-scroll-fade", canScroll);
      el.toggleAttribute("data-more-right", canScroll && el.scrollWidth - el.clientWidth - el.scrollLeft > 1);
    };
    update();
    el.addEventListener("scroll", update, { passive: true });
    window.addEventListener("resize", update);
    return () => {
      el.removeAttribute("data-scroll-fade");
      el.removeAttribute("data-more-right");
      el.removeEventListener("scroll", update);
      window.removeEventListener("resize", update);
    };
  });
  return ref;
}
