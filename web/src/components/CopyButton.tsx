import { useEffect, useRef, useState } from "react";
import { Check, Copy } from "lucide-react";
import { useToast } from "./Toast";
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
  const toast = useToast();
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  useEffect(() => () => clearTimeout(timer.current), []);
  return (
    <button
      type="button"
      aria-label={copied ? "Copied" : label}
      title={label}
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(text);
          setCopied(true);
          clearTimeout(timer.current);
          timer.current = setTimeout(() => setCopied(false), 1200);
        } catch {
          toast("Couldn’t copy. Select the value and copy it manually.", "err");
        }
      }}
      className={cn(
        "inline-flex size-11 shrink-0 cursor-pointer items-center justify-center rounded-md text-mid hover:bg-bg2 hover:text-hi",
        className,
      )}
    >
      {copied ? <Check size={16} className="text-ok" /> : <Copy size={16} />}
    </button>
  );
}
