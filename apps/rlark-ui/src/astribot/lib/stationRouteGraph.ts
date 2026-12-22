import type {
  StationMember,
  StationNodeRoute,
  StationSegment,
} from "./stationOverview.js";
import { stationLinkRates } from "./stationTelemetry.js";

export function buildStationRouteGraph(routes: StationNodeRoute[]) {
  const edges = new Map<
    string,
    { segment: StationSegment; destinations: Set<string> }
  >();
  const relays = new Map<string, StationMember>();
  for (const route of routes) {
    if (route.segments.length === 2) {
      const relay = route.segments[0].target;
      relays.set(relay.id, relay);
    }
    for (const segment of route.segments) {
      const key = JSON.stringify([segment.source.id, segment.target.id]);
      const edge = edges.get(key) ?? {
        segment,
        destinations: new Set<string>(),
      };
      edge.destinations.add(route.target.id);
      edges.set(key, edge);
    }
  }
  return { edges, relays: [...relays.values()] };
}

function linkTone(path: StationSegment["path"]) {
  if (path?.stale) return "stale";
  if (!path?.wireguardPeer) return "unknown";
  return path.connected === false ? "failed" : "peer";
}

export function stationGraphLink(segment: StationSegment, paused: boolean) {
  const { path } = segment;
  const tone = linkTone(path);
  const { upload, download } = path ? stationLinkRates(path) : {};
  const responseUs =
    tone === "peer" && path?.connected === true ? path.responseUs : undefined;
  return {
    tone,
    upload,
    download,
    responseUs,
    movingOut: !paused && (upload ?? 0) > 0,
    movingIn: !paused && (download ?? 0) > 0,
  };
}
