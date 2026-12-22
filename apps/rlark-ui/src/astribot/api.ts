import type { RobotHolder } from "./lib/robotHolder";
import type { RobotVR } from "./lib/robotVR.js";
// The console's requests to the Gateway routes this fork adds. backend.ts keeps RLark's own.
import { ApiError, request, requestJson, withQuery } from "../api.js";
import { webBase } from "./lib/webBase.js";
import { nodesApi } from "../backend.js";
import { withSlashes } from "./lib/slashes.js";
import type {IssuedNodeAdmission, NodeAdmission, SiteNode} from "./lib/siteNodeDisplay.js";
import type {RobotPowerDesired} from "./lib/robotPower.js";
import { type NodeClassAccess, type MachineList, type AdmittedMachine } from "./lib/machine.js";
import type { NodeJoin } from "./lib/nodeJoin.js";
import type { ClusterProvision, NewClusterForm } from "./lib/clusterProvision.js";
import type { BodyCapabilities, StationBodyState } from "./lib/bodyCapabilities.js";
import type { CRDNode } from "../types.js";
import { RESTART_REQUEST_LABEL } from "./lib/nodeRestart.js";
import { parseStationSummary } from "./lib/stationFleet.js";
import { bilingual } from "./i18n.js";

// What a failed read of a registry says to the person browsing it.
export function registryError(error: unknown, zh: boolean): string {
  const t = bilingual(zh);
  if (error instanceof ApiError && error.status === 403) {
    return t("浏览镜像仓库需要管理员权限。", "Registry browsing requires administrator access.");
  }
  return t(
    "读取仓库失败，请检查 Gateway 白名单、网络、证书和仓库认证后重试。",
    "Cannot read the registry. Check the Gateway allowlist, network, certificate and registry credentials, then retry.",
  );
}

