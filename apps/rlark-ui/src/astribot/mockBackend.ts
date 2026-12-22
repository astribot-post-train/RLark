import type { RobotRef, SiteDiscoveryScan } from "./api";
// The mock console's answers to the Gateway routes this fork adds or changes. mockBackend.ts asks
// astribotMockRoute first and adds the fields of our storages to the ones it saves.
import type { CRDNode } from "../types.js";
import { displayNameError } from "./lib/displayName.js";
import type { StorageClass } from "./lib/storageClass.js";
import {
  mockAdmissions,
  mockSiteNodes,
  mockStationCameraFrame,
  mockStationCameraReport,
  mockStationClusterNames,
  mockStations,
} from "./mockStations.js";

// The demo storages: RLark's two and an SMB share.
const storage = (fields: Partial<StorageClass> & Pick<StorageClass, "id" | "type" | "description" | "createdAt">): StorageClass => ({
  name: fields.id,
  namespace: "default",
  clusters: ["cloud-east-a"],
  provider: "",
  endpoint: "",
  region: "",
  bucket: "",
  accessKeyId: "",
  pathStyle: false,
  host: "",
  share: "",
  subPath: "",
  username: "",
  domain: "",
  ...fields,
});
const s3 = { type: "s3" as const, accessKeyId: "mock-access-key" };

export const mockStorageClasses: StorageClass[] = [
  storage({ ...s3, id: "training-datasets", provider: "MinIO", endpoint: "https://minio.mock.local", region: "local", bucket: "rlark-training", pathStyle: true, description: "用于训练数据集的 Mock 对象存储", createdAt: "2026-08-01T08:00:00Z" }),
  storage({ ...s3, id: "evaluation-results", provider: "AWS S3", endpoint: "https://s3.mock.local", region: "cn-east-1", bucket: "rlark-evaluation", description: "用于评估产物的 Mock 对象存储", createdAt: "2026-08-02T08:00:00Z" }),
  storage({ id: "lab-nas", type: "smb", host: "10.0.0.10", share: "shared", subPath: "datasets", username: "mock-user", description: "用于共享数据集的 Mock SMB 存储", createdAt: "2026-08-03T08:00:00Z" }),
];

// The fields of our storages in a created or updated one, from the request body.
export function mockStorageFields(payload: Record<string, any>) {
  return {
    type: payload.type === "smb" ? "smb" : "s3",
    provider: payload.type === "smb" ? "" : payload.provider || "MinIO",
    mount_endpoint: payload.mount_endpoint || "",
    prefix: payload.prefix || "",
    mount_profile: payload.mount_profile || "default",
    mount_options: payload.mount_options || [],
    vfs_cache_mode: payload.vfs_cache_mode === "off" ? "off" : "writes",
    host: payload.host || "",
    share: payload.share || "",
    subPath: payload.sub_path || "",
    username: payload.username || "",
    domain: payload.domain || "",
  };
}

// A display name set through PUT …/display-name, by cluster ID (the demo clusters' names).
const clusterDisplayNames = new Map<string, string>();

// A cluster as the Gateway lists it: its display name as its name when one is set.
export function withMockDisplayName<T extends { id: string }>(cluster: T) {
  const displayName = clusterDisplayNames.get(cluster.id);
  return {
    ...cluster,
    name: displayName || cluster.id,
    displayName,
    agentNamespace: cluster.id,
  };
}

const mockClusterProvisions = [
  {
    apiVersion: "rlinf.io/v1alpha1",
    kind: "ClusterProvision",
    metadata: { name: "rlark-baidu-gpu" },
    spec: {
      site: "baidu",
      machine: { address: "1.2.3.4", port: 22, user: "root" },
    },
    status: {
      phase: "Failed",
      stage: "control-plane",
      stages: [
        {
          name: "precheck",
          state: "Done",
          readback:
            "bd-gpu-1, Ubuntu 22.04.5 LTS, kernel 6.8.0; 8 × NVIDIA RTX PRO 6000; /var/lib 3500 GiB free; private address 192.168.0.10",
        },
        {
          name: "bundle",
          state: "Done",
          readback: "installer sha256 f8528e6d0aa1…; tunnel public key K1aR…=",
        },
        {
          name: "declare",
          state: "Done",
          readback:
            "site baidu; cp.rlark-baidu-gpu.rlark.internal → 10.254.240.20; Pod 10.200.0.0/16, Service 10.201.0.0/16",
        },
        {
          name: "control-plane",
          state: "Failed",
          message:
            "the management plane does not reach the API at 10.254.240.20:6443 through the tunnel (is UDP 51820 open to 1.2.3.4?)",
        },
      ],
    },
  },
];

