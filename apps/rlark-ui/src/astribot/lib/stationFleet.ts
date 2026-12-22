import type {
  StationClusterSummary,
  StationItem,
  StationSummary,
  StationSummaryPhase,
} from "../api";
import type { ClusterSummary } from "../../types";
import { clusterForStation, stationPhase } from "./stationDisplay.js";
import {machineModel} from "./siteNodeDisplay.js";
import {
  robotSelfCheckState,
  robotSelfCheckFailures,
  robotPowerCodes,
  robotRepair,
  robotPowerState,
  robotMaintenanceState,
  isRobotNode,
} from "./robotPower.js";
import { robotPoseDesired } from "./robotPose.js";
import { vendorCodesLabel } from "./vendorCodes.js";
import { cameraCells, publishedCameras } from "./cameras.js";

export type FleetViewMode = "table" | "cards" | "wall";
export type FleetSortKey = "alert" | "name" | "heartbeat" | "restarts";
export type FleetPowerFilter = "all" | "running" | "powered" | "off" | "alert";
export type FleetOccupancyFilter = "all" | "occupied" | "idle";
export interface FleetFilters {
  q?: string;
  phase?: string;
  cluster?: string;
  model?: string;
  zone?: string;
  power?: FleetPowerFilter;
  occupancy?: FleetOccupancyFilter;
  alertOnly?: boolean;
  sort?: FleetSortKey;
}
export type StationSummaryMetrics = StationSummary;

type ZhEn = readonly [zh: string, en: string];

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
  const language = zh ? 0 : 1;
  const detail = meta.alertDetail[language];
  return meta.alertReason[language] + (detail && `${zh ? "：" : ": "}${detail}`);
}

export interface FleetStation extends StationItem {
  clusterName?: string;
  clusterID?: string;
  labels?: Record<string, string>;
  annotations?: Record<string, string>;
  site?: {
    name?: string;
    zone?: string;
    labels?: Record<string, string>;
    declared_model?: string;
    declared_type?: string;
    observed_model?: string;
    observed_type?: string;
    cameras?: string;
  };
}

export function defaultViewModeForCount(
  robotCount: number,
  saved: FleetViewMode | null,
): FleetViewMode {
  return saved ?? (robotCount > 12 ? "table" : "cards");
}

