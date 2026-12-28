import { useEffect, useLayoutEffect, useRef } from "react";

/** Menus and sheets are portalled directly under body. */
export const overlayOpen = () => Boolean(document.querySelector(".menu-card, .sheet-panel"));

/** Keep mounted views quiet while hidden. Resume once if a tick was missed,
 * without polling again for every menu that opens and closes. */
export function useOverlayInterval(fn: () => void, ms: number, active: boolean): void {
  const run = useRef(fn);
  const due = useRef(0);
  useLayoutEffect(() => { run.current = fn; });
  useEffect(() => {
    if (!active) return;
    let timer = 0;
    const schedule = () => {
      window.clearTimeout(timer);
      if (document.hidden || overlayOpen()) return;
      const now = Date.now();
      if (due.current <= now) {
        if (due.current) run.current();
        due.current = now + ms;
      }
      timer = window.setTimeout(schedule, due.current - now);
    };
    const observer = new MutationObserver(schedule);
    observer.observe(document.body, { childList: true });
    document.addEventListener("visibilitychange", schedule);
    schedule();
    return () => {
      observer.disconnect();
      document.removeEventListener("visibilitychange", schedule);
      window.clearTimeout(timer);
    };
  }, [ms, active]);
}
