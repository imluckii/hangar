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