interface Condition {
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
    uid?: string;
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

export type StationSummaryPhase = "Bound" | "Offline" | "Conflict" | "Retired" | "Unknown";

export interface StationClusterSummary {
  clusterId: string;
  namespace: string;
  total: number;
  robots: number;
  bound: number;
  offline: number;
  conflict: number;
  alerts: number;
  driverReady: number;
  cameraFault: number;
}

export interface StationSummary {
  total: number;
  robots: number;
  otherNodes: number;
  byPhase: Record<StationSummaryPhase, number>;
  alerts: number;
  driverReady: number;
  cameraFault: number;
  occupied: number;
  clusters: StationClusterSummary[];
  generatedAt?: string;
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
  metadata: { name: string; namespace: string; annotations?: Record<string, string>; creationTimestamp?: string; uid?: string };
  spec: { action: "Join" | "Remove"; nodeName: string; clusterID?: string; requestID?: string; nodeUID?: string };
  status?: {
    phase?: "Pending" | "Running" | "Blocked" | "Succeeded" | "Failed";
    stage?: string;
    conditions?: Condition[];
  };
}

// A cluster's type, the Cluster's label rlark.io/cluster-type; the Gateway's cluster list and detail (ClusterInfo)
// carry it as clusterType, absent on a cluster whose type was never set. Not the official ClusterInfo.type
// (Cloud / Embodied / Hybrid, from its nodes). A Node's kind stays the official rlark.io/node-category-* label.
export type ClusterType = "gpu" | "robot";
export const clusterTypes: { value: ClusterType; zh: string; en: string }[] = [
  { value: "gpu", zh: "GPU 集群", en: "GPU cluster" },
  { value: "robot", zh: "机器人集群", en: "Robot cluster" },
];
export type WithClusterType = { clusterType?: ClusterType };

// An administrator's change to an existing cluster: its display name, its type, or where it is (the Cluster's
// annotation rlark.io/city, which its nodes show unless one names its own place). An empty value clears it; the
// answer is the cluster as GET /api/v1/clusters/{id} gives it.
export async function putClusterField<T = unknown>(
  id: string,
  field: "display-name" | "cluster-type" | "location",
  body: { displayName: string } | { clusterType: ClusterType } | { location: string },
) {
  const response = await requestJson<{ data?: T }>(`/api/v1/clusters/${encodeURIComponent(id)}/${field}`, { method: "PUT", body });
  return response.data;
}

export const clusterProvisionsApi = {
  // Newest first; the Gateway answers by name.
  async list() {
    const response = await requestJson<{ data?: ClusterProvision[] }>("/api/v1/cluster-provisions");
    const created = (provision: ClusterProvision) => Date.parse(provision.metadata!.creationTimestamp!);
    return (response.data ?? []).sort((a, b) => created(b) - created(a));
  },
  // The new cluster's name, left empty, is rlark-<site>-<clusterType>.
  async create(form: NewClusterForm & { clusterType: ClusterType }) {
    const response = await requestJson<{ data: ClusterProvision }>("/api/v1/cluster-provisions", {
      method: "POST",
      body: {
        type: form.clusterType,
        site: form.site.trim(),
        cluster: form.cluster.trim(),
        ...(form.joinBy === "code" ? { node_name: form.nodeName.trim() } : {
          address: form.address.trim(),
          port: Number(form.port),
          user: form.user.trim(),
          password: form.password,
          ...(form.tunnelEndpoint.trim() ? { tunnel_endpoint: form.tunnelEndpoint.trim() } : {}),
        }),
      },
    });
    return response.data;
  },
  // A code for the machine that becomes the new cluster's control plane; an earlier one stops working.
  code(name: string, ttlSeconds: number) {
    return requestJson<IssuedNodeAdmission>(`/api/v1/cluster-provisions/${encodeURIComponent(name)}/code`, { method: "POST", body: { ttl_seconds: ttlSeconds } });
  },
  async retry(name: string, password: string, user: string) {
    const response = await requestJson<{ data: ClusterProvision }>(
      `/api/v1/cluster-provisions/${encodeURIComponent(name)}/retry`,
      { method: "POST", body: { password, user: user.trim() } },
    );
    return response.data;
  },
};

export const stationsApi = {
  list(query: StationListQuery = {}, signal?: AbortSignal) {
    const { powerState, alertOnly, ...rest } = query;
    return requestJson<Page<StationItem>>(withQuery("/api/v1/station/stations", { ...rest, power_state: powerState, alert_only: alertOnly }), { signal });
  },
  async summary(clusterId?: string, signal?: AbortSignal): Promise<StationSummary | undefined> {
    const response = await requestJson<unknown>(withQuery("/api/v1/station/summary", { cluster_id: clusterId }), { signal });
    return parseStationSummary(response);
  },
  bodyState(name: string, clusterID: string, nodeUID: string, signal: AbortSignal) {
    const path = `/api/v1/station/stations/${encodeURIComponent(name)}/body-state`;
    return requestJson<StationBodyState>(withQuery(path, { cluster_id: clusterID, node_uid: nodeUID }), { signal });
  },
  runningImages(name: string, clusterID: string, nodeUID: string, signal?: AbortSignal) {
    const path = `/api/v1/station/stations/${encodeURIComponent(name)}/running-images`;
    return requestJson<{ items: StationRunningImage[] }>(withQuery(path, { cluster_id: clusterID, node_uid: nodeUID }), { signal });
  },
  listNodeOperations(clusterID: string, signal?: AbortSignal, pageToken?: string) {
    return requestJson<Page<NodeOperation>>(withQuery("/api/v1/station/node-operations", { cluster_id: clusterID, limit: 100, continue: pageToken || undefined }), { signal });
  },
  getNodeOperation(name: string, clusterID: string, signal?: AbortSignal) {
    return requestJson<NodeOperation>(withQuery(`/api/v1/station/node-operations/${encodeURIComponent(name)}`, { cluster_id: clusterID }), { signal });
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
    return request(withQuery(`/api/v1/rlinf.io/v1alpha1/nodes/${encodeURIComponent(node)}/robot-holder`, { namespace }), { method: "PUT", body: offline ? { holder, offline } : { holder } });
  },
  // Toggle a robot's locate call: a red lamp, with a voice every 10 s unless its calls are muted.
  setRobotCall(node: string, namespace: string, active: boolean) {
    return request(withQuery(`/api/v1/rlinf.io/v1alpha1/nodes/${encodeURIComponent(node)}/robot-call`, { namespace }), { method: "PUT", body: { active } });
  },
  // Set desired call mute state on a robot Node (rlark.io/robot-call-mute): true = red lamp only, false = lamp + voice.
  setRobotCallMute(node: string, namespace: string, muted: boolean) {
    return request(withQuery(`/api/v1/rlinf.io/v1alpha1/nodes/${encodeURIComponent(node)}/robot-call-mute`, { namespace }), { method: "PUT", body: { muted } });
  },
  // Set desired pose state on a robot Node (rlark.io/robot-pose, the Gateway writes "home.<when>"): "home" = keep at HOME when idle, "" = any pose.
  setRobotPose(node: string, namespace: string, desired: "" | "home") {
    return request(withQuery(`/api/v1/rlinf.io/v1alpha1/nodes/${encodeURIComponent(node)}/robot-pose`, { namespace }), { method: "PUT", body: { desired } });
  },
  // A whole-machine restart is a one-shot Node label, not a command: the robot's node tuner runs it once per value,
  // under its node-profile, emergency-stop and fault guards, and reports the outcome in
  // rlark.io/restart-request-state. Only this label is written; the claim holder's rlark.io/robot-restart annotation is
  // never touched, and no Wake-on-LAN or shell path is involved. The resourceVersion of the read that passed the
  // outstanding-request check makes the write conditional: a 409 means another request changed the Node first.
  requestRestart(node: string, namespace: string, requestID: string, resourceVersion?: string, nodeUID?: string) {
    if (webBase() === "/rlark") {
      return request(withQuery(`/api/v1/rlinf.io/v1alpha1/nodes/${encodeURIComponent(node)}/machine-restart`, { namespace }), {
        method: "POST", body: { request_id: requestID, node_uid: nodeUID, resource_version: resourceVersion },
      });
    }
    // Unconfirmed production state: internal console (webBase() === "") has not been verified to expose
    // POST /machine-restart on its Gateway/nginx route, so internal admin keeps the raw Node-label PATCH.
    return nodesApi.patch(node, {
      metadata: {
        labels: { [RESTART_REQUEST_LABEL]: requestID },
        ...(resourceVersion ? { resourceVersion } : {}),
      },
    }, namespace);
  },
  // Home (初始姿势) in one press, or its stop (administrator or operator). A home that is given up by signal starts no
  // robot the Gateway had not told yet. Home: 202 started, 409 refused, 502 not started, 504 unknown (it may move).
  // Stop: 200 taken, anything else unconfirmed.
  robotPose(robots: RobotRef[], action: "home" | "stop", signal?: AbortSignal) {
    return requestJson<RobotResult[]>("/api/v1/rlinf.io/v1alpha1/robots/pose", { method: "POST", signal, body: { action, robots } });
  },
  robotRollCall(robot: RobotRef & { node_uid: string }, action: "roll_call" | "roll_call_stop" | "roll_call_status", requestID: string, signal?: AbortSignal) {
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

export interface SiteNetworkMember {
  clusterID: string;
  nodeName: string;
  role: string;
  site: string;
  address: string;
}

export interface SiteNetworkNodeClass {
  name: string;
  hasAccess: boolean;
  hasDiscovery: boolean;
  entryPort?: number;
  hostKeyFingerprints?: string[];
}

export interface SiteNetworkDiscovery {
  enabled: boolean;
  ranges: string[];
  intervalSeconds: number;
  from: { clusterID: string; nodeName: string };
  includeUnclassified?: boolean;
  sshPorts?: number[];
}

export interface SiteNetworkSite {
  name: string;
  clusters: string[];
  discovery?: SiteNetworkDiscovery;
}

export interface SiteNetworkView {
  resourceVersion: string;
  generation: number;
  sites: SiteNetworkSite[];
  members: SiteNetworkMember[];
  nodeClasses: SiteNetworkNodeClass[];
  status: {
    observedGeneration?: number;
    members?: number;
    unreachable?: string[];
    conditions?: Condition[];
  };
}

export interface SiteNetworkDiscoveryInput {
  resourceVersion: string;
  discovery: SiteNetworkDiscovery | null;
}

export interface SiteDiscoveryScan {
  id: string;
  startedAt: string;
  phase: "Running" | "Succeeded" | "Failed" | "TimedOut";
  total: number;
  completed: number;
  failed: number;
}

const discoveryScanPath = (site: string) => `/api/v1/station/site-network/sites/${encodeURIComponent(site)}/scan`;

// What an administrator declares of the site network; a node's other fields are kept as they are.
export interface SiteNetworkSpec {
  resourceVersion: string;
  nodes: { clusterID: string; nodeName: string; relay?: boolean; endpoints?: { address?: string; scope: string }[]; [field: string]: unknown }[];
}

export const siteNetworkApi = {
  spec() {
    return requestJson<SiteNetworkSpec>("/api/v1/station/site-network/spec");
  },
  updateSpec(spec: SiteNetworkSpec) {
    return requestJson<SiteNetworkSpec>("/api/v1/station/site-network/spec", { method: "PUT", body: { resourceVersion: spec.resourceVersion, nodes: spec.nodes } });
  },
  getScan(site: string, signal?: AbortSignal) {
    return requestJson<SiteDiscoveryScan | null>(discoveryScanPath(site), { signal });
  },
  startScan(site: string, id: string) {
    return requestJson<SiteDiscoveryScan>(discoveryScanPath(site), { method: "POST", body: { id } });
  },
  get(signal?: AbortSignal) {
    return requestJson<SiteNetworkView>("/api/v1/station/site-network", { signal });
  },
  updateDiscovery(site: string, input: SiteNetworkDiscoveryInput) {
    return requestJson<SiteNetworkView>(
      `/api/v1/station/site-network/sites/${encodeURIComponent(site)}/discovery`,
      { method: "PUT", body: input },
    );
  },
};

export interface RobotModelItem {
  name: string;
  displayName?: string;
  vendor?: string;
  description?: string;
  capabilities?: BodyCapabilities;
  references: { nodeClasses: number; nodes: number; machines: number; nodeAdmissions: number; nodeJoins: number };
}

export const robotModelsApi = {
  list(signal?: AbortSignal) {
    return requestJson<{ items: RobotModelItem[] }>("/api/v1/station/robot-models", { signal });
  },
  delete(name: string) {
    return request(`/api/v1/station/robot-models/${encodeURIComponent(name)}`, { method: "DELETE" });
  },
};

export const siteNodesApi = {
  list(clusterID: string, signal?: AbortSignal) {
    return requestJson<{ items: SiteNode[] }>(
      withQuery("/api/v1/site-nodes", { cluster_id: clusterID }),
      { signal },
    );
  },
};

// Joins over SSH: RLark logs in to the machine with the account given and joins it in stages, which the NodeJoin
// records; the password is sent with the request that starts or retries a join only.
export const nodeJoinsApi = {
  async list(clusterID: string, signal?: AbortSignal) {
    const response = await requestJson<{ items?: NodeJoin[] }>(withQuery("/api/v1/station/node-joins", { cluster_id: clusterID }), { signal });
    return response.items ?? [];
  },
  async create(input: {
    cluster_id: string;
    machine_name?: string;
    host_key?: string;
    host_key_algorithm?: string;
    machine_type?: "Robot" | "Server";
    machine_model?: string;
    labels?: Record<string, string>;
    address: string;
    port?: number;
    user: string;
    password: string;
    sudo_password?: string;
    node_name?: string;
    tunnel_endpoint?: string;
  }) {
    const response = await requestJson<{ data: NodeJoin }>("/api/v1/station/node-joins", { method: "POST", body: input });
    return response.data;
  },
  async retry(name: string, password: string, user: string, sudoPassword = "") {
    const response = await requestJson<{ data: NodeJoin }>(`/api/v1/station/node-joins/${encodeURIComponent(name)}/retry`, {
      method: "POST",
      body: { password, user: user.trim(), ...(sudoPassword ? { sudo_password: sudoPassword } : {}) },
    });
    return response.data;
  },
  async clear(name: string, password: string, user: string, machineGone: boolean, sudoPassword = "") {
    const response = await requestJson<{ steps?: string[] }>(`/api/v1/station/node-joins/${encodeURIComponent(name)}/clear`, {
      method: "POST",
      body: { password, user: user.trim(), machine_gone: machineGone, ...(sudoPassword ? { sudo_password: sudoPassword } : {}) },
    });
    return response.steps ?? [];
  },
};

// Join codes. The code is in the answer of issue and reissue only; the
// management plane keeps its hash.
export const nodeAdmissionsApi = {
  list(clusterID: string, signal?: AbortSignal) {
    return requestJson<{ items: NodeAdmission[] }>(
      withQuery("/api/v1/station/node-admissions", { cluster_id: clusterID }),
      { signal },
    );
  },
  issue(input: {
    cluster_id: string;
    node_name: string;
    site?: string;
    address?: string;
    uplink?: string;
    node_class?: string;
    machine?: { category: "Robot" | "Server"; model?: string; body?: string };
    labels?: Record<string, string>;
    taints?: string[];
    ttl_seconds?: number;
    public?: boolean;
  }) {
    return requestJson<IssuedNodeAdmission>("/api/v1/station/node-admissions", {
      method: "POST",
      body: input,
    });
  },
  reissue(name: string, clusterID: string) {
    return requestJson<IssuedNodeAdmission>(
      withQuery(`/api/v1/station/node-admissions/${encodeURIComponent(name)}/reissue`, { cluster_id: clusterID }),
      { method: "POST", body: {} },
    );
  },
  revoke(name: string, clusterID: string) {
    return requestJson<{ admission: NodeAdmission }>(
      withQuery(`/api/v1/station/node-admissions/${encodeURIComponent(name)}/revoke`, { cluster_id: clusterID }),
      { method: "POST" },
    );
  },
};

export const machinesApi = {
  // site scopes the list to the machines that site's hubs found; empty lists every site's.
  list(site = "", signal?: AbortSignal) {
    return requestJson<MachineList>(withQuery("/api/v1/station/machines", { site }), { signal });
  },
  admit(input: { cluster_id: string; machines: { name: string; number?: number }[]; node_class?: string; machine_type?: "Robot" | "Server"; machine_model?: string; model?: string; labels?: Record<string, string> }) {
    return requestJson<{ machines: AdmittedMachine[] }>("/api/v1/station/machines/admit", {
      method: "POST",
      body: input,
    });
  },
  // One retry of a robot that already joined this cluster. The Gateway returns 202 and the NodeOperation to follow;
  // the same request_id returns the same operation. No SSH password is sent.
  async rejoin(name: string, input: { cluster_id: string; request_id: string; robot_model?: string }, signal?: AbortSignal) {
    const response = await requestJson<{ data?: NodeOperation }>(
      `/api/v1/station/machines/${encodeURIComponent(name)}/rejoin`,
      { method: "POST", body: input, signal },
    );
    if (!response.data?.metadata?.name) throw new ApiError(502, "rejoin response has no operation", response);
    return response.data;
  },
  // Takes back a join or change of hands that stopped: a node stays one, another machine waits to be admitted again.
  withdraw(name: string) {
    return requestJson<{ name: string }>(`/api/v1/station/machines/${encodeURIComponent(name)}/withdraw`, { method: "POST", body: {} });
  },
  // The node's passwords of a NodeClass: written, never read back.
  setClassAccess(nodeClass: string, input: { node_password: string; sudo_password?: string }) {
    return requestJson<NodeClassAccess>(`/api/v1/station/node-classes/${encodeURIComponent(nodeClass)}/access`, {
      method: "PUT",
      body: input,
    });
  },
};

// Joining again and starting over (astribot/docs/install-join.md): a node removed by its name, a cluster's
// making cleared, a site node's record deleted.
export const selfHealApi = {
  // Removes whatever is under the name: the Node its cluster has (nodeUID names the instance RLark verified, when
  // it has one), or, when its cluster has none, what RLark keeps of the name.
  removeNode(clusterID: string, nodeName: string, requestID: string, nodeUID?: string) {
    return requestJson<NodeOperation>("/api/v1/station/node-operations", {
      method: "POST",
      body: { cluster_id: clusterID, request_id: requestID, action: "Remove", node_name: nodeName, ...(nodeUID ? { node_uid: nodeUID } : {}) },
    });
  },
  // Clears what RLark keeps of a name that has no Node; refused when its cluster has one.
  clearNodeRecord(clusterID: string, nodeName: string, requestID: string) {
    return requestJson<NodeOperation>("/api/v1/station/node-operations", {
      method: "POST",
      body: { cluster_id: clusterID, request_id: requestID, action: "Remove", node_name: nodeName, record_only: true },
    });
  },
  // Takes away a making that stopped, or what the making of a deleted cluster left; answers what it did.
  async clearClusterProvision(name: string, password: string, user: string, machineGone: boolean) {
    const response = await requestJson<{ steps?: string[] }>(
      `/api/v1/cluster-provisions/${encodeURIComponent(name)}/clear`,
      { method: "POST", body: { password, user: user.trim(), machine_gone: machineGone } },
    );
    return response.steps ?? [];
  },
  // Deletes the record of a removed node, of a node in Conflict, or of a name no node reports under and RLark has
  // no Node of.
  forgetConflictingStation(name: string, clusterID: string, recordUID: string) {
    return request(
      withQuery(`/api/v1/station/stations/${encodeURIComponent(name)}/conflict`, {
        cluster_id: clusterID,
        record_uid: recordUID,
      }),
      { method: "DELETE" },
    );
  },
  deleteStation(name: string, clusterID: string) {
    return request(withQuery(`/api/v1/station/stations/${encodeURIComponent(name)}`, { cluster_id: clusterID }), { method: "DELETE" });
  },
};

/** One tag with image metadata read by the Gateway; `error` marks unreadable metadata. */
export interface RegistryTagDetail {
  tag: string;
  digest?: string;
  created?: string;
  size?: number;
  platforms?: string[];
  error?: "unavailable";
}

export interface RegistryTagDetailPage {
  items: RegistryTagDetail[];
  next: string;
}

// A Node's display name: an empty one clears it; its metadata.name never changes.
export const displayNameApi = {
  node(name: string, namespace: string, displayName: string) {
    return requestJson<CRDNode>(withQuery(`/api/v1/rlinf.io/v1alpha1/nodes/${encodeURIComponent(name)}/display-name`, { namespace }), {
      method: "PUT",
      body: { displayName },
    });
  },
};

// Read-only browsing of a configured image registry through the Gateway: its password, repositories and tags; pages continue from `next` as `last`.
const registryQuery = (values: Record<string, string>) => withSlashes(withQuery("", values));
export const registryBrowseApi = {
  password(id: string, signal?: AbortSignal) {
    return requestJson<{ password: string }>(`/api/v1/image-registries/${encodeURIComponent(id)}/password`, { signal });
  },
  repositories(id: string, last = "", signal?: AbortSignal) {
    return requestJson<{ items: string[]; next: string }>(`/api/v1/image-registries/${encodeURIComponent(id)}/repositories${registryQuery({ last })}`, { signal });
  },
  tags(id: string, repository: string, last = "", signal?: AbortSignal) {
    return requestJson<{ items: string[]; next: string }>(`/api/v1/image-registries/${encodeURIComponent(id)}/tags${registryQuery({ repository, last })}`, { signal });
  },
  tagDetails(id: string, repository: string, last = "", signal?: AbortSignal) {
    return requestJson<RegistryTagDetailPage>(`/api/v1/image-registries/${encodeURIComponent(id)}/tag-details${registryQuery({ repository, last })}`, { signal });
  },
};

// Every robot's ssh keys as its x86 and Orin publish them (GET /api/v1/robot-ssh), and the same as an ssh_config or
// known_hosts. The keys on the SSH key page log in to every one of them.
export interface RobotSSHKeys { account: string; address?: string; host: string[]; clients: string[] }
export interface RobotSSH { name: string; namespace: string; displayName?: string; address: string; x86: RobotSSHKeys | null; orin: RobotSSHKeys | null; vr: RobotVR | null }
export const robotSSHApi = {
  list(signal?: AbortSignal) {
    return requestJson<{ items: RobotSSH[] }>("/api/v1/robot-ssh", { signal });
  },
  async text(format: "ssh_config" | "known_hosts", signal?: AbortSignal) {
    return (await request(withQuery("/api/v1/robot-ssh", { format }), { signal })).text();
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
    withQuery(`/api/v1/rlinf.io/v1alpha1/nodes/${encodeURIComponent(node)}/hardware-summary`, { namespace }),
    { signal },
  );
}

export function readTrend(node: string, namespace: string, metric: HostMetric, hours: number, signal: AbortSignal) {
  return requestJson<HostHistory>(
    withQuery(`/api/v1/rlinf.io/v1alpha1/nodes/${encodeURIComponent(node)}/hardware-history`, { namespace, metric, hours }),
    { signal },
  );
}
