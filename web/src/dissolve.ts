import { EASE_OUT, batchLayout, reducedMotion } from "./lib/motion";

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
  let planned: (() => void) | undefined;
  let scroll = window.scrollY;

  const remember = () => {
    planned = undefined;
    if (reducedMotion()) return;
    scroll = window.scrollY;
    boxes.clear();
    const next = new Set<Element>();
    for (const bar of root.querySelectorAll(SELECTOR)) {
      if (bar.closest(".view-host.hidden")) continue;
      for (let el: Element | null = bar; el && el !== root && !next.has(el); el = el.parentElement) {
        next.add(el);
        const box = el.getBoundingClientRect();
        if (box.width) boxes.set(el, box);
      }
    }
    const hosts = new Set([...next].filter((el) => el.parentElement === root && boxes.has(el)));
    for (const el of observed) {
      if (!hosts.has(el)) {
        resize.unobserve(el);
        observed.delete(el);
      }
    }
    for (const el of hosts) {
      if (observed.has(el)) continue;
      resize.observe(el);
      observed.add(el);
    }
  };

  const schedule = () => {
    planned ??= batchLayout(remember);
  };
  const resize = new ResizeObserver(schedule);

  const dissolve = (node: Element, parent: Node): (() => void) | undefined => {
    const box = boxes.get(node);
    const scrollDelta = window.scrollY - scroll;
    if (!box || box.bottom - scrollDelta < 0 || box.top - scrollDelta > window.innerHeight) return;
    const ghost = document.createElement("div");
    ghost.className = "exit-ghost";
    ghost.setAttribute("aria-hidden", "true");
    ghost.inert = true;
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
    const moves = replacement ? [...node.querySelectorAll(SELECTOR)].map((bar, i) => ({
      first: boxes.get(bar),
      last: replacement.querySelector([".kpi-cap", ".kpi-figure"][i])?.getBoundingClientRect(),
    })) : [];
    return () => {
      if (replacement) {
        ghost.classList.add("exit-ghost--kpi");
        clone.querySelectorAll<HTMLElement>(SELECTOR).forEach((bar, i) => {
          const { first, last } = moves[i];
          if (!first?.width || !first.height || !last?.width) return;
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
  };

  const observer = new MutationObserver((records) => {
    if (reducedMotion()) return;
    let changed = false;
    const removed: { node: Element; parent: Node }[] = [];
    for (const record of records) {
      for (const node of record.removedNodes) {
        if (node instanceof Element && boxes.has(node)) {
          removed.push({ node, parent: record.target });
          changed = true;
        }
      }
      if (!changed) {
        changed = [...record.addedNodes].some((node) =>
          node instanceof Element && (node.matches(SELECTOR) || node.querySelector(SELECTOR)));
      }
    }
    if (removed.length) batchLayout(() => {
      if (!root.isConnected) return;
      const writes = removed.map(({ node, parent }) => dissolve(node, parent));
      return () => { for (const write of writes) write?.(); };
    });
    if (changed) schedule();
  });
  const clear = () => {
    for (const ghost of ghosts) ghost.remove();
    ghosts.clear();
  };
  observer.observe(root, { childList: true, subtree: true });
  schedule();

  return {
    clear,
    disconnect: () => {
      observer.disconnect();
      resize.disconnect();
      planned?.();
      clear();
    },
  };
}
