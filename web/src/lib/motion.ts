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
