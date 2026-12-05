import { batchLayout } from "./lib/motion";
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
    let cancel: (() => void) | undefined;
    const update = () => {
      cancel?.();
      cancel = batchLayout(() => {
        const canScroll = ["auto", "scroll"].includes(getComputedStyle(el).overflowX);
        const more = canScroll && el.scrollWidth - el.clientWidth - el.scrollLeft > 1;
        return () => {
          el.toggleAttribute("data-scroll-fade", canScroll);
          el.toggleAttribute("data-more-right", more);
        };
      });
    };
    update();
    const observer = new MutationObserver(update);
    observer.observe(el, { childList: true, subtree: true, characterData: true });
    el.addEventListener("scroll", update, { passive: true });
    window.addEventListener("resize", update);
    return () => {
      cancel?.();
      observer.disconnect();
      el.removeEventListener("scroll", update);
      window.removeEventListener("resize", update);
    };
  });
  return ref;
}
