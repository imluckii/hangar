import { useState } from "react";
import { Button } from "./Button";
import { Modal } from "./Modal";

/** Keep destructive confirmation explicit, with its target in full. */
export function DangerConfirm({
  label,
  confirmLabel,
  target,
  onConfirm,
}: {
  label: string;
  confirmLabel: string;
  target: string;
  onConfirm: () => void | Promise<void>;
}) {
  const [open, setOpen] = useState(false);
  const [pending, setPending] = useState(false);
  return (
    <>
      <Button variant="ghost" size="sm" onClick={() => setOpen(true)}>
        {label}
      </Button>
      <Modal
        open={open}
        title={confirmLabel}
        dismissible={!pending}
        onClose={() => setOpen(false)}
      >
        <p className="break-words text-small text-mid [overflow-wrap:anywhere]">
          {target}
        </p>
        <div className="mt-5 flex flex-wrap justify-end gap-2">
          <Button
            variant="ghost"
            disabled={pending}
            onClick={() => setOpen(false)}
          >
            Cancel
          </Button>
          <Button
            variant="danger"
            disabled={pending}
            onClick={async () => {
              if (pending) return;
              setPending(true);
              try {
                await onConfirm();
                setOpen(false);
              } finally {
                setPending(false);
              }
            }}
          >
            {pending ? "Applying" : confirmLabel}
          </Button>
        </div>
      </Modal>
    </>
  );
}
