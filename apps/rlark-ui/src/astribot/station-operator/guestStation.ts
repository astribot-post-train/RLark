import type { StationItem } from "../api";
import { guestSnapshotCells, type CameraCell } from "../lib/cameras";
import type { FleetStation } from "../lib/stationFleet";

export type RobotStation = StationItem & {
  spec: StationItem["spec"] & { clusterID: string };
};
// A station with what the shared fleet views read from it.
export type GuestStation = RobotStation & FleetStation;

export function guestStationKey(station: StationItem): string {
  return JSON.stringify([station.spec.clusterID, station.metadata.name, station.spec.nodeUID]);
}

// The labels a card reads, made from what the station API reports instead of the Node the guest cannot read.
function guestLabels(station: RobotStation): Record<string, string> {
  const labels: Record<string, string> = { "rlark.io/node-category": "robot" };
  const state = station.status?.node?.powerState;
  if (!state) return labels;
  labels["rlark.io/power-state"] = state;
  if (state === "off" || state === "powered" || state === "ready") labels["rlark.io/power-desired"] = state;
  return labels;
}

const bound = (station: StationItem) => station.status?.node?.state === "Bound";
export const guestSelectable = (station: StationItem) => bound(station) && station.status?.node?.controlsReady === true;
export const guestHoldReady = (station: RobotStation) => bound(station) && station.status?.node?.holdReady === true;
export const guestRestartReady = (station: RobotStation) => bound(station) && station.status?.node?.restartReady === true;

// The station API reports no cameras. A robot that is not bound shows its tile without asking for a frame.
export function guestPictureCells(station: StationItem): CameraCell[] {
  return guestSnapshotCells(undefined, true, bound(station));
}

// The wall shows the head camera alone.
export function guestHeadWallCells(station: StationItem): CameraCell[] {
  return guestPictureCells(station).filter((cell) => cell.view === "head");
}

export function asFleet(station: RobotStation): GuestStation {
  return {
    ...station,
    clusterID: station.spec.clusterID,
    clusterName: station.spec.clusterID,
    labels: guestLabels(station),
  };
}
