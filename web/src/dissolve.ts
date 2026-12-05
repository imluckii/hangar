import { EASE_OUT, reducedMotion } from "./lib/motion";

const SELECTOR = ".skeleton";
export const SKELETON_FADE_MS = 260;

export interface SkeletonDissolve {
  clear: () => void;
  disconnect: () => void;
}

export function dissolveRemovedSkeletons(root: HTMLElement): SkeletonDissolve {
  if (typeof root.animate !== "function") return { clear: () => {}, disconnect: () => {} };
  const ghosts = new Set<HTMLElement>();
  const boxes = new Map<Element, DOMRect>();
  const observed = new Set<Element>();
  let planned = 0;
  let scroll = window.scrollY;

  const remember = () => {
    planned = 0;
    if (reducedMotion()) return;
    scroll = window.scrollY;
    boxes.clear();
    const next = new Set<Element>();
    for (const bar of root.querySelectorAll(SELECTOR)) {
      for (let el: Element | null = bar; el && el !== root && !next.has(el); el = el.parentElement) {
        next.add(el);
        const box = el.getBoundingClientRect();
        if (box.width) boxes.set(el, box);
      }
    }
    for (const el of observed) {
      if (!next.has(el)) {
        resize.unobserve(el);
        observed.delete(el);
      }
    }
    for (const el of next) {
      if (observed.has(el)) continue;
      resize.observe(el);
      observed.add(el);
    }
  };

  const schedule = () => {
    if (!planned) planned = requestAnimationFrame(remember);
  };
  const resize = new ResizeObserver(schedule);

  const dissolve = (node: Element, parent: Node) => {
    const box = boxes.get(node);
    if (!box || box.bottom < 0 || box.top > window.innerHeight) return;
    const ghost = document.createElement("div");
    ghost.className = "exit-ghost";
    ghost.setAttribute("aria-hidden", "true");
    ghost.inert = true;
    const scrollDelta = window.scrollY - scroll;
    Object.assign(ghost.style, {
      top: `${box.top - scrollDelta}px`,
      left: `${box.left}px`,
      width: `${box.width}px`,
    });
    const clone = node.cloneNode(true) as Element;
    ghost.append(clone);
    const kpi = node.getAttribute("data-kpi");
    const replacement = kpi && parent instanceof Element
      ? parent.querySelector(`[data-kpi="${CSS.escape(kpi)}"]:not(.sk)`)
      : null;

    // KPI bars travel above the arriving card. Their destination is the
    // real figure and caption, measured after React commits the content.
    if (replacement) {
      ghost.classList.add("exit-ghost--kpi");
      const bars = node.querySelectorAll(SELECTOR);
      const positions = [".kpi-cap", ".kpi-figure"];
      clone.querySelectorAll(SELECTOR).forEach((el, i) => {
        const first = boxes.get(bars[i]);
        const last = replacement.querySelector(positions[i])?.getBoundingClientRect();
        if (!first || !last || !last.width) return;
        const bar = el as HTMLElement;
        Object.assign(bar.style, {
          position: "absolute",
          left: `${first.left - box.left}px`,
          top: `${first.top - box.top}px`,
          width: `${first.width}px`,
          height: `${first.height}px`,
          transformOrigin: "top left",
        });
        bar.animate([
          { transform: "none" },
          { transform: `translate(${last.left - first.left}px, ${last.top - first.top + scrollDelta}px) scale(${last.width / first.width}, ${last.height / first.height})` },
        ], { duration: SKELETON_FADE_MS, easing: EASE_OUT, fill: "forwards" });
      });
    }
    (root.parentElement ?? document.body).append(ghost);
    ghosts.add(ghost);
    const fade = ghost.animate([{ opacity: 1 }, { opacity: 0 }], {
      duration: SKELETON_FADE_MS, easing: EASE_OUT, fill: "forwards",
    });
    fade.onfinish = () => {
      ghost.remove();
      ghosts.delete(ghost);
    };
  };

  const observer = new MutationObserver((records) => {
    if (reducedMotion()) return;
    let changed = false;
    for (const record of records) {
      for (const node of record.removedNodes) {
        if (node instanceof Element && boxes.has(node)) {
          dissolve(node, record.target);
          changed = true;
        }
      }
      if (!changed) {
        changed = [...record.addedNodes].some((node) =>
          node instanceof Element && (node.matches(SELECTOR) || node.querySelector(SELECTOR)));
      }
    }
    if (changed) schedule();
  });
  const clear = () => {
    for (const ghost of ghosts) ghost.remove();
    ghosts.clear();
  };
  observer.observe(root, { childList: true, subtree: true });
  schedule();
  window.addEventListener("scroll", schedule, { passive: true });

  return {
    clear,
    disconnect: () => {
      observer.disconnect();
      resize.disconnect();
      window.removeEventListener("scroll", schedule);
      cancelAnimationFrame(planned);
      clear();
    },
  };
}
