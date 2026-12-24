import type { ZhEn } from "../i18n.js";

// A cluster's type, the Cluster's label rlark.io/cluster-type; the Gateway's cluster list and detail (ClusterInfo)
// carry it as clusterType, absent on a cluster whose type was never set. Not the official ClusterInfo.type
// (Cloud / Embodied / Hybrid, from its nodes). A Node's kind stays the official rlark.io/node-category-* label.
export type ClusterType = "gpu" | "robot";
export const clusterTypes: { value: ClusterType; label: ZhEn }[] = [
  { value: "gpu", label: ["GPU 集群", "GPU cluster"] },
  { value: "robot", label: ["机器人集群", "Robot cluster"] },
];
