import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { Glyph } from "./ui";

interface Toast {
  id: number;
  kind: "ok" | "err";
  text: string;
}

const ToastCtx = createContext<(kind: "ok" | "err", text: string) => void>(() => {});

export const useToast = () => useContext(ToastCtx);

/**
 * A toast: a floating card that drops in at the top of the screen, says its
 * one line, and leaves. Never modal, never in the way of the bottom dock.
 */
export function ToastHost({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const seq = useRef(0);
  const timers = useRef(new Set<ReturnType<typeof setTimeout>>());

  // Drop every pending dismissal on unmount so no timer fires into a
  // torn-down tree (and no toast leaks a setState after teardown).
  useEffect(() => {
    const pending = timers.current;
    return () => {
      pending.forEach((t) => clearTimeout(t));
      pending.clear();
    };
  }, []);

  const push = useCallback((kind: "ok" | "err", text: string) => {
    const id = ++seq.current;
    setToasts((t) => [...t.slice(-2), { id, kind, text }]);
    const timer = setTimeout(() => {
      timers.current.delete(timer);
      setToasts((t) => t.filter((x) => x.id !== id));
    }, 3600);
    timers.current.add(timer);
  }, []);

  return (
    <ToastCtx.Provider value={push}>
      {children}
      <div
        aria-live="polite"
        className="fixed left-1/2 -translate-x-1/2 top-[calc(env(safe-area-inset-top,0px)+12px)] md:top-6 z-[100] flex flex-col items-center gap-2 px-4 w-full max-w-[440px] pointer-events-none"
      >
        {toasts.map((t) => (
          <div key={t.id} className="toast">
            <span
              className="flex-none flex"
              style={{ color: t.kind === "ok" ? "var(--color-ok)" : "var(--color-bad-ink)" }}
            >
              <Glyph name={t.kind === "ok" ? "check" : "alert"} />
            </span>
            <span>{t.text}</span>
          </div>
        ))}
      </div>
    </ToastCtx.Provider>
  );
}
