import { useLayoutEffect, useRef } from "react";
import { fmtInt } from "../lib/format";
import { DATA_TWEEN_MS, easeOutProgress, reducedMotion } from "../lib/motion";

export const wholeNumber = (value: number) => fmtInt(Math.round(value));

const frames = new Set<(time: number) => void>();
let frame = 0;
function tick(time: number) {
  frame = 0;
  for (const update of frames) update(time);
  if (frames.size) frame = requestAnimationFrame(tick);
}

export function MotionNumber({
  value, format, countIn = false,
}: {
  value: number;
  format: (value: number) => string;
  countIn?: boolean;
}) {
  const node = useRef<HTMLSpanElement>(null);
  const number = useRef<number | null>(null);
  const final = format(value);

  useLayoutEffect(() => {
    const el = node.current;
    if (!el) return;
    const write = (text: string) => {
      const current = el.firstChild;
      if (current instanceof Text) {
        if (current.nodeValue !== text) current.nodeValue = text;
      } else {
        el.textContent = text;
      }
    };
    const host = el.closest<HTMLElement>(".view-host");
    const entrance = countIn && number.current === null ? host?.dataset.entrance : null;
    const speed = entrance === "fast" ? 0.6 : 1;
    const from = number.current ?? (entrance ? 0 : value);
    if (reducedMotion() || !el.getClientRects().length || from === value) {
      number.current = value;
      write(final);
      return;
    }
    const card = entrance ? el.closest(".kpi") : null;
    const order = card?.parentElement ? Array.from(card.parentElement.children).indexOf(card) : 0;
    const delay = card ? (320 + 45 * order) * speed : 0;
    let start: number | undefined;
    let nextFrame = 0;
    write(format(from));
    const update = (time: number) => {
      start ??= time;
      if (time < nextFrame) return;
      nextFrame = time + 24;
      const progress = reducedMotion() ? 1 : Math.max(0, Math.min(1, (time - start - delay) / (DATA_TWEEN_MS * (entrance === "fast" ? 0.5 : 1))));
      const current = from + (value - from) * easeOutProgress(progress);
      number.current = current;
      const text = progress === 1 ? final : format(current);
      write(text);
      if (progress === 1) frames.delete(update);
    };
    frames.add(update);
    if (!frame) frame = requestAnimationFrame(tick);
    return () => { frames.delete(update); };
  }, [value, final, format, countIn]);

  return (
    <span className="motion-number tnum">
      <span className="motion-number-size" aria-hidden>{final}</span>
      <span className="sr-only">{final}</span>
      <span className="motion-number-value" ref={node} aria-hidden>{final}</span>
    </span>
  );
}
