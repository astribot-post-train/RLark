import { placeIndex, robotPlace } from "./robotPlace.js";
import { groupNameOf, groupOf, type FleetStation, type StationFleetMeta } from "./stationFleet.js";

export type FleetViewMode = "table" | "cards" | "wall";
export type FleetSortKey = "place" | "alert" | "name" | "heartbeat" | "restarts";
export type FleetPowerFilter = "all" | "running" | "powered" | "off" | "alert";
export type FleetOccupancyFilter = "all" | "occupied" | "idle";
export interface FleetFilters {
  q?: string;
  cluster?: string;
  model?: string;
  zone?: string;
  power?: FleetPowerFilter;
  occupancy?: FleetOccupancyFilter;
  alertOnly?: boolean;
  sort?: FleetSortKey;
}

export function defaultViewModeForCount(
  robotCount: number,
  saved: FleetViewMode | null,
): FleetViewMode {
  return saved ?? (robotCount > 12 ? "table" : "cards");
}

// The powered filter also takes the robots whose driver runs.
function matchesPower(meta: StationFleetMeta, power: FleetPowerFilter = "all") {
  if (power === "all") return true;
  if (power === "powered") return meta.powerBucket === "powered" || meta.powerBucket === "running";
  return meta.powerBucket === power;
}

type SearchTexts = (string | undefined)[];

function matchesQuery(item: FleetStation, meta: StationFleetMeta, more: SearchTexts, query: string) {
  const texts: SearchTexts = [
    item.metadata.name,
    item.metadata.namespace,
    item.spec.nodeUID,
    item.clusterName,
    meta.model,
    meta.zone,
    ...more,
  ];
  return texts.some((text) => text?.toLocaleLowerCase().includes(query));
}

// What a sort puts first; the sorts by place and by name have no rank.
const fleetRanks: Record<Exclude<FleetSortKey, "place" | "name">, (meta: StationFleetMeta) => number> = {
  alert: (meta) => meta.alertSeverity,
  heartbeat: (meta) => meta.heartbeatMs,
  restarts: (meta) => meta.restarts,
};

function fleetOrder(
  sort: FleetSortKey,
  metaOf: (item: FleetStation) => StationFleetMeta,
): (a: FleetStation, b: FleetStation) => number {
  const byName = (a: FleetStation, b: FleetStation) =>
    a.metadata.name.localeCompare(b.metadata.name, undefined, { numeric: true });
  if (sort === "name") return byName;
  if (sort === "place") {
    const index = (item: FleetStation) => placeIndex(robotPlace(item.labels)) ?? Number.MAX_SAFE_INTEGER;
    return (a, b) => index(a) - index(b) || byName(a, b);
  }
  const rank = (item: FleetStation) => fleetRanks[sort](metaOf(item));
  return (a, b) =>
    rank(b) - rank(a) ||
    groupNameOf(a).localeCompare(groupNameOf(b)) ||
    a.metadata.name.localeCompare(b.metadata.name);
}

// searchMore: what else of a site node the search matches.
export function filterAndSortFleetItems<T extends FleetStation>(
  items: T[],
  metaOf: (item: FleetStation) => StationFleetMeta,
  filters: FleetFilters = {},
  searchMore: (item: FleetStation) => SearchTexts = () => [],
): T[] {
  const query = filters.q?.trim().toLocaleLowerCase() ?? "";
  const { cluster, model, zone, power, occupancy = "all", alertOnly, sort = "name" } = filters;
  return items
    .filter((item) => {
      const meta = metaOf(item);
      return (
        matchesQuery(item, meta, searchMore(item), query) &&
        (!cluster || groupOf(item) === cluster) &&
        (!model || meta.model === model) &&
        (!zone || meta.zone === zone) &&
        matchesPower(meta, power) &&
        (occupancy === "all" || meta.occupied === (occupancy === "occupied")) &&
        (!alertOnly || meta.alertSeverity > 0)
      );
    })
    .sort(fleetOrder(sort, metaOf));
}

export type SummaryFilter =
  | ""
  | "robots"
  | "allClear"
  | "alerts"
  | "vendor"
  | "driver"
  | "powered"
  | "off"
  | "home"
  | "notHome"
  | "calling"
  | "camera"
  | "occupied"
  | "free"
  | "offline";

export function matchesSummaryFilter(
  meta: StationFleetMeta,
  phase: string,
  filter: SummaryFilter,
  isRobot = false,
): boolean {
  switch (filter) {
    case "robots": return isRobot;
    case "allClear": return meta.allClear;
    case "alerts": return meta.alertSeverity > 0;
    case "vendor": return meta.vendorHeld;
    case "driver": return meta.driverReady;
    case "powered": return meta.powerBucket === "powered";
    case "off": return meta.powerBucket === "off";
    case "home": return meta.home;
    case "notHome": return meta.notHome;
    case "calling": return meta.calling;
    case "camera": return meta.cameraFault;
    case "occupied": return meta.occupied;
    case "free": return isRobot && !meta.occupied;
    case "offline": return phase === "Offline";
    default: return true;
  }
}
