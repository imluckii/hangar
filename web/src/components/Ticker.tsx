import { useEffect, useRef } from "react";
import { animate, useReducedMotion } from "framer-motion";
import { fmtInt } from "../lib/format";

/**
 * A number that glides to its new value instead of snapping.
 * Falls back to instant updates when the user prefers reduced motion.
 */
export function Ticker({
  value,
  format = fmtInt,
}: {
  value: number;
  format?: (n: number) => string;
}) {
  const ref = useRef<HTMLSpanElement>(null);
  const prev = useRef(value);
  const reduced = useReducedMotion();

  useEffect(() => {
    const el = ref.current;
    if (!el) return;
    const from = prev.current;
    prev.current = value;
    if (reduced || from === value) {
      el.textContent = format(value);
      return;
    }
    const controls = animate(from, value, {
      duration: 0.6,
      ease: [0.22, 1, 0.36, 1],
      onUpdate: (v) => {
        el.textContent = format(v);
      },
    });
    return () => controls.stop();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [value, reduced]);

  return (
    <span ref={ref} className="tnum">
      {format(value)}
    </span>
  );
}
