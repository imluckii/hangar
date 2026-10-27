import { useId } from "react";
import { motion } from "framer-motion";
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
}: {
  options: SegmentOption<T>[];
  value: T;
  onChange: (next: T) => void;
  size?: "sm" | "md";
  className?: string;
}) {
  const layoutId = useId();
  return (
    <div
      role="tablist"
      className={cn(
        "inline-flex items-center gap-0.5 rounded-md border border-line bg-bg0 p-0.5",
        className,
      )}
    >
      {options.map((opt) => {
        const active = opt.value === value;
        return (
          <button
            key={opt.value}
            role="tab"
            aria-selected={active}
            onClick={() => onChange(opt.value)}
            className={cn(
              "hit relative cursor-pointer rounded-[5px] text-mid transition-colors duration-150 active:opacity-75",
              // 44px targets on touch; compact from sm
              size === "sm"
                ? "min-h-11 px-3 text-[13px] sm:min-h-0 sm:px-2.5 sm:py-1 sm:text-[12px]"
                : "min-h-11 px-3.5 text-[13.5px] sm:min-h-0 sm:px-3 sm:py-1.5 sm:text-[13px]",
              active && "text-hi",
              !active && "hover:text-hi",
            )}
          >
            {active && (
              <motion.span
                layoutId={layoutId}
                className="absolute inset-0 rounded-[5px] border border-line2 bg-bg2"
                transition={{ type: "spring", stiffness: 500, damping: 38 }}
              />
            )}
            <span className="relative">{opt.label}</span>
          </button>
        );
      })}
    </div>
  );
}
