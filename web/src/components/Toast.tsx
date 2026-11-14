import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { Check, TriangleAlert, X } from "lucide-react";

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
  const layer = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (toasts.length) layer.current?.showPopover();
    else layer.current?.hidePopover();
  }, [toasts]);

  const push = useCallback((msg: string, kind: Kind = "ok") => {
    const id = nextId.current++;
    setToasts((t) => [...t.slice(-3), { id, msg, kind }]);
    if (kind === "ok")
      setTimeout(() => setToasts((t) => t.filter((x) => x.id !== id)), 4000);
  }, []);

  return (
    <ToastCtx.Provider value={push}>
      {children}
      <div
        ref={layer}
        popover="manual"
        className="pointer-events-none fixed inset-x-3 top-auto bottom-[calc(64px+env(safe-area-inset-bottom)+12px)] m-0 ml-auto w-auto max-w-md overflow-visible border-0 bg-transparent p-0 text-hi sm:left-auto sm:right-4 lg:bottom-4"
      >
        <div className="flex flex-col gap-2">
          {toasts.map((t) => (
            <div
              key={t.id}
              role="status"
              className="data-enter pointer-events-auto flex w-full max-w-md items-center gap-3 break-words rounded-lg border border-line2 bg-bg2 p-4 text-small text-hi"
            >
              {t.kind === "ok" ? (
                <Check
                  size={16}
                  strokeWidth={1.5}
                  className="shrink-0 text-ok"
                />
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
              <button
                type="button"
                aria-label="Dismiss notification"
                className="ml-auto flex size-11 shrink-0 cursor-pointer items-center justify-center rounded-md text-mid hover:text-hi"
                onClick={() =>
                  setToasts((list) => list.filter((item) => item.id !== t.id))
                }
              >
                <X size={16} strokeWidth={1.5} />
              </button>
            </div>
          ))}
        </div>
      </div>
    </ToastCtx.Provider>
  );
}
