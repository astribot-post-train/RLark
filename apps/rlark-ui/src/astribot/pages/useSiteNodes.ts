import { useState } from "react";
import type { ClusterSummary } from "../../types";
import { siteNodesApi, type StationItem } from "../api";
import type { SiteNode } from "../lib/siteNodeDisplay";
import { clusterForStation } from "../lib/stationDisplay";
import { clusterNodeKey } from "../lib/stationKeys";

export type SiteDataState = "loading" | "ready" | "unavailable";

export function useSiteNodes(clusters: ClusterSummary[], clusterID: string) {
  const [siteNodes, setSiteNodes] = useState<Record<string, SiteNode>>({});
  const [siteDataState, setSiteDataState] = useState<SiteDataState>("loading");
  // The clusters whose site nodes could not be read last time: they keep the nodes read before.
  const [unreadClusters, setUnreadClusters] = useState<string[]>([]);

  const loadSiteNodes = async (latestClusters: ClusterSummary[], signal: AbortSignal) => {
    setSiteDataState((current) => (current === "ready" ? current : "loading"));
    const targets = latestClusters.filter(
      (cluster) => (!clusterID || cluster.id === clusterID) && !cluster.agentNamespaceConflict,
    );
    const results = await Promise.allSettled(
      targets.map((cluster) => siteNodesApi.list(cluster.id, signal)),
    );
    if (signal.aborted) return;
    const unread = targets
      .filter((_, index) => results[index].status === "rejected")
      .map((cluster) => cluster.id);
    const read = results.flatMap((result) =>
      result.status === "fulfilled" ? result.value.items : [],
    );
    setSiteNodes((current) => {
      const kept = Object.values(current).filter((node) => unread.includes(node.cluster_id));
      return Object.fromEntries(
        [...kept, ...read].map((node) => [clusterNodeKey(node.cluster_id, node.node_name), node]),
      );
    });
    setUnreadClusters(unread);
    setSiteDataState("ready");
  };

  const clusterIDOf = (item: StationItem) =>
    clusterForStation(clusters, item.metadata.namespace)?.id;
  const siteNodeOf = (item: StationItem) =>
    siteNodes[clusterNodeKey(clusterIDOf(item), item.metadata.name)];
  // Of the station's own cluster: one that cannot be read says nothing about the others.
  const siteDataStateOf = (item: StationItem) =>
    unreadClusters.includes(clusterIDOf(item) ?? "") ? "unavailable" : siteDataState;

  return { siteNodes, siteDataState, setSiteDataState, loadSiteNodes, siteNodeOf, siteDataStateOf };
}
