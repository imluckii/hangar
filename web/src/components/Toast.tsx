import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";

interface Toast {
  id: number;
  kind: "ok" | "err";
  text: string;
}

const ToastCtx = createContext<(kind: "ok" | "err", text: string) => void>(() => {});

export const useToast = () => useContext(ToastCtx);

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
    setToasts((t) => [...t, { id, kind, text }]);
    const timer = setTimeout(() => {
      timers.current.delete(timer);
      setToasts((t) => t.filter((x) => x.id !== id));
    }, 3600);
    timers.current.add(timer);
  }, []);

  return (
    <ToastCtx.Provider value={push}>
      {children}
      <div className="fixed bottom-16 md:bottom-6 right-4 flex flex-col gap-2 z-50">
        {toasts.map((t) => (
          <div
            key={t.id}
            className="toast-in flex items-center gap-2.5 bg-bg3 border border-line2 rounded-[10px] px-3.5 py-2.5 shadow-[0_8px_24px_rgb(0_0_0/0.4)]"
          >
            <i
              className="w-[7px] h-[7px] rounded-full shrink-0"
              style={{ background: t.kind === "ok" ? "var(--color-ok)" : "var(--color-err)" }}
            />
            <span className="text-caption text-hi">{t.text}</span>
          </div>
        ))}
      </div>
    </ToastCtx.Provider>
  );
}
