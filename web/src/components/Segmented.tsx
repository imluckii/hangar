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
              "hit cursor-pointer rounded-sm text-mid transition-colors duration-150 active:opacity-75",
              // 44px targets on touch; compact from sm
              size === "sm"
                ? "min-h-11 px-3 text-small sm:min-h-0 sm:px-2.5 sm:py-1 sm:text-caption"
                : "min-h-11 px-3.5 text-small sm:min-h-0 sm:px-3 sm:py-1.5",
              active && "border border-line2 bg-bg2 text-hi",
              !active && "border border-transparent hover:text-hi",
            )}
          >
            {opt.label}
          </button>
        );
      })}
    </div>
  );
}
