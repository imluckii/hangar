import { cn } from "../lib/cn";

export function Toggle({
  checked,
  onChange,
  label,
  disabled,
}: {
  checked: boolean;
  onChange: (next: boolean) => void;
  label: string;
  disabled?: boolean;
}) {
  return (
    <button
      type="button"
      role="switch"
      aria-checked={checked}
      aria-label={label}
      disabled={disabled}
      onClick={() => onChange(!checked)}
      className={cn(
        "relative flex h-11 w-16 shrink-0 cursor-pointer items-center justify-center rounded-md",
        disabled && "pointer-events-none opacity-40",
      )}
    >
      <span
        aria-hidden
        className={cn(
          "absolute h-6 w-11 rounded-full",
          checked ? "bg-accent" : "bg-bg0 border border-mid/70",
        )}
      />
      <span
        className={cn(
          "absolute top-1/2 size-4 -translate-y-1/2 rounded-full",
          checked ? "bg-bg0" : "bg-mid",
          "left-[14px] transition-transform duration-[var(--dur-1)]",
          checked ? "translate-x-5" : "translate-x-0",
        )}
      />
    </button>
  );
}
