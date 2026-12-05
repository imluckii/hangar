export interface Point {
  x: number;
  y: number;
}

const isFinitePoint = (p: Point) => Number.isFinite(p.x) && Number.isFinite(p.y);

/** Gentle S-curve through the points (vertical control points — no overshoot). */
export function smoothPath(pts: Point[]): string {
  const p = pts.filter(isFinitePoint);
  if (p.length === 0) return "";
  if (p.length === 1) return `M${p[0].x},${p[0].y}`;
  let d = `M${p[0].x},${p[0].y}`;
  for (let i = 1; i < p.length; i++) {
    const p0 = p[i - 1];
    const p1 = p[i];
    const mx = (p0.x + p1.x) / 2;
    d += ` C${mx},${p0.y} ${mx},${p1.y} ${p1.x},${p1.y}`;
  }
  return d;
}

/**
 * Closed stacked-area path: the top edge and the reverse base edge use the
 * same curve, so neighbouring layers share an identical boundary and no
 * seam can show through. A straight closing polyline diverges from the next
 * layer's curve by up to ~14px, which is the gap this avoids.
 */
export function areaPath(top: Point[], base: Point[]): string {
  const topD = smoothPath(top);
  if (!topD) return "";
  const back = smoothPath([...base].reverse());
  if (!back) return `${topD} Z`;
  return `${topD} ${back.replace(/^M/, "L")} Z`;
}

/**
 * Path for one contiguous run. A lone point becomes a zero-length segment so
 * a round linecap paints it as a dot; a bare `M x,y` would render nothing.
 */
export function runPath(pts: Point[]): string {
  const p = pts.filter(isFinitePoint);
  if (p.length === 0) return "";
  if (p.length === 1) return `M${p[0].x},${p[0].y} L${p[0].x},${p[0].y}`;
  return smoothPath(p);
}

/** Keep the exact curve while dividing it into a fixed number of cubic
 * segments. SVG can then interpolate between different bucket counts.
 * Hermite endpoint derivatives give the control points of each subcurve. */
export function sampledPath(points: Point[], segments: number): string {
  const edges = Math.max(1, points.length - 1);
  const number = (v: number) => Math.round(v * 100) / 100;
  const start = points[0];
  let d = `M${number(start.x)},${number(start.y)}`;
  for (let i = 0; i < edges; i++) {
    const a = points[i];
    const b = points[i + 1] ?? a;
    const steps = Math.floor(((i + 1) * segments) / edges) - Math.floor((i * segments) / edges);
    const x = (t: number) => a.x + (b.x - a.x) * (1.5 * t - 1.5 * t * t + t ** 3);
    const y = (t: number) => a.y + (b.y - a.y) * t * t * (3 - 2 * t);
    const dx = (t: number) => (b.x - a.x) * (1.5 - 3 * t + 3 * t * t);
    const dy = (t: number) => (b.y - a.y) * 6 * t * (1 - t);
    for (let j = 0; j < steps; j++) {
      const t0 = j / steps;
      const t1 = (j + 1) / steps;
      const k = 1 / (3 * steps);
      d += ` C${number(x(t0) + k * dx(t0))},${number(y(t0) + k * dy(t0))} ${number(x(t1) - k * dx(t1))},${number(y(t1) - k * dy(t1))} ${number(x(t1))},${number(y(t1))}`;
    }
  }
  return d;
}
