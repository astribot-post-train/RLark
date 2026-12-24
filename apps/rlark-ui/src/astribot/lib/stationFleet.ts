import type { StationItem } from "../api";
import { bilingual, type ZhEn } from "../i18n.js";
import { stationPhase, type StationPhase } from "./stationDisplay.js";
import { machineModel, type SiteNode } from "./siteNodeDisplay.js";
import {
  robotSelfCheckState,
  robotSelfCheckFailures,
  robotPowerCodes,
  robotPowerState,
  robotMaintenanceState,
  vendorHolds,
  type RobotPowerState,
} from "./robotPower.js";
import { robotRepair } from "./robotRepair.js";
import { robotPoseDesired } from "./robotPose.js";
import { vendorCodesLabel } from "./vendorCodes.js";
import { cameraCells, publishedCameras, type CameraCell } from "./cameras.js";
import { stationTileState } from "./stationTile.js";

export type FleetViewMode = "table" | "cards" | "wall";
export type FleetSortKey = "alert" | "name" | "heartbeat" | "restarts";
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

export interface StationFleetMeta {
  model: string;
  zone: string;
  powerBucket: "running" | "powered" | "off" | "alert" | "unknown";
  driverReady: boolean;
  // Wanted home (rlark.io/robot-pose) and there, or wanted home and not there (moving, waiting, away, left it).
  home: boolean;
  notHome: boolean;
  calling: boolean;
  cameraFault: boolean;
  occupied: boolean;
  alertSeverity: number;
  alertReason: ZhEn;
  // Nothing about it needs anyone: no alert of any severity, its driver ready, not calling, home where wanted.
  allClear: boolean;
  // Returned to its vendor's software (rlark.io/robot-holder): RLark runs nothing on it.
  vendorHeld: boolean;
  // What the reason is about: the self-check's failed items.
  alertDetail: ZhEn;
  heartbeatMs: number;
  restarts: number;
}

export function fleetAlertLabel(meta: StationFleetMeta, zh: boolean) {
  const t = bilingual(zh);
  const detail = t(...meta.alertDetail);
  return t(...meta.alertReason) + (detail && t("：", ": ") + detail);
}

export interface FleetStation extends StationItem {
  clusterName?: string;
  clusterID?: string;
  labels?: Record<string, string>;
  annotations?: Record<string, string>;
  site?: SiteNode;
  // Its Node's annotation rlark.io/cameras, or the site view's copy while the page has no such Node.
  cameraReport?: string;
}

export function defaultViewModeForCount(
  robotCount: number,
  saved: FleetViewMode | null,
): FleetViewMode {
  return saved ?? (robotCount > 12 ? "table" : "cards");
}

type FleetAlert = { severity: 1 | 2 | 3; reason: ZhEn };
const fleetAlerts = {
  estop: { severity: 3, reason: ["急停", "Emergency stop"] },
  fault: { severity: 3, reason: ["硬件报错", "Hardware error"] },
  selfCheck: { severity: 3, reason: ["自检没过", "Self-check failed"] },
  Conflict: { severity: 2, reason: ["冲突", "Conflict"] },
  Offline: { severity: 2, reason: ["离线", "Offline"] },
  camera: { severity: 1, reason: ["相机异常", "Camera fault"] },
  maintenance: { severity: 1, reason: ["维护中", "Maintenance"] },
} satisfies Record<string, FleetAlert>;
type FleetAlertCause = keyof typeof fleetAlerts;

// The gravest thing wrong with a site node; undefined when nothing is.
function alertCause(
  labels: Record<string, string>,
  phase: StationPhase,
  cameraFault: boolean,
): FleetAlertCause | undefined {
  const power = robotPowerState(labels);
  if (power === "estop" || power === "fault") return power;
  if (robotSelfCheckState(labels) === "failed") return "selfCheck";
  if (phase === "Conflict" || phase === "Offline") return phase;
  if (cameraFault) return "camera";
  return robotMaintenanceState(labels) ? "maintenance" : undefined;
}

function alertDetail(
  cause: FleetAlertCause | undefined,
  annotations: Record<string, string>,
): ZhEn {
  if (cause === "fault") {
    const codes = robotPowerCodes(annotations["rlark.io/power"]);
    return [vendorCodesLabel(codes, true), vendorCodesLabel(codes, false)];
  }
  if (cause === "selfCheck") {
    const failures = robotSelfCheckFailures(annotations["rlark.io/self-check"]);
    return [failures.join("、"), failures.join(", ")];
  }
  return ["", ""];
}

// Power and driver only: a robot whose self-check failed is still powered.
const powerBuckets: Record<RobotPowerState | "", StationFleetMeta["powerBucket"]> = {
  fault: "alert",
  estop: "alert",
  ready: "running",
  powered: "powered",
  off: "off",
  unknown: "unknown",
  "": "unknown",
};

