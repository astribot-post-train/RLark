// The mock console's site-node fixtures: a robot cluster with a control plane, two cloud clusters, and enough
// states to exercise the cards, the full-row detail and the camera preview without a backend.
import type { Cluster } from "../data";
import type { StationItem } from "./api";
import type { CalibrationPose, CalibrationRecord, CalibrationRound } from "./lib/robotCalibration";
import type { CameraReport, CameraView } from "./lib/cameras";
import type { NodeAdmission, SiteNode } from "./lib/siteNodeDisplay";

const now = Date.now();
const ago = (seconds: number) => new Date(now - seconds * 1000).toISOString();
const uid = (n: number) => `3f712a0${n}-af6d-4c1c-9307-29a809b3da0${n}`;
const system = (n: number) => `d49b0c2${n}-53df-44fe-b14e-14e6524c231${n}`;
const cp = { "node-role.kubernetes.io/control-plane": "" };
const robot = { "rlark.io/robot-model": "s1u" };
const publicKey = (n: number) => `B5RwJ8qmVszSa08Nb30Ck6wHx9JpfQAeTwR6G2eC10${n}=`;

export const mockStationClusterNames = {
  robot: "深圳公司S1U调试集群",
  cloud: "金山云西北宁夏裸金属集群",
  local: "深圳公司本地开发集群",
};
const { robot: robotCluster, cloud, local } = mockStationClusterNames;

// The clusters these nodes are in, beside RLark's own demo clusters.
export const mockStationClusters: Cluster[] = [
  {
    id: "rlark-robot-s1u-01",
    name: robotCluster,
    type: "Embodied",
    region: "深圳 · S1U Lab",
    location: "深圳",
    phase: "Online",
    cloudNodes: 0,
    embodiedNodes: 4,
    robots: 3,
    gpuModels: [],
    robotModels: ["S1U"],
    cpuUsage: 42,
    gpuUsage: 0,
    robotUsage: 61,
    runningJobs: 2,
    description: "深圳办公室的 S1U 机器人调试集群，控制面与三台整机在同一网络域。",
  },
  {
    id: "rlark-ksyun-gpu",
    name: cloud,
    type: "Cloud",
    region: "宁夏 · 中卫",
    location: "宁夏",
    phase: "Online",
    cloudNodes: 2,
    embodiedNodes: 0,
    robots: 0,
    gpuModels: ["NVIDIA H800"],
    robotModels: [],
    cpuUsage: 70,
    gpuUsage: 82,
    robotUsage: 0,
    runningJobs: 4,
    description: "金山云西北宁夏裸金属 GPU 集群，承载训练与仿真任务。",
  },
  {
    id: "rlark-local-dev-gpu",
    name: local,
    type: "Cloud",
    region: "深圳 · 本地机房",
    location: "深圳",
    phase: "Online",
    cloudNodes: 2,
    embodiedNodes: 0,
    robots: 0,
    gpuModels: ["NVIDIA L40S"],
    robotModels: [],
    cpuUsage: 35,
    gpuUsage: 41,
    robotUsage: 0,
    runningJobs: 1,
    description: "深圳办公室的本地开发集群，供日常调试和小规模评测。",
  },
];

const camera = (state: CameraReport["state"], extra: Partial<CameraReport> = {}): CameraReport => ({
  state,
  fps: state === "ok" ? 30 : 0,
  age_seconds: state === "ok" ? 0.1 : 120,
  step: 0,
  attempts: 0,
  next_attempt_at: null,
  last_action: null,
  last_result: null,
  reason: null,
  diagnosis: null,
  usb: null,
  usb_advice: null,
  ...extra,
});

const cameras = (entries: Partial<Record<CameraView, CameraReport>>) =>
  JSON.stringify({ state: "ok", cameras: entries, updated_at: Math.floor(now / 1000) });

type ConditionType = "Observed" | "IdentityMatched" | "NetworkVerified" | "RLarkLinked" | "Rebooted";
type ConditionRow = [status: "True" | "False" | "Unknown", reason: string, message: string, seconds?: number];

