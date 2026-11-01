import type { InputHTMLAttributes, ReactNode } from "react";
import { cn } from "../lib/cn";

export function Field({
  label,
  hint,
  children,
  className,
}: {
  label: string;
  hint?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <label className={cn("block", className)}>
      <span className="mb-1.5 block text-caption text-mid">{label}</span>
      {children}
      {hint && <span className="mt-1.5 block text-caption text-low">{hint}</span>}
    </label>
  );
}

export function Input({ className, ...rest }: InputHTMLAttributes<HTMLInputElement>) {
  return (
    <input
      {...rest}
      className={cn(
        // 16px under lg so iOS never zooms on focus; desktop keeps the compact size
        "h-11 w-full rounded-md border border-line2 bg-bg0 px-3.5 text-base text-hi",
        "sm:h-10 lg:h-9 lg:px-3 lg:text-small",
        // border shift on any focus, ring on keyboard focus (global rule)
        "placeholder:text-low transition-colors duration-150 focus:border-accent/70",
        className,
      )}
    />
  );
}
