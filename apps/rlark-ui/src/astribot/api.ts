// The console's requests to the Gateway's routes of stations, robots and their nodes. Clusters, the site network, joining
// machines and image registries have files of their own beside this one; backend.ts keeps RLark's own requests.
import { request, requestJson, withQuery } from "../api.js";
import type { CRDNode } from "../types.js";
import type { StationBodyState } from "./lib/bodyCapabilities.js";
import type { CalibrationPose, CalibrationRound } from "./lib/robotCalibration.js";
import type { RobotHolder } from "./lib/robotHolder.js";
import type { RobotPowerDesired } from "./lib/robotPower.js";
import type { RobotVR } from "./lib/robotVR.js";

// The Gateway's routes of one management-plane Node and of one station. What a call reads or writes is spelled where it
// is made: rlarkctl's coverage test reads the console's requests out of this source.
const nodePath = (node: string) => `/api/v1/rlinf.io/v1alpha1/nodes/${encodeURIComponent(node)}`;
const stationPath = (name: string) => `/api/v1/station/stations/${encodeURIComponent(name)}`;

// A removal of what a name stands for: a Node, or only what RLark keeps of it.
const postRemoval = (clusterID: string, nodeName: string, requestID: string, target: { node_uid?: string; record_only?: true }) =>
  requestJson<NodeOperation>("/api/v1/station/node-operations", {
    method: "POST",
    body: { cluster_id: clusterID, request_id: requestID, action: "Remove", node_name: nodeName, ...target },
  });

export interface Condition {
  type: string;
  status: string;
  reason?: string;
  message?: string;
  lastTransitionTime?: string;
}

// A page of a Station API list: continue asks for the next.
type Page<T> = { items: T[]; continue?: string };
export interface StationListQuery extends Record<string, string | boolean | undefined> {
  cluster_id?: string; limit?: string; continue?: string; q?: string; phase?: string; model?: string;
  zone?: string; powerState?: string; occupancy?: string; alertOnly?: boolean | string; sort?: string;
}

// A site node: the NetworkEnrollment of the node its name is, as GET /api/v1/station/stations lists it.
export interface StationItem {
  metadata: {
    name: string;
    namespace: string;
    uid: string;
    labels?: Record<string, string>;
    annotations?: Record<string, string>;
  };
  spec: {
    nodeUID: string;
    clusterID?: string;
    publicKey?: string;
    // The node was removed: the record stays until it is deleted or the node is admitted again.
    retired?: boolean;
  };
  status?: {
    phase?: "Pending" | "Enrolled" | "Rejected";
    role?: "Hub" | "Leaf";
    relay?: string;
    site?: string;
    tunnelAddress?: string;
    // The node's last report; nodeUID and systemUUID are the Node's that made it.
    observation?: {
      nodeUID: string;
      systemUUID?: string;
      reportedAt?: string;
      bootTime?: string;
      identity?: { category?: "Robot" | "Server" };
      probes?: { target: string; via?: string; ok: boolean; rttMs?: number; responseUs?: number }[];
      wireguard?: {
        interface?: string;
        publicKey?: string;
        peers?: { name: string; latestHandshake?: string; receivedBytes?: number; sentBytes?: number }[];
      };
    };
    node?: {
      state?: "Bound" | "Offline" | "Conflict" | "Retired";
      bootTime?: string;
      lastSeenTime?: string;
      reboots?: number;
      conditions?: Condition[];
      powerState?: string;
      controlsReady?: boolean;
      holdReady?: boolean;
      restartReady?: boolean;
    };
  };
}

export interface StationRunningImage {
  namespace: string;
  pod: string;
  container: string;
  image: string;
  imageID?: string;
}

