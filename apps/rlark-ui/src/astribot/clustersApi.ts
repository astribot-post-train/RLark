// The clusters as an administrator names, types and places them, and the making of new ones.
import { requestJson } from "../api.js";
import type { ClusterProvision, NewClusterForm } from "./lib/clusterProvision.js";
import type { IssuedNodeAdmission } from "./lib/siteNodeDisplay.js";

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

const provisionPath = (name: string) => `/api/v1/cluster-provisions/${encodeURIComponent(name)}`;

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
    return requestJson<IssuedNodeAdmission>(`${provisionPath(name)}/code`, { method: "POST", body: { ttl_seconds: ttlSeconds } });
  },
  async retry(name: string, password: string, user: string) {
    const response = await requestJson<{ data: ClusterProvision }>(
      `${provisionPath(name)}/retry`,
      { method: "POST", body: { password, user: user.trim() } },
    );
    return response.data;
  },
  // Takes away a making that stopped, or what the making of a deleted cluster left; answers what it did.
  async clear(name: string, password: string, user: string, machineGone: boolean) {
    const response = await requestJson<{ steps?: string[] }>(
      `${provisionPath(name)}/clear`,
      { method: "POST", body: { password, user: user.trim(), machine_gone: machineGone } },
    );
    return response.steps ?? [];
  },
};