const healthy: Record<ConditionType, ConditionRow> = {
  Observed: ["True", "NodeReported", "The node reported its state."],
  IdentityMatched: ["True", "Matched", "Bound UID and report agree."],
  NetworkVerified: ["True", "ProbeSucceeded", "The last probe succeeded."],
  RLarkLinked: ["True", "LinkEstablished", "The node is connected to the management plane."],
  Rebooted: ["Unknown", "NoRecentReboot", "No recent reboot was observed."],
};

// A Station's five conditions, the healthy ones unless overridden, each as old as it says or else age seconds.
const conditions = (overrides: Partial<Record<ConditionType, ConditionRow>> = {}, age = 60) =>
  Object.entries({ ...healthy, ...overrides }).map(([type, [status, reason, message, seconds]]) => ({
    type,
    status,
    reason,
    message,
    lastTransitionTime: ago(seconds ?? age),
  }));

const station = (
  namespace: string,
  name: string,
  index: number,
  node: Partial<NonNullable<StationItem["status"]>["node"]>,
  observedUID = uid(index),
): StationItem => ({
  metadata: { name, namespace, uid: `mock-record-${index}` },
  spec: { nodeUID: uid(index) },
  status: {
    observation: { nodeUID: observedUID, systemUUID: system(index) },
    node: { state: "Bound", reboots: 0, conditions: conditions(), ...node },
  },
});

// The demo's robots as they stand in the hall; 1-3 and 2-1 are empty.
const mockPlaces: Record<string, string> = {
  "s1u-01-x86": "1-2", "s1u-02-x86": "1-1", "s1u-03-x86": "1-4", "s1u-04-x86": "1-5", "s1u-05-x86": "2-2",
  "s1u-06-x86": "2-4", "s1u-07-x86": "2-3",
};

const site = (
  cluster_id: string,
  node_name: string,
  index: number,
  labels: Record<string, string>,
  extra: Partial<SiteNode> = {},
): SiteNode => ({
  cluster_id,
  node_name,
  online: true,
  labels: mockPlaces[node_name] ? { ...labels, "rlark.io/robot-place": mockPlaces[node_name] } : labels,
  network: { public_key: publicKey(index), links: [], link_summary: "" },
  ...extra,
});

const admission = (
  cluster_id: string,
  node_name: string,
  index: number,
  labels: Record<string, string> = robot,
  state: NodeAdmission["state"] = "Joined",
): NodeAdmission => ({
  cluster_id,
  node_name,
  state,
  labels,
  expires_at: ago(state === "Joined" ? -86400 : 86400),
  issued_by: "admin",
  public_key: publicKey(index),
  tunnel_address: `10.254.240.${20 + index}`,
  ssh_login: `astri@10.254.240.${20 + index}:22`,
  ssh_host_key: `SHA256:h3GxpQ5FwUu32tTMo0sErSj72l9aW1L1f85A7eD3Kr${index}`,
});

const readyRobot = { ...robot, "rlark.io/power-state": "ready", "rlark.io/power-desired": "ready", "rlark.io/self-check-state": "ok" };
const allCamerasOk = { head: camera("ok"), torso: camera("ok"), wrist_left: camera("ok"), wrist_right: camera("ok") };

// Enough healthy robots for a full 3×3 wall, on top of s1u-01 (healthy) and the two faulted machines.
const wall = Array.from({ length: 8 }, (_, offset) => ({ name: `s1u-${String(offset + 4).padStart(2, "0")}-x86`, index: 10 + offset }));

