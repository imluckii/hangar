/**
 * Skeletons leave by dissolving under the content that replaces them.
 *
 * React takes a skeleton off the screen in one commit, so a view that had
 * been loading went skeleton, nothing, content fading in: a blank flash at
 * the end of every load. The moment a skeleton is removed it is drawn again
 * where it stood (fixed, untouchable, out of the accessibility tree, in the
 * layer under the content) and fades out while that content rises over it.
 *
 * It has to outlast the entrance. Content takes --motion-slow plus its
 * stagger to arrive from opacity 0, and wherever both are partly clear the
 * page background shows between them: (1 - content) x (1 - skeleton). A
 * fade as short as the entrance left a dip on every load, so the skeleton
 * holds until the first cards are mostly in, then goes.
 *
 * Where it stood is written down while it still stands. By the time a node
 * is reported removed there is no way left to ask: its parent may already
 * have changed under it (React hands a skeleton list's wrapper to the
 * content and swaps its class), so putting the node back to measure it
 * returns a different place than the one it had.
 *
 * One rule keeps this off tab switches: a view leaving by display: none
 * keeps its DOM, so nothing is removed and nothing dissolves.
 */

/** How long a removed skeleton stays under the content that replaced it. */
export const SKELETON_FADE_MS = 480;
/** The share of that time the skeleton stays at full strength. */
const HOLD = 0.3;

const SKELETON = ".skeleton";

const holdsSkeleton = (node: Node): node is Element =>
  node instanceof Element && (node.matches(SKELETON) || node.querySelector(SKELETON) !== null);

export interface SkeletonDissolve {
  /** Takes every skeleton still dissolving off the screen at once. */
  clear: () => void;
  disconnect: () => void;
}

export function dissolveRemovedSkeletons(root: HTMLElement): SkeletonDissolve {
  if (typeof root.animate !== "function") return { clear: () => {}, disconnect: () => {} };
  const reduced = () => window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  const ghosts = new Set<HTMLDivElement>();

  // Every skeleton on screen and each element above it up to the root, as of
  // the frame about to paint.
  const boxes = new Map<Element, DOMRect>();
  let watching = false;
  const remember = () => {
    watching = false;
    if (reduced()) return;
    boxes.clear();
    for (const skel of root.querySelectorAll(SKELETON)) {
      const own = skel.getBoundingClientRect();
      if (own.width === 0) continue; // inside a view that is display: none
      boxes.set(skel, own);
      for (let up = skel.parentElement; up && !boxes.has(up); up = up.parentElement) boxes.set(up, up.getBoundingClientRect());
    }
    if (root.querySelector(SKELETON)) watch(); // still loading: keep looking
  };
  const watch = () => {
    if (watching) return;
    watching = true;
    requestAnimationFrame(remember);
  };

  const observer = new MutationObserver((records) => {
    if (reduced()) return;
    for (const rec of records) {
      for (const node of rec.addedNodes) if (holdsSkeleton(node)) watch();
    }
    for (const rec of records) {
      for (const node of rec.removedNodes) {
        if (!holdsSkeleton(node)) continue;
        const box = boxes.get(node);
        if (!box || box.bottom < 0 || box.top > window.innerHeight) continue; // was never on screen

        const ghost = document.createElement("div");
        ghost.className = "exit-ghost";
        ghost.setAttribute("aria-hidden", "true");
        ghost.inert = true;
        ghost.style.top = `${box.top}px`;
        ghost.style.left = `${box.left}px`;
        ghost.style.width = `${box.width}px`;
        // Laid out by the same width rules as the original: the view is a
        // query container, and the clone has to read the same one.
        for (let up = rec.target instanceof Element ? rec.target : null; up && root.contains(up); up = up.parentElement) {
          const cs = getComputedStyle(up);
          if (cs.containerType === "normal") continue;
          ghost.style.containerType = cs.containerType;
          ghost.style.containerName = cs.containerName;
          break;
        }
        ghost.append(node.cloneNode(true));
        (root.parentElement ?? document.body).append(ghost);
        ghosts.add(ghost);
        const fade = ghost.animate(
          [{ opacity: 1, offset: 0 }, { opacity: 1, offset: HOLD }, { opacity: 0, offset: 1 }],
          { duration: SKELETON_FADE_MS, easing: "linear", fill: "forwards" },
        );
        fade.onfinish = () => {
          ghost.remove();
          ghosts.delete(ghost);
        };
      }
    }
  });

  observer.observe(root, { childList: true, subtree: true });
  watch();
  return {
    clear: () => {
      for (const ghost of ghosts) {
        ghost.getAnimations().forEach((a) => a.cancel());
        ghost.remove();
      }
      ghosts.clear();
    },
    disconnect: () => {
      observer.disconnect();
      boxes.clear();
      for (const ghost of ghosts) ghost.remove();
      ghosts.clear();
    },
  };
}
