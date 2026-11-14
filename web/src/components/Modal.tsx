import { useEffect, useId, useRef, type ReactNode } from "react";
import { X } from "lucide-react";
import { IconButton } from "./Button";

export function Modal({
  open,
  onClose,
  title,
  children,
  footer,
  width = "max-w-md",
  dismissible = true,
  sheet = false,
}: {
  open: boolean;
  onClose: () => void;
  title: string;
  children: ReactNode;
  footer?: ReactNode;
  width?: string;
  dismissible?: boolean;
  sheet?: boolean;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const id = useId();
  useEffect(() => {
    const el = ref.current;
    if (!open || !el) return;
    const previous = document.activeElement as HTMLElement | null;
    const overflow = document.body.style.overflow;
    document.body.style.overflow = "hidden";
    el.showModal();
    return () => {
      el.close();
      document.body.style.overflow = overflow;
      if (previous?.isConnected) previous.focus();
      else {
        const heading = document.querySelector<HTMLElement>(
          "main h1, #page-content h1",
        );
        heading?.setAttribute("tabindex", "-1");
        heading?.focus({ preventScroll: true });
      }
    };
  }, [open]);
  useEffect(() => {
    if (!open) return;
    const content = ref.current?.querySelector("[data-modal-content]");
    const target =
      content?.querySelector<HTMLElement>(
        "input:not(:disabled),select:not(:disabled),textarea:not(:disabled),button:not(:disabled),a[href]",
      ) ??
      ref.current?.querySelector<HTMLElement>("footer button:not(:disabled)");
    target?.focus();
  }, [open, title]);
  if (!open) return null;
  return (
    <dialog
      ref={ref}
      aria-labelledby={id}
      onKeyDown={(e) => {
        if (e.key !== "Tab") return;
        const elements = [
          ...e.currentTarget.querySelectorAll<HTMLElement>(
            'a[href],button:not(:disabled),input:not(:disabled),select:not(:disabled),textarea:not(:disabled),[tabindex="0"]',
          ),
        ].filter((el) => el.getClientRects().length > 0);
        const first = elements[0],
          last = elements[elements.length - 1];
        if (!first) {
          e.preventDefault();
          return;
        }
        if (
          e.shiftKey &&
          (document.activeElement === first ||
            document.activeElement === e.currentTarget)
        ) {
          e.preventDefault();
          last.focus();
        } else if (!e.shiftKey && document.activeElement === last) {
          e.preventDefault();
          first.focus();
        }
      }}
      onCancel={(e) => {
        e.preventDefault();
        if (dismissible) onClose();
      }}
      onClick={(e) => {
        if (e.target === e.currentTarget && dismissible) onClose();
      }}
      style={{ width: "calc(100% - 32px)" }}
      className={`fixed inset-0 m-auto max-h-[calc(100dvh-32px)] overflow-y-auto rounded-xl border border-line2 bg-bg1 p-0 text-hi backdrop:bg-black/70 ${width} ${sheet ? "sheet-dialog" : ""}`}
    >
      <div className={`mx-auto w-full ${width} ${sheet ? "sheet-dialog" : ""}`}>
        <header className="flex min-h-16 items-center justify-between gap-3 px-4 md:px-5">
          <h2 id={id} className="text-lead font-medium">
            {title}
          </h2>
          <IconButton label="Close" disabled={!dismissible} onClick={onClose}>
            <X size={18} />
          </IconButton>
        </header>
        <div data-modal-content className="px-4 pb-4 md:px-5 md:pb-5">
          {children}
        </div>
        {footer && (
          <footer className="flex flex-wrap justify-end gap-2 border-t border-line p-4 md:p-5">
            {footer}
          </footer>
        )}
      </div>
    </dialog>
  );
}
