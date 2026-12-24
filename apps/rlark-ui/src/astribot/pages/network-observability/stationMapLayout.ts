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
const rightOf = (card: Point) => card.x + stationCard.width;

// Up to six sites: the main one's card on the left, the others in a column. Every wire turns in a lane of its own, the
// main site's between the two, the rest right of the column.
const around = {
  width: 1040,
  minHeight: 520,
  rowHeight: 144,
  mainX: 58,
  columnX: 615,
  mainLanes: { x: 330, step: 30 },
  sideLanes: { x: 835, step: 17, labelOffset: 25 },
};

/** The site with the most nodes on the left, every other one in a column on the right. */
function layoutAroundMainSite(sites: StationMapSite[], links: StationMapLink[]): Drawing {
  const { width } = around;
  const height = Math.max(around.minHeight, (sites.length - 1) * around.rowHeight + 48);
  if (!sites.length) return { width, height, cards: [], wires: new Map() };

  const mainSite = sites.reduce((best, site) =>
    site.members.length > best.members.length ? site : best,
  );
  const others = sites.filter((site) => site !== mainSite);
  const main = {
    ...mainSite,
    x: others.length ? around.mainX : (width - stationCard.width) / 2,
    y: (height - stationCard.height) / 2,
  };
  const column = others.map((site, index) => ({
    ...site,
    x: around.columnX,
    y: ((index + 1) * height) / (others.length + 1) - stationCard.height / 2,
  }));
  const vertices = new Map([main, ...column].map((card) => [card.id, card]));
  return {
    width,
    height,
    cards: sites.map(({ id }) => vertices.get(id)!),
    wires: wiresAroundMainSite(main, vertices, links),
  };
}

function wiresAroundMainSite(
  main: StationMapVertex,
  vertices: Map<string, StationMapVertex>,
  links: StationMapLink[],
) {
  const wires = new Map<string, Wire>();
  const touchesMain = ({ from, to }: StationMapLink) => from === main.id || to === main.id;
  const mainLinks = links.filter(touchesMain);
  mainLinks.forEach(({ id, from, to }, index) => {
    const peer = vertices.get(from === main.id ? to : from)!;
    const peerY = middleOf(peer);
    const mainY = main.y + ((index + 1) * stationCard.height) / (mainLinks.length + 1);
    const lane = around.mainLanes.x + index * around.mainLanes.step;
    wires.set(id, {
      d: `M ${rightOf(main)} ${mainY} H ${lane} V ${peerY} H ${peer.x}`,
      anchor: { x: (lane + peer.x) / 2, y: peerY },
    });
  });
  const sideLinks = links.filter((link) => !touchesMain(link));
  sideLinks.forEach((link, index) => {
    const from = vertices.get(link.from)!;
    const to = vertices.get(link.to)!;
    const lane = around.sideLanes.x + index * around.sideLanes.step;
    wires.set(link.id, {
      d: `M ${rightOf(from)} ${middleOf(from)} H ${lane} V ${middleOf(to)} H ${rightOf(to)}`,
      anchor: { x: lane + around.sideLanes.labelOffset, y: (middleOf(from) + middleOf(to)) / 2 },
    });
  });
  return wires;
}

const portMargin = 20;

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
    return x + portMargin + (port * (stationCard.width - 2 * portMargin)) / (total.get(id)! + 1);
  };
}

// More sites: two rows of cards, with the channel their wires run through between them. Past the last lane the wires
// share lanes from the first again.
const rows = {
  columnWidth: 232,
  gap: 32,
  topY: 34,
  channelY: 152,
  minChannelHeight: 76,
  bottomMargin: 30,
  lanes: { offset: 12, step: 13, count: 10 },
};

/** Two rows of cards with the wires in a channel between them. */
function layoutInTwoRows(sites: StationMapSite[], links: StationMapLink[]): Drawing {
  const { columnWidth, gap, lanes } = rows;
  const topCount = Math.ceil(sites.length / 2);
  const width = topCount * columnWidth + gap;
  const lanesHeight = Math.min(links.length, lanes.count) * lanes.step + 36;
  const bottomY = rows.channelY + Math.max(rows.minChannelHeight, lanesHeight);

  const rowOf = (row: StationMapSite[], y: number) =>
    row.map((site, column) => ({
      ...site,
      x: (width - row.length * columnWidth + gap) / 2 + column * columnWidth,
      y,
    }));
  const cards = [...rowOf(sites.slice(0, topCount), rows.topY), ...rowOf(sites.slice(topCount), bottomY)];
  return {
    width,
    height: bottomY + stationCard.height + rows.bottomMargin,
    cards,
    wires: wiresThroughChannel(cards, links),
  };
}

function wiresThroughChannel(cards: StationMapVertex[], links: StationMapLink[]) {
  const { channelY, lanes } = rows;
  const vertices = new Map(cards.map((card) => [card.id, card]));
  const nextPort = cardPorts(links);
  const innerEdge = ({ y }: StationMapVertex) => (y === rows.topY ? y + stationCard.height : y);
  return new Map(
    links.map((link, index): [string, Wire] => {
      const from = vertices.get(link.from)!;
      const to = vertices.get(link.to)!;
      const fromX = nextPort(from);
      const toX = nextPort(to);
      const lane = channelY + lanes.offset + (index % lanes.count) * lanes.step;
      return [
        link.id,
        {
          d: `M ${fromX} ${innerEdge(from)} V ${lane} H ${toX} V ${innerEdge(to)}`,
          anchor: { x: (fromX + toX) / 2, y: lane },
        },
      ];
    }),
  );
}
