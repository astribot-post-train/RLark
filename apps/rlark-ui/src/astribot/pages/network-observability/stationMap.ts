import type { StationTelemetryPath } from "../../lib/stationTelemetry.js";
import type { StationMember } from "../../lib/stationOverview.js";
import { layoutTopologyLabels } from "../../../utils/networkObservability.js";

export type StationMapFilter = "all" | "same" | "cross" | "alerts";
export type StationMapTone = "good" | "down" | "stale" | "unknown";

export function stationMapTone(path: StationTelemetryPath): StationMapTone {
  if (path.stale) return "stale";
  if (path.connected === false) return "down";
  if (path.connected === true) return "good";
  return "unknown";
}

export function stationMapMatches(
  path: StationTelemetryPath,
  filter: StationMapFilter,
): boolean {
  return (
    filter === "all" ||
    (filter === "alerts"
      ? ["down", "stale"].includes(stationMapTone(path))
      : path.scope === filter)
  );
}

type Vertex = {
  id: string;
  label: string;
  cluster?: string;
  members: string[];
  localPaths: number;
  x: number;
  y: number;
  top: boolean;
};
type Edge = {
  id: string;
  from: string;
  to: string;
  paths: StationTelemetryPath[];
  tone: StationMapTone;
  d: string;
  label: { x: number; y: number };
  anchor: { x: number; y: number };
};
export const stationCard = { width: 200, height: 94 };

export function stationSiteKey(path: StationTelemetryPath): string {
  return path.sourceSite
    ? `site:${path.sourceSite}`
    : `cluster:${path.sourceCluster}`;
}

export function buildStationMap(
  paths: StationTelemetryPath[],
  focus: string,
  filter: StationMapFilter,
  inventory: StationMember[] = [],
) {
  const vertices = new Map<string, Vertex>();
  const links = new Map<string, Edge>();
  const add = (id: string, label: string, member: string, cluster?: string) => {
    let vertex = vertices.get(id);
    if (!vertex) {
      vertex = {
        id,
        label,
        cluster,
        members: [],
        localPaths: 0,
        x: 0,
        y: 0,
        top: false,
      };
      vertices.set(id, vertex);
    }
    if (member && !vertex.members.includes(member)) vertex.members.push(member);
  };
  const sitesByMember = new Map(inventory.map(({ id, site }) => [id, site]));
  if (!focus) {
    for (const member of inventory)
      add(`site:${member.site}`, member.site, member.id);
  }
  for (const path of paths) {
    const sourceSite = stationSiteKey(path);
    const knownPeer = path.destination.includes("/");
    const peerCluster = knownPeer ? path.destination.split("/")[0] : undefined;
    const fromSite = path.sourceSite || sitesByMember.get(path.source);
    const toSite = path.destinationSite || sitesByMember.get(path.destination);
    const peerSite = toSite
      ? `site:${toSite}`
      : peerCluster
        ? `cluster:${peerCluster}`
        : "peer";
    if (focus && path.source !== focus && path.destination !== focus) continue;
    const from = focus
      ? path.source
      : fromSite
        ? `site:${fromSite}`
        : sourceSite;
    const to = focus ? path.destination : peerSite;
    add(
      from,
      focus ? path.sourceNode : fromSite || path.sourceCluster,
      path.source,
      focus ? path.sourceCluster : undefined,
    );
    if (!stationMapMatches(path, filter)) continue;
    if (from === to) {
      vertices.get(from)!.localPaths++;
      continue;
    }
    add(
      to,
      focus ? path.destination.split("/").at(-1)! : toSite || peerCluster || "",
      knownPeer ? path.destination : "",
      focus ? peerCluster : undefined,
    );
    const [a, b] = [from, to].sort();
    const id = JSON.stringify([a, b]);
    let link = links.get(id);
    if (!link) {
      link = {
        id,
        from: a,
        to: b,
        paths: [],
        tone: "unknown",
        d: "",
        label: { x: 0, y: 0 },
        anchor: { x: 0, y: 0 },
      };
      links.set(id, link);
    }
    link.paths.push(path);
  }
  const cards = [...vertices.values()].sort((a, b) => a.id.localeCompare(b.id));
  const edges = [...links.values()].sort((a, b) => a.id.localeCompare(b.id));
  const layout =
    !focus && cards.length <= 6
      ? layoutSiteMap(cards, edges, vertices)
      : layoutNodeMap(cards, edges, vertices);
  for (const edge of edges) {
    edge.tone =
      (["down", "stale", "good", "unknown"] as const).find((tone) =>
        edge.paths.some((path) => stationMapTone(path) === tone),
      ) ?? "unknown";
  }
  return { cards, edges, ...layout };
}