const mockSiteNetwork = {
  resourceVersion: "mock-rv-12",
  generation: 12,
  sites: [
    {
      name: "office",
      clusters: ["rlark-local-dev-gpu"],
      discovery: {
        enabled: false,
        ranges: ["10.11.12.0/22"],
        intervalSeconds: 30,
        from: { clusterID: "rlark-local-dev-gpu", nodeName: "office-hub-1" },
      },
    },
    {
      name: "lab",
      clusters: ["rlark-robot-s1u-01"],
      discovery: {
        enabled: true,
        ranges: ["192.168.31.0/24", "10.11.12.0/22"],
        intervalSeconds: 30,
        from: { clusterID: "rlark-local-dev-gpu", nodeName: "office-hub-1" },
      },
    },
    { name: "ksyun", clusters: ["rlark-ksyun-gpu"] },
  ],
  members: [
    { clusterID: "rlark-local-dev-gpu", nodeName: "office-hub-1", role: "Hub", site: "office", address: "10.254.240.1" },
    { clusterID: "rlark-local-dev-gpu", nodeName: "office-hub-2", role: "Hub", site: "office", address: "10.254.240.6" },
    { clusterID: "rlark-robot-s1u-01", nodeName: "lab-hub", role: "Hub", site: "lab", address: "10.254.240.5" },
    { clusterID: "rlark-ksyun-gpu", nodeName: "10-0-2-57", role: "Hub", site: "ksyun", address: "10.254.240.2" },
  ],
  nodeClasses: [
    {
      name: "s1u",
      hasAccess: true,
      hasDiscovery: true,
      entryPort: 22,
      hostKeyFingerprints: ["SHA256:mock-factory-key"],
    },
  ],
  status: {
    observedGeneration: 12,
    members: 4,
    unreachable: [],
    conditions: [
      { type: "Ready", status: "True", reason: "Computed", message: "" },
      {
        type: "FullyConnected",
        status: "True",
        reason: "AllPairsReachable",
        message: "",
      },
    ],
  },
};

const mockDiscoveryScans = new Map<string, SiteDiscoveryScan>();

// The one restart request the demo's station Nodes remember, by node name.
const mockRestartRequests = new Map<
  string,
  { requestID: string; startedAt: number }
>();

// Simulated rejoins for the offline robot s1u-02. Nothing here talks to a machine; the phase moves on a clock so the
// card can show submit, progress, success and a refresh of the same task. The records stay in this tab, the way a
// Gateway would still have them after a reload. They are never sent to a robot.
const MOCK_REJOIN_KEY = "rlark.mock-rejoin-ops.v1";
type MockRejoinOp = {
  name: string;
  clusterID: string;
  nodeName: string;
  requestID: string;
  startedAt: number;
  fail: boolean;
};

// A corrupt record starts the mock afresh; the unit tests load this module without a sessionStorage at all.
function storedMockRejoinOps(): MockRejoinOp[] {
  try {
    return JSON.parse(sessionStorage.getItem(MOCK_REJOIN_KEY) ?? "[]");
  } catch {
    return [];
  }
}
const mockRejoinOps = new Map(storedMockRejoinOps().map((op) => [op.name, op]));

// The phase and stage a simulated rejoin has reached after so many milliseconds.
const mockRejoinTimeline: [number, "Pending" | "Running" | "Succeeded" | "Failed", string][] = [
  [5500, "Succeeded", "VerifyAddons"],
  [3500, "Running", "Install"],
  [1500, "Running", "Preflight"],
  [0, "Pending", ""],
];

function mockRejoinView(op: MockRejoinOp) {
  const elapsed = Date.now() - op.startedAt;
  const failed = op.fail && elapsed >= 2000;
  const [, phase, stage] = failed
    ? ([0, "Failed", "Preflight"] as const)
    : mockRejoinTimeline.find(([after]) => elapsed >= after)!;
  const conditions = failed
    ? [{ type: "Failed", status: "False", reason: "EntryUnreachable", message: "mock: the entry device did not answer" }]
    : [];
  return {
    apiVersion: "station.rlark.io/v1alpha1",
    kind: "NodeOperation",
    metadata: {
      name: op.name,
      namespace: op.clusterID,
      creationTimestamp: new Date(op.startedAt).toISOString(),
    },
    spec: {
      action: "Join" as const,
      nodeName: op.nodeName,
      clusterID: op.clusterID,
      requestID: `rejoin-${op.requestID}`,
    },
    status: {
      phase,
      ...(stage ? { stage } : {}),
      ...(conditions.length ? { conditions } : {}),
    },
  };
}