export const mockStations: StationItem[] = [
  station(cloud, "10-0-2-57", 0, { bootTime: ago(14 * 86400), lastSeenTime: ago(33) }),
  station(cloud, "10-0-2-196", 1, { bootTime: ago(2 * 86400 + 14400), lastSeenTime: ago(16), reboots: 1 }),
  station(local, "office-hub-1", 2, {
    bootTime: ago(3 * 86400 + 14400),
    lastSeenTime: ago(24),
    reboots: 2,
    conditions: conditions({ NetworkVerified: ["False", "ProbeUnavailable", "The last probe did not get through.", 31] }, 24),
  }),
  station(local, "office-hub-2", 3, { bootTime: ago(4 * 86400 + 14400), lastSeenTime: ago(32) }),
  station(robotCluster, "lab-hub", 4, { bootTime: ago(5 * 86400 + 14400), lastSeenTime: ago(40), reboots: 1 }),
  station(robotCluster, "s1u-01-x86", 5, { bootTime: ago(6 * 86400 + 14400), lastSeenTime: ago(48), reboots: 2 }),
  station(robotCluster, "s1u-02-x86", 6, {
    state: "Offline",
    lastSeenTime: ago(2 * 3600),
    conditions: conditions({
      Observed: ["Unknown", "ReportStale", "The node has not reported recently."],
      IdentityMatched: ["Unknown", "AwaitingReport", "Waiting for the node to report."],
      NetworkVerified: ["Unknown", "AwaitingProbe", "No probe result is available."],
      RLarkLinked: ["Unknown", "ObservationMissing", "Waiting for the node to report."],
    }, 7200),
  }),
  // A different node reported under s1u-03's name: its observed UID is not the bound one.
  station(
    robotCluster,
    "s1u-03-x86",
    7,
    {
      state: "Conflict",
      lastSeenTime: ago(64),
      reboots: 1,
      conditions: conditions({
        IdentityMatched: ["False", "NodeUIDChanged", "A node with this name reported a different UID.", 58],
        NetworkVerified: ["False", "ProbeUnavailable", "No successful probe result is available.", 41],
        RLarkLinked: ["False", "IdentityConflict", "A node with this name reported a different UID.", 58],
        Rebooted: ["True", "BootTimeChanged", "A boot time change was detected.", 78],
      }),
    },
    uid(8),
  ),
  ...wall.map(({ name, index }) =>
    station(robotCluster, name, index, { bootTime: ago((index + 1) * 86400), lastSeenTime: ago(20 + index) }),
  ),
];

export const mockSiteNodes: SiteNode[] = [
  site(cloud, "10-0-2-57", 0, cp),
  site(cloud, "10-0-2-196", 1, {}),
  site(local, "office-hub-1", 2, cp),
  site(local, "office-hub-2", 3, {}),
  site(robotCluster, "lab-hub", 4, cp),
  site(robotCluster, "s1u-01-x86", 5, readyRobot, { cameras: cameras({ ...allCamerasOk, wrist_left: camera("slow", { fps: 7 }) }) }),
  site(
    robotCluster,
    "s1u-02-x86",
    6,
    { ...robot, "rlark.io/power-state": "powered", "rlark.io/power-desired": "ready", "rlark.io/self-check-state": "pending" },
    { online: false, cameras: cameras({ head: camera("stale"), torso: camera("absent") }) },
  ),
  site(
    robotCluster,
    "s1u-03-x86",
    7,
    {
      ...robot,
      "rlark.io/power-state": "estop",
      "rlark.io/power-desired": "off",
      "rlark.io/self-check-state": "failed",
      "rlark.io/maintenance-state": "waiting",
    },
    {
      cameras: cameras({
        head: camera("ok"),
        torso: camera("stale", { step: 3, attempts: 4, last_result: "USB reset did not hold", diagnosis: "Orbbec camera on USB 2.1" }),
      }),
    },
  ),
  ...wall.map(({ name, index }) => site(robotCluster, name, index, readyRobot, { cameras: cameras(allCamerasOk) })),
];

export const mockAdmissions: NodeAdmission[] = [
  admission(cloud, "10-0-2-57", 0, cp),
  admission(local, "office-hub-1", 2, cp),
  admission(local, "office-hub-2", 3, {}, "Expired"),
  admission(robotCluster, "s1u-01-x86", 5),
  admission(robotCluster, "s1u-02-x86", 6),
  admission(robotCluster, "s1u-03-x86", 7, robot, "Redeemed"),
  ...wall.map(({ name, index }) => admission(robotCluster, name, index)),
];

