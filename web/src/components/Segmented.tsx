import { useLayoutEffect, useRef, useState } from "react";
import { cn } from "../lib/cn";
export interface SegmentOption<T extends string> {
  value: T;
  label: string;
}
export function Segmented<T extends string>({
  options,
  value,
  onChange,
  size = "md",
  className,
  ariaLabel,
}: {
  options: SegmentOption<T>[];
  value: T;
  onChange: (next: T) => void;
  size?: "sm" | "md";
  className?: string;
  ariaLabel: string;
}) {
  const ref = useRef<HTMLDivElement>(null);
  const [slot, setSlot] = useState<{ left: number; width: number } | null>(
    null,
  );
  const optionKey = options.map((o) => o.value).join("|");
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const measure = () => {
      const buttons = [...el.querySelectorAll<HTMLButtonElement>("button")];
      const active = buttons.find((b) => b.dataset.value === value);
      setSlot(
        active && buttons.every((b) => b.offsetTop === active.offsetTop)
          ? { left: active.offsetLeft, width: active.offsetWidth }
          : null,
      );
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    return () => observer.disconnect();
  }, [value, optionKey]);
  return (
    <div
      ref={ref}
      role="group"
      aria-label={ariaLabel}
      className={cn(
        "relative inline-flex max-w-full flex-wrap items-center gap-2",
        className,
      )}
    >
      {slot && (
        <span
          aria-hidden
          className="segment-pill"
          style={{ width: slot.width, transform: `translateX(${slot.left}px)` }}
        />
      )}
      {options.map((opt) => (
        <button
          key={opt.value}
          data-value={opt.value}
          type="button"
          aria-pressed={opt.value === value}
          onClick={() => onChange(opt.value)}
          className={cn(
            "relative z-10 min-h-11 min-w-11 cursor-pointer rounded-md px-3 text-small transition-colors",
            size === "sm" && "sm:text-caption",
            opt.value === value ? "text-hi" : "text-mid hover:text-hi",
            !slot && opt.value === value && "bg-bg2",
          )}
        >
          {opt.label}
        </button>
      ))}
    </div>
  );
}
