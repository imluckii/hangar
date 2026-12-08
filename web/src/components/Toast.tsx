import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { Glyph } from "./ui";
import { EASE_IN, EASE_OUT, BASE_MS, DATA_MS, canAnimate, cancelScripts, currentPose, currentTranslateY, reducedMotion } from "../lib/motion";

interface Toast {
  id: number;
  kind: "ok" | "err";
  text: string;
  /** Dismissed: on its way out, still on screen for the length of its exit. */
  leaving?: boolean;
}

const ToastCtx = createContext<(kind: "ok" | "err", text: string) => void>(() => {});

export const useToast = () => useContext(ToastCtx);

/** How long a toast stays before it leaves on its own. */
const TOAST_MS = 3600;
/** How long its exit takes. */
const EXIT_MS = 140;

/**
 * A toast: a floating card that drops in at the top of the screen, says its
 * one line, and leaves — by its timer, or by a tap. Never modal, never in
 * the way of the bottom dock. A toast that leaves is taken out of the
 * stack at once (pinned where it stood while it fades) so the ones under it
 * slide up to close the gap while it is still on its way out, not after.
 */
export function ToastHost({ children }: { children: ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([]);
  const seq = useRef(0);
  const timers = useRef(new Map<number, ReturnType<typeof setTimeout>>());
  const hostRef = useRef<HTMLDivElement>(null);
  /** Each toast's place after the last render, for the slide into a gap. */
  const places = useRef(new Map<number, number>());

  // Drop every pending dismissal on unmount so no timer fires into a
  // torn-down tree (and no toast leaks a setState after teardown).
  useEffect(() => {
    const pending = timers.current;
    return () => {
      pending.forEach((t) => clearTimeout(t));
      pending.clear();
    };
  }, []);

  const dismiss = useCallback((id: number) => {
    const t = timers.current.get(id);
    if (t) clearTimeout(t);
    timers.current.delete(id);
    setToasts((all) =>
      all.some((x) => x.id === id && !x.leaving) ? all.map((x) => (x.id === id ? { ...x, leaving: true } : x)) : all,
    );
  }, []);

  const gone = useCallback((id: number) => {
    setToasts((all) => (all.some((x) => x.id === id) ? all.filter((x) => x.id !== id) : all));
  }, []);

  const push = useCallback(
    (kind: "ok" | "err", text: string) => {
      const id = ++seq.current;
      setToasts((t) => [...t.slice(-2), { id, kind, text }]);
      const timer = setTimeout(() => {
        timers.current.delete(id);
        dismiss(id);
      }, TOAST_MS);
      timers.current.set(id, timer);
    },
    [dismiss],
  );

  // After every commit, before paint: a toast that moved (one above it left,
  // one arrived above it) slides from where it was to where it is now. Runs
  // after the items' own layout effects, so a leaving toast is already out
  // of the flow and the rest are measured at their new places.
  useLayoutEffect(() => {
    const host = hostRef.current;
    if (!host) return;
    const next = new Map<number, number>();
    for (const el of host.querySelectorAll<HTMLElement>(".toast")) {
      const id = Number(el.dataset.id);
      const top = el.offsetTop;
      const prev = places.current.get(id);
      next.set(id, top);
      if (prev === undefined || prev === top || el.dataset.leaving != null || reducedMotion() || !canAnimate(el)) continue;
      const from = prev - top + currentTranslateY(el);
      cancelScripts(el);
      el.animate([{ transform: `translateY(${from}px)` }, { transform: "none" }], { duration: DATA_MS, easing: EASE_OUT });
    }
    places.current = next;
  });

  return (
    <ToastCtx.Provider value={push}>
      {children}
      <div
        ref={hostRef}
        aria-live="polite"
        className="fixed left-1/2 -translate-x-1/2 top-[calc(env(safe-area-inset-top,0px)+12px)] md:top-6 z-[100] flex flex-col items-center gap-2 px-4 w-full max-w-[440px] pointer-events-none"
      >
        {toasts.map((t) => (
          <ToastItem key={t.id} toast={t} onDismiss={dismiss} onGone={gone} />
        ))}
      </div>
    </ToastCtx.Provider>
  );
}

function ToastItem({
  toast,
  onDismiss,
  onGone,
}: {
  toast: Toast;
  onDismiss: (id: number) => void;
  onGone: (id: number) => void;
}) {
  const ref = useRef<HTMLDivElement>(null);

  useLayoutEffect(() => {
    const el = ref.current;
    if (!canAnimate(el) || reducedMotion()) return;
    el.animate([{ opacity: 0, transform: "translateY(8px) scale(.98)" }, { opacity: 1, transform: "none" }], {
      duration: BASE_MS, easing: EASE_OUT,
    });
  }, []);

  // The exit: the toast is pinned where it stands (out of the stack, so the
  // rest close over it in this same frame), fades up and out, then goes.
  useLayoutEffect(() => {
    const el = ref.current;
    if (!toast.leaving || !el) return;
    const exit = () => onGone(toast.id);
    if (reducedMotion() || !canAnimate(el)) {
      exit();
      return;
    }
    const host = el.parentElement;
    if (host) {
      const r = el.getBoundingClientRect();
      const h = host.getBoundingClientRect();
      el.style.position = "absolute";
      el.style.top = `${r.top - h.top}px`;
      el.style.left = "0";
      el.style.right = "0";
      el.style.margin = "0 auto";
      el.style.width = "fit-content";
    }
    el.inert = true;
    el.setAttribute("aria-hidden", "true");
    const pose = currentPose(el);
    cancelScripts(el);
    const anim = el.animate([pose, { opacity: 0, transform: "translateY(-8px) scale(0.98)" }], {
      duration: EXIT_MS,
      easing: EASE_IN,
      fill: "forwards",
    });
    anim.onfinish = exit;
    // a hidden tab may hold the animation's finish; the toast still goes,
    // but never before an exit that is merely slow has had its time
    const failsafe = setTimeout(exit, 1000);
    return () => clearTimeout(failsafe);
  }, [toast.leaving, toast.id, onGone]);

  return (
    <div
      ref={ref}
      data-id={toast.id}
      data-leaving={toast.leaving ? "" : undefined}
      className="toast"
      role="status"
    >
      <span
        className="flex-none flex"
        style={{ color: toast.kind === "ok" ? "var(--color-ok)" : "var(--color-bad-ink)" }}
      >
        <Glyph name={toast.kind === "ok" ? "check" : "alert"} />
      </span>
      <span>{toast.text}</span>
      <button
        type="button"
        className="toast-dismiss"
        aria-label={`Dismiss notification: ${toast.text}`}
        onClick={() => onDismiss(toast.id)}
      >
        <Glyph name="close" />
      </button>
    </div>
  );
}
