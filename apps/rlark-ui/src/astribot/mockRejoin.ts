import { json, type Route } from "./mockResponses.js";
import { mockStationClusterNames } from "./mockStations.js";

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
  [5500, "Succeeded", "VerifyRLark"],
  [3500, "Running", "VerifyNode"],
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
export const mockRejoinMachine = {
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

export const rejoinRoute: Route = async (method, path, request) => {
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
