export interface TopologyLabelPosition {
  x: number;
  y: number;
}

export interface TopologyLabelAnchor extends TopologyLabelPosition {
  id: string;
}

export interface TopologyLabelObstacle extends TopologyLabelPosition {
  width: number;
  height: number;
}

const EDGE_MARGIN = 8;

/** Eight more positions on every ring around an anchor; ring 0 is the anchor itself. */
function ringPositions(anchor: TopologyLabelPosition, ring: number, step: number): TopologyLabelPosition[] {
  if (ring === 0) return [{ x: anchor.x, y: anchor.y }];
  const distance = ring * step;
  return Array.from({ length: ring * 8 }, (_, index) => {
    const angle = (index * Math.PI * 2) / (ring * 8);
    return { x: anchor.x + Math.cos(angle) * distance, y: anchor.y + Math.sin(angle) * distance };
  });
}

const apart = (a: TopologyLabelPosition, b: TopologyLabelPosition, width: number, height: number) =>
  Math.abs(a.x - b.x) >= width || Math.abs(a.y - b.y) >= height;

/** Place fixed-size edge labels clear of centered obstacles and other labels. */
export function layoutTopologyLabels(
  anchors: TopologyLabelAnchor[],
  width: number,
  obstacles: readonly TopologyLabelObstacle[],
  labelWidth: number,
  labelHeight: number,
  gap: number,
): { positions: Map<string, TopologyLabelPosition>; height: number } {
  const positions = new Map<string, TopologyLabelPosition>();
  const below = labelHeight / 2 + EDGE_MARGIN;
  const margin = labelWidth / 2 + EDGE_MARGIN;
  const obstacleBottom = Math.max(0, ...obstacles.map((obstacle) => obstacle.y + obstacle.height / 2));
  const maxRing = anchors.length * 2 + 4;
  let height = 0;

  const isFree = (at: TopologyLabelPosition) =>
    at.x >= margin &&
    at.x <= width - margin &&
    at.y >= below &&
    obstacles.every((obstacle) => apart(at, obstacle, (labelWidth + obstacle.width) / 2, (labelHeight + obstacle.height) / 2)) &&
    [...positions.values()].every((label) => apart(at, label, labelWidth + gap, labelHeight + gap));

  for (const anchor of anchors) {
    let position: TopologyLabelPosition | undefined;
    for (let ring = 0; ring <= maxRing && !position; ring++) {
      position = ringPositions(anchor, ring, labelHeight + gap).find(isFree);
    }
    // No room around the anchor: under everything placed so far.
    position ??= { x: width / 2, y: Math.max(obstacleBottom + below, height + labelHeight + gap) };
    positions.set(anchor.id, position);
    height = Math.max(height, position.y + below);
  }
  return { positions, height: Math.max(height, labelHeight + 2 * EDGE_MARGIN) };
}
