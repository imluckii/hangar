import { useLayoutEffect, useRef, useState, type RefObject } from "react";
import { EASE_IN, EASE_OUT, reducedMotion } from "../lib/motion";
import { MORPH_MS } from "./theme";

/** How far into the morph the labels take to fade out. Measured against
 *  the morph's own ease-out, the paths are 86% of their way by then (76% at
 *  120ms): the new words land clearly behind the shapes. */
const DIP_MS = 160;
/** A hidden tab can hold an animation's finish; the swap still lands. */
const SWAP_FAILSAFE_MS = 600;

const canDip = (el: SVGGElement | null): el is SVGGElement =>
  el != null && !reducedMotion() && typeof el.animate === "function";

/**
 * Labels that dip instead of jumping.
 *
 * A data change morphs the paths over MORPH_MS, but text cannot morph: the
 * axis used to swap to the new scale in the same frame the morph began, so
 * for its whole run the ticks named a scale the shapes were not at. Now the
 * label group fades out, the text swaps at zero opacity, and the group fades
 * back in while the shapes arrive. `value` is what the labels show and `sig`
 * names the scale it belongs to; until the swap they still show the previous
 * value, so a glyph only ever changes while its group is invisible.
 *
 * The swap waits on the fade-out's own finish, not on a wall-clock timer: a
 * Web Animation starts on its first frame, so under dropped frames a timer
 * would fire while the group was still visible.
 */
export function useDip<T>(value: T, sig: string): { shown: T; ref: RefObject<SVGGElement | null> } {
  const ref = useRef<SVGGElement | null>(null);
  const [lag, setLag] = useState({ sig, value });
  const anim = useRef<Animation | null>(null);
  const timer = useRef(0);
  /** What the swap commits, read when it happens rather than when the effect ran. */
  const latest = useRef({ sig, value });
  useLayoutEffect(() => {
    latest.current = { sig, value };
  });

  useLayoutEffect(() => {
    const el = ref.current;
    // the pose before anything is cancelled: an interrupted dip continues from where it is
    const from = el ? Number(getComputedStyle(el).opacity) : 1;
    anim.current?.cancel();
    window.clearTimeout(timer.current);
    if (lag.sig === sig) {
      // the labels name the scale on screen: rise back from wherever the dip left them
      if (canDip(el) && from < 1) {
        anim.current = el.animate([{ opacity: from }, { opacity: 1 }], { duration: MORPH_MS - DIP_MS, easing: EASE_OUT });
      }
      return;
    }
    // the same sig twice (finish, then the failsafe) is no change at all
    const swap = () => setLag((prev) => (prev.sig === latest.current.sig ? prev : { ...latest.current }));
    if (!canDip(el)) {
      // reduced motion, or no Web Animations: the swap is only a task away
      timer.current = window.setTimeout(swap, 0);
      return;
    }
    anim.current = el.animate([{ opacity: from }, { opacity: 0 }], { duration: DIP_MS, easing: EASE_IN, fill: "forwards" });
    anim.current.finished.then(swap, () => {});
    timer.current = window.setTimeout(swap, DIP_MS + SWAP_FAILSAFE_MS);
    // `lag` is read for its sig alone: a re-run on catch-up is the dip's second half
  }, [sig, lag.sig]);

  return { shown: lag.sig === sig ? value : lag.value, ref };
}
