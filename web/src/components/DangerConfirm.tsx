import { useEffect, useRef, useState } from "react";
import { Button } from "./Button";

/**
 * Two-click destructive action: first click arms ("Remove?"), second fires.
 * Disarms itself after 2.5s of inaction.
 */
export function DangerConfirm({
  label,
  confirmLabel,
  onConfirm,
}: {
  label: string;
  confirmLabel: string;
  onConfirm: () => void | Promise<void>;
}) {
  const [armed, setArmed] = useState(false);
  const [pending, setPending] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout>>(null);

  useEffect(() => {
    if (armed) {
      timer.current = setTimeout(() => setArmed(false), 2500);
    }
    return () => {
      if (timer.current) clearTimeout(timer.current);
    };
  }, [armed]);

  return (
    <Button
      variant={armed ? "danger" : "ghost"}
      size="sm"
      disabled={pending}
      onClick={async () => {
        if (armed) {
          setArmed(false);
          setPending(true);
          try {
            await onConfirm();
          } finally {
            setPending(false);
          }
        } else {
          setArmed(true);
        }
      }}
    >
      {armed ? confirmLabel : label}
    </Button>
  );
}
