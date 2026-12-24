import { useMemo, useState } from "react";
import type { ClusterSummary } from "../../types";
import type { StationItem } from "../api";
import { siteNodesApi } from "../siteNetworkApi";
import { keepUnread, readByCluster } from "../lib/clusterReads";
import type { SiteNode } from "../lib/siteNodeDisplay";
import { clusterForStation } from "../lib/stationDisplay";
import { clusterNodeKey } from "../lib/stationKeys";

export type SiteDataState = "loading" | "ready" | "unavailable";

export function useSiteNodes(clusters: ClusterSummary[], clusterID: string) {
  const [nodesByCluster, setNodesByCluster] = useState<Record<string, SiteNode[]>>({});
  const [siteDataState, setSiteDataState] = useState<SiteDataState>("loading");
  // The clusters whose site nodes could not be read last time: they keep the nodes read before.
  const [unreadClusters, setUnreadClusters] = useState<string[]>([]);

  const loadSiteNodes = async (latestClusters: ClusterSummary[], signal: AbortSignal) => {
    setSiteDataState((current) => (current === "ready" ? current : "loading"));
    const clusterIDs = latestClusters
      .filter((cluster) => (!clusterID || cluster.id === clusterID) && !cluster.agentNamespaceConflict)
      .map(({ id }) => id);
    const { read, failures } = await readByCluster(clusterIDs, (id) => siteNodesApi.list(id, signal));
    if (signal.aborted) return;
    setNodesByCluster((current) => keepUnread(current, clusterIDs, read));
    setUnreadClusters(failures.map((failure) => failure.clusterID));
    setSiteDataState("ready");
  };

  const siteNodes = useMemo(
    () =>
      Object.fromEntries(
        Object.values(nodesByCluster)
          .flat()
          .map((node) => [clusterNodeKey(node.cluster_id, node.node_name), node]),
      ),
    [nodesByCluster],
  );
  const clusterIDOf = (item: StationItem) =>
    clusterForStation(clusters, item.metadata.namespace)?.id;
  const siteNodeOf = (item: StationItem) =>
    siteNodes[clusterNodeKey(clusterIDOf(item), item.metadata.name)];
  // Of the station's own cluster: one that cannot be read says nothing about the others.
  const siteDataStateOf = (item: StationItem) =>
    unreadClusters.includes(clusterIDOf(item) ?? "") ? "unavailable" : siteDataState;

  return { siteNodes, siteDataState, setSiteDataState, loadSiteNodes, siteNodeOf, siteDataStateOf };
}
