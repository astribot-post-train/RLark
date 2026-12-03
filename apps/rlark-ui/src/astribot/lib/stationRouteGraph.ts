import type {
  StationMember,
  StationNodeRoute,
  StationSegment,
} from "./stationOverview.js";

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

export function stationGraphLink(segment: StationSegment, paused: boolean) {
  const { path } = segment;
  const tone = path?.stale
    ? "stale"
    : !path?.wireguardPeer
      ? "unknown"
      : path.connected === false
        ? "failed"
        : "peer";
  const seconds =
    path?.wireguardPeer && !path.stale ? path.sampleSeconds : undefined;
  const upload =
    seconds && seconds > 0 && path?.sentDelta !== undefined
      ? path.sentDelta / seconds
      : undefined;
  const download =
    seconds && seconds > 0 && path?.receivedDelta !== undefined
      ? path.receivedDelta / seconds
      : undefined;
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
