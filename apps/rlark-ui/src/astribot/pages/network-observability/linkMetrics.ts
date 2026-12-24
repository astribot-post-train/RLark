import type { StationMember } from "../../lib/stationOverview.js";
import { stationDirectionKey, stationLinkRates, type StationTelemetryPath } from "../../lib/stationTelemetry.js";

export type StationMapTone = "good" | "down" | "partial" | "stale" | "unknown";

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

// A peer's transmit counter and its opposite report's receive counter cover the same direction: the sender's is taken
// over the receiver's, which stands where the sender has none.
export function stationTrafficDirections(paths: StationTelemetryPath[]) {
  const directions = new Map<string, { source: string; destination: string; rate: number }>();
  const setRate = (source: string, destination: string, rate?: number) => {
    if (rate === undefined) return;
    const direction = { source, destination, rate };
    directions.set(stationDirectionKey(direction), direction);
  };
  const rates = paths.map((path) => ({ ...path, ...stationLinkRates(path) }));
  for (const { source, destination, download } of rates) setRate(destination, source, download);
  for (const { source, destination, upload } of rates) setRate(source, destination, upload);
  return [...directions.values()];
}

export type LinkPaths = { id: string; from: string; to: string; paths: StationTelemetryPath[] };

/** The paths between two sites, by link. Both ends of such a path are enrolled stations, which always have a site. */
export function groupPathsByLink(paths: StationTelemetryPath[]) {
  const links = new Map<string, LinkPaths>();
  for (const path of paths) {
    if (path.sourceSite === path.destinationSite) continue;
    const [from, to] = [path.sourceSite!, path.destinationSite!].sort();
    const id = JSON.stringify([from, to]);
    const link = links.get(id) ?? { id, from, to, paths: [] };
    link.paths.push(path);
    links.set(id, link);
  }
  return links;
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
  edge: Omit<LinkPaths, "id">,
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
