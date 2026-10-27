import { motion } from "framer-motion";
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
        "hit-lg relative h-[18px] w-8 shrink-0 cursor-pointer rounded-full border transition-colors duration-200",
        checked ? "border-accent/60 bg-accent" : "border-line2 bg-bg3",
        disabled && "pointer-events-none opacity-40",
      )}
    >
      <motion.span
        className="absolute top-1/2 size-3 -translate-y-1/2 rounded-full bg-hi shadow"
        animate={{ left: checked ? 18 : 3 }}
        transition={{ type: "spring", stiffness: 500, damping: 32 }}
      />
    </button>
  );
}