function positionLabels(
  cards: Vertex[],
  edges: Edge[],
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
    112,
    24,
    6,
  );
  for (const edge of edges)
    edge.label = labels.positions.get(edge.id) ?? edge.anchor;
  return { width, height: Math.max(height, labels.height) };
}

function layoutSiteMap(
  cards: Vertex[],
  edges: Edge[],
  vertices: Map<string, Vertex>,
) {
  const width = 1040;
  const height = Math.max(520, (cards.length - 1) * 144 + 48);
  const main = cards.reduce<Vertex | undefined>(
    (best, card) =>
      !best || card.members.length > best.members.length ? card : best,
    undefined,
  );
  if (!main) return { width, height };
  main.x = cards.length === 1 ? (width - stationCard.width) / 2 : 58;
  main.y = (height - stationCard.height) / 2;
  const others = cards.filter((card) => card !== main);
  others.forEach((card, index) => {
    card.x = 615;
    card.y =
      ((index + 1) * height) / (others.length + 1) - stationCard.height / 2;
  });
  const mainLinks = edges.filter(
    (edge) => edge.from === main.id || edge.to === main.id,
  );
  let secondary = 0;
  for (const edge of edges) {
    const from = vertices.get(edge.from)!;
    const to = vertices.get(edge.to)!;
    if (from === main || to === main) {
      const peer = from === main ? to : from;
      const peerY = peer.y + stationCard.height / 2;
      const mainY =
        main.y +
        ((mainLinks.indexOf(edge) + 1) * stationCard.height) /
          (mainLinks.length + 1);
      const lane = 330 + mainLinks.indexOf(edge) * 30;
      edge.d = `M ${main.x + stationCard.width} ${mainY} H ${lane} V ${peerY} H ${peer.x}`;
      edge.anchor = { x: (lane + peer.x) / 2, y: peerY };
    } else {
      const aX = from.x + stationCard.width;
      const bX = to.x + stationCard.width;
      const aY = from.y + stationCard.height / 2;
      const bY = to.y + stationCard.height / 2;
      const lane = 835 + secondary++ * 17;
      edge.d = `M ${aX} ${aY} H ${lane} V ${bY} H ${bX}`;
      edge.anchor = { x: lane + 25, y: (aY + bY) / 2 };
    }
  }
  return positionLabels(cards, edges, width, height);
}

function layoutNodeMap(
  cards: Vertex[],
  edges: Edge[],
  vertices: Map<string, Vertex>,
) {
  const topCount = Math.ceil(cards.length / 2);
  const columns = Math.max(2, topCount);
  const width = columns * 232 + 32;
  const channel = 152;
  const bottom = channel + Math.max(76, Math.min(edges.length, 10) * 13 + 36);
  cards.forEach((card, index) => {
    card.top = index < topCount;
    const count = card.top ? topCount : cards.length - topCount;
    card.x =
      (width - count * 232 + 32) / 2 +
      (card.top ? index : index - topCount) * 232;
    card.y = card.top ? 34 : bottom;
  });
  const occupied = new Map<string, number>();
  const ports = new Map<string, number>();
  for (const edge of edges) {
    for (const id of [edge.from, edge.to])
      ports.set(id, (ports.get(id) ?? 0) + 1);
  }
  const port = (card: Vertex) => {
    const next = (occupied.get(card.id) ?? 0) + 1;
    occupied.set(card.id, next);
    return (
      card.x +
      20 +
      (next * (stationCard.width - 40)) / ((ports.get(card.id) ?? 0) + 1)
    );
  };
  edges.forEach((edge, index) => {
    const a = vertices.get(edge.from)!;
    const b = vertices.get(edge.to)!;
    const x1 = port(a),
      x2 = port(b);
    const y1 = a.top ? a.y + stationCard.height : a.y;
    const y2 = b.top ? b.y + stationCard.height : b.y;
    const lane = channel + 12 + (index % 10) * 13;
    edge.d = `M ${x1} ${y1} V ${lane} H ${x2} V ${y2}`;
    edge.anchor = { x: (x1 + x2) / 2, y: lane };
  });
  return positionLabels(cards, edges, width, bottom + stationCard.height + 30);
}
