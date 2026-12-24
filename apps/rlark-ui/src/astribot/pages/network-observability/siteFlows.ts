import type { StationMember } from "../../lib/stationOverview.js";
import type { StationTelemetryPath } from "../../lib/stationTelemetry.js";
import {
  pathRttMs,
  stationLinkNeedsAttention,
  stationLinkPriority,
  stationMapTone,
  stationTrafficDirections,
  type StationMapTone,
} from "./linkMetrics.js";

export type SiteFlow = {
  source: string;
  destination: string;
  rate?: number;
  rttMs?: number;
  tone?: StationMapTone;
};
export type FlowDirection = "inbound" | "outbound";
export type SiteNode = ReturnType<typeof stationSiteNetwork>[number];

/** One flow per observed direction: the probe of its own report and the rate of either end's counters. */
function siteFlows(paths: StationTelemetryPath[]): SiteFlow[] {
  const flows = new Map<string, SiteFlow>();
  const key = (source: string, destination: string) =>
    JSON.stringify([source, destination]);
  for (const path of paths) {
    const { source, destination } = path;
    flows.set(key(source, destination), {
      source,
      destination,
      tone: stationMapTone(path),
      rttMs: pathRttMs(path),
    });
  }
  for (const { source, destination, rate } of stationTrafficDirections(paths)) {
    const id = key(source, destination);
    flows.set(id, { ...flows.get(id), source, destination, rate });
  }
  return [...flows.values()];
}

/** The other end of a flow of a node: who it sends to, or who it hears from. */
export const flowPeer = ({ source, destination }: SiteFlow, direction: FlowDirection) =>
  direction === "outbound" ? destination : source;

const flowPriority = ({ tone }: SiteFlow) =>
  tone && stationLinkNeedsAttention(tone) ? stationLinkPriority(tone) : 3;

const compareFlows = (a: SiteFlow, b: SiteFlow) =>
  flowPriority(a) - flowPriority(b) ||
  (b.rate ?? -1) - (a.rate ?? -1) ||
  a.source.localeCompare(b.source) ||
  a.destination.localeCompare(b.destination);

/** Indexes the observed directions touching enrolled nodes at one site. */
export function stationSiteNetwork(
  site: string,
  inventory: StationMember[],
  paths: StationTelemetryPath[],
  scope: StationMember[],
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
  for (const flow of siteFlows(observed)) {
    const source = members.get(flow.source);
    const destination = members.get(flow.destination);
    source?.outbound.push(flow);
    source?.peers.add(flow.destination);
    destination?.inbound.push(flow);
    destination?.peers.add(flow.source);
  }
  return [...members.values()]
    .map(({ peers, ...member }) => ({
      ...member,
      localPeers: [...peers].filter((peer) => siteIDs.has(peer)).length,
      externalPeers: [...peers].filter((peer) => !siteIDs.has(peer)).length,
      outbound: member.outbound.sort(compareFlows),
      inbound: member.inbound.sort(compareFlows),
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
  direction: FlowDirection,
  query: string,
  requestedPage: number,
) {
  const term = query.trim().toLocaleLowerCase();
  const matches = flows.filter((flow) =>
    flowPeer(flow, direction).toLocaleLowerCase().includes(term),
  );
  const total = matches.length;
  const lastPage = Math.max(0, Math.ceil(total / stationSiteFlowPageSize) - 1);
  const page = Math.min(requestedPage, lastPage);
  const start = page * stationSiteFlowPageSize;
  const visible = matches.slice(start, start + stationSiteFlowPageSize);
  return { visible, total, page, lastPage, start };
}
