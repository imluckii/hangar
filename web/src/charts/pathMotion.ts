import { onFrame } from "../lib/frame";
import { easeOutProgress } from "../lib/motion";
import { MORPH_MS } from "./theme";

interface Shape {
  template: string[];
  points: Float32Array;
  source: string;
}

/** All area series share cubic commands. Parse their coordinates once when
 * the geometry changes, then interpolate those coordinates in the frame loop. */
export function shape(source: string): Shape {
  const number = /-?\d+(?:\.\d+)?(?:e[+-]?\d+)?/gi;
  return { template: source.split(number), points: Float32Array.from(source.match(number) ?? [], Number), source };
}

export function movePath(node: SVGPathElement, from: Shape, to: Shape, opacity?: readonly [number, number]): () => void {
  if (from.points.length !== to.points.length || from.source === to.source && !opacity) {
    node.setAttribute("d", to.source);
    if (opacity) node.style.opacity = String(opacity[1]);
    return () => {};
  }
  node.setAttribute("d", from.source);
  let start: number | undefined;
  return onFrame((time) => {
    if (!node.isConnected) return false;
    start ??= time;
    const elapsed = (time - start) / MORPH_MS;
    if (elapsed >= 1) {
      node.setAttribute("d", to.source);
      if (opacity) node.style.opacity = String(opacity[1]);
      return false;
    }
    const progress = easeOutProgress(elapsed);
    const { template, points } = to;
    let d = template[0];
    for (let i = 0; i < points.length; i++) {
      const a = from.points[i];
      d += Math.round((a + (points[i] - a) * progress) * 100) / 100 + template[i + 1];
    }
    node.setAttribute("d", d);
    if (opacity) node.style.opacity = String(opacity[0] + (opacity[1] - opacity[0]) * progress);
    return true;
  });
}
