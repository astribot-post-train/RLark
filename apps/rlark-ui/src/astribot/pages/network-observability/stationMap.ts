import {
  stationLinkRates,
  type StationTelemetryPath,
} from "../../lib/stationTelemetry.js";
import type { StationMember } from "../../lib/stationOverview.js";
import { stationTrendWindowMs } from "../../lib/stationTrends.js";
import { layoutTopologyLabels } from "../../../utils/networkObservability.js";

export type StationMapFilter = "all" | "same" | "cross" | "alerts";
export type StationMapTone = "good" | "down" | "partial" | "stale" | "unknown";

export const stationLinkStatuses = {
  down: ["全部探测失败", "All probes failed"],
  partial: ["部分探测失败", "Some probes failed"],
  good: ["可达", "Reachable"],
  stale: ["上报过期", "Stale report"],
  unknown: ["无探测结果", "No probe result"],
} as const satisfies Record<StationMapTone, readonly [string, string]>;

export function stationLinkPriority(tone: StationMapTone): number {
  return { down: 0, partial: 1, stale: 2, unknown: 3, good: 4 }[tone];
}

export function stationLinkNeedsAttention(tone: StationMapTone): boolean {
  return tone === "down" || tone === "partial" || tone === "stale";
}

export function stationMapTone(
  path: StationTelemetryPath,
): Exclude<StationMapTone, "partial"> {
  if (path.stale) return "stale";
  if (path.connected === false) return "down";
  if (path.connected === true) return "good";
  return "unknown";
}