export interface NodeOperation {
  // annotations: what a removal's PowerOff stage found (station.rlark.io/power-off).
  metadata: { name: string; namespace: string; annotations?: Record<string, string>; creationTimestamp: string; uid?: string };
  spec: { action: "Join" | "Remove"; nodeName: string; clusterID?: string; requestID?: string; nodeUID?: string };
  status?: {
    phase?: "Pending" | "Running" | "Blocked" | "Succeeded" | "Failed";
    stage?: string;
    conditions?: Condition[];
  };
}

export const stationsApi = {
  list(query: StationListQuery = {}, signal?: AbortSignal) {
    const { powerState, alertOnly, ...rest } = query;
    const filters = { ...rest, power_state: powerState, alert_only: alertOnly };
    return requestJson<Page<StationItem>>(withQuery("/api/v1/station/stations", filters), { signal });
  },
  bodyState(name: string, clusterID: string, nodeUID: string, signal: AbortSignal) {
    return requestJson<StationBodyState>(withQuery(`${stationPath(name)}/body-state`, { cluster_id: clusterID, node_uid: nodeUID }), { signal });
  },
  runningImages(name: string, clusterID: string, nodeUID: string, signal?: AbortSignal) {
    const target = { cluster_id: clusterID, node_uid: nodeUID };
    return requestJson<{ items: StationRunningImage[] }>(withQuery(`${stationPath(name)}/running-images`, target), { signal });
  },
  listNodeOperations(clusterID: string, signal?: AbortSignal, pageToken?: string) {
    const page = { cluster_id: clusterID, limit: 100, continue: pageToken };
    return requestJson<Page<NodeOperation>>(withQuery("/api/v1/station/node-operations", page), { signal });
  },
  getNodeOperation(name: string, clusterID: string, signal?: AbortSignal) {
    return requestJson<NodeOperation>(withQuery(`/api/v1/station/node-operations/${encodeURIComponent(name)}`, { cluster_id: clusterID }), { signal });
  },
  // Removes whatever is under the name: the Node its cluster has (nodeUID names the instance RLark verified, when
  // it has one), or, when its cluster has none, what RLark keeps of the name.
  removeNode(clusterID: string, nodeName: string, requestID: string, nodeUID?: string) {
    return postRemoval(clusterID, nodeName, requestID, nodeUID ? { node_uid: nodeUID } : {});
  },
  // Clears what RLark keeps of a name that has no Node; refused when its cluster has one.
  clearNodeRecord(clusterID: string, nodeName: string, requestID: string) {
    return postRemoval(clusterID, nodeName, requestID, { record_only: true });
  },
  // Deletes the record of a removed node, of a node in Conflict, or of a name no node reports under and RLark has
  // no Node of.
  forgetConflictingStation(name: string, clusterID: string, recordUID: string) {
    return request(
      withQuery(`${stationPath(name)}/conflict`, {
        cluster_id: clusterID,
        record_uid: recordUID,
      }),
      { method: "DELETE" },
    );
  },
  deleteStation(name: string, clusterID: string) {
    return request(withQuery(stationPath(name), { cluster_id: clusterID }), { method: "DELETE" });
  },
  // Every Node as it is, then each change of one the moment it happens, told to onEvent until the stream ends or signal.
  async followNodes(onEvent: (event: NodeEvent) => void, signal: AbortSignal) {
    const reader = (await request("/api/v1/station/node-events", { signal })).body!.pipeThrough(new TextDecoderStream()).getReader();
    let rest = "";
    for (;;) {
      const { done, value } = await reader.read();
      if (done) return;
      const lines = (rest + value).split("\n");
      rest = lines.pop()!;
      for (const line of lines) if (line) onEvent(JSON.parse(line) as NodeEvent);
    }
  },
  // The desired power of robots, which their Addon converges on; the Gateway records who set it. 409 "superseded": a
  // later request was written first.
  setRobotPower(robots: RobotRef[], desired: RobotPowerDesired) {
    return requestJson<RobotResult[]>("/api/v1/rlinf.io/v1alpha1/robots/power", { method: "PUT", body: { desired, robots } });
  },
  // Who is to hold a robot: its vendor's software or RLark.
  // offline: a return of a robot that does not answer, whose handover on the robot RLark does once it answers again.
  setRobotHolder(node: string, namespace: string, holder: RobotHolder, offline = false) {
    return request(withQuery(`${nodePath(node)}/robot-holder`, { namespace }), { method: "PUT", body: offline ? { holder, offline } : { holder } });
  },
  // Toggle a robot's locate call: a red lamp, with a voice every 10 s unless its calls are muted.
  setRobotCall(node: string, namespace: string, active: boolean) {
    return request(withQuery(`${nodePath(node)}/robot-call`, { namespace }), { method: "PUT", body: { active } });
  },
  // Set desired call mute state on a robot Node (rlark.io/robot-call-mute): true = red lamp only, false = lamp + voice.
  setRobotCallMute(node: string, namespace: string, muted: boolean) {
    return request(withQuery(`${nodePath(node)}/robot-call-mute`, { namespace }), { method: "PUT", body: { muted } });
  },
  // Set desired pose state on a robot Node (rlark.io/robot-pose, the Gateway writes "home.<when>"): "home" = keep at HOME when idle, "" = any pose.
  setRobotPose(node: string, namespace: string, desired: "" | "home") {
    return request(withQuery(`${nodePath(node)}/robot-pose`, { namespace }), { method: "PUT", body: { desired } });
  },
  // Where in the hall a robot stands (rlark.io/robot-place), "row-number"; "" takes it off. 409: another robot is there.
  setRobotPlace(node: string, namespace: string, place: string) {
    return request(withQuery(`${nodePath(node)}/robot-place`, { namespace }), { method: "PUT", body: { place } });
  },
  // The newest rounds of a robot's camera calibration. 409: the serial of its body is not known; 404 NOT_CONFIGURED: the
  // Gateway has no database.
  calibrations(node: string, namespace: string, signal: AbortSignal) {
    return requestJson<{ items: CalibrationRound[] }>(withQuery(`${nodePath(node)}/calibrations`, { namespace }), { signal });
  },
  calibration(node: string, namespace: string, id: string, signal: AbortSignal) {
    return requestJson<{ round: CalibrationRound; poses: CalibrationPose[] }>(
      withQuery(`${nodePath(node)}/calibrations/${encodeURIComponent(id)}`, { namespace }),
      { signal },
    );
  },
  async calibrationPicture(node: string, namespace: string, id: string, pose: number, picture: string, signal: AbortSignal) {
    const path = `${nodePath(node)}/calibrations/${encodeURIComponent(id)}/poses/${pose}/pictures/${encodeURIComponent(picture)}`;
    return (await request(withQuery(path, { namespace }), { signal })).blob();
  },
  // The finished round that is in force; "" is none, for a camera that was changed or knocked.
  setCalibration(node: string, namespace: string, id: string) {
    return request(withQuery(`${nodePath(node)}/calibration`, { namespace }), { method: "PUT", body: { id } });
  },
  // A whole-machine restart is a one-shot Node label, not a command: the Gateway writes it once it has checked the
  // robot's holder, enrollment and member Node; the robot's node tuner runs it once per value, under its node-profile,
  // emergency-stop and fault guards, and reports the outcome in rlark.io/restart-request-state. Only this label is written; the claim holder's rlark.io/robot-restart annotation is
  // never touched, and no Wake-on-LAN or shell path is involved. The resourceVersion of the read that passed the
  // outstanding-request check makes the write conditional: a 409 means another request changed the Node first.
  requestRestart(node: string, namespace: string, requestID: string, resourceVersion: string, nodeUID: string) {
    return request(withQuery(`${nodePath(node)}/machine-restart`, { namespace }), {
      method: "POST", body: { request_id: requestID, node_uid: nodeUID, resource_version: resourceVersion },
    });
  },
  // Home (初始姿势) in one press, or its stop (administrator or operator). A home that is given up by signal starts no
  // robot the Gateway had not told yet. Home: 202 started, 409 refused, 502 not started, 504 unknown (it may move).
  // Stop: 200 taken, anything else unconfirmed.
  robotPose(robots: RobotRef[], action: "home" | "stop", signal?: AbortSignal) {
    return requestJson<RobotResult[]>("/api/v1/rlinf.io/v1alpha1/robots/pose", { method: "POST", signal, body: { action, robots } });
  },
  robotRollCall(
    robot: RobotRef & { node_uid: string },
    action: "roll_call" | "roll_call_stop" | "roll_call_status",
    requestID: string,
    signal?: AbortSignal,
  ) {
    return requestJson<RobotRollCallResult[]>("/api/v1/rlinf.io/v1alpha1/robots/pose", {
      method: "POST", signal, body: { action, request_id: requestID, robots: [robot] },
    });
  },
};

