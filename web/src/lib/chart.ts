/** Horizontal positions reflect elapsed time, including idle gaps. */
export function timePositions(points: Array<{ t: string }>): number[] {
  if (points.length < 2) return points.map(() => 0);
  const start = Date.parse(points[0].t);
  const span = Date.parse(points[points.length - 1].t) - start;
  return points.map((point, i) =>
    span > 0 ? (Date.parse(point.t) - start) / span : i / (points.length - 1),
  );
}
