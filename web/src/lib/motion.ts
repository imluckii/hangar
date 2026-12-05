/** The panel's motion vocabulary, in one place.
 *
 * Entrances decelerate (things settle exactly into place), exits accelerate
 * (things leave before you can follow them), and nothing ever disappears
 * without leaving. Every scripted animation asks `reducedMotion()` first.
 */

import { useCallback, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from "react";

/** Arrivals: a long, even deceleration with no overshoot. */
export const EASE_OUT = "cubic-bezier(0.22, 1, 0.36, 1)";
/** Departures: the mirror of EASE_OUT. */
export const EASE_IN = "cubic-bezier(0.5, 0, 0.75, 0.6)";

/** Data surfaces start on the same React commit and share this clock. */
export const DATA_TWEEN_MS = 600;
export const DATA_MORPH_MS = 650;

/** Evaluate the CSS ease-out at time t for numeric text on the same clock. */
export function easeOutProgress(t: number): number {
  if (t <= 0 || t >= 1) return t;
  const cubic = (p: number, a: number, b: number) =>
    3 * (1 - p) * p * ((1 - p) * a + p * b) + p ** 3;
  let left = 0;
  let right = 1;
  for (let i = 0; i < 10; i++) {
    const p = (left + right) / 2;
    if (cubic(p, 0.22, 0.36) < t) left = p;
    else right = p;
  }
  return cubic((left + right) / 2, 1, 1);
}

/** Sample a unit-mass spring into a compositor easing. Both springs use the
 * same 500ms clock before scaling to the duration of a particular surface. */
function springEase(stiffness: number, damping: number) {
  const decay = damping / 2;
  const frequency = Math.sqrt(stiffness - decay * decay);
  const steps = Array.from({ length: 25 }, (_, i) => {
    const time = i / 48;
    const phase = time * frequency;
    const displacement = Math.cos(phase) + (decay / frequency) * Math.sin(phase);
    return i === 24 ? 1 : Math.min(1.04, 1 - Math.exp(-decay * time) * displacement).toFixed(4);
  });
  return `linear(${steps.join(", ")})`;
}

export const SNAPPY = springEase(380, 30);
export const SOFT = springEase(260, 28);

let reducedQuery: MediaQueryList | undefined;
export const reducedMotion = () =>
  typeof window !== "undefined" && (reducedQuery ??= window.matchMedia("(prefers-reduced-motion: reduce)")).matches;

const subscribeReduced = (onChange: () => void) => {
  const mq = window.matchMedia("(prefers-reduced-motion: reduce)");
  mq.addEventListener("change", onChange);
  return () => mq.removeEventListener("change", onChange);
};
/** The same setting, readable while rendering (it decides whether an exit exists at all). */
const useReducedMotion = () => useSyncExternalStore(subscribeReduced, reducedMotion, () => false);

/** True when Web Animations can run on this element. */
export const canAnimate = (el: Element | null | undefined): el is HTMLElement =>
  el instanceof HTMLElement && typeof el.animate === "function";

/** The element's current transform and opacity, as keyframe values.
 *
 * An exit must start from wherever the element is NOW, including mid-way
 * through an entrance; keyframes written from the settled state would jump
 * there first. Reading the computed style before any animation is cancelled
 * gives exactly the on-screen values. */
export function currentPose(el: HTMLElement): { opacity: string; transform: string } {
  const cs = getComputedStyle(el);
  return { opacity: cs.opacity, transform: cs.transform };
}

/** A vertical translate read from a computed transform matrix (0 for none). */
export function currentTranslateY(el: HTMLElement): number {
  const t = getComputedStyle(el).transform;
  if (!t || t === "none") return 0;
  return new DOMMatrixReadOnly(t).m42;
}

/** Cancel every Web Animations on `el` (CSS animations are left alone). */
export function cancelScripts(el: HTMLElement): void {
  for (const a of el.getAnimations()) if (!(a instanceof CSSAnimation)) a.cancel();
}

/**
 * No CSS entrance may outlive its own duration.
 *
 * A CSS keyframe animation can freeze at its first keyframe on some Android
 * compositors (a sheet stuck 60% down, a dock translated off-screen, a chip
 * at opacity 0), and nothing in CSS ever recovers it: `animationend` never
 * fires, so the element stays wherever the compositor left it. Every CSS
 * animation that starts on the page gets a timer for its own duration plus a
 * margin; if it is still "running" by then, it is cancelled, which drops it
 * from the cascade and lets the element's real styles show. The looping
 * live lamp is left alone.
 */
export function guardCssAnimations(): () => void {
  if (typeof document === "undefined") return () => {};
  const onStart = (e: AnimationEvent) => {
    const el = e.target;
    if (!(el instanceof Element)) return;
    const anim = el
      .getAnimations()
      .find((a): a is CSSAnimation => a instanceof CSSAnimation && a.animationName === e.animationName);
    if (!anim || !anim.effect) return;
    const timing = anim.effect.getComputedTiming();
    const iterations = timing.iterations;
    const end = Number(timing.endTime);
    if (iterations === Infinity || !Number.isFinite(end)) return;
    const failsafe = window.setTimeout(() => {
      if (anim.playState === "running") anim.cancel();
    }, Math.ceil(end + 160));
    // once it really ends, the timer has nothing left to guard
    anim.addEventListener("finish", () => window.clearTimeout(failsafe), { once: true });
    anim.addEventListener("cancel", () => window.clearTimeout(failsafe), { once: true });
  };
  document.addEventListener("animationstart", onStart, true);
  return () => document.removeEventListener("animationstart", onStart, true);
}

/**
 * The page's scroll offset as of the last frame painted.
 *
 * A flip has to know where a thing stood on screen BEFORE the commit, and a
 * scroll is the one movement that happens between commits. Read inside the
 * commit's layout effect, before any rectangle does, this is still the offset
 * the previous frame was painted with: the browser's scroll anchoring adjusts
 * the offset during the commit's own layout and only reports it (a scroll
 * event) a frame later. `scrollSettled()` takes that adjustment in.
 */
let paintedScroll: number | null = null;
function trackScroll(): void {
  if (paintedScroll !== null || typeof window === "undefined") return;
  paintedScroll = window.scrollY;
  window.addEventListener("scroll", () => {
    paintedScroll = window.scrollY;
  }, { passive: true });
}
export function scrollAtLastPaint(): number {
  trackScroll();
  return paintedScroll ?? 0;
}
/** After a commit's layout has been read: the offset it settled on. */
export function scrollSettled(): void {
  if (typeof window !== "undefined") paintedScroll = window.scrollY;
}

/** Web Animations exist on this page at all (constant for the page). */
const WAAPI = typeof Element !== "undefined" && typeof Element.prototype.animate === "function";

/** Queue measurements together, then write styles without forcing the
 * next item to lay the document out again. */
const measurements = new Set<() => (() => void) | void>();
let measureFrame = 0;
function flushLayout() {
  measureFrame = 0;
  const reads = [...measurements];
  measurements.clear();
  const writes = reads.map((measure) => measure());
  for (const write of writes) write?.();
}

export function batchLayout(read: () => (() => void) | void): () => void {
  measurements.add(read);
  if (!measureFrame) measureFrame = requestAnimationFrame(flushLayout);
  return () => { measurements.delete(read); };
}

/** A parent can finish its children's initial geometry before first paint. */
export function settleLayout(): void {
  if (!measureFrame) return;
  cancelAnimationFrame(measureFrame);
  flushLayout();
}

/** One selection surface that follows the pressed button. Write its final
 * geometry once, then FLIP from its on-screen box, including mid-slide. */
export function useSelectionThumb(selection: string) {
  const group = useRef<HTMLElement | null>(null);
  const thumb = useRef<HTMLSpanElement>(null);
  const slide = useRef<Animation | null>(null);
  const previous = useRef<string | null>(null);
  const layout = useRef<{ x: number; y: number; w: number; h: number } | null>(null);
  const place = useCallback((animate: boolean) => batchLayout(() => {
    const active = group.current?.querySelector<HTMLButtonElement>('button[aria-pressed="true"]');
    const node = thumb.current;
    if (!active || !node) return;
    const { offsetLeft: x, offsetTop: y, offsetWidth: w, offsetHeight: h } = active;
    const before = layout.current;
    if (!w || (before && before.x === x && before.y === y && before.w === w && before.h === h)) return;
    const running = slide.current?.playState === "running" ? getComputedStyle(node).transform : "none";
    const pose = new DOMMatrixReadOnly(running === "none" ? undefined : running);
    layout.current = { x, y, w, h };
    return () => {
      slide.current?.cancel();
      Object.assign(node.style, { width: `${w}px`, height: `${h}px`, left: `${x}px`, top: `${y}px`, visibility: "visible" });
      if (!animate || !before || reducedMotion()) return;
      const transform = `translate(${before.x + pose.m41 - x}px, ${before.y + pose.m42 - y}px) scale(${before.w * pose.a / w}, ${before.h * pose.d / h})`;
      slide.current = node.animate([{ transform }, { transform: "none" }], { duration: 280, easing: SNAPPY });
    };
  }), []);
  const groupRef = useCallback((node: HTMLElement | null) => {
    group.current = node;
    if (!node) return;
    const observer = new ResizeObserver(() => place(false));
    observer.observe(node);
    for (const button of node.querySelectorAll("button")) observer.observe(button);
    return () => observer.disconnect();
  }, [place]);
  useLayoutEffect(() => {
    const cancel = place(previous.current !== null && previous.current !== selection);
    previous.current = selection;
    return cancel;
  }, [place, selection]);
  return { groupRef, thumb };
}

/** A keyed row keeps its DOM node when the list is sorted. Its offsets are
 * the layout positions, with any running translation kept separately. */
export function useFlipPosition<T extends HTMLElement>() {
  const ref = useRef<T>(null);
  const previous = useRef<{ x: number; y: number; parent: Element | null } | null>(null);
  const flight = useRef<Animation | null>(null);
  useLayoutEffect(() => batchLayout(() => {
    const row = ref.current;
    if (!row?.offsetWidth) return;
    const before = previous.current;
    const after = { x: row.offsetLeft, y: row.offsetTop, parent: row.offsetParent };
    previous.current = after;
    if (!before || before.parent !== after.parent || (before.x === after.x && before.y === after.y) || reducedMotion()) return;
    const onScreen = flight.current?.playState === "running" ? getComputedStyle(row).transform : "none";
    const m = new DOMMatrixReadOnly(onScreen === "none" ? undefined : onScreen);
    return () => {
      flight.current?.cancel();
      flight.current = row.animate(
        [{ transform: `translate(${before.x - after.x + m.m41}px, ${before.y - after.y + m.m42}px)` }, { transform: "none" }],
        { duration: 320, easing: SNAPPY },
      );
    };
  }));
  return ref;
}

/** Only sections whose top started below the visible fold get a reveal. */
export function observeBelowFold(host: HTMLElement, seen: WeakSet<Element>): () => void {
  if (reducedMotion()) return () => {};
  const observer = new IntersectionObserver((entries) => {
    for (const entry of entries) {
      if (!entry.isIntersecting) continue;
      const el = entry.target;
      observer.unobserve(el);
      seen.add(el);
      if (reducedMotion()) continue;
      el.animate([{ transform: "translateY(16px)", opacity: 0 }, { transform: "none", opacity: 1 }], {
        duration: 400, easing: EASE_OUT,
      });
    }
  }, { threshold: 0.03 });
  const selector = "section.sec, .duo:not(:has(> section)), .plan-grid";
  const track = (el: Element) => {
    if (seen.has(el)) return;
    if (el.getBoundingClientRect().top >= window.innerHeight) observer.observe(el);
    else seen.add(el);
  };
  host.querySelectorAll(selector).forEach(track);
  const added = new MutationObserver((records) => {
    for (const record of records) {
      for (const node of record.addedNodes) {
        if (!(node instanceof Element)) continue;
        if (node.matches(selector)) track(node);
        else node.querySelectorAll(selector).forEach(track);
      }
    }
  });
  added.observe(host, { childList: true, subtree: true });
  return () => {
    observer.disconnect();
    added.disconnect();
  };
}

/** Portalled controls use the same entrance and settle as the dashboard. */
export function openPopover(card: HTMLElement, items: string): void {
  if (reducedMotion() || !canAnimate(card)) return;
  card.animate([
    { transform: "translateY(8px) scale(.96)" },
    { transform: "none" },
  ], { duration: 260, easing: SNAPPY });
  staggerItems(card, items);
}

export function staggerItems(container: HTMLElement, selector: string): void {
  if (reducedMotion()) return;
  [...container.querySelectorAll(selector)].slice(0, 10).forEach((item, index) => {
    item.animate([{ transform: "translateY(5px)" }, { transform: "none" }], {
      duration: 180, delay: index * 15, easing: SOFT, fill: "backwards",
    });
  });
}

export interface FlowPresence {
  /** The ref of the element that comes and goes: hand it to a child element
   *  through a prop of this name (a `ref` prop read from an object is
   *  something the React Compiler lint refuses at the call site). */
  setNode: (node: HTMLElement | null) => void;
  /** True while it must be in the DOM: present, or still on its way out. */
  mounted: boolean;
  /** True from the commit that ended its presence until its exit has run. */
  leaving: boolean;
}

export interface FlowOptions {
  /** The entrance, ms. */
  enter?: number;
  /** False when the element brings its own entrance (`card-in`): only the
   *  content under it follows. */
  rise?: boolean;
  /** The exit fade, ms. */
  exit?: number;
  /** How long the content under it takes to follow, ms. */
  follow?: number;
  /** The entrance is over (at once, when nothing animates). */
  onEntered?: () => void;
}

/** Arrive from just above; leave the way it came. */
const RISE_IN: Keyframe[] = [{ opacity: 0, transform: "translateY(-6px)" }, { opacity: 1, transform: "none" }];
const FALL_OUT: Keyframe = { opacity: 0, transform: "translateY(-6px)" };

/**
 * An element that comes and goes in normal flow: a notice strip, a banner, a
 * disclosure's panel. It used to mount and unmount in one commit, shoving
 * everything under it by its height in a single frame, both ways. Now it
 * rises into place, and on leaving is pinned where it stood (out of the flow,
 * untouchable, out of the accessibility tree) while it fades, then goes.
 *
 * The content after it follows, the way ledger rows and toasts do: a flip
 * from where it stood to where the change in the flow put it. Its place a
 * frame ago is read, never computed: for a departure it still stands there;
 * for an arrival the newcomer is taken out of the flow for one reading. The
 * browser's scroll anchoring is inside those readings, so content that
 * anchoring kept still is left alone.
 *
 * Nothing here touches text under a fade: the element's own content is the
 * caller's, and `onEntered` tells the caller when the entrance is over.
 */
export function useFlowPresence(present: boolean, options: FlowOptions = {}): FlowPresence {
  const { enter = 200, exit = 150, follow = 260, rise = true } = options;
  const onEntered = options.onEntered;
  const reduced = useReducedMotion();
  /** True from the moment the element is wanted until its exit has run its
   *  course. Without an exit to play (reduced motion, no Web Animations) it
   *  is simply taken off, in the very commit that ends it. */
  const [held, setHeld] = useState(present);
  if (present && !held) setHeld(true);
  const leaving = !present && held && WAAPI && !reduced;
  const mounted = present || leaving;

  const node = useRef<HTMLElement | null>(null);
  const ref = useCallback((el: HTMLElement | null) => {
    node.current = el;
  }, []);
  /** none: not on screen; in: present; out: on its way. */
  const phase = useRef<"none" | "in" | "out">("none");
  const fade = useRef<Animation | null>(null);
  const slides = useRef(new WeakMap<HTMLElement, Animation>());
  const failsafe = useRef(0);
  const entered = useRef(onEntered);
  useLayoutEffect(() => {
    entered.current = onEntered;
  });

  useEffect(
    () => () => {
      window.clearTimeout(failsafe.current);
      fade.current?.cancel();
    },
    [],
  );

  /** The children after `el` in its parent: what its place in the flow moves. */
  const followers = (el: HTMLElement): HTMLElement[] => {
    const out: HTMLElement[] = [];
    for (let s = el.nextElementSibling; s; s = s.nextElementSibling) if (canAnimate(s)) out.push(s);
    return out;
  };
  /** Each one slides from where it stood (`before`, viewport px) to where it
   *  is laid out now. A slide still running is continued from its residual
   *  offset, never restarted from a whole step back. */
  const slide = (els: HTMLElement[], before: number[], can: boolean) => {
    const residual = els.map((f) => {
      const s = slides.current.get(f);
      return s && s.playState === "running" ? currentTranslateY(f) : 0;
    });
    els.forEach((f, i) => {
      if (!can) return;
      const from = before[i] - (f.getBoundingClientRect().top - residual[i]);
      if (Math.abs(from) < 1) return;
      slides.current.get(f)?.cancel();
      slides.current.set(
        f,
        f.animate([{ transform: `translateY(${from}px)` }, { transform: "none" }], { duration: follow, easing: EASE_OUT }),
      );
    });
  };
  /** Out of the flow, drawn exactly where it stood. The containing block is
   *  found by measurement: a view is a query container, and containment makes
   *  it, not the page, what an absolute box is placed against. */
  const pin = (el: HTMLElement, r: DOMRect) => {
    const s = el.style;
    s.position = "absolute";
    s.margin = "0";
    s.top = "0";
    s.left = "0";
    s.width = `${r.width}px`;
    const o = el.getBoundingClientRect();
    s.top = `${r.top - o.top}px`;
    s.left = `${r.left - o.left}px`;
    s.zIndex = "1";
  };
  const unpin = (el: HTMLElement) => {
    const s = el.style;
    s.position = s.top = s.left = s.width = s.margin = s.zIndex = "";
    el.inert = false;
    el.removeAttribute("aria-hidden");
  };
  const arrive = (el: HTMLElement, can: boolean) => {
    const after = followers(el);
    if (after.length > 0) {
      // one reading with the newcomer out of the flow is where the rest stood a frame ago
      const position = el.style.position;
      el.style.position = "absolute";
      const before = after.map((f) => f.getBoundingClientRect().top);
      el.style.position = position;
      slide(after, before, can);
    }
    if (!can || !rise) {
      entered.current?.();
      return;
    }
    const a = el.animate(RISE_IN, { duration: enter, easing: EASE_OUT });
    fade.current = a;
    a.finished.then(
      () => {
        if (fade.current !== a) return;
        fade.current = null;
        entered.current?.();
      },
      () => {},
    );
  };
  const depart = (el: HTMLElement, can: boolean) => {
    const finish = () => {
      window.clearTimeout(failsafe.current);
      setHeld(false);
    };
    const r = el.getBoundingClientRect();
    if (r.width === 0) {
      // its view is not on screen: there is nothing to show of a leaving
      failsafe.current = window.setTimeout(finish, 0);
      return;
    }
    const after = followers(el);
    const before = after.map((f) => f.getBoundingClientRect().top);
    pin(el, r);
    el.inert = true;
    el.setAttribute("aria-hidden", "true");
    slide(after, before, can);
    if (!can) {
      failsafe.current = window.setTimeout(finish, 0);
      return;
    }
    // from wherever it is now (it may still be arriving)
    const a = el.animate([currentPose(el), FALL_OUT], { duration: exit, easing: EASE_IN, fill: "forwards" });
    fade.current = a;
    a.onfinish = finish;
    // a hidden tab can hold the animation's finish; the element still goes
    failsafe.current = window.setTimeout(finish, 1000);
  };
  /** Wanted again mid-exit: back into the flow where it stands, not a remount. */
  const returnToFlow = (el: HTMLElement, can: boolean) => {
    const after = followers(el);
    const before = after.map((f) => f.getBoundingClientRect().top);
    const from = can ? currentPose(el) : null;
    // read the pose first: cancelling drops it to the base styles
    fade.current?.cancel();
    fade.current = null;
    window.clearTimeout(failsafe.current);
    unpin(el);
    slide(after, before, can);
    // arriving a second time: it reports that too, once it is back in place
    if (!from || (from.opacity === "1" && from.transform === "none")) {
      entered.current?.();
      return;
    }
    const back = el.animate([from, { opacity: 1, transform: "none" }], { duration: 180, easing: EASE_OUT });
    back.finished.then(
      () => entered.current?.(),
      () => {},
    );
  };

  // After every commit, before paint. The state of the last commit is kept
  // in a ref because the same `leaving` can be committed many times.
  useLayoutEffect(() => {
    const el = node.current;
    if (!el) {
      phase.current = "none";
      return;
    }
    const can = canAnimate(el) && !reduced;
    if (leaving) {
      if (phase.current !== "out") {
        phase.current = "out";
        depart(el, can);
      }
      return;
    }
    if (phase.current === "out") returnToFlow(el, can);
    else if (phase.current === "none") arrive(el, can);
    phase.current = "in";
  });

  return { setNode: ref, mounted, leaving };
}
