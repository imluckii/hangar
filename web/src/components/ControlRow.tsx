import type { ReactNode } from "react";
import { cn } from "../lib/cn";

/**
 * One control row: a text column and a fixed 64px control column. Text
 * wraps inside its own column and never slides under the control, and
 * every control in a list lands on the same right edge.
 */
export function ControlRow({
  title,
  children,
  control,
  className,
}: {
  /** Optional row heading above the body text. */
  title?: ReactNode;
  /** Body text — the description that must not wrap under the control. */
  children?: ReactNode;
  control: ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("flex items-center justify-between gap-x-3", className)}>
      <div className="min-w-0 flex-1">
        {title && <p className="text-small text-hi">{title}</p>}
        {children}
      </div>
      <div className="flex w-16 shrink-0 items-center justify-end">
        {control}
      </div>
    </div>
  );
}
