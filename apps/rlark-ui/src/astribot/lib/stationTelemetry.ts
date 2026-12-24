import type { StationItem } from "../api.js";

type StationObservation = NonNullable<NonNullable<StationItem["status"]>["observation"]>;

export type StationTelemetryPath = {
  source: string;
  sourceCluster: string;
  sourceNode: string;
  sourceSite?: string;
  destination: string;
  destinationSite?: string;
  counterIdentity: string;
  scope: "same" | "cross" | "unknown";
  observedAt: string;
  stale: boolean;
  wireguardPeer?: true;
  latestHandshake?: string;
  connected?: boolean;
  responseUs?: number;
  connectMs?: number;
  receivedBytes?: number;
  sentBytes?: number;
  receivedDelta?: number;
  sentDelta?: number;
  sampleSeconds?: number;
};

/** The key of the direction from one node to another. */
export const stationDirectionKey = ({ source, destination }: Pick<StationTelemetryPath, "source" | "destination">) =>
  JSON.stringify([source, destination]);

export const stationTelemetryFreshnessMs = 120_000;

export function stationLinkRates(path: StationTelemetryPath) {
  const seconds =
    path.wireguardPeer && !path.stale ? path.sampleSeconds : undefined;
  const rate = (delta?: number) =>
    seconds && seconds > 0 && delta !== undefined ? delta / seconds : undefined;
  return { upload: rate(path.sentDelta), download: rate(path.receivedDelta) };
}

export function enrolledStations(stations: StationItem[]) {
  return stations.filter(
    (station) =>
      station.spec.clusterID &&
      !station.spec.retired &&
      station.status?.phase === "Enrolled" &&
      station.status.node?.state !== "Conflict" &&
      station.status.node?.state !== "Retired",
  );
}

const memberID = (station: StationItem) =>
  `${station.spec.clusterID}/${station.metadata.name}`;

function siteScope(from?: string, to?: string): StationTelemetryPath["scope"] {
  if (!from || !to) return "unknown";
  return from === to ? "same" : "cross";
}

function isStale(observedAt: string, now: number) {
  const age = now - Date.parse(observedAt);
  return !(age >= 0 && age <= stationTelemetryFreshnessMs);
}

// The enrolled stations by their tunnel address; null for an address two of them claim.
function stationsByAddress(stations: StationItem[]) {
  const byAddress = new Map<string, StationItem | null>();
  for (const station of stations) {
    const address = station.status?.tunnelAddress?.split("/")[0];
    if (address) byAddress.set(address, byAddress.has(address) ? null : station);
  }
  return byAddress;
}

function unmeasuredPath(
  station: StationItem,
  observation: StationObservation,
  destination: string,
  peer: StationItem | undefined,
  stale: boolean,
): StationTelemetryPath {
  const sourceSite = station.status?.site;
  const destinationSite = peer?.status?.site;
  return {
    source: memberID(station),
    sourceCluster: station.spec.clusterID!,
    sourceNode: station.metadata.name,
    sourceSite,
    destination,
    destinationSite,
    scope: siteScope(sourceSite, destinationSite),
    observedAt: observation.reportedAt!,
    stale,
    counterIdentity: JSON.stringify([
      station.spec.nodeUID,
      observation.bootTime,
      observation.wireguard?.interface,
      observation.wireguard?.publicKey,
      peer?.spec.nodeUID,
      peer?.spec.publicKey,
    ]),
  };
}

export function stationTelemetryPaths(
  stations: StationItem[],
  now: number,
): StationTelemetryPath[] {
  const current = enrolledStations(stations);
  const byMember = new Map(current.map((station) => [memberID(station), station]));
  const byAddress = stationsByAddress(current);
  return current.flatMap((station) => {
    const observation = station.status?.observation;
    if (!observation?.reportedAt || observation.nodeUID !== station.spec.nodeUID) return [];
    const stale = isStale(observation.reportedAt, now);
    const paths = new Map<string, StationTelemetryPath>();
    const pathTo = (destination: string) => {
      const path =
        paths.get(destination) ??
        unmeasuredPath(station, observation, destination, byMember.get(destination), stale);
      paths.set(destination, path);
      return path;
    };
    for (const peer of observation.wireguard?.peers ?? []) {
      const path = pathTo(peer.name);
      path.wireguardPeer = true;
      path.latestHandshake = peer.latestHandshake;
      path.receivedBytes = peer.receivedBytes;
      path.sentBytes = peer.sentBytes;
    }
    for (const probe of observation.probes ?? []) {
      const target = byAddress.get(probe.target);
      const path = pathTo(target ? memberID(target) : probe.target);
      path.connected = probe.ok;
      if (probe.ok) {
        path.responseUs = probe.responseUs;
        path.connectMs = probe.rttMs;
      }
    }
    return [...paths.values()];
  });
}

const counterDelta = (current?: number, previous?: number) =>
  current === undefined || previous === undefined ? undefined : current - previous;

export function stationTelemetrySample(
  previous: StationTelemetryPath[],
  current: StationTelemetryPath[],
): StationTelemetryPath[] {
  const key = (row: StationTelemetryPath) =>
    JSON.stringify([row.source, row.destination, row.counterIdentity]);
  const byPath = new Map(previous.map((row) => [key(row), row]));
  return current.map((row) => {
    const last = byPath.get(key(row));
    if (!last) return row;
    const elapsed = Date.parse(row.observedAt) - Date.parse(last.observedAt);
    if (elapsed === 0)
      return {
        ...row,
        receivedDelta: last.receivedDelta,
        sentDelta: last.sentDelta,
        sampleSeconds: last.sampleSeconds,
      };
    if (
      !Number.isFinite(elapsed) ||
      elapsed < 0 ||
      elapsed > stationTelemetryFreshnessMs
    )
      return row;
    const received = counterDelta(row.receivedBytes, last.receivedBytes);
    const sent = counterDelta(row.sentBytes, last.sentBytes);
    if ((received ?? 0) < 0 || (sent ?? 0) < 0) return row;
    return {
      ...row,
      receivedDelta: received,
      sentDelta: sent,
      sampleSeconds: elapsed / 1000,
    };
  });
}

const BYTE_UNITS = [
  ["GiB", 1024 ** 3],
  ["MiB", 1024 ** 2],
  ["KiB", 1024],
  ["B", 1],
] as const;

export function formatByteCount(
  value: number | undefined,
  zh: boolean,
  unit = "",
  maximumFractionDigits = 2,
): string {
  if (value === undefined) return "—";
  const [label, scale] =
    BYTE_UNITS.find(([, factor]) => value >= factor) ?? BYTE_UNITS[3];
  return `${(value / scale).toLocaleString(zh ? "zh-CN" : "en", { maximumFractionDigits })} ${label}${unit}`;
}