// The one Machine the demo lists: the offline robot whose rejoin is simulated above.
const mockRejoinMachine = {
  name: "machine-s1u-02",
  site: "shenzhen",
  node_class: "s1u",
  machine_type: "Robot",
  machine_model: "s1u",
  source: "mock",
  phase: "Joined",
  cluster_id: mockStationClusterNames.robot,
  node_name: "s1u-02-x86",
  admissible: false,
  joining: false,
};

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });

const refusal = (error: { status: number; message: string }) =>
  json({ code: error.status === 409 ? "RESOURCE_CONFLICT" : "INVALID_REQUEST", message: error.message }, error.status);
const conflict = (message: string) => refusal({ status: 409, message });
const notFound = (message = "not found") => json({ code: "RESOURCE_NOT_FOUND", message }, 404);

// The mock's state these routes read and change.
export interface MockState {
  clusterPayload: () => Array<{ id: string; displayName?: string }>;
  nodes: CRDNode[];
  imageRegistries: Array<{ id: string }>;
}

type Route = (method: string, path: string, request: Request, state: MockState) => Promise<Response | undefined>;

const siteNetworkRoute: Route = async (method, path, request) => {
  if (method === "GET" && path === "/api/v1/station/site-network") return json(mockSiteNetwork);
  const scanRoute = path.match(/^\/api\/v1\/station\/site-network\/sites\/([^/]+)\/scan$/);
  if (scanRoute && (method === "GET" || method === "POST")) {
    const siteName = decodeURIComponent(scanRoute[1]);
    const site = mockSiteNetwork.sites.find((item) => item.name === siteName);
    if (!site) return notFound("site not found");
    const current = mockDiscoveryScans.get(siteName);
    if (current?.phase === "Running" && Date.now() - Date.parse(current.startedAt) > 2500) {
      current.phase = "Succeeded";
      current.completed = current.total;
    }
    if (method === "GET") return json(current ?? null);
    const { id } = await request.json();
    if (current && (current.id === id || current.phase === "Running"))
      return json(current, current.phase === "Running" ? 202 : 200);
    if (!site.discovery?.enabled) return conflict("Save scan settings first.");
    const total = mockSiteNetwork.members.filter((member) => member.site === siteName && member.role === "Hub").length;
    const scan: SiteDiscoveryScan = { id, startedAt: new Date().toISOString(), phase: "Running", total, completed: 0, failed: 0 };
    mockDiscoveryScans.set(siteName, scan);
    return json(scan, 202);
  }
  const discoveryRoute = path.match(/^\/api\/v1\/station\/site-network\/sites\/([^/]+)\/discovery$/);
  if (method === "PUT" && discoveryRoute) {
    const body = await request.json();
    if (body.resourceVersion !== mockSiteNetwork.resourceVersion) return conflict("The site network changed meanwhile.");
    const site = mockSiteNetwork.sites.find((item) => item.name === decodeURIComponent(discoveryRoute[1]));
    if (!site) return notFound("site not found");
    site.discovery = body.discovery;
    mockSiteNetwork.resourceVersion = `mock-rv-${Number(mockSiteNetwork.resourceVersion.split("-").at(-1)) + 1}`;
    mockSiteNetwork.generation += 1;
    mockSiteNetwork.status.observedGeneration = mockSiteNetwork.generation;
    return json(mockSiteNetwork);
  }
};

