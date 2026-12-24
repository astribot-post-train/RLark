import type { StationItem } from "../api";
import { bilingual, type ZhEn } from "../i18n.js";
import { stationPhase, type StationPhase } from "./stationDisplay.js";
import { machineModel, type SiteNode } from "./siteNodeDisplay.js";
import { robotMaintenanceState, robotSelfCheckFailures, robotSelfCheckState } from "./robotHealth.js";
import { vendorHolds } from "./robotHolder.js";
import { robotPowerState, type RobotPowerState } from "./robotPower.js";
import { robotPowerCodes } from "./robotPowerNote.js";
import { robotRepair } from "./robotRepair.js";
import { robotPoseDesired } from "./robotPose.js";
import { vendorCodesLabel } from "./vendorCodes.js";
import { reportedCameraCells } from "./stationCameras.js";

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
}

// The cluster a site node is listed under and how it is named: its namespace while the cluster is not known.
export const groupOf = (item: FleetStation) => item.clusterID ?? item.metadata.namespace;
export const groupNameOf = (item: FleetStation) => item.clusterName ?? item.metadata.namespace;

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
  const cameraFault = reportedCameraCells(item, false).some((camera) => camera.tone === "failed");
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
    powerBucket: powerBuckets[power],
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
