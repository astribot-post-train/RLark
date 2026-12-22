import { useState } from "react";
import { clustersApi, nodesApi } from "../../backend";
import { useAutoRefresh } from "../../hooks";
import type { CRDNode, NodeCategory } from "../../types";
import { hasNodeCategory, isBusinessWorkerNode } from "../../utils/nodes";
import type { ClusterSummary } from "../lib/clusterDisplay";
import { controlPlanesOf } from "../lib/controlPlanes";
import { kubernetesVersionsOf } from "../lib/kubernetesVersion";

const nodesOf = (cluster: ClusterSummary, nodes: CRDNode[]) =>
  nodes.filter((node) => node.metadata.namespace === cluster.agentNamespace);

// The Gateway's cluster with what its Nodes add. The Nodes of a namespace two clusters claim are counted for neither.
function withNodeCounts(
  cluster: ClusterSummary,
  nodes: CRDNode[],
  workerOnly: boolean,
): ClusterSummary {
  const clusterNodes = cluster.agentNamespaceConflict ? [] : nodesOf(cluster, nodes);
  const countOf = (category: NodeCategory) =>
    clusterNodes.filter((node) => hasNodeCategory(node, category)).length;
  const counted = workerOnly ? clusterNodes.filter(isBusinessWorkerNode) : clusterNodes;
  const onlineNodes = counted.filter((node) => node.status?.phase === "Online").length;
  return {
    ...cluster,
    totalNodes: counted.length,
    onlineNodes,
    offlineNodes: counted.length - onlineNodes,
    cloudNodes: countOf("cloud"),
    embodiedNodes: countOf("edge"),
    robots: countOf("robot"),
    controlPlanes: cluster.agentNamespaceConflict
      ? undefined
      : controlPlanesOf(nodes, cluster.agentNamespace),
    kubernetes: kubernetesVersionsOf(clusterNodes),
  };
}

// The clusters and Nodes of the management page, read again every 10 s. Only an administrator sees a delisted
// cluster in the list; one opened by its address is shown to whoever the Gateway lists it for.
export function useManagedClusters({
  selectedClusterID,
  workerOnly,
  adminMode,
}: {
  selectedClusterID?: string;
  workerOnly: boolean;
  adminMode: boolean;
}) {
  const [listed, setListed] = useState<ClusterSummary[]>([]);
  const [nodes, setNodes] = useState<CRDNode[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  const load = async (isInitial: boolean) => {
    if (isInitial) setLoading(true);
    try {
      const [readNodes, readClusters] = await Promise.all([
        nodesApi.list(),
        clustersApi.list<ClusterSummary>(),
      ]);
      setError("");
      setNodes(readNodes);
      setListed(readClusters.map((cluster) => withNodeCounts(cluster, readNodes, workerOnly)));
    } catch (reason) {
      setError((reason as Error).message);
    } finally {
      setLoading(false);
    }
  };
  useAutoRefresh(load, 10000, [selectedClusterID, adminMode]);

  const clusters = listed.filter(
    (cluster) => adminMode || cluster.phase !== "Delisted" || cluster.id === selectedClusterID,
  );
  const selectedCluster = clusters.find((cluster) => cluster.id === selectedClusterID);
  const selectedNodes = selectedCluster ? nodesOf(selectedCluster, nodes) : [];
  return {
    clusters,
    selectedCluster,
    selectedNodes: workerOnly ? selectedNodes.filter(isBusinessWorkerNode) : selectedNodes,
    loading,
    error,
    setError,
    reload: () => load(false),
  };
}
