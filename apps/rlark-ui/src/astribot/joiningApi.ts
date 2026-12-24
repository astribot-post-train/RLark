// The ways a machine becomes a node: over SSH, by a join code, or found by a scan; and the robot models it may be.
import { request, requestJson, withQuery } from "../api.js";
import type { NodeOperation } from "./api.js";
import type { BodyCapabilities } from "./lib/bodyCapabilities.js";
import type { AdmittedMachine, MachineList, NodeClassAccess } from "./lib/machine.js";
import type { NodeJoin } from "./lib/nodeJoin.js";
import type { IssuedNodeAdmission, NodeAdmission } from "./lib/siteNodeDisplay.js";

const joinPath = (name: string) => `/api/v1/station/node-joins/${encodeURIComponent(name)}`;
const admissionPath = (name: string) => `/api/v1/station/node-admissions/${encodeURIComponent(name)}`;

// The account a retry or a clearing logs in with; without a sudo password of its own the login's is used.
const sshAccount = (user: string, password: string, sudoPassword: string) =>
  ({ password, user: user.trim(), ...(sudoPassword ? { sudo_password: sudoPassword } : {}) });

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

// Joins over SSH: RLark logs in to the machine with the account given and joins it in stages, which the NodeJoin
// records; the password is sent with the request that starts or retries a join only.
export const nodeJoinsApi = {
  async list(clusterID: string, signal?: AbortSignal) {
    const response = await requestJson<{ items: NodeJoin[] }>(withQuery("/api/v1/station/node-joins", { cluster_id: clusterID }), { signal });
    return response.items;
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
    const response = await requestJson<{ data: NodeJoin }>(`${joinPath(name)}/retry`, {
      method: "POST", body: sshAccount(user, password, sudoPassword),
    });
    return response.data;
  },
  async clear(name: string, password: string, user: string, machineGone: boolean, sudoPassword = "") {
    const response = await requestJson<{ steps: string[] }>(`${joinPath(name)}/clear`, {
      method: "POST", body: { ...sshAccount(user, password, sudoPassword), machine_gone: machineGone },
    });
    return response.steps;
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
    return requestJson<IssuedNodeAdmission>(withQuery(`${admissionPath(name)}/reissue`, { cluster_id: clusterID }), { method: "POST", body: {} });
  },
  revoke(name: string, clusterID: string) {
    return requestJson<{ admission: NodeAdmission }>(withQuery(`${admissionPath(name)}/revoke`, { cluster_id: clusterID }), { method: "POST" });
  },
};

export const machinesApi = {
  // site scopes the list to the machines that site's hubs found; empty lists every site's.
  list(site = "", signal?: AbortSignal) {
    return requestJson<MachineList>(withQuery("/api/v1/station/machines", { site }), { signal });
  },
  admit(input: {
    cluster_id: string;
    machines: { name: string; number?: number }[];
    node_class?: string;
    machine_type?: "Robot" | "Server";
    machine_model?: string;
    model?: string;
    labels?: Record<string, string>;
  }) {
    return requestJson<{ machines: AdmittedMachine[] }>("/api/v1/station/machines/admit", {
      method: "POST",
      body: input,
    });
  },
  // One retry of a robot that already joined this cluster. The Gateway returns 202 and the NodeOperation to follow;
  // the same request_id returns the same operation. No SSH password is sent.
  async rejoin(name: string, input: { cluster_id: string; request_id: string; robot_model?: string }, signal?: AbortSignal) {
    const response = await requestJson<{ data: NodeOperation }>(
      `/api/v1/station/machines/${encodeURIComponent(name)}/rejoin`,
      { method: "POST", body: input, signal },
    );
    return response.data;
  },
  // Takes back a join or change of hands that stopped: a node stays one, another machine waits to be admitted again.
  withdraw(name: string) {
    return requestJson<{ name: string }>(`/api/v1/station/machines/${encodeURIComponent(name)}/withdraw`, { method: "POST", body: {} });
  },
  // The node's passwords of a NodeClass: written, never read back. A blank sudo password is the login password.
  setClassAccess(nodeClass: string, { password, sudo }: { password: string; sudo: string }) {
    return requestJson<NodeClassAccess>(`/api/v1/station/node-classes/${encodeURIComponent(nodeClass)}/access`, {
      method: "PUT",
      body: { node_password: password, ...(sudo.trim() ? { sudo_password: sudo } : {}) },
    });
  },
};