const correction = (x: number, y: number, z: number, turn: number) => [
  [Math.cos(turn), -Math.sin(turn), 0, x],
  [Math.sin(turn), Math.cos(turn), 0, y],
  [0, 0, 1, z],
  [0, 0, 0, 1],
];
const passedRecord: CalibrationRecord = {
  date: "2026-12-28",
  cameras: {
    head: { correction: correction(0.003, 0.002, 0.002, 0.028), residual_mm: 0.7 },
    left_wrist: { correction: correction(0.002, 0.001, -0.004, 0.017), residual_mm: 1.3 },
    right_wrist: { correction: correction(-0.002, 0.002, -0.004, 0.019), residual_mm: 2.6 },
  },
  rejected: {},
};
const calibrationRound = (n: number, record: CalibrationRecord | null): CalibrationRound => ({
  id: `5f0c1d2${n}-7a41-4c55-9d0e-2b7c9e6f1a0${n}`,
  place: "1-2", holder: "mock-run", episode: `mock-episode-${n}`, code: "mock",
  method: "the tags on the hands for the head, the desk sheet for the wrists", created_by: "fleet-runner",
  started_at: ago(n * 3600), finished_at: record && ago(n * 3600 - 180),
  passed: record !== null && !Object.keys(record.rejected ?? {}).length, record,
});

// The rounds of the robots whose cameras the demo tells of, the newest first: one that passed, one whose last finished
// round failed a camera and whose newest has no result yet, and one never calibrated.
export const mockCalibrations: Record<string, CalibrationRound[]> = {
  "s1u-01-x86": [calibrationRound(1, passedRecord)],
  "s1u-04-x86": [
    calibrationRound(2, null),
    calibrationRound(3, { ...passedRecord, rejected: { right_wrist: "off by 8.4 mm where it was tested, over 5 mm" } }),
  ],
  "s1u-05-x86": [],
};

const target = { left: { xyz: [0.42, 0.18, 0.95], rotation: [[1, 0, 0], [0, 1, 0], [0, 0, 1]] } };
export const mockCalibrationPoses: CalibrationPose[] = [
  {
    number: 1,
    record: {
      tries: [{
        target,
        action: Array.from({ length: 40 }, (_, step) => Array.from({ length: 29 }, (_, i) => Math.sin(step / 40 + i))),
        state: Array.from({ length: 29 }, (_, i) => Math.sin(1 + i)),
        measured: Array.from({ length: 29 }, (_, i) => Math.sin(1.002 + i)),
        joints: Array.from({ length: 18 }, (_, i) => Math.cos(i)),
        tags: { head: [{ id: 20, pixels: [[612.4, 388.1], [655.9, 390.2], [653.7, 433.8], [610.2, 431.6]] }], left_wrist: [] },
      }],
      read: ["head read the left tag"],
    },
    pictures: ["head_1", "left_wrist_1", "right_wrist_1"],
  },
  { number: 2, record: { tries: [{ target, refused: "the left arm stops 3 cm short" }], read: [] }, pictures: [] },
];

export const mockStationCameraReport = (nodeName: string) => {
  const entry = mockSiteNodes.find((node) => node.node_name === nodeName);
  return entry?.cameras ? JSON.parse(entry.cameras) : { state: "ok", cameras: {}, updated_at: Math.floor(now / 1000) };
};

export const mockStationCameraFrame = (view: string) =>
  `<svg xmlns="http://www.w3.org/2000/svg" width="640" height="360"><rect width="640" height="360" fill="#172534"/><path d="M0 360 192 190h256l192 170Z" fill="#394957"/><text x="28" y="64" fill="#7dd3fc" font-size="34">${view}</text><text x="28" y="104" fill="#9ca8ba" font-size="20">mock frame</text></svg>`;
