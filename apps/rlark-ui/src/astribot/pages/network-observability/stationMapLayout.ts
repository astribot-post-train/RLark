import { layoutTopologyLabels } from "../../lib/networkTopology.js";
import type { StationMapEdge, StationMapVertex } from "./stationMap.js";

export const stationCard = { width: 200, height: 94 };
export const stationLinkLabel = { width: 224, height: 56 };

type Vertices = Map<string, StationMapVertex>;

/** Places the cards, wires and labels, and returns the size of the drawing. */
export function layoutStationMap(cards: StationMapVertex[], edges: StationMapEdge[]) {
  const vertices: Vertices = new Map(cards.map((card) => [card.id, card]));
  return cards.length <= 6
    ? layoutAroundMainSite(cards, edges, vertices)
    : layoutInTwoRows(cards, edges, vertices);
}

function positionLabels(
  cards: StationMapVertex[],
  edges: StationMapEdge[],
  width: number,
  height: number,
) {
  const labels = layoutTopologyLabels(
    edges.map((edge) => ({ id: edge.id, ...edge.anchor })),
    width,
    cards.map((card) => ({
      x: card.x + stationCard.width / 2,
      y: card.y + stationCard.height / 2,
      ...stationCard,
    })),
    stationLinkLabel.width,
    stationLinkLabel.height,
    8,
  );
  for (const edge of edges)
    edge.label = labels.positions.get(edge.id) ?? edge.anchor;
  return { width, height: Math.max(height, labels.height) };
}

/** The site with the most nodes on the left, every other one in a column on the right. */
function layoutAroundMainSite(
  cards: StationMapVertex[],
  edges: StationMapEdge[],
  vertices: Vertices,
) {
  const width = 1040;
  const height = Math.max(520, (cards.length - 1) * 144 + 48);
  if (!cards.length) return { width, height };
  const main = cards.reduce((best, card) =>
    card.members.length > best.members.length ? card : best,
  );
  main.x = cards.length === 1 ? (width - stationCard.width) / 2 : 58;
  main.y = (height - stationCard.height) / 2;
  const others = cards.filter((card) => card !== main);
  others.forEach((card, index) => {
    card.x = 615;
    card.y =
      ((index + 1) * height) / (others.length + 1) - stationCard.height / 2;
  });
  const touchesMain = (edge: StationMapEdge) =>
    edge.from === main.id || edge.to === main.id;
  const mainLinks = edges.filter(touchesMain);
  mainLinks.forEach((edge, index) => {
    const peer = vertices.get(edge.from === main.id ? edge.to : edge.from)!;
    const peerY = peer.y + stationCard.height / 2;
    const mainY =
      main.y + ((index + 1) * stationCard.height) / (mainLinks.length + 1);
    const lane = 330 + index * 30;
    edge.d = `M ${main.x + stationCard.width} ${mainY} H ${lane} V ${peerY} H ${peer.x}`;
    edge.anchor = { x: (lane + peer.x) / 2, y: peerY };
  });
  const otherLinks = edges.filter((edge) => !touchesMain(edge));
  otherLinks.forEach((edge, index) => {
    const from = vertices.get(edge.from)!;
    const to = vertices.get(edge.to)!;
    const fromY = from.y + stationCard.height / 2;
    const toY = to.y + stationCard.height / 2;
    const lane = 835 + index * 17;
    edge.d = `M ${from.x + stationCard.width} ${fromY} H ${lane} V ${toY} H ${to.x + stationCard.width}`;
    edge.anchor = { x: lane + 25, y: (fromY + toY) / 2 };
  });
  return positionLabels(cards, edges, width, height);
}

/** Two rows of cards with the wires in a channel between them. */
function layoutInTwoRows(
  cards: StationMapVertex[],
  edges: StationMapEdge[],
  vertices: Vertices,
) {
  const columnWidth = 232;
  const topCount = Math.ceil(cards.length / 2);
  const width = topCount * columnWidth + 32;
  const channel = 152;
  const bottom = channel + Math.max(76, Math.min(edges.length, 10) * 13 + 36);
  cards.forEach((card, index) => {
    card.top = index < topCount;
    const count = card.top ? topCount : cards.length - topCount;
    const column = card.top ? index : index - topCount;
    card.x = (width - count * columnWidth + 32) / 2 + column * columnWidth;
    card.y = card.top ? 34 : bottom;
  });
  const ports = new Map<string, number>();
  for (const { from, to } of edges) {
    for (const id of [from, to]) ports.set(id, (ports.get(id) ?? 0) + 1);
  }
  const occupied = new Map<string, number>();
  const nextPort = (card: StationMapVertex) => {
    const next = (occupied.get(card.id) ?? 0) + 1;
    occupied.set(card.id, next);
    return (
      card.x + 20 + (next * (stationCard.width - 40)) / (ports.get(card.id)! + 1)
    );
  };
  const wireY = (card: StationMapVertex) =>
    card.top ? card.y + stationCard.height : card.y;
  edges.forEach((edge, index) => {
    const from = vertices.get(edge.from)!;
    const to = vertices.get(edge.to)!;
    const fromX = nextPort(from);
    const toX = nextPort(to);
    const lane = channel + 12 + (index % 10) * 13;
    edge.d = `M ${fromX} ${wireY(from)} V ${lane} H ${toX} V ${wireY(to)}`;
    edge.anchor = { x: (fromX + toX) / 2, y: lane };
  });
  return positionLabels(cards, edges, width, bottom + stationCard.height + 30);
}
