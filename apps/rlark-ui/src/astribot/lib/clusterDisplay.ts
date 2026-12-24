import type { ClusterSummary as RLarkClusterSummary } from "../../types";
import { clusterTypes, type ClusterType, type WithClusterType } from "../api.js";
import { bilingual, type ZhEn } from "../i18n.js";
import type { ControlPlaneNode } from "./controlPlanes.js";
import type { KubernetesVersions } from "./kubernetesVersion.js";

export type ClusterSummary = RLarkClusterSummary &
  WithClusterType & {
    displayName?: string;
    controlPlanes?: ControlPlaneNode[];
    kubernetes?: KubernetesVersions;
  };

export const clusterPhaseLabels: Record<string, ZhEn> = {
  Online: ["在线", "Online"],
  Downgraded: ["服务降级", "Downgraded"],
  Delisted: ["已下架", "Delisted"],
  Cordoned: ["停用调度", "Cordoned"],
  Draining: ["排空中", "Draining"],
  Offline: ["离线", "Offline"],
};

const clusterTypeLabels: Record<string, ZhEn> = {
  Cloud: ["云集群", "Cloud"],
  Embodied: ["具身集群", "Embodied"],
  Hybrid: ["混合集群", "Hybrid"],
};

export function clusterTypeLabel(type: string, zh: boolean) {
  const label = clusterTypeLabels[type];
  return label ? bilingual(zh)(...label) : type || "—";
}

export function ourClusterTypeLabel(type: ClusterType | undefined, zh: boolean) {
  const label = clusterTypes.find((item) => item.value === type) ?? { zh: "未分类", en: "No type" };
  return bilingual(zh)(label.zh, label.en);
}

// The share of the cluster's nodes that are online, in percent.
export function clusterOnlineRate({ onlineNodes, totalNodes }: RLarkClusterSummary) {
  return totalNodes ? Math.round((onlineNodes / totalNodes) * 100) : 0;
}
