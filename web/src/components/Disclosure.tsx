import { useState, type ReactNode } from "react";
import { ChevronDown } from "lucide-react";
import { cn } from "../lib/cn";

/**
 * Collapsed-by-default section with an honest one-line summary.
 * The summary answers "what is in here" so the section can stay shut.
 */
export function Disclosure({
  title,
  summary,
  defaultOpen = false,
  children,
  className,
}: {
  title: string;
  summary?: ReactNode;
  defaultOpen?: boolean;
  children: ReactNode;
  className?: string;
}) {
  const [open, setOpen] = useState(defaultOpen);
  return (
    <section className={cn("card", className)}>
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        className="hit flex w-full cursor-pointer items-center justify-between gap-x-4 gap-y-2 flex-wrap px-4 py-4 text-left md:px-5"
      >
        <span className="text-small font-medium text-hi">{title}</span>
        <span className="flex min-w-0 items-center gap-2">
          {summary != null && (
            <span className="truncate text-caption text-low">{summary}</span>
          )}
          <ChevronDown
            size={15}
            className={cn(
              "shrink-0 text-low transition-transform duration-[var(--dur-1)]",
              open ? "" : "-rotate-90",
            )}
          />
        </span>
      </button>
      {open && (
        <div className="data-enter border-t border-line px-4 pb-4 pt-3 md:px-5">
          {children}
        </div>
      )}
    </section>
  );
}