export function extractStationMeta(item: FleetStation): StationFleetMeta {
  const labels = item.labels ?? {};
  const state = robotPowerState(labels);
  const maintenance = robotMaintenanceState(labels);
  const annotations = item.annotations ?? {};
  const cameraReport = publishedCameras(
    annotations["rlark.io/cameras"] ?? item.site?.cameras,
  );
  const cameraFault = Boolean(
    labels["rlark.io/camera-fault"] ||
    annotations["rlark.io/camera-fault"] ||
    (cameraReport &&
      cameraCells(cameraReport, false).some(
        (camera) => camera.tone === "failed",
      )),
  );
  const conditions = item.status?.node?.conditions ?? [];
  const selfCheckFailed =
    robotSelfCheckState(labels) === "failed" ||
    conditions.some(
      (condition) =>
        condition.type === "SelfCheck" && condition.status === "False",
    );
  const phase = stationPhase(item);
  const severity =
    state === "fault" || state === "estop" || selfCheckFailed
      ? 3
      : phase === "Conflict" || phase === "Offline"
        ? 2
        : cameraFault || Boolean(maintenance)
          ? 1
          : 0;
  const notHome = robotPoseDesired(labels) === "home" && labels["rlark.io/pose-state"] !== "home";
  // Called from RLark, or by the robot itself once its repair gave up.
  const calling = annotations["rlark.io/robot-call"] === "true" || robotRepair(annotations["rlark.io/repair"])?.phase === "called";
  let alertDetail: ZhEn = ["", ""];
  if (state === "fault") {
    const codes = robotPowerCodes(annotations["rlark.io/power"]);
    alertDetail = [vendorCodesLabel(codes, true), vendorCodesLabel(codes, false)];
  } else if (selfCheckFailed && state !== "estop") {
    const failures = robotSelfCheckFailures(annotations["rlark.io/self-check"]);
    alertDetail = [failures.join("、"), failures.join(", ")];
  }
  const lastSeen = Date.parse(item.status?.node?.lastSeenTime ?? "");
  const zone =
    item.site?.zone ||
    item.site?.name ||
    item.site?.labels?.["site.rlark.io/zone"] ||
    labels["site.rlark.io/zone"] ||
    labels["rlark.io/zone"] ||
    "";
  return {
    model:
      machineModel(labels) ||
      item.site?.declared_model ||
      item.site?.observed_model ||
      item.site?.declared_type ||
      item.site?.observed_type ||
      item.site?.labels?.["rlark.io/robot-model"] ||
      "",
    zone,
    // Power and driver only: a robot whose self-check failed is still powered.
    powerBucket:
      state === "fault" || state === "estop"
        ? "alert"
        : state === "ready"
          ? "running"
          : state === "powered"
            ? "powered"
            : state === "off"
              ? "off"
              : "unknown",
    driverReady: state === "ready",
    home:
      robotPoseDesired(labels) === "home" &&
      labels["rlark.io/pose-state"] === "home",
    notHome,
    calling,
    cameraFault,
    // Held by a Run or another program (a batch replay): the claim the Gateway grants, rlark.io/robot-claim.
    occupied: Boolean(labels["rlark.io/robot-claim"]),
    alertSeverity: severity,
    allClear: severity === 0 && state === "ready" && !calling && !notHome,
    vendorHeld: labels["rlark.io/robot-holder"] === "vendor",
    alertReason: severity
      ? state === "estop"
        ? ["急停", "Emergency stop"]
        : state === "fault"
          ? ["硬件报错", "Hardware error"]
          : selfCheckFailed
            ? ["自检没过", "Self-check failed"]
            : phase === "Conflict"
              ? ["冲突", "Conflict"]
              : phase === "Offline"
                ? ["离线", "Offline"]
                : cameraFault
                  ? ["相机异常", "Camera fault"]
                  : ["维护中", "Maintenance"]
      : ["", ""],
    alertDetail,
    heartbeatMs: Number.isFinite(lastSeen) ? lastSeen : 0,
    restarts: item.status?.node?.reboots ?? 0,
  };
}

export function filterAndSortFleetItems<T extends FleetStation>(
  items: T[],
  filters: FleetFilters = {},
  clusters: ClusterSummary[] = [],
): T[] {
  const query = filters.q?.trim().toLocaleLowerCase() ?? "";
  const selected = items.filter((item) => {
    const meta = extractStationMeta(item);
    const cluster = clusterForStation(clusters, item.metadata.namespace);
    const values = [
      item.metadata.name,
      item.metadata.namespace,
      item.spec.nodeUID,
      cluster?.name ?? item.clusterName ?? "",
      meta.model,
      meta.zone,
    ];
    if (
      query &&
      !values.some((value) => value.toLocaleLowerCase().includes(query))
    )
      return false;
    if (filters.phase && stationPhase(item) !== filters.phase) return false;
    if (
      filters.cluster &&
      (cluster?.id ?? item.clusterID ?? item.metadata.namespace) !==
        filters.cluster
    )
      return false;
    if (filters.model && meta.model !== filters.model) return false;
    if (filters.zone && meta.zone !== filters.zone) return false;
    if (
      filters.power &&
      filters.power !== "all" &&
      !(filters.power === "powered"
        ? meta.powerBucket === "powered" || meta.powerBucket === "running"
        : meta.powerBucket === filters.power)
    )
      return false;
    if (
      (filters.occupancy === "occupied" && !meta.occupied) ||
      (filters.occupancy === "idle" && meta.occupied)
    )
      return false;
    if (filters.alertOnly && !meta.alertSeverity) return false;
    return true;
  });
  const sort = filters.sort ?? "name";
  return selected.sort((a, b) => {
    const ma = extractStationMeta(a),
      mb = extractStationMeta(b);
    if (sort === "alert" && ma.alertSeverity !== mb.alertSeverity)
      return mb.alertSeverity - ma.alertSeverity;
    if (sort === "heartbeat" && ma.heartbeatMs !== mb.heartbeatMs)
      return mb.heartbeatMs - ma.heartbeatMs;
    if (sort === "restarts" && ma.restarts !== mb.restarts)
      return mb.restarts - ma.restarts;
    if (sort === "name")
      return a.metadata.name.localeCompare(b.metadata.name, undefined, {
        numeric: true,
      });
    const ca =
      clusterForStation(clusters, a.metadata.namespace)?.name ??
      a.clusterName ??
      a.metadata.namespace;
    const cb =
      clusterForStation(clusters, b.metadata.namespace)?.name ??
      b.clusterName ??
      b.metadata.namespace;
    return (
      ca.localeCompare(cb) || a.metadata.name.localeCompare(b.metadata.name)
    );
  });
}

