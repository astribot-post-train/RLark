import type { StationSegment } from "./stationOverview.js";
import { stationLinkRates } from "./stationTelemetry.js";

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
