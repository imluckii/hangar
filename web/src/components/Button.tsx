import type { ButtonHTMLAttributes, ReactNode } from "react";
import { cn } from "../lib/cn";

type Variant = "primary" | "default" | "ghost" | "danger";

const variants: Record<Variant, string> = {
  primary:
    "bg-accent text-[#1d1503] font-medium hover:bg-accent-hi border border-transparent active:bg-accent-hi",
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

export function Button({ variant = "default", size = "md", className, ...rest }: Props) {
  return (
    <button
      {...rest}
      className={cn(
        "inline-flex cursor-pointer items-center justify-center gap-1.5 rounded-md select-none",
        "transition-[colors,transform] duration-150 active:scale-[0.97]",
        "disabled:pointer-events-none disabled:opacity-45",
        // 44px targets on touch; the compact desktop size returns at sm
        size === "sm"
          ? "h-11 px-4 text-[13px] sm:h-8 sm:px-3 sm:text-[12.5px]"
          : "h-11 px-4 text-[14px] sm:h-9 sm:px-4 sm:text-[13.5px]",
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
}: ButtonHTMLAttributes<HTMLButtonElement> & { label: string; children: ReactNode }) {
  return (
    <button
      {...rest}
      title={label}
      aria-label={label}
      className={cn(
        "inline-flex h-8 w-8 cursor-pointer items-center justify-center rounded-md text-mid",
        "transition-colors duration-150 hover:bg-bg2 hover:text-hi active:bg-bg3",
        "disabled:opacity-40 disabled:pointer-events-none",
        className,
      )}
    >
      {children}
    </button>
  );
}
