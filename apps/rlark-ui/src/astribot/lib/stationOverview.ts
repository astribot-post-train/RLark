import type { StationItem } from "../api.js";
import type { ClusterSummary } from "../../types.js";
import { clusterName } from "./displayName.js";
import {
  enrolledStations,
  memberID,
  type StationTelemetryPath,
} from "./stationTelemetry.js";

export type StationMember = {
  id: string;
  node: string;
  cluster: string;
  site: string;
  robot: boolean;
  hub: boolean;
  relay?: string;
};
export type StationSegment = {
  source: StationMember;
  target: StationMember;
  path?: StationTelemetryPath;
};
export type StationNodeRoute = {
  target: StationMember;
  probe?: StationTelemetryPath;
  kind: "direct" | "relay" | "partial" | "unknown";
  segments: StationSegment[];
};

export function stationClusterLabels(
  clusters: Pick<ClusterSummary, "id" | "name">[],
  members: StationMember[],
) {
  const cluster = (id: string) => clusterName(clusters, id);
  const sites = new Map<string, Set<string>>();
  for (const member of members) {
    const ids = sites.get(member.site) ?? new Set<string>();
    ids.add(member.cluster);
    sites.set(member.site, ids);
  }
  const site = (id: string) => {
    const clusters = sites.get(id);
    return clusters ? [...clusters].map(cluster).join(" / ") : cluster(id);
  };
  return { cluster, site };
}

function stationMember(station: StationItem): StationMember {
  const cluster = station.spec.clusterID!;
  const observation = station.status?.observation;
  return {
    id: memberID(station),
    node: station.metadata.name,
    cluster,
    site: station.status?.site || cluster,
    robot:
      observation?.nodeUID === station.spec.nodeUID &&
      observation.identity?.category === "Robot",
    hub: station.status?.role === "Hub",
    relay: station.status?.relay,
  };
}

export function buildStationOverview(
  stations: StationItem[],
  paths: StationTelemetryPath[],
  cluster = "",
  node = "",
) {
  const members = new Map(
    enrolledStations(stations).map(stationMember).map((member) => [member.id, member]),
  );
  const nodes = [...members.values()].sort(
    (a, b) =>
      a.site.localeCompare(b.site) ||
      a.node.localeCompare(b.node, undefined, { numeric: true }) ||
      a.id.localeCompare(b.id),
  );
  const scoped = nodes.filter(
    (member) =>
      (!cluster || member.cluster === cluster) &&
      (!node || member.node === node),
  );
  const sources = scoped.filter((member) => member.robot);
  const pathsBySource = new Map<string, Map<string, StationTelemetryPath>>();
  for (const path of paths) {
    if (!members.has(path.source) || !members.has(path.destination)) continue;
    const outbound = pathsBySource.get(path.source) ?? new Map<string, StationTelemetryPath>();
    pathsBySource.set(path.source, outbound.set(path.destination, path));
  }
  return {
    members,
    nodes,
    scoped,
    sources: sources.length ? sources : scoped,
    pathsBySource,
  };
}

type StationOverviewModel = ReturnType<typeof buildStationOverview>;

const segmentBetween = (
  data: StationOverviewModel,
  source: StationMember,
  target: StationMember,
): StationSegment => ({
  source,
  target,
  path: data.pathsBySource.get(source.id)?.get(target.id),
});

const freshPeer = ({ path }: StationSegment) =>
  Boolean(path?.wireguardPeer && !path.stale);

// The ways to a target through a relay of either end, with how many of their two segments are fresh peers.
function relayCandidates(
  data: StationOverviewModel,
  source: StationMember,
  target: StationMember,
) {
  const candidates = [];
  for (const relayID of new Set([source.relay, target.relay])) {
    const relay = relayID && data.members.get(relayID);
    if (!relay || relay.id === source.id || relay.id === target.id) continue;
    const toRelay = segmentBetween(data, source, relay);
    const segments = [toRelay, segmentBetween(data, relay, target)];
    const fresh = segments.filter(freshPeer).length;
    // A target's relay is a candidate only when the source reports that peer.
    const reachable = relayID === source.relay || freshPeer(toRelay);
    if (fresh && reachable) candidates.push({ segments, fresh });
  }
  return candidates;
}

function routeTo(
  data: StationOverviewModel,
  source: StationMember,
  target: StationMember,
): Pick<StationNodeRoute, "kind" | "segments"> {
  const direct = segmentBetween(data, source, target);
  if (freshPeer(direct)) return { kind: "direct", segments: [direct] };
  const candidates = relayCandidates(data, source, target);
  // Conflicting relay candidates cannot identify a unique path.
  const complete = candidates.filter(({ fresh }) => fresh === 2);
  if (complete.length === 1) return { kind: "relay", segments: complete[0].segments };
  if (candidates.length === 1) return { kind: "partial", segments: candidates[0].segments };
  return { kind: "unknown", segments: direct.path?.wireguardPeer ? [direct] : [] };
}

export function stationNodeRoutes(
  data: StationOverviewModel,
  source: StationMember,
): StationNodeRoute[] {
  return data.nodes
    .filter((target) => target.id !== source.id)
    .map((target) => {
      const { path } = segmentBetween(data, source, target);
      const probe = path?.connected !== undefined ? path : undefined;
      return { target, probe, ...routeTo(data, source, target) };
    });
}
