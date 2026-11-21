import { useEffect, useRef, useState } from "react";

const easeOutCubic = (t: number) => 1 - Math.pow(1 - t, 3);

/** rAF runs outside CSS, so the stylesheet's reduced-motion rule can't reach it. */
function prefersReducedMotion(): boolean {
  return (
    typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches
  );
}

/** Tween a figure when its value changes — numbers glide, they don't jump. */
export function useTween(target: number, dur = 480): number {
  const [value, setValue] = useState(() => prefersReducedMotion() ? target : 0);
  const fromRef = useRef(value);
  const rafRef = useRef(0);

  useEffect(() => {
    const from = fromRef.current;
    if (from === target) return;
    // reduced motion: jump straight to the target, no frames
    if (!(dur > 0) || prefersReducedMotion()) {
      fromRef.current = target;
      setValue(target);
      return;
    }
    const t0 = performance.now();
    const tick = (t: number) => {
      const p = Math.min(1, (t - t0) / dur);
      const v = from + (target - from) * easeOutCubic(p);
      setValue(v);
      fromRef.current = v;
      if (p < 1) rafRef.current = requestAnimationFrame(tick);
      else fromRef.current = target;
    };
    rafRef.current = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(rafRef.current);
  }, [target, dur]);

  return value;
}
