import type { InputHTMLAttributes, ReactNode } from "react";
import { useState } from "react";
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
      {hint && (
        <span className="mt-1.5 block text-caption text-low">{hint}</span>
      )}
    </label>
  );
}

export function Input({
  className,
  ...rest
}: InputHTMLAttributes<HTMLInputElement>) {
  return (
    <input
      {...rest}
      className={cn(
        // 16px under lg so iOS never zooms on focus; desktop keeps the compact size
        "h-11 w-full rounded-md border border-line2 bg-bg0 px-3 text-base text-hi",
        "lg:h-11 lg:px-3 lg:text-small",
        // border shift on any focus, ring on keyboard focus (global rule)
        "placeholder:text-low transition-colors duration-100 focus:border-accent/70",
        className,
      )}
    />
  );
}

// NumField: type freely while focused (clearing "30" stays empty, no forced
// clamp fighting the keyboard); the clamped number lands on blur or Enter.
export function NumField({
  value,
  onCommit,
  min = 1,
  max,
  className,
  ...rest
}: {
  value: number;
  onCommit: (n: number) => void;
  min?: number;
  max?: number;
} & Omit<
  InputHTMLAttributes<HTMLInputElement>,
  "value" | "onChange" | "type"
>) {
  const [raw, setRaw] = useState<string | null>(null);
  const commit = () => {
    if (raw === null) return;
    setRaw(null);
    const parsed = Math.round(Number(raw));
    const n = Math.min(
      max ?? Infinity,
      Math.max(min, Number.isFinite(parsed) ? parsed : min),
    );
    if (n !== value) onCommit(n);
  };
  return (
    <Input
      {...rest}
      type="number"
      min={min}
      max={max}
      value={raw ?? String(value)}
      onChange={(e) => setRaw(e.target.value)}
      onBlur={commit}
      onKeyDown={(e) => {
        if (e.key === "Enter") {
          e.preventDefault();
          (e.target as HTMLInputElement).blur();
        }
      }}
      className={className}
    />
  );
}