// The page also reads each station's management Node by name for its power and restart records. The demo has no
// such Node objects, so a station's own record answers as one: its bound UID, and one restart that moves from
// requested to done. A patch carries the resourceVersion of the read that passed the request check, so a 409 is
// reproduced for a second writer.
const stationNodeRoute: Route = async (method, path, request) => {
  const route = path.match(/^\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/([^/]+)$/);
  const station = route && mockStations.find((item) => item.metadata.name === decodeURIComponent(route[1]));
  if (!station) return;
  const name = station.metadata.name;
  const restart = mockRestartRequests.get(name);
  const elapsed = restart ? Date.now() - restart.startedAt : 0;
  const annotations: Record<string, string> = {};
  if (restart && elapsed >= 5000) {
    const acting = elapsed >= 20000;
    annotations["rlark.io/maintenance"] = JSON.stringify({
      kind: "host",
      of: `request ${restart.requestID}`,
      state: acting ? "acting" : "waiting",
      why: acting ? "mock: rebooting the robot" : "mock: waiting for the robot to be idle",
      since: restart.startedAt / 1000,
    });
    if (acting)
      annotations["rlark.io/restart-request-state"] = JSON.stringify({
        kind: "host",
        profile: restart.requestID,
        attempts: 1,
        was: "mock-kernel",
        at: restart.startedAt / 1000,
        done: new Date(restart.startedAt + 15000).toISOString(),
      });
  }
  const node = {
    apiVersion: "rlinf.io/v1alpha1",
    kind: "Node",
    metadata: {
      name,
      namespace: station.metadata.namespace,
      labels: restart ? { "rlark.io/restart-request": restart.requestID } : {},
      annotations,
      resourceVersion: restart ? `mock-${restart.startedAt}` : "mock-0",
    },
    spec: {},
    status: { phase: "Running", kubernetesNodeUID: station.spec.nodeUID },
  };
  if (method === "GET") return json(node);
  if (method !== "PATCH") return;
  const body = await request.json();
  const resourceVersion = body?.metadata?.resourceVersion;
  if (resourceVersion !== undefined && resourceVersion !== node.metadata.resourceVersion)
    return conflict("The Node changed before this write.");
  const requestID = body?.metadata?.labels?.["rlark.io/restart-request"];
  if (requestID) mockRestartRequests.set(name, { requestID, startedAt: Date.now() });
  return json(node);
};

const rejoinRoute: Route = async (method, path, request) => {
  const rejoin = path.match(/^\/api\/v1\/station\/machines\/([^/]+)\/rejoin$/);
  if (method === "POST" && rejoin) {
    if (decodeURIComponent(rejoin[1]) !== "machine-s1u-02")
      return json({ code: "MACHINE_NOT_FOUND", error: "machine not found" }, 404);
    const body = (await request.json()) as { cluster_id?: string; request_id?: string };
    const clusterID = body.cluster_id ?? "";
    const requestID = body.request_id ?? "";
    if (!requestID || clusterID !== mockStationClusterNames.robot)
      return json({ code: "MACHINE_NOT_JOINED", error: "machine is not joined to the requested cluster" }, 409);
    const ops = [...mockRejoinOps.values()];
    const same = ops.find((op) => op.requestID === requestID);
    if (same) return json({ data: mockRejoinView(same) }, 202);
    const active = ops.some((op) => !["Succeeded", "Failed"].includes(mockRejoinView(op).status.phase));
    if (active) return json({ code: "REJOIN_IN_PROGRESS", error: "another rejoin request is active" }, 409);
    const op = {
      name: `join-rejoin-${requestID.slice(0, 24)}`,
      clusterID,
      nodeName: "s1u-02-x86",
      requestID,
      startedAt: Date.now(),
      fail: requestID.includes("fail"),
    };
    mockRejoinOps.set(op.name, op);
    sessionStorage.setItem(MOCK_REJOIN_KEY, JSON.stringify([...mockRejoinOps.values()]));
    return json({ data: mockRejoinView(op) }, 202);
  }
  const cluster = new URL(request.url).searchParams.get("cluster_id");
  if (method === "GET" && path === "/api/v1/station/node-operations")
    return json({
      items: [...mockRejoinOps.values()].filter((op) => !cluster || op.clusterID === cluster).map(mockRejoinView),
    });
  const operation = path.match(/^\/api\/v1\/station\/node-operations\/([^/]+)$/);
  if (method === "GET" && operation) {
    const op = mockRejoinOps.get(decodeURIComponent(operation[1]));
    if (!op || (cluster && cluster !== op.clusterID)) return json({ error: "node operation not found" }, 404);
    return json(mockRejoinView(op));
  }
};

