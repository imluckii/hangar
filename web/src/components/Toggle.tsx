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
        "hit-lg relative h-[18px] w-8 shrink-0 cursor-pointer rounded-full border",
        checked ? "border-accent/60 bg-accent" : "border-line2 bg-bg3",
        disabled && "pointer-events-none opacity-40",
      )}
    >
      <span
        className={cn(
          "absolute top-1/2 size-3 -translate-y-1/2 rounded-full bg-hi shadow",
          "transition-[left] duration-100",
          checked ? "left-[18px]" : "left-[3px]",
        )}
      />
    </button>
  );
}
