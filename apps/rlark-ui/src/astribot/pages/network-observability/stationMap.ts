import type { StationMember } from "../../lib/stationOverview.js";
import { formatByteCount } from "../../lib/format.js";
import type { StationTelemetryPath } from "../../lib/stationTelemetry.js";
import {
  groupPathsByLink,
  stationDisplayDirection,
  stationLinkMetrics,
  stationLinkTone,
} from "./linkMetrics.js";
import { layoutStationMap, type StationMapEdge } from "./stationMapLayout.js";

/** The node path the map opens in the other view: a pair of nodes, or the first one that fits. */
export type StationNodeSelection = {
  source?: string;
  reverse?: boolean;
  target?: string;
  site?: string;
};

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

const byID = (a: { id: string }, b: { id: string }) => a.id.localeCompare(b.id);

export function buildStationMap(paths: StationTelemetryPath[], inventory: StationMember[]) {
  const sites = [...mapSites(paths, inventory)]
    .map(([id, { members, localPaths }]) => ({ id, members: [...members], localPaths }))
    .sort(byID);
  const links = [...groupPathsByLink(paths).values()]
    .map((link) => ({ ...link, tone: stationLinkTone(link.paths) }))
    .sort(byID);
  return layoutStationMap(sites, links);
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
