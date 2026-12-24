import { isRobot } from "./robotPower.js";
import { stationPhase } from "./stationDisplay.js";
import type { FleetStation, StationFleetMeta } from "./stationFleet.js";

export type FleetSummary = ReturnType<typeof computeFleetSummary>;

// The counts of the site nodes a page lists, those whose record is away while they change hands included.
export function computeFleetSummary(items: FleetStation[], metaOf: (item: FleetStation) => StationFleetMeta) {
  const byPhase = { Bound: 0, Offline: 0, Conflict: 0, Retired: 0, Unknown: 0 };
  for (const item of items) byPhase[stationPhase(item)]++;
  const metas = items.map(metaOf);
  const count = (matches: (meta: StationFleetMeta) => boolean) => metas.filter(matches).length;
  return {
    robots: items.filter((item) => isRobot(item.labels)).length,
    byPhase,
    alerts: count((meta) => meta.alertSeverity > 0),
    driverReady: count((meta) => meta.driverReady),
    cameraFault: count((meta) => meta.cameraFault),
    occupied: count((meta) => meta.occupied),
  };
}
