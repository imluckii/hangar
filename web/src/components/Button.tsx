import type { ButtonHTMLAttributes, ReactNode } from "react";
import { cn } from "../lib/cn";

type Variant = "primary" | "default" | "ghost" | "danger";

const variants: Record<Variant, string> = {
  primary:
    "bg-accent text-bg0 font-medium hover:bg-accent-hi border border-transparent active:bg-accent-hi",
  default:
    "bg-bg2 text-hi border border-line2 hover:border-low hover:bg-bg3 active:bg-bg3",
  ghost:
    "bg-transparent text-mid border border-transparent hover:text-hi hover:bg-bg2 active:bg-bg2",
  danger:
    "bg-transparent text-err border border-err/25 hover:bg-err/10 hover:border-err/40 active:bg-err/15",
};

type Props = ButtonHTMLAttributes<HTMLButtonElement> & {
  variant?: Variant;
  size?: "sm" | "md";
};

export function Button({
  variant = "default",
  size = "md",
  className,
  ...rest
}: Props) {
  return (
    <button
      {...rest}
      className={cn(
        "inline-flex cursor-pointer items-center justify-center gap-2 rounded-md select-none",
        "transition-colors duration-[var(--dur-1)]",
        "disabled:pointer-events-none disabled:opacity-45",
        // 44px targets on touch; the compact desktop size returns at sm
        size === "sm" ? "min-h-11 px-3 text-small" : "min-h-11 px-4 text-small",
        variants[variant],
        className,
      )}
    />
  );
}

export function IconButton({
  label,
  children,
  className,
  ...rest
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  label: string;
  children: ReactNode;
}) {
  return (
    <button
      {...rest}
      title={label}
      aria-label={label}
      className={cn(
        "inline-flex h-11 w-11 cursor-pointer items-center justify-center rounded-md text-mid",
        "transition-colors duration-[var(--dur-1)] hover:bg-bg2 hover:text-hi active:bg-bg3",
        "disabled:opacity-40 disabled:pointer-events-none",
        className,
      )}
    >
      {children}
    </button>
  );
}
