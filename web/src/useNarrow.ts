import { useSyncExternalStore } from "react";

/** A phone in the hand: the viewport under 768px wide (the width the
 *  shell stops showing its rail at). */
const NARROW = "(max-width: 767px)";
const matches = () => window.matchMedia(NARROW).matches;
const subscribe = (onChange: () => void) => {
  const mq = window.matchMedia(NARROW);
  mq.addEventListener("change", onChange);
  return () => mq.removeEventListener("change", onChange);
};

/**
 * True while the viewport is under 768px wide, following it live. What
 * cannot be a container query reads this: how many rows a list shows, which
 * controls a card head carries.
 */
export function useNarrow(): boolean {
  return useSyncExternalStore(subscribe, matches, () => false);
}