// The site-node page's fixtures: the same shapes the Gateway serves, so the real cards and detail render.
const stationRoute: Route = async (method, path, request) => {
  const cluster = new URL(request.url).searchParams.get("cluster_id");
  if (method === "GET" && path === "/api/v1/station/stations") return json({ items: mockStations });
  if (method === "GET" && path === "/api/v1/site-nodes")
    return json({ items: mockSiteNodes.filter((node) => !cluster || node.cluster_id === cluster) });
  if (method === "GET" && path === "/api/v1/station/node-admissions")
    return json({ items: mockAdmissions.filter((item) => !cluster || item.cluster_id === cluster) });
  if (method === "GET" && path === "/api/v1/station/machines")
    return json({ items: [mockRejoinMachine], classes: {} });
  const cameraReport = path.match(/^\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/([^/]+)\/cameras$/);
  if (method === "GET" && cameraReport) return json(mockStationCameraReport(decodeURIComponent(cameraReport[1])));
  const cameraFrame = path.match(/^\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/[^/]+\/cameras\/([^/]+)\.jpg$/);
  if (method === "GET" && cameraFrame)
    return new Response(mockStationCameraFrame(cameraFrame[1]), { headers: { "Content-Type": "image/svg+xml" } });
  const admissionAction = path.match(/^\/api\/v1\/station\/node-admissions\/([^/]+)\/(reissue|revoke)$/);
  if (method === "POST" && admissionAction) {
    const name = decodeURIComponent(admissionAction[1]);
    if (admissionAction[2] === "revoke")
      return json({
        admission: { cluster_id: cluster ?? "", node_name: name, state: "Expired", expires_at: new Date().toISOString() },
      });
    return json({
      admission: { cluster_id: cluster ?? "", node_name: name, state: "Pending", expires_at: new Date(Date.now() + 86400_000).toISOString() },
      code: "MOCK-JOIN-CODE",
      command: "mock-join MOCK-JOIN-CODE",
    });
  }
  if (method === "DELETE" && /^\/api\/v1\/station\/stations\/[^/]+$/.test(path)) return json({});
  if (path.endsWith("/robots/power") || path.endsWith("/robots/pose")) {
    const { robots, action } = await request.json();
    return json(robots.map((robot: RobotRef) => ({ ...robot, status: action === "home" ? 202 : 200, reason: "" })));
  }
  if (path.startsWith("/api/v1/station/") || path.startsWith("/api/v1/site-nodes"))
    return json({ error: "Station is unavailable in mock mode" }, 503);
};

const consoleRoute: Route = async (method, path, request, state) => {
  if (method === "GET" && path === "/api/v1/cluster-provisions")
    return json({ success: true, data: mockClusterProvisions });
  if (method === "PUT" && /^\/api\/v1\/clusters\/[^/]+\/display-name$/.test(path)) {
    const id = decodeURIComponent(path.split("/")[4]);
    const clusters = state.clusterPayload();
    if (!clusters.some((cluster) => cluster.id === id)) return notFound();
    const { displayName = "" } = await request.json();
    const peers = clusters.map((cluster) => ({ id: cluster.id, name: cluster.id, displayName: cluster.displayName }));
    const error = displayNameError(displayName, id, peers);
    if (error) return refusal(error);
    if (displayName.trim()) clusterDisplayNames.set(id, displayName.trim());
    else clusterDisplayNames.delete(id);
    return json({ data: state.clusterPayload().find((cluster) => cluster.id === id) });
  }
  if (method === "PUT" && /^\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/[^/]+\/display-name$/.test(path)) {
    const name = decodeURIComponent(path.split("/")[6]);
    const node = state.nodes.find((item) => item.metadata.name === name);
    if (!node) return notFound();
    const { displayName = "" } = await request.json();
    const peers = state.nodes.map((item) => ({
      id: `${item.metadata.namespace}/${item.metadata.name}`,
      name: item.metadata.name,
      displayName: item.spec.displayName,
    }));
    const error = displayNameError(displayName, `${node.metadata.namespace}/${name}`, peers);
    if (error) return refusal(error);
    node.spec.displayName = displayName.trim() || undefined;
    return json(node);
  }
  const registry = path.match(/^\/api\/v1\/image-registries\/([^/]+)\/(password|repositories|tags|manifest)$/);
  if (method === "GET" && registry) {
    if (!state.imageRegistries.some((item) => item.id === decodeURIComponent(registry[1]))) return notFound();
    if (registry[2] === "password") return json({ password: "example-password" });
    if (registry[2] === "manifest") return json({ digest: `sha256:${"a".repeat(64)}` });
    return json({ items: [registry[2] === "tags" ? "demo" : "example/image"], next: "" });
  }
};

// The answer to a request on one of our routes; undefined for RLark's own. Order matters: a station's Node and the
// rejoin routes answer before the station catch-all that refuses the rest of /api/v1/station/ in mock mode.
const routes = [siteNetworkRoute, stationNodeRoute, rejoinRoute, stationRoute, consoleRoute];
export async function astribotMockRoute(method: string, path: string, request: Request, state: MockState) {
  for (const route of routes) {
    const response = await route(method, path, request, state);
    if (response) return response;
  }
  return undefined;
}