export function extractStationMeta(item: FleetStation): StationFleetMeta {
  const labels = item.labels ?? {};
  const annotations = item.annotations ?? {};
  const power = robotPowerState(labels);
  const cameraFault = cameraCells(publishedCameras(item.cameraReport), false).some(
    (camera) => camera.tone === "failed",
  );
  const cause = alertCause(labels, stationPhase(item), cameraFault);
  const alert: FleetAlert | undefined = cause && fleetAlerts[cause];

  const wantedHome = robotPoseDesired(labels) === "home";
  const atHome = labels["rlark.io/pose-state"] === "home";
  const notHome = wantedHome && !atHome;
  // Called from RLark, or by the robot itself once its repair gave up.
  const calling =
    annotations["rlark.io/robot-call"] === "true" ||
    robotRepair(annotations["rlark.io/repair"])?.phase === "called";
  return {
    model:
      machineModel(labels) ||
      item.site?.declared_model ||
      item.site?.observed_model ||
      item.site?.declared_type ||
      item.site?.observed_type ||
      "",
    zone: item.status?.site ?? "",
    powerBucket: powerBuckets[power] ?? "unknown",
    driverReady: power === "ready",
    home: wantedHome && atHome,
    notHome,
    calling,
    cameraFault,
    // Held by a Run or another program (a batch replay): the claim the Gateway grants, rlark.io/robot-claim.
    occupied: Boolean(labels["rlark.io/robot-claim"]),
    alertSeverity: alert?.severity ?? 0,
    allClear: !alert && power === "ready" && !calling && !notHome,
    vendorHeld: vendorHolds(labels),
    alertReason: alert?.reason ?? ["", ""],
    alertDetail: alertDetail(cause, annotations),
    heartbeatMs: Date.parse(item.status?.node?.lastSeenTime ?? "") || 0,
    restarts: item.status?.node?.reboots ?? 0,
  };
}

// The powered filter also takes the robots whose driver runs.
function matchesPower(meta: StationFleetMeta, power: FleetPowerFilter = "all") {
  if (power === "all") return true;
  if (power === "powered") return meta.powerBucket === "powered" || meta.powerBucket === "running";
  return meta.powerBucket === power;
}

function matchesQuery(item: FleetStation, meta: StationFleetMeta, query: string) {
  return [
    item.metadata.name,
    item.metadata.namespace,
    item.spec.nodeUID,
    item.clusterName ?? "",
    meta.model,
    meta.zone,
  ].some((value) => value.toLocaleLowerCase().includes(query));
}

// What a sort puts first; the name sort has no rank.
const fleetRanks: Record<Exclude<FleetSortKey, "name">, (meta: StationFleetMeta) => number> = {
  alert: (meta) => meta.alertSeverity,
  heartbeat: (meta) => meta.heartbeatMs,
  restarts: (meta) => meta.restarts,
};

function fleetOrder(
  sort: FleetSortKey,
  metaOf: (item: FleetStation) => StationFleetMeta,
): (a: FleetStation, b: FleetStation) => number {
  if (sort === "name")
    return (a, b) => a.metadata.name.localeCompare(b.metadata.name, undefined, { numeric: true });
  const rank = (item: FleetStation) => fleetRanks[sort](metaOf(item));
  const cluster = (item: FleetStation) => item.clusterName ?? item.metadata.namespace;
  return (a, b) =>
    rank(b) - rank(a) ||
    cluster(a).localeCompare(cluster(b)) ||
    a.metadata.name.localeCompare(b.metadata.name);
}

export function filterAndSortFleetItems<T extends FleetStation>(
  items: T[],
  metaOf: (item: FleetStation) => StationFleetMeta,
  filters: FleetFilters = {},
): T[] {
  const query = filters.q?.trim().toLocaleLowerCase() ?? "";
  const { cluster, model, zone, power, occupancy = "all", alertOnly, sort = "name" } = filters;
  return items
    .filter((item) => {
      const meta = metaOf(item);
      return (
        matchesQuery(item, meta, query) &&
        (!cluster || (item.clusterID ?? item.metadata.namespace) === cluster) &&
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
  isRobot?: boolean,
): boolean {
  switch (filter) {
    case "robots": return Boolean(isRobot);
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
    case "free": return Boolean(isRobot) && !meta.occupied;
    case "offline": return phase === "Offline";
    default: return true;
  }
}

// A camera of a robot the plane does not see: its last report is not shown as live, and no frame is asked for.
export function offlineCell(cell: CameraCell, zh: boolean): CameraCell {
  if (cell.present === false) return cell;
  return {
    ...cell, badge: bilingual(zh)("离线", "Offline"), tone: "stopped", age: "—",
    frames: false, note: undefined, advice: undefined,
  };
}

export function stationCameraCells(item: FleetStation, zh: boolean) {
  const cells = cameraCells(publishedCameras(item.cameraReport), zh);
  return stationTileState(item, item.labels).offline ? cells.map((cell) => offlineCell(cell, zh)) : cells;
}
