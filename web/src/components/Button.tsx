import type { ButtonHTMLAttributes, ReactNode } from "react";
import { cn } from "../lib/cn";

type Variant = "primary" | "default" | "ghost" | "danger";

const variants: Record<Variant, string> = {
  primary:
    "bg-accent text-[#1d1503] font-medium hover:bg-accent-hi border border-transparent",
  default:
    "bg-bg2 text-hi border border-line2 hover:border-low hover:bg-bg3",
  ghost: "bg-transparent text-mid border border-transparent hover:text-hi hover:bg-bg2",
  danger:
    "bg-transparent text-err border border-err/25 hover:bg-err/10 hover:border-err/40",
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
        "inline-flex cursor-pointer items-center justify-center gap-1.5 rounded-md transition-colors duration-150 select-none",
        "disabled:pointer-events-none disabled:opacity-45",
        size === "sm" ? "h-8 px-3 text-[12.5px]" : "h-9 px-4 text-[13.5px]",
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
        "transition-colors duration-150 hover:bg-bg2 hover:text-hi disabled:opacity-40 disabled:pointer-events-none",
        className,
      )}
    >
      {children}
    </button>
  );
}
