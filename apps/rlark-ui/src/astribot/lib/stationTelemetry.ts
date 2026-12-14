import type { StationItem } from "../api.js";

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

export function stationTelemetryPaths(
  stations: StationItem[],
  now: number,
): StationTelemetryPath[] {
  const current = enrolledStations(stations);
  const member = (station: StationItem) =>
    `${station.spec.clusterID}/${station.metadata.name}`;
  const byMember = new Map(
    current.map((station) => [member(station), station]),
  );
  const byAddress = new Map<string, StationItem | null>();
  for (const station of current) {
    const addr = station.status?.tunnelAddress?.split("/")[0];
    if (addr) byAddress.set(addr, byAddress.has(addr) ? null : station);
  }
  return current.flatMap((station) => {
    const observation = station.status?.observation;
    if (observation?.nodeUID !== station.spec.nodeUID) return [];
    const observedAt = observation?.reportedAt;
    if (!observedAt) return [];
    const age = now - Date.parse(observedAt);
    const stale =
      !Number.isFinite(age) || age < 0 || age > stationTelemetryFreshnessMs;
    const rows = new Map<string, StationTelemetryPath>();
    const row = (destination: string) => {
      const existing = rows.get(destination);
      if (existing) return existing;
      const fromSite = station.status?.site;
      const peer = byMember.get(destination);
      const toSite = peer?.status?.site;
      const result: StationTelemetryPath = {
        source: member(station),
        sourceCluster: station.spec.clusterID!,
        sourceNode: station.metadata.name,
        sourceSite: fromSite,
        destination,
        destinationSite: toSite,
        scope:
          fromSite && toSite
            ? fromSite === toSite
              ? "same"
              : "cross"
            : "unknown",
        observedAt,
        stale,
        counterIdentity: JSON.stringify([
          station.spec.nodeUID,
          observation?.bootTime,
          observation?.wireguard?.interface,
          observation?.wireguard?.publicKey,
          peer?.spec.nodeUID,
          peer?.spec.publicKey,
        ]),
      };
      rows.set(destination, result);
      return result;
    };
    for (const peer of observation?.wireguard?.peers ?? []) {
      const path = row(peer.name);
      path.wireguardPeer = true;
      path.latestHandshake = peer.latestHandshake;
      path.receivedBytes = peer.receivedBytes;
      path.sentBytes = peer.sentBytes;
    }
    for (const probe of observation?.probes ?? []) {
      const target = byAddress.get(probe.target);
      const path = row(target ? member(target) : probe.target);
      path.connected = probe.ok;
      if (probe.ok) {
        path.responseUs = probe.responseUs;
        path.connectMs = probe.rttMs;
      }
    }
    return [...rows.values()];
  });
}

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
    const received =
      row.receivedBytes == null || last.receivedBytes == null
        ? undefined
        : row.receivedBytes - last.receivedBytes;
    const sent =
      row.sentBytes == null || last.sentBytes == null
        ? undefined
        : row.sentBytes - last.sentBytes;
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