export interface NodeEvent {
  type: "ADDED" | "MODIFIED" | "DELETED";
  node: CRDNode;
}

export interface RobotRef {
  namespace: string;
  name: string;
}

// What became of one robot of a batch: an HTTP status, and why when it was not done.
export interface RobotResult extends RobotRef {
  status: number;
  reason: string;
}

export type RobotRollCallPhase = "homing" | "nodding" | "answering" | "stopping" | "stop_unconfirmed" | "closed" | "failed";

export interface RobotRollCallResult extends RobotResult {
  request_id?: string;
  phase?: RobotRollCallPhase;
}

// A Node's display name: an empty one clears it; its metadata.name never changes.
export const displayNameApi = {
  node(name: string, namespace: string, displayName: string) {
    return requestJson<CRDNode>(withQuery(`${nodePath(name)}/display-name`, { namespace }), {
      method: "PUT",
      body: { displayName },
    });
  },
};

// Every robot's ssh keys as its x86 and Orin publish them (GET /api/v1/robot-ssh), and the same as an ssh_config or
// known_hosts. The keys on the SSH key page log in to every one of them.
export interface RobotSSHKeys { account: string; address?: string; host: string[]; clients: string[] }
export interface RobotSSH {
  name: string;
  namespace: string;
  displayName?: string;
  address: string;
  x86: RobotSSHKeys | null;
  orin: RobotSSHKeys | null;
  vr: RobotVR | null;
}
export const robotSSHApi = {
  list(signal?: AbortSignal) {
    return requestJson<{ items: RobotSSH[] }>("/api/v1/robot-ssh", { signal });
  },
  async text(format: "ssh_config" | "known_hosts", signal?: AbortSignal) {
    return (await request(withQuery("/api/v1/robot-ssh", { format }), { signal })).text();
  },
};

// The sheets of the place tags to print (GET /api/v1/place-tags): the gripper tags of the first rows (pdf), or the desk
// sheet (desk).
export const placeTagsApi = {
  async sheet(format: "pdf" | "desk", rows: number) {
    return (await request(withQuery("/api/v1/place-tags", { format, rows }))).blob();
  },
};

export type HostMetric = "cpu" | "temperature" | "memory" | "systemDisk";
export type HostSummary = Record<HostMetric, number | null> & {
  member_uid: string;
  observed_at: number;
  cores?: Record<string, number>;
};
export type HostHistory = {
  member_uid: string;
  start: number;
  step: number;
  values: (number | null)[];
};

export function readHost(node: string, namespace: string, signal: AbortSignal) {
  return requestJson<{ nodes: Record<string, HostSummary> }>(
    withQuery(`${nodePath(node)}/hardware-summary`, { namespace }),
    { signal },
  );
}

export function readTrend(node: string, namespace: string, metric: HostMetric, hours: number, signal: AbortSignal) {
  return requestJson<HostHistory>(
    withQuery(`${nodePath(node)}/hardware-history`, { namespace, metric, hours }),
    { signal },
  );
}
