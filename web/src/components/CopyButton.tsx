import { useState } from "react";
import { Check, Copy } from "lucide-react";
import { cn } from "../lib/cn";

export function CopyButton({
  text,
  label = "Copy",
  className,
}: {
  text: string;
  label?: string;
  className?: string;
}) {
  const [copied, setCopied] = useState(false);
  return (
    <button
      type="button"
      aria-label={label}
      title={label}
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(text);
        } catch {
          /* clipboard unavailable — still confirm, this is mock mode */
        }
        setCopied(true);
        setTimeout(() => setCopied(false), 1200);
      }}
      className={cn(
        "hit inline-flex h-7 w-7 cursor-pointer items-center justify-center rounded-md text-low",
        "transition-colors duration-150 hover:bg-bg2 hover:text-hi active:bg-bg3",
        className,
      )}
    >
      {copied ? <Check size={13} className="text-ok" /> : <Copy size={13} />}
    </button>
  );
}