function summaryPhase(item: FleetStation): StationSummaryPhase {
  const phase = stationPhase(item).toLowerCase();
  switch (phase) {
    case "bound":
      return "Bound";
    case "offline":
      return "Offline";
    case "conflict":
      return "Conflict";
    case "retired":
      return "Retired";
    default:
      return "Unknown";
  }
}

const isCount = (value: unknown): value is number =>
  typeof value === "number" && Number.isSafeInteger(value) && value >= 0;

function isClusterSummary(value: unknown): value is StationClusterSummary {
  if (!value || typeof value !== "object") return false;
  const cluster = value as Record<string, unknown>;
  return (
    typeof cluster.clusterId === "string" &&
    typeof cluster.namespace === "string" &&
    [
      cluster.total,
      cluster.robots,
      cluster.bound,
      cluster.offline,
      cluster.conflict,
      cluster.alerts,
      cluster.driverReady,
      cluster.cameraFault,
    ].every(isCount)
  );
}

// Gateways that predate the canonical casing are readable when the rest of the summary is complete.
export function parseStationSummary(
  value: unknown,
): StationSummary | undefined {
  if (!value || typeof value !== "object") return undefined;
  const {
    total,
    robots,
    otherNodes,
    byPhase,
    alerts,
    driverReady,
    cameraFault,
    occupied,
    clusters,
    generatedAt,
  } = value as Record<string, unknown>;
  if (
    !isCount(total) ||
    !isCount(robots) ||
    !isCount(otherNodes) ||
    robots + otherNodes !== total ||
    !isCount(alerts) ||
    !isCount(driverReady) ||
    !isCount(cameraFault) ||
    !isCount(occupied) ||
    !Array.isArray(clusters) ||
    !clusters.every(isClusterSummary) ||
    !byPhase ||
    typeof byPhase !== "object"
  )
    return undefined;
  if (clusters.reduce((count, cluster) => count + cluster.total, 0) !== total)
    return undefined;
  const phases = byPhase as Record<string, unknown>;
  const bound = phases.Bound ?? phases.bound;
  const offline = phases.Offline ?? phases.offline;
  const conflict = phases.Conflict ?? phases.conflict;
  const retired = phases.Retired ?? phases.retired;
  const unknown = phases.Unknown ?? phases.unknown ?? 0;
  if (
    !isCount(bound) ||
    !isCount(offline) ||
    !isCount(conflict) ||
    !isCount(retired) ||
    !isCount(unknown) ||
    bound + offline + conflict + retired + unknown !== total
  )
    return undefined;
  return {
    total,
    robots,
    otherNodes,
    alerts,
    driverReady,
    cameraFault,
    occupied,
    clusters,
    byPhase: {
      Bound: bound,
      Offline: offline,
      Conflict: conflict,
      Retired: retired,
      Unknown: unknown,
    },
    ...(typeof generatedAt === "string" ? { generatedAt } : {}),
  };
}

