import {
  createContext,
  useCallback,
  useContext,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { Check, TriangleAlert } from "lucide-react";

type Kind = "ok" | "err";
interface Toast {
  id: number;
  msg: string;
  kind: Kind;
}

const ToastCtx = createContext<(msg: string, kind?: Kind) => void>(() => {});

export function useToast() {
  return useContext(ToastCtx);
}

export function ToastProvider({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const nextId = useRef(0);

  const push = useCallback((msg: string, kind: Kind = "ok") => {
    const id = nextId.current++;
    setToasts((t) => [...t.slice(-3), { id, msg, kind }]);
    setTimeout(() => setToasts((t) => t.filter((x) => x.id !== id)), 2600);
  }, []);

  return (
    <ToastCtx.Provider value={push}>
      {children}
      <div className="pointer-events-none fixed inset-x-3 top-[max(0.75rem,env(safe-area-inset-top))] z-[60] flex flex-col items-center gap-2 sm:inset-x-auto sm:right-4 sm:items-end">
        {toasts.map((t) => (
          <div
            key={t.id}
            role="status"
            className="flex w-full max-w-md items-center gap-3 break-words rounded-lg border border-line2 bg-bg2 p-4 text-small text-hi"
          >
            {t.kind === "ok" ? (
              <Check size={16} strokeWidth={1.5} className="shrink-0 text-ok" />
            ) : (
              <TriangleAlert
                size={16}
                strokeWidth={1.5}
                className="shrink-0 text-err"
              />
            )}
            <span className="min-w-0 break-words [overflow-wrap:anywhere]">
              {t.msg}
            </span>
          </div>
        ))}
      </div>
    </ToastCtx.Provider>
  );
}
