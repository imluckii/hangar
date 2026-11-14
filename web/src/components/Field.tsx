import type { InputHTMLAttributes, ReactNode, ReactElement } from "react";
import { useState, useId, cloneElement, isValidElement } from "react";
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
  const generatedId = useId();
  const control = isValidElement(children)
    ? (children as ReactElement<{ id?: string; "aria-describedby"?: string }>)
    : null;
  const id = control?.props.id ?? generatedId;
  const hintId = `${id}-hint`;
  return (
    <div className={cn("block", className)}>
      <label htmlFor={id} className="mb-1.5 block text-caption text-mid">
        {label}
      </label>
      {control
        ? cloneElement(control, {
            id,
            "aria-describedby":
              [control.props["aria-describedby"], hint ? hintId : undefined]
                .filter(Boolean)
                .join(" ") || undefined,
          })
        : children}
      {hint && (
        <span id={hintId} className="mt-1.5 block text-caption text-low">
          {hint}
        </span>
      )}
    </div>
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
        "placeholder:text-low transition-colors duration-[var(--dur-1)] focus:border-accent/70",
        // disabled controls dim like the Toggle so the state reads at a glance
        "disabled:opacity-40 disabled:cursor-not-allowed",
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
  const [rangeMessage, setRangeMessage] = useState("");
  const commit = () => {
    if (raw === null) return;
    setRaw(null);
    if (raw.trim() === "") {
      setRangeMessage("Kept the previous value. Enter a number to change it.");
      return;
    }
    const parsed = Math.round(Number(raw));
    const n = Math.min(
      max ?? Infinity,
      Math.max(min, Number.isFinite(parsed) ? parsed : min),
    );
    setRangeMessage(
      n !== parsed
        ? `Use ${min.toLocaleString()}${max === undefined ? " or more" : `–${max.toLocaleString()}`}. Kept ${n.toLocaleString()}.`
        : "",
    );
    if (n !== value) onCommit(n);
  };
  return (
    <>
      <Input
        {...rest}
        type="number"
        min={min}
        max={max}
        value={raw ?? String(value)}
        onChange={(e) => {
          setRaw(e.target.value);
          setRangeMessage("");
        }}
        onBlur={commit}
        onKeyDown={(e) => {
          if (e.key === "Enter") {
            e.preventDefault();
            (e.target as HTMLInputElement).blur();
          }
        }}
        className={className}
      />
      {rangeMessage && (
        <span className="mt-1.5 block text-caption text-warn" role="status">
          {rangeMessage}
        </span>
      )}
    </>
  );
}
