import { useEffect, useMemo, useRef } from "react";
import type { ClusterSummary, CRDNode } from "../../types";
import { entryOutcome } from "./removalEntries";
import { useRemovalProgress } from "./removalProgressContext";

// Tells the removals which clusters and nodes a page lists, refreshes the page when one completes, and gives those that
// still run in its clusters.
export function useRemovalSync(clusters: ClusterSummary[], nodes: CRDNode[], onRefresh?: () => void | Promise<void>) {
  const { registerClusters, registerNodes, entries, completionRevision, openDrawer } = useRemovalProgress();
  const clusterIDs = useMemo(() => clusters.map((cluster) => cluster.id), [clusters]);
  const lastCompletionRevision = useRef(0);

  useEffect(() => {
    registerClusters(clusterIDs);
    for (const cluster of clusters) {
      // Management Node CR metadata.uid is not the member Kubernetes Node UID a NodeOperation names,
      // so operations match by name, creation time and age instead.
      registerNodes(cluster.id, nodes
        .filter((node) => node.metadata.namespace === cluster.agentNamespace)
        .map((node) => ({ name: node.metadata.name, creationTimestamp: node.metadata.creationTimestamp })));
    }
  }, [clusterIDs, clusters, nodes, registerClusters, registerNodes]);
  useEffect(() => {
    if (completionRevision && completionRevision !== lastCompletionRevision.current) {
      lastCompletionRevision.current = completionRevision;
      void onRefresh?.();
    }
  }, [completionRevision, onRefresh]);

  const activeRemovals = entries.filter((entry) => clusterIDs.includes(entry.clusterID) && entryOutcome(entry) === "active");
  return { activeRemovals, openDrawer };
}
