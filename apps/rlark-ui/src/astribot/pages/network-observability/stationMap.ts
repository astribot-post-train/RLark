import type { KeyboardEvent } from "react";
import type { StationMember } from "../../lib/stationOverview.js";
import {
  formatByteCount,
  stationLinkRates,
  type StationTelemetryPath,
} from "../../lib/stationTelemetry.js";
import { layoutStationMap } from "./stationMapLayout.js";

export type StationMapTone = "good" | "down" | "partial" | "stale" | "unknown";

/** A text in Chinese and in English, spread into bilingual(zh). */
export type LabelPair = readonly [zh: string, en: string];

export const probeFailedLabel: LabelPair = ["探测失败", "Probe failed"];

export const stationLinkStatuses: Record<StationMapTone, LabelPair> = {
  down: ["全部探测失败", "All probes failed"],
  partial: ["部分探测失败", "Some probes failed"],
  good: ["可达", "Reachable"],
  stale: ["上报过期", "Stale report"],
  unknown: ["无探测结果", "No probe result"],
};

export const linkWords: Record<
  "outbound" | "inbound" | "noSample" | "lossNotMeasured",
  LabelPair
> = {
  outbound: ["出站", "Outbound"],
  inbound: ["入站", "Inbound"],
  noSample: ["无样本", "No sample"],
  lossNotMeasured: ["未采集", "Not measured"],
};

export function onActivateKey<T extends Element>(
  action: (event: KeyboardEvent<T>) => void,
) {
  return (event: KeyboardEvent<T>) => {
    if (event.key === "Enter" || event.key === " ") {
      event.preventDefault();
      action(event);
    }
  };
}

export const formatByteRate = (value: number | undefined, zh: boolean) =>
  formatByteCount(value, zh, "/s", 1);

export const formatRttMs = (ms: number | undefined, zh: boolean) =>
  ms === undefined
    ? "—"
    : `${ms.toLocaleString(zh ? "zh-CN" : "en", { maximumFractionDigits: 2 })} ms`;

/** The node of a "cluster/node" station ID. */
export const stationNodeName = (id: string) => id.split("/").at(-1)!;

export function pathRttMs(path: StationTelemetryPath): number | undefined {
  return !path.stale && path.connected && path.responseUs !== undefined
    ? path.responseUs / 1000
    : undefined;
}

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

