/** The panel's motion vocabulary, in one place.
 *
 * Entrances decelerate (things settle exactly into place), exits accelerate
 * (things leave before you can follow them), and nothing ever disappears
 * without leaving. Every scripted animation asks `reducedMotion()` first.
 */

/** Arrivals: a long, even deceleration with no overshoot. */
export const EASE_OUT = "cubic-bezier(0.22, 1, 0.36, 1)";
/** Departures: the mirror of EASE_OUT. */
export const EASE_IN = "cubic-bezier(0.5, 0, 0.75, 0.6)";

export const reducedMotion = () =>
  typeof window !== "undefined" && window.matchMedia("(prefers-reduced-motion: reduce)").matches;

/** True when Web Animations can run on this element. */
export const canAnimate = (el: Element | null | undefined): el is HTMLElement =>
  el instanceof HTMLElement && typeof el.animate === "function";

/** The element's current transform and opacity, as keyframe values.
 *
 * An exit must start from wherever the element is NOW, including mid-way
 * through an entrance; keyframes written from the settled state would jump
 * there first. Reading the computed style before any animation is cancelled
 * gives exactly the on-screen values. */
export function currentPose(el: HTMLElement): { opacity: string; transform: string } {
  const cs = getComputedStyle(el);
  return { opacity: cs.opacity, transform: cs.transform };
}

/** A vertical translate read from a computed transform matrix (0 for none). */
export function currentTranslateY(el: HTMLElement): number {
  const t = getComputedStyle(el).transform;
  if (!t || t === "none") return 0;
  return new DOMMatrixReadOnly(t).m42;
}

/** Cancel every Web Animations on `el` (CSS animations are left alone). */
export function cancelScripts(el: HTMLElement): void {
  for (const a of el.getAnimations()) if (!(a instanceof CSSAnimation)) a.cancel();
}

/**
 * No CSS entrance may outlive its own duration.
 *
 * A CSS keyframe animation can freeze at its first keyframe on some Android
 * compositors (a sheet stuck 60% down, a dock translated off-screen, a chip
 * at opacity 0), and nothing in CSS ever recovers it: `animationend` never
 * fires, so the element stays wherever the compositor left it. Every CSS
 * animation that starts on the page gets a timer for its own duration plus a
 * margin; if it is still "running" by then, it is cancelled, which drops it
 * from the cascade and lets the element's real styles show. Loops (the
 * skeleton pulse) are left alone.
 */
export function guardCssAnimations(): () => void {
  if (typeof document === "undefined") return () => {};
  const onStart = (e: AnimationEvent) => {
    const el = e.target;
    if (!(el instanceof Element)) return;
    const anim = el
      .getAnimations()
      .find((a): a is CSSAnimation => a instanceof CSSAnimation && a.animationName === e.animationName);
    if (!anim || !anim.effect) return;
    const timing = anim.effect.getComputedTiming();
    const iterations = timing.iterations;
    const end = Number(timing.endTime);
    if (iterations === Infinity || !Number.isFinite(end)) return;
    const failsafe = window.setTimeout(() => {
      if (anim.playState === "running") anim.cancel();
    }, Math.ceil(end + 160));
    // once it really ends, the timer has nothing left to guard
    anim.addEventListener("finish", () => window.clearTimeout(failsafe), { once: true });
    anim.addEventListener("cancel", () => window.clearTimeout(failsafe), { once: true });
  };
  document.addEventListener("animationstart", onStart, true);
  return () => document.removeEventListener("animationstart", onStart, true);
}
