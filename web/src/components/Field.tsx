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
      <span className="mb-1.5 block text-[12px] text-mid">{label}</span>
      {children}
      {hint && <span className="mt-1.5 block text-[12px] text-low">{hint}</span>}
    </label>
  );
}

export function Input({ className, ...rest }: InputHTMLAttributes<HTMLInputElement>) {
  return (
    <input
      {...rest}
      className={cn(
        "h-9 w-full rounded-md border border-line2 bg-bg0 px-3 text-[13.5px] text-hi",
        "placeholder:text-low transition-colors duration-150",
        "focus:border-accent/70 focus:outline-none",
        className,
      )}
    />
  );
}