export function stationLinkTone(paths: StationTelemetryPath[]): StationMapTone {
  const observations = paths.map(stationMapTone);
  if (observations.includes("down")) {
    return observations.every((tone) => tone === "down") ? "down" : "partial";
  }
  if (observations.includes("stale")) return "stale";
  return observations.includes("good") ? "good" : "unknown";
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
export const stationLinkLabel = { width: 224, height: 56 };

// A peer's transmit counter and its opposite report's receive counter cover the
// same direction. Use the sender when available and the receiver as a fallback.
function stationTrafficDirections(paths: StationTelemetryPath[]) {
  const directions = new Map<
    string,
    { source: string; destination: string; sent?: number; received?: number }
  >();
  const direction = (source: string, destination: string) => {
    const key = JSON.stringify([source, destination]);
    const value = directions.get(key) ?? { source, destination };
    directions.set(key, value);
    return value;
  };
  for (const path of paths) {
    const { upload, download } = stationLinkRates(path);
    if (upload !== undefined)
      direction(path.source, path.destination).sent = upload;
    if (download !== undefined)
      direction(path.destination, path.source).received = download;
  }
  return [...directions.values()].map(
    ({ source, destination, sent, received }) => ({
      source,
      destination,
      rate: sent ?? received ?? 0,
    }),
  );
}

export function stationLinkMetrics(
  paths: StationTelemetryPath[],
  reference: string,
  sites = new Map<string, string>(),
) {
  const directions = stationTrafficDirections(paths);
  const endpointSites = new Map<string, string>();
  let maxRttMs: number | undefined;
  for (const path of paths) {
    if (!path.stale && path.connected && path.responseUs !== undefined) {
      maxRttMs = Math.max(maxRttMs ?? 0, path.responseUs / 1000);
    }
    const { from, to } = stationLinkEndpoints(path, sites);
    endpointSites.set(path.source, from);
    endpointSites.set(path.destination, to);
  }
  let outbound: number | undefined;
  let inbound: number | undefined;
  for (const { source, rate } of directions) {
    if (endpointSites.get(source) === reference)
      outbound = (outbound ?? 0) + rate;
    else inbound = (inbound ?? 0) + rate;
  }

  const traffic = directions.length
    ? directions.reduce((sum, sample) => sum + sample.rate, 0)
    : undefined;
  return { traffic, outbound, inbound, maxRttMs };
}

export function stationDisplayDirection<
  T extends { outbound?: number; inbound?: number },
>(values: T, reverse: boolean): T {
  return reverse
    ? { ...values, inbound: values.outbound, outbound: values.inbound }
    : values;
}
export function stationSiteKey(path: StationTelemetryPath): string {
  return path.sourceSite
    ? `site:${path.sourceSite}`
    : `cluster:${path.sourceCluster}`;
}

function stationLinkEndpoints(
  path: StationTelemetryPath,
  sites: Map<string, string>,
) {
  const fromSite = path.sourceSite || sites.get(path.source);
  const toSite = path.destinationSite || sites.get(path.destination);
  const peerCluster = path.destination.includes("/")
    ? path.destination.split("/")[0]
    : undefined;
  return {
    from: fromSite ? `site:${fromSite}` : stationSiteKey(path),
    to: toSite
      ? `site:${toSite}`
      : peerCluster
        ? `cluster:${peerCluster}`
        : "peer",
    fromSite,
    toSite,
    peerCluster,
  };
}

export function stationLinkDistribution(
  edge: Pick<Edge, "from" | "to" | "paths">,
  inventory: StationMember[],
) {
  const sites = new Map(inventory.map(({ id, site }) => [id, site]));
  const members = new Map<
    string,
    {
      id: string;
      name: string;
      site: string;
      outbound?: number;
      inbound?: number;
    }
  >();
  for (const member of inventory) {
    const site = `site:${member.site}`;
    if (site === edge.from || site === edge.to)
      members.set(member.id, { id: member.id, name: member.node, site });
  }
  for (const path of edge.paths) {
    const { from, to } = stationLinkEndpoints(path, sites);
    if (!members.has(path.source))
      members.set(path.source, {
        id: path.source,
        name: path.sourceNode,
        site: from,
      });
    if (!members.has(path.destination))
      members.set(path.destination, {
        id: path.destination,
        name: path.destination.split("/").at(-1) ?? path.destination,
        site: to,
      });
  }
  for (const { source, destination, rate } of stationTrafficDirections(
    edge.paths,
  )) {
    const from = members.get(source)!;
    const to = members.get(destination)!;
    from.outbound = (from.outbound ?? 0) + rate;
    to.inbound = (to.inbound ?? 0) + rate;
  }
  return [edge.from, edge.to].map((site) => ({
    site,
    nodes: [...members.values()]
      .filter((member) => member.site === site)
      .sort((a, b) => {
        const weight = (node: typeof a) =>
          node.outbound === undefined && node.inbound === undefined
            ? -1
            : (node.outbound ?? 0) + (node.inbound ?? 0);
        return (
          weight(b) - weight(a) ||
          a.id.localeCompare(b.id, undefined, { numeric: true })
        );
      }),
  }));
}

type SiteFlow = {
  source: string;
  destination: string;
  rate?: number;
  rttMs?: number;
  tone?: StationMapTone;
};

/** Indexes the observed directions touching enrolled nodes at one site. */
export function stationSiteNetwork(
  site: string,
  inventory: StationMember[],
  paths: StationTelemetryPath[],
  scope = inventory,
) {
  const relays = new Set(inventory.map(({ relay }) => relay));
  const siteIDs = new Set(
    inventory.filter((member) => member.site === site).map(({ id }) => id),
  );
  const members = new Map(
    scope
      .filter((member) => member.site === site)
      .map((member) => [
        member.id,
        {
          ...member,
          isRelay: member.hub || relays.has(member.id),
          outbound: [] as SiteFlow[],
          inbound: [] as SiteFlow[],
          peers: new Set<string>(),
        },
      ]),
  );
  const observed = paths.filter(
    ({ source, destination }) => members.has(source) || members.has(destination),
  );
  const directions = new Map<string, SiteFlow>();
  for (const path of observed) {
    const { source, destination, responseUs } = path;
    directions.set(JSON.stringify([source, destination]), {
      source,
      destination,
      tone: stationMapTone(path),
      rttMs:
        !path.stale && path.connected && responseUs !== undefined
          ? responseUs / 1000
          : undefined,
    });
  }
  for (const { source, destination, rate } of stationTrafficDirections(
    observed,
  )) {
    const key = JSON.stringify([source, destination]);
    directions.set(key, { ...directions.get(key), source, destination, rate });
  }
  for (const flow of directions.values()) {
    const source = members.get(flow.source);
    const destination = members.get(flow.destination);
    source?.outbound.push(flow);
    source?.peers.add(flow.destination);
    destination?.inbound.push(flow);
    destination?.peers.add(flow.source);
  }

  const priority = ({ tone }: SiteFlow) =>
    tone && stationLinkNeedsAttention(tone) ? stationLinkPriority(tone) : 3;
  const compare = (a: SiteFlow, b: SiteFlow) =>
    priority(a) - priority(b) ||
    (b.rate ?? -1) - (a.rate ?? -1) ||
    a.source.localeCompare(b.source) ||
    a.destination.localeCompare(b.destination);
  return [...members.values()]
    .map(({ peers, ...member }) => ({
      ...member,
      localPeers: [...peers].filter((peer) => siteIDs.has(peer)).length,
      externalPeers: [...peers].filter((peer) => !siteIDs.has(peer)).length,
      outbound: member.outbound.sort(compare),
      inbound: member.inbound.sort(compare),
    }))
    .sort(
      (a, b) =>
        Number(b.isRelay) - Number(a.isRelay) ||
        a.node.localeCompare(b.node, undefined, { numeric: true }) ||
        a.id.localeCompare(b.id),
    );
}

export const stationSiteFlowPageSize = 6;

/** Returns the visible connections for one direction with its page bounds. */
export function stationSiteFlowPage(
  flows: SiteFlow[],
  direction: "inbound" | "outbound",
  query: string,
  requestedPage: number,
) {
  const term = query.trim().toLocaleLowerCase();
  const matches = flows.filter(({ source, destination }) => {
    const peer = direction === "outbound" ? destination : source;
    return peer.toLocaleLowerCase().includes(term);
  });
  const total = matches.length;
  const lastPage = Math.max(0, Math.ceil(total / stationSiteFlowPageSize) - 1);
  const page = Math.min(requestedPage, lastPage);
  const start = page * stationSiteFlowPageSize;
  const visible = matches.slice(start, start + stationSiteFlowPageSize);
  return { visible, total, page, lastPage, start };
}

export type StationLinkPoint = ReturnType<typeof stationLinkMetrics> & {
  time: number;
};

export function stationLinkTrendMetrics(samples: StationLinkPoint[]) {
  return (["outbound", "inbound", "maxRttMs"] as const).filter(
    (key) => samples.filter((point) => point[key] !== undefined).length >= 2,
  );
}

export function stationLinkPlotStart(
  samples: StationLinkPoint[],
  now: number,
): number {
  return Math.max(
    now - stationTrendWindowMs,
    Math.min(now - 60_000, samples[0]?.time ?? now),
  );
}
type StationLinkHistoryEntry = {
  reports: string;
  points: StationLinkPoint[];
  trafficPendingSince?: number;
};
export type StationLinkHistory = ReadonlyMap<string, StationLinkHistoryEntry>;

export function stationLinkTrafficPending(
  link: StationLinkHistoryEntry | undefined,
  now: number,
): boolean {
  return (
    link?.trafficPendingSince !== undefined &&
    now - link.trafficPendingSince < 90_000
  );
}

export function recordStationLinkHistory(
  previous: StationLinkHistory | undefined,
  paths: StationTelemetryPath[],
  inventory: StationMember[],
  now: number,
): StationLinkHistory {
  const cutoff = now - stationTrendWindowMs;
  const sites = new Map(inventory.map(({ id, site }) => [id, site]));
  const groups = new Map<
    string,
    { reference: string; paths: StationTelemetryPath[] }
  >();
  for (const path of paths) {
    const { from, to } = stationLinkEndpoints(path, sites);
    if (from === to) continue;
    const endpoints = [from, to].sort();
    const id = JSON.stringify(endpoints);
    const group = groups.get(id) ?? { reference: endpoints[0], paths: [] };
    group.paths.push(path);
    groups.set(id, group);
  }
  const history = new Map<string, StationLinkHistoryEntry>();
  for (const id of new Set([...(previous?.keys() ?? []), ...groups.keys()])) {
    const last = previous?.get(id);
    const points = last?.points.filter(({ time }) => time >= cutoff) ?? [];
    const group = groups.get(id);
    if (group) {
      const reports = JSON.stringify(
        group.paths
          .map((path) =>
            JSON.stringify([
              path.source,
              path.destination,
              path.counterIdentity,
              path.observedAt,
              path.stale,
            ]),
          )
          .sort(),
      );
      const metrics = stationLinkMetrics(group.paths, group.reference, sites);
      if (!points.length || reports !== last?.reports) {
        points.push({ time: now, ...metrics });
      }
      const hasFreshCounters = group.paths.some(
        (path) =>
          path.wireguardPeer &&
          !path.stale &&
          (path.sentBytes !== undefined || path.receivedBytes !== undefined),
      );
      const trafficPendingSince =
        metrics.traffic === undefined && hasFreshCounters
          ? (last?.trafficPendingSince ?? now)
          : undefined;
      history.set(id, { reports, points, trafficPendingSince });
    } else if (last && points.length) {
      const lastPoint = points.at(-1);
      if (
        lastPoint?.traffic !== undefined ||
        lastPoint?.maxRttMs !== undefined
      ) {
        points.push({
          time: now,
          traffic: undefined,
          outbound: undefined,
          inbound: undefined,
          maxRttMs: undefined,
        });
      }
      history.set(id, { reports: last.reports, points });
    }
  }
  return history;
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
    if (focus && path.source !== focus && path.destination !== focus) continue;
    const {
      from: sourceSite,
      to: peerSite,
      fromSite,
      toSite,
      peerCluster,
    } = stationLinkEndpoints(path, sitesByMember);
    const from = focus ? path.source : sourceSite;
    const to = focus ? path.destination : peerSite;
    add(
      from,
      focus ? path.sourceNode : fromSite || path.sourceCluster,
      path.source,
      focus ? path.sourceCluster : undefined,
    );
    if (filter !== "alerts" && !stationMapMatches(path, filter)) continue;
    if (from === to) {
      if (stationMapMatches(path, filter)) vertices.get(from)!.localPaths++;
      continue;
    }
    add(
      to,
      focus ? path.destination.split("/").at(-1)! : toSite || peerCluster || "",
      peerCluster !== undefined ? path.destination : "",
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
  const edges = [...links.values()]
    .filter((edge) => {
      edge.tone = stationLinkTone(edge.paths);
      return filter !== "alerts" || stationLinkNeedsAttention(edge.tone);
    })
    .sort((a, b) => a.id.localeCompare(b.id));
  const layout =
    !focus && cards.length <= 6
      ? layoutSiteMap(cards, edges, vertices)
      : layoutNodeMap(cards, edges, vertices);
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
    stationLinkLabel.width,
    stationLinkLabel.height,
    8,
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