export function selectFleetSummary(
  server: StationSummary | undefined,
  local: StationSummary,
): StationSummary {
  // Older Gateways may see enrollment records without the robot labels the UI reads from the Node and site views.
  return server && server.total >= local.total && server.robots >= local.robots
    ? server
    : local;
}

export function computeFleetSummary(
  items: FleetStation[],
  clusters: ClusterSummary[] = [],
): StationSummaryMetrics {
  const byPhase = { Bound: 0, Offline: 0, Conflict: 0, Retired: 0, Unknown: 0 };
  let robots = 0,
    alerts = 0,
    driverReady = 0,
    cameraFault = 0,
    occupied = 0;
  const byCluster = new Map<string, StationClusterSummary>();
  for (const item of items) {
    const phase = summaryPhase(item);
    byPhase[phase]++;
    const namespace = item.metadata.namespace;
    const clusterId =
      clusterForStation(clusters, namespace)?.id ?? item.clusterID ?? namespace;
    let cluster = byCluster.get(clusterId);
    if (!cluster) {
      cluster = {
        clusterId,
        namespace,
        total: 0,
        robots: 0,
        bound: 0,
        offline: 0,
        conflict: 0,
        alerts: 0,
        driverReady: 0,
        cameraFault: 0,
      };
      byCluster.set(clusterId, cluster);
    }
    cluster.total++;
    if (phase === "Bound") cluster.bound++;
    if (phase === "Offline") cluster.offline++;
    if (phase === "Conflict") cluster.conflict++;
    const labels = item.labels;
    const robot =
      isRobotNode(labels) ||
      Boolean(labels?.["rlark.io/robot-id"]) ||
      labels?.["rlark.io/node-category"] === "robot";
    if (robot) {
      robots++;
      cluster.robots++;
    }
    const meta = extractStationMeta(item);
    if (meta.alertSeverity) {
      alerts++;
      cluster.alerts++;
    }
    if (meta.driverReady) {
      driverReady++;
      cluster.driverReady++;
    }
    if (meta.cameraFault) {
      cameraFault++;
      cluster.cameraFault++;
    }
    if (meta.occupied) occupied++;
  }
  return {
    total: items.length,
    robots,
    otherNodes: items.length - robots,
    byPhase,
    alerts,
    driverReady,
    cameraFault,
    occupied,
    clusters: [...byCluster.values()].sort((a, b) =>
      a.clusterId.localeCompare(b.clusterId),
    ),
  };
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
    case "free": return Boolean(meta.model) && !meta.occupied;
    case "offline": return phase === "Offline";
    default: return true;
  }
}

export function stationCameraCells(item: FleetStation, zh: boolean) {
  return cameraCells(
    publishedCameras(item.site?.cameras ?? item.annotations?.["rlark.io/cameras"]),
    zh,
  );
}

export function computeVirtualWindow({
  totalCount,
  scrollTop,
  viewportHeight,
  rowHeight,
  overscan = 5,
}: {
  totalCount: number;
  scrollTop: number;
  viewportHeight: number;
  rowHeight: number;
  overscan?: number;
}) {
  const count = Math.max(0, Math.floor(totalCount));
  const height = Math.max(1, rowHeight);
  const startIndex = Math.max(
    0,
    Math.min(
      count,
      Math.floor(Math.max(0, scrollTop) / height) - Math.max(0, overscan),
    ),
  );
  const endIndex = Math.min(
    count,
    Math.ceil((Math.max(0, scrollTop) + Math.max(0, viewportHeight)) / height) +
      Math.max(0, overscan),
  );
  return {
    startIndex,
    endIndex,
    offsetTop: startIndex * height,
    totalHeight: count * height,
  };
}
