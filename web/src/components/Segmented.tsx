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
  /** What the group chooses between, e.g. "Time range". */
  ariaLabel: string;
}) {
  return (
    <div
      role="group"
      aria-label={ariaLabel}
      className={cn(
        "inline-flex max-w-full flex-wrap items-center gap-2",
        className,
      )}
    >
      {options.map((opt) => {
        const active = opt.value === value;
        return (
          <button
            key={opt.value}
            type="button"
            aria-pressed={active}
            onClick={() => onChange(opt.value)}
            className={cn(
              "hit cursor-pointer rounded-sm text-mid transition-colors duration-100 active:opacity-75",
              // 44px targets on touch; compact from sm
              size === "sm"
                ? "min-h-11 min-w-11 px-3 text-small sm:min-h-11 sm:min-w-11 sm:px-2 sm:py-1 sm:text-caption"
                : "min-h-11 min-w-11 px-3 text-small sm:min-h-11 sm:min-w-11 sm:px-3 sm:py-2",
              active && "bg-bg2 text-hi",
              !active && "hover:text-hi",
            )}
          >
            {opt.label}
          </button>
        );
      })}
    </div>
  );
}
