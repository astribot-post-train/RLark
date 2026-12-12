import type { StationItem } from "../api.js";
import type { ClusterSummary } from "../../types.js";
import {
  enrolledStations,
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
  const names = new Map(clusters.map(({ id, name }) => [id, name]));
  const cluster = (id: string) => names.get(id) || id;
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

export function buildStationOverview(
  stations: StationItem[],
  paths: StationTelemetryPath[],
  cluster = "",
  node = "",
) {
  const members = new Map<string, StationMember>();
  for (const station of enrolledStations(stations)) {
    const cluster = station.spec.clusterID!;
    const node = station.metadata.name;
    const id = `${cluster}/${node}`;
    const observation = station.status?.observation;
    members.set(id, {
      id,
      node,
      cluster,
      site: station.status?.site || cluster,
      robot:
        observation?.nodeUID === station.spec.nodeUID &&
        observation.identity?.category === "Robot",
      hub: station.status?.role === "Hub",
      relay: station.status?.relay,
    });
  }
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
    let outbound = pathsBySource.get(path.source);
    if (!outbound) pathsBySource.set(path.source, (outbound = new Map()));
    outbound.set(path.destination, path);
  }
  return {
    members,
    nodes,
    scoped,
    sources: sources.length ? sources : scoped,
    pathsBySource,
  };
}

export function stationNodeRoutes(
  data: ReturnType<typeof buildStationOverview>,
  source: StationMember,
): StationNodeRoute[] {
  const edge = (from: StationMember, to: StationMember): StationSegment => ({
    source: from,
    target: to,
    path: data.pathsBySource.get(from.id)?.get(to.id),
  });
  const freshPeer = ({ path }: StationSegment) =>
    Boolean(path?.wireguardPeer && !path.stale);
  return data.nodes
    .filter((target) => target.id !== source.id)
    .map((target) => {
      const direct = edge(source, target);
      const probe =
        direct.path?.connected !== undefined ? direct.path : undefined;
      if (freshPeer(direct))
        return { target, probe, kind: "direct", segments: [direct] };

      const candidates = [];
      for (const relayID of new Set([source.relay, target.relay])) {
        const relay = relayID && data.members.get(relayID);
        if (!relay || relay.id === source.id || relay.id === target.id)
          continue;
        const segments = [edge(source, relay), edge(relay, target)];
        const count = segments.filter(freshPeer).length;
        // A target's relay is a candidate only when the source reports that peer.
        if (count && (relayID === source.relay || freshPeer(segments[0])))
          candidates.push({ segments, count });
      }
      // Conflicting relay candidates cannot identify a unique path.
      const complete = candidates.filter(({ count }) => count === 2);
      if (complete.length === 1)
        return { target, probe, kind: "relay", segments: complete[0].segments };
      if (candidates.length === 1)
        return {
          target,
          probe,
          kind: "partial",
          segments: candidates[0].segments,
        };
      return {
        target,
        probe,
        kind: "unknown",
        segments: direct.path?.wireguardPeer ? [direct] : [],
      };
    });
}
