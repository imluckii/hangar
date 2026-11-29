/**
 * Popups over the analytics views, and what may run underneath them.
 *
 * A menu card and a sheet panel are fixed, composited surfaces. Text that
 * changes under one of those (a countdown ticking, a quota row re-rendering)
 * can leave stale tiles on the owner's Android phone. So the views' clocks
 * and polls stop while one is on screen, and tick once the moment it closes
 * so nothing shown is older than the pause.
 */
import { useEffect, useLayoutEffect, useRef } from "react";

/** The fixed surfaces: a MenuButton card, a Sheet panel. */
const OVERLAY = ".menu-card, .sheet-panel";

/** True while a menu card or a sheet panel is on screen. */
export const overlayOpen = (): boolean => Boolean(document.body.querySelector(OVERLAY));

/**
 * `fn` every `ms`, paused while any popup covers the page and resumed (with
 * one tick at once) when the last one closes. A closing card stays mounted
 * for its exit, so the pause lasts until it is really gone.
 */
export function useOverlayInterval(fn: () => void, ms: number): void {
  const run = useRef(fn);
  useLayoutEffect(() => {
    run.current = fn;
  });
  useEffect(() => {
    let timer = 0;
    let paused = false;
    const start = () => {
      timer = window.setInterval(() => run.current(), ms);
    };
    const stop = () => {
      window.clearInterval(timer);
      timer = 0;
    };
    if (typeof MutationObserver === "undefined") {
      start();
      return stop;
    }
    start();
    const mo = new MutationObserver(() => {
      const open = overlayOpen();
      if (open === paused) return;
      paused = open;
      if (open) {
        stop();
        return;
      }
      run.current();
      start();
    });
    mo.observe(document.body, { childList: true, subtree: true });
    return () => {
      mo.disconnect();
      stop();
    };
  }, [ms]);
}
