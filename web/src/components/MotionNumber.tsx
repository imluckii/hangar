import { useLayoutEffect, useRef } from "react";
import { onFrame } from "../lib/frame";
import { fmtInt } from "../lib/format";
import { DATA_TWEEN_MS, easeOutProgress, reducedMotion } from "../lib/motion";

export const wholeNumber = (value: number) => fmtInt(Math.round(value));

export function MotionNumber({
  value, format,
}: {
  value: number;
  format: (value: number) => string;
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
    const from = number.current ?? value;
    if (reducedMotion() || from === value || el.closest(".view-host.hidden")) {
      number.current = value;
      write(final);
      return;
    }
    // The box is as wide as the final text (the ::before below). A count whose
    // first frames would be wider than that (a token total counted down to a
    // request count: "3,795,632,814" over the room for "32,055,082") runs over
    // whatever sits to its right, the next legend chip's name. One character
    // of overrun stays inside a chip's gap; more than that lands at once.
    if (format(from).length > final.length + 1) {
      number.current = value;
      write(final);
      return;
    }
    let start: number | undefined;
    let nextFrame = 0;
    write(format(from));
    return onFrame((time) => {
      start ??= time;
      if (time < nextFrame) return true;
      nextFrame = time + 24;
      const progress = reducedMotion() ? 1 : Math.max(0, Math.min(1, (time - start) / DATA_TWEEN_MS));
      const current = from + (value - from) * easeOutProgress(progress);
      number.current = current;
      const text = progress === 1 ? final : format(current);
      write(text);
      return progress < 1;
    });
  }, [value, final, format]);

  return (
    <span className="motion-number tnum" data-final={final}>
      <span className="motion-number-value" ref={node}>{final}</span>
    </span>
  );
}
