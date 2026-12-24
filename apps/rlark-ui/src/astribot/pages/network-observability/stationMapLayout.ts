import { layoutTopologyLabels } from "../../lib/networkTopology.js";
import type { StationTelemetryPath } from "../../lib/stationTelemetry.js";
import type { StationMapTone } from "./linkMetrics.js";

export type StationMapSite = {
  id: string;
  members: string[];
  localPaths: number;
};
export type StationMapLink = {
  id: string;
  from: string;
  to: string;
  paths: StationTelemetryPath[];
  tone: StationMapTone;
};

type Point = { x: number; y: number };
type Wire = { d: string; anchor: Point };
export type StationMapVertex = StationMapSite & Point;
export type StationMapEdge = StationMapLink & Wire & { label: Point };

type Drawing = {
  width: number;
  height: number;
  cards: StationMapVertex[];
  wires: Map<string, Wire>;
};

export const stationCard = { width: 200, height: 94 };
export const stationLinkLabel = { width: 224, height: 56 };

/** Places the cards, wires and labels, and gives the size of the drawing. */
export function layoutStationMap(sites: StationMapSite[], links: StationMapLink[]) {
  const drawing = sites.length <= 6 ? layoutAroundMainSite(sites, links) : layoutInTwoRows(sites, links);
  return withLabels(drawing, links);
}

function withLabels({ width, height, cards, wires }: Drawing, links: StationMapLink[]) {
  const labels = layoutTopologyLabels(
    links.map(({ id }) => ({ id, ...wires.get(id)!.anchor })),
    width,
    cards.map((card) => ({
      x: card.x + stationCard.width / 2,
      y: middleOf(card),
      ...stationCard,
    })),
    stationLinkLabel.width,
    stationLinkLabel.height,
    8,
  );
  const edges = links.map((link): StationMapEdge => {
    const wire = wires.get(link.id)!;
    return { ...link, ...wire, label: labels.positions.get(link.id)! };
  });
  return { cards, edges, width, height: Math.max(height, labels.height) };
}

const middleOf = (card: Point) => card.y + stationCard.height / 2;

/** The site with the most nodes on the left, every other one in a column on the right. */
function layoutAroundMainSite(sites: StationMapSite[], links: StationMapLink[]): Drawing {
  const width = 1040;
  const height = Math.max(520, (sites.length - 1) * 144 + 48);
  const wires = new Map<string, Wire>();
  if (!sites.length) return { width, height, cards: [], wires };

  const mainSite = sites.reduce((best, site) =>
    site.members.length > best.members.length ? site : best,
  );
  const others = sites.filter((site) => site !== mainSite);
  const main = {
    ...mainSite,
    x: others.length ? 58 : (width - stationCard.width) / 2,
    y: (height - stationCard.height) / 2,
  };
  const column = others.map((site, index) => ({
    ...site,
    x: 615,
    y: ((index + 1) * height) / (others.length + 1) - stationCard.height / 2,
  }));
  const vertices = new Map([main, ...column].map((card) => [card.id, card]));

  const touchesMain = ({ from, to }: StationMapLink) => from === main.id || to === main.id;
  const mainLinks = links.filter(touchesMain);
  mainLinks.forEach(({ id, from, to }, index) => {
    const peer = vertices.get(from === main.id ? to : from)!;
    const peerY = middleOf(peer);
    const mainY = main.y + ((index + 1) * stationCard.height) / (mainLinks.length + 1);
    const lane = 330 + index * 30;
    wires.set(id, {
      d: `M ${main.x + stationCard.width} ${mainY} H ${lane} V ${peerY} H ${peer.x}`,
      anchor: { x: (lane + peer.x) / 2, y: peerY },
    });
  });
  const otherLinks = links.filter((link) => !touchesMain(link));
  otherLinks.forEach((link, index) => {
    const from = vertices.get(link.from)!;
    const to = vertices.get(link.to)!;
    const lane = 835 + index * 17;
    wires.set(link.id, {
      d: `M ${from.x + stationCard.width} ${middleOf(from)} H ${lane} V ${middleOf(to)} H ${to.x + stationCard.width}`,
      anchor: { x: lane + 25, y: (middleOf(from) + middleOf(to)) / 2 },
    });
  });
  return { width, height, cards: sites.map(({ id }) => vertices.get(id)!), wires };
}

/** Hands out the places on a card's edge its wires leave from, spread evenly in the order they are asked for. */
function cardPorts(links: StationMapLink[]) {
  const total = new Map<string, number>();
  for (const { from, to } of links) {
    for (const id of [from, to]) total.set(id, (total.get(id) ?? 0) + 1);
  }
  const taken = new Map<string, number>();
  return ({ id, x }: StationMapVertex) => {
    const port = (taken.get(id) ?? 0) + 1;
    taken.set(id, port);
    return x + 20 + (port * (stationCard.width - 40)) / (total.get(id)! + 1);
  };
}

/** Two rows of cards with the wires in a channel between them. */
function layoutInTwoRows(sites: StationMapSite[], links: StationMapLink[]): Drawing {
  const columnWidth = 232;
  const topCount = Math.ceil(sites.length / 2);
  const width = topCount * columnWidth + 32;
  const channel = 152;
  const top = 34;
  const bottom = channel + Math.max(76, Math.min(links.length, 10) * 13 + 36);

  const rowOf = (row: StationMapSite[], y: number) =>
    row.map((site, column) => ({
      ...site,
      x: (width - row.length * columnWidth + 32) / 2 + column * columnWidth,
      y,
    }));
  const cards = [...rowOf(sites.slice(0, topCount), top), ...rowOf(sites.slice(topCount), bottom)];
  const vertices = new Map(cards.map((card) => [card.id, card]));

  const nextPort = cardPorts(links);
  const innerEdge = ({ y }: StationMapVertex) => (y === top ? y + stationCard.height : y);
  const wires = new Map(
    links.map((link, index): [string, Wire] => {
      const from = vertices.get(link.from)!;
      const to = vertices.get(link.to)!;
      const fromX = nextPort(from);
      const toX = nextPort(to);
      const lane = channel + 12 + (index % 10) * 13;
      return [
        link.id,
        {
          d: `M ${fromX} ${innerEdge(from)} V ${lane} H ${toX} V ${innerEdge(to)}`,
          anchor: { x: (fromX + toX) / 2, y: lane },
        },
      ];
    }),
  );
  return { width, height: bottom + stationCard.height + 30, cards, wires };
}