export type StationMapVertex = {
  id: string;
  members: string[];
  localPaths: number;
  x: number;
  y: number;
  top: boolean;
};
export type StationMapEdge = {
  id: string;
  from: string;
  to: string;
  paths: StationTelemetryPath[];
  tone: StationMapTone;
  d: string;
  label: { x: number; y: number };
  anchor: { x: number; y: number };
};
// A peer's transmit counter and its opposite report's receive counter cover the
// same direction. Use the sender when available and the receiver as a fallback.
export function stationTrafficDirections(paths: StationTelemetryPath[]) {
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

// Both ends of a path on the map are enrolled stations, and an enrolled station always has a site.
export function stationPathLink(path: StationTelemetryPath) {
  const [from, to] = [path.sourceSite!, path.destinationSite!].sort();
  return { id: JSON.stringify([from, to]), from, to };
}

export function stationLinkMetrics(
  paths: StationTelemetryPath[],
  reference: string,
) {
  const directions = stationTrafficDirections(paths);
  const endpointSites = new Map<string, string>();
  let maxRttMs: number | undefined;
  for (const path of paths) {
    const rttMs = pathRttMs(path);
    if (rttMs !== undefined) maxRttMs = Math.max(maxRttMs ?? 0, rttMs);
    endpointSites.set(path.source, path.sourceSite!);
    endpointSites.set(path.destination, path.destinationSite!);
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

type NodeTraffic = {
  id: string;
  name: string;
  site: string;
  outbound?: number;
  inbound?: number;
};

const trafficWeight = ({ outbound, inbound }: NodeTraffic) =>
  outbound === undefined && inbound === undefined
    ? -1
    : (outbound ?? 0) + (inbound ?? 0);

/** The traffic of every node at either end of a link, busiest first. */
export function stationLinkDistribution(
  edge: Pick<StationMapEdge, "from" | "to" | "paths">,
  inventory: StationMember[],
) {
  const members = new Map<string, NodeTraffic>();
  const add = (id: string, name: string, site: string) => {
    if (!members.has(id)) members.set(id, { id, name, site });
  };
  for (const { id, node, site } of inventory) {
    if (site === edge.from || site === edge.to) add(id, node, site);
  }
  // The inventory is scoped by the page's filter; a path may lead to a node outside it.
  for (const path of edge.paths) {
    add(path.source, path.sourceNode, path.sourceSite!);
    add(path.destination, stationNodeName(path.destination), path.destinationSite!);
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
      .sort(
        (a, b) =>
          trafficWeight(b) - trafficWeight(a) ||
          a.id.localeCompare(b.id, undefined, { numeric: true }),
      ),
  }));
}

function mapSites(paths: StationTelemetryPath[], inventory: StationMember[]) {
  const sites = new Map<string, { members: Set<string>; localPaths: number }>();
  const add = (site: string, member: string) => {
    const entry = sites.get(site) ?? { members: new Set(), localPaths: 0 };
    entry.members.add(member);
    sites.set(site, entry);
  };
  for (const { site, id } of inventory) add(site, id);
  for (const path of paths) {
    const site = path.sourceSite!;
    add(site, path.source);
    if (site === path.destinationSite) sites.get(site)!.localPaths++;
    else add(path.destinationSite!, path.destination);
  }
  return sites;
}

export function buildStationMap(
  paths: StationTelemetryPath[],
  inventory: StationMember[] = [],
) {
  const cards = [...mapSites(paths, inventory)]
    .map(([id, { members, localPaths }]): StationMapVertex => ({
      id,
      members: [...members],
      localPaths,
      x: 0,
      y: 0,
      top: false,
    }))
    .sort((a, b) => a.id.localeCompare(b.id));
  const links = new Map<string, StationMapEdge>();
  for (const path of paths) {
    if (path.sourceSite === path.destinationSite) continue;
    const link = stationPathLink(path);
    const edge = links.get(link.id) ?? {
      ...link,
      paths: [],
      tone: "unknown",
      d: "",
      label: { x: 0, y: 0 },
      anchor: { x: 0, y: 0 },
    };
    edge.paths.push(path);
    links.set(link.id, edge);
  }
  const edges = [...links.values()]
    .map((edge) => ({ ...edge, tone: stationLinkTone(edge.paths) }))
    .sort((a, b) => a.id.localeCompare(b.id));
  return { cards, edges, ...layoutStationMap(cards, edges) };
}

/** A link as every view names and reads it: from its left site, or the upper one of a vertical link. */
export type StationLinkRow = ReturnType<typeof stationLinkMetrics> & {
  edge: StationMapEdge;
  reversed: boolean;
  sites: [string, string];
  label: string;
};

export function stationLinkRows(
  { cards, edges }: Pick<ReturnType<typeof buildStationMap>, "cards" | "edges">,
  siteLabel: (site: string) => string,
): StationLinkRow[] {
  const positions = new Map(cards.map((card) => [card.id, card]));
  return edges.map((edge) => {
    const from = positions.get(edge.from)!;
    const to = positions.get(edge.to)!;
    const reversed = from.x > to.x || (from.x === to.x && from.y > to.y);
    const [first, second] = reversed ? [edge.to, edge.from] : [edge.from, edge.to];
    const sites: [string, string] = [siteLabel(first), siteLabel(second)];
    const metrics = stationLinkMetrics(edge.paths, edge.from);
    return {
      ...stationDisplayDirection(metrics, reversed),
      edge,
      reversed,
      sites,
      label: sites.join(" ↔ "),
    };
  });
}

/** The slowest links first, and among equals the busiest. */
export function rankStationLinks(links: StationLinkRow[]): StationLinkRow[] {
  return [...links].sort(
    (a, b) =>
      (b.maxRttMs ?? -1) - (a.maxRttMs ?? -1) ||
      (b.traffic ?? -1) - (a.traffic ?? -1),
  );
}
