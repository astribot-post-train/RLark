// The mock console's answers to the Gateway routes this fork adds or changes. mockBackend.ts asks
// astribotMockRoute first and adds the fields of our storages to the ones it saves.
import type { RobotRef, StationItem } from "./api";
import { displayNameError, type NamedObject } from "./lib/displayName.js";
import { MAINTENANCE_ANNOTATION, RESTART_REQUEST_LABEL, RESTART_STATE_ANNOTATION } from "./lib/nodeRestart.js";
import { keyOf } from "./lib/stationKeys.js";
import { blankStorageClass, type StorageClass } from "./lib/storageClass.js";
import { mockRejoinMachine, rejoinRoute } from "./mockRejoin.js";
import { conflict, json, notFound, refusal, type MockState, type Route } from "./mockResponses.js";
import { siteNetworkRoute } from "./mockSiteNetwork.js";
import {
  mockAdmissions,
  mockCalibrationPoses,
  mockCalibrations,
  mockSiteNodes,
  mockStationCameraFrame,
  mockStationCameraReport,
  mockStations,
} from "./mockStations.js";

// The demo storages: RLark's two and an SMB share.
const storage = (fields: Partial<StorageClass> & Pick<StorageClass, "id" | "type" | "description" | "createdAt">): StorageClass => ({
  ...blankStorageClass,
  name: fields.id,
  clusters: ["cloud-east-a"],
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
const clusterDisplayNames = new Map<string, string | undefined>();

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
    metadata: { name: "rlark-baidu-gpu", creationTimestamp: "2026-11-28T08:00:00Z" },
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

type MockRestart = { requestID: string; startedAt: number };

// The one restart request the demo's station Nodes remember, by node name.
const mockRestarts = new Map<string, MockRestart>();

// What the robot's Addon would have written of a restart by now: nothing at first, then that it waits, then the outcome.
function restartAnnotations({ requestID, startedAt }: MockRestart): Record<string, string> {
  const elapsed = Date.now() - startedAt;
  if (elapsed < 5000) return {};
  const acting = elapsed >= 20000;
  const maintenance = {
    kind: "host",
    of: `request ${requestID}`,
    state: acting ? "acting" : "waiting",
    why: acting ? "mock: rebooting the robot" : "mock: waiting for the robot to be idle",
    since: startedAt / 1000,
  };
  const outcome = {
    kind: "host",
    profile: requestID,
    attempts: 1,
    was: "mock-kernel",
    at: startedAt / 1000,
    done: new Date(startedAt + 15000).toISOString(),
  };
  return {
    [MAINTENANCE_ANNOTATION]: JSON.stringify(maintenance),
    ...(acting ? { [RESTART_STATE_ANNOTATION]: JSON.stringify(outcome) } : {}),
  };
}

// The round in force on each robot, by node name.
const calibrationsInForce = new Map(
  Object.entries(mockCalibrations).map(([name, rounds]) => [name, rounds.find((round) => round.record)]),
);

function calibrationMetadata(name: string) {
  const round = calibrationsInForce.get(name);
  if (!round) return {};
  return {
    labels: round.passed ? { "rlark.io/calibrated": round.record!.date } : {},
    annotations: { "rlark.io/robot-calibration": JSON.stringify({ ...round.record, id: round.id }) },
  };
}

function mockStationNode({ metadata, spec }: StationItem) {
  const restart = mockRestarts.get(metadata.name);
  const calibration = calibrationMetadata(metadata.name);
  return {
    apiVersion: "rlinf.io/v1alpha1",
    kind: "Node",
    metadata: {
      name: metadata.name,
      namespace: metadata.namespace,
      labels: {
        ...mockSiteNodes.find((node) => node.node_name === metadata.name)?.labels,
        ...calibration.labels,
        ...(restart ? { [RESTART_REQUEST_LABEL]: restart.requestID } : {}),
      },
      annotations: { ...calibration.annotations, ...(restart ? restartAnnotations(restart) : {}) },
      resourceVersion: restart ? `mock-${restart.startedAt}` : "mock-0",
    },
    spec: {},
    status: { phase: "Running", kubernetesNodeUID: spec.nodeUID },
  };
}

// The page also reads each station's management Node by name for its power and restart records. The demo has no
// such Node objects, so a station's own record answers as one: its bound UID, and one restart that moves from
// requested to done. A restart carries the resourceVersion of the read that passed the request check, so a 409 is
// reproduced for a second writer.
const stationNodeRoute: Route = async (method, path, request) => {
  const route = path.match(/^\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/([^/]+)(\/machine-restart)?$/);
  const station = route && mockStations.find((item) => item.metadata.name === decodeURIComponent(route[1]));
  if (!station) return;
  const node = mockStationNode(station);
  if (method === "GET" && !route[2]) return json(node);
  if (method !== "POST" || !route[2]) return;
  const { request_id: requestID, resource_version: resourceVersion } = await request.json();
  if (resourceVersion !== node.metadata.resourceVersion) return conflict("The Node changed before this write.");
  mockRestarts.set(node.metadata.name, { requestID, startedAt: Date.now() });
  return new Response(null, { status: 202 });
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
  if (method === "DELETE" && /^\/api\/v1\/station\/stations\/[^/]+(\/conflict)?$/.test(path)) return json({});
};

// A robot's camera report, and a view's still.
const cameraRoute: Route = async (method, path) => {
  const route = path.match(/^\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/([^/]+)\/cameras(?:\/([^/]+)\.jpg)?$/);
  if (method !== "GET" || !route) return;
  const [, node, view] = route;
  if (!view) return json(mockStationCameraReport(decodeURIComponent(node)));
  return new Response(mockStationCameraFrame(view), { headers: { "Content-Type": "image/svg+xml" } });
};

// The robots of mockCalibrations have a Node in the list, which carries their calibration.
const calibrationRoute: Route = async (method, path, request, state) => {
  if (method === "GET" && path === "/api/v1/rlinf.io/v1alpha1/nodes")
    return json({ items: [...state.nodes, ...mockStations.filter(({ metadata }) => metadata.name in mockCalibrations).map(mockStationNode)] });
  const route = path.match(/^\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/([^/]+)\/calibration(s)?(?:\/([^/]+))?(?:\/poses\/\d+\/pictures\/([^/]+))?$/);
  if (!route) return;
  const [, node, many, id, picture] = route;
  const rounds = mockCalibrations[node] ?? [];
  if (method === "PUT" && !many) {
    const { id: chosen } = await request.json();
    calibrationsInForce.set(node, rounds.find((round) => round.id === chosen));
    return json({});
  }
  if (method !== "GET") return;
  if (picture) return new Response(mockStationCameraFrame(picture), { headers: { "Content-Type": "image/svg+xml" } });
  if (!id) return json({ items: rounds });
  return json({ round: rounds.find((round) => round.id === id), poses: mockCalibrationPoses });
};

const robotCommandRoute: Route = async (_method, path, request) => {
  if (!path.endsWith("/robots/power") && !path.endsWith("/robots/pose")) return;
  const { robots, action } = await request.json();
  return json(robots.map((robot: RobotRef) => ({ ...robot, status: action === "home" ? 202 : 200, reason: "" })));
};

const unavailableRoute: Route = async (_method, path) => {
  if (path.startsWith("/api/v1/station/") || path.startsWith("/api/v1/site-nodes"))
    return json({ error: "Station is unavailable in mock mode" }, 503);
};

const admissionRoute: Route = async (method, path, request) => {
  const action = path.match(/^\/api\/v1\/station\/node-admissions\/([^/]+)\/(reissue|revoke)$/);
  if (method !== "POST" || !action) return;
  const admission = {
    cluster_id: new URL(request.url).searchParams.get("cluster_id") ?? "",
    node_name: decodeURIComponent(action[1]),
  };
  if (action[2] === "revoke")
    return json({ admission: { ...admission, state: "Expired", expires_at: new Date().toISOString() } });
  return json({
    admission: { ...admission, state: "Pending", expires_at: new Date(Date.now() + 86400_000).toISOString() },
    code: "MOCK-JOIN-CODE",
    command: "mock-join MOCK-JOIN-CODE",
  });
};

const provisionRoute: Route = async (method, path) => {
  if (method === "GET" && path === "/api/v1/cluster-provisions")
    return json({ success: true, data: mockClusterProvisions });
};

// A PUT of a display name, refused as the Gateway refuses it. save sets the name of the object with the id, or clears
// it, and answers what the Gateway does.
const renameRoute = (
  pattern: RegExp,
  objectsOf: (state: MockState) => NamedObject[],
  save: (id: string, displayName: string | undefined, state: MockState) => unknown,
): Route => async (method, path, request, state) => {
  const route = path.match(pattern);
  if (method !== "PUT" || !route) return;
  const objects = objectsOf(state);
  const renamed = objects.find((object) => object.name === decodeURIComponent(route[1]));
  if (!renamed) return notFound();
  const { displayName = "" } = await request.json();
  const error = displayNameError(displayName, renamed.id, objects);
  return error ? refusal(error) : json(save(renamed.id, displayName.trim() || undefined, state));
};

const clusterNameRoute = renameRoute(
  /^\/api\/v1\/clusters\/([^/]+)\/display-name$/,
  (state) => state.clusterPayload().map(({ id, displayName }) => ({ id, name: id, displayName })),
  (id, displayName, state) => {
    clusterDisplayNames.set(id, displayName);
    return { data: state.clusterPayload().find((cluster) => cluster.id === id) };
  },
);

const nodeNameRoute = renameRoute(
  /^\/api\/v1\/rlinf\.io\/v1alpha1\/nodes\/([^/]+)\/display-name$/,
  (state) => state.nodes.map((node) => ({ id: keyOf(node), name: node.metadata.name, displayName: node.spec.displayName })),
  (id, displayName, state) => {
    const node = state.nodes.find((item) => keyOf(item) === id)!;
    node.spec.displayName = displayName;
    return node;
  },
);

const registryRoute: Route = async (method, path, _request, state) => {
  const route = path.match(/^\/api\/v1\/image-registries\/([^/]+)\/(password|repositories|tags|manifest)$/);
  if (method !== "GET" || !route) return;
  if (!state.imageRegistries.some((item) => item.id === decodeURIComponent(route[1]))) return notFound();
  switch (route[2]) {
    case "password":
      return json({ password: "example-password" });
    case "manifest":
      return json({ digest: `sha256:${"a".repeat(64)}` });
    case "tags":
      return json({ items: ["demo"], next: "" });
    default:
      return json({ items: ["example/image"], next: "" });
  }
};

// The answer to a request on one of our routes; undefined for RLark's own. unavailableRoute is last: it refuses the
// rest of the station routes.
const routes = [
  siteNetworkRoute, stationNodeRoute, rejoinRoute, admissionRoute, stationRoute, cameraRoute, calibrationRoute, robotCommandRoute,
  provisionRoute, clusterNameRoute, nodeNameRoute, registryRoute, unavailableRoute,
];
export async function astribotMockRoute(method: string, path: string, request: Request, state: MockState) {
  for (const route of routes) {
    const response = await route(method, path, request, state);
    if (response) return response;
  }
  return undefined;
}
