import type { NetworkNodeRef, NetworkPathSummary } from "./api";
import { clusterName } from "../lib/displayName";
import type { NetworkObservabilityState } from "../lib/networkController";
import { isAnomalousPath } from "../lib/networkObservability";

// Whether a path's ID or one of its two ends (name, UID, cluster) contains the text.
function matchesKeyword(path: NetworkPathSummary, keyword: string, clusterNameOf: (id: string) => string) {
  const words = (end: NetworkNodeRef) => [end.name, end.uid, end.clusterId, clusterNameOf(end.clusterId)];
  return [path.pathId, ...words(path.source), ...words(path.destination)].join(" ").toLowerCase().includes(keyword);
}

export function derivePodMetricsView(state: NetworkObservabilityState, searchText: string) {
  const { overview, paths, scope, selectedPathId } = state;
  const coverage = overview?.coverage;
  const clusters = overview?.clusters ?? [];
  const nodes = overview?.nodes ?? [];
  const snapshotPaths = overview?.paths ?? [];
  const tableItems = paths?.items ?? [];
  const clusterNameOf = (id: string) => clusterName(clusters, id);
  const keyword = searchText.trim().toLowerCase();
  const isSelected = (path: NetworkPathSummary) => path.pathId === selectedPathId;
  return {
    clusters,
    nodes,
    clusterNameOf,
    filteredTableItems: keyword ? tableItems.filter((path) => matchesKeyword(path, keyword, clusterNameOf)) : tableItems,
    selectedPath: tableItems.find(isSelected) ?? snapshotPaths.find(isSelected),
    anomalousPaths: snapshotPaths.filter(isAnomalousPath).sort((left, right) => left.pathId.localeCompare(right.pathId)),
    hasPodMetrics: Boolean(coverage?.configuredProbes || coverage?.expectedBusinessPaths || paths?.total || selectedPathId),
    selectedNodeLabel: nodes.find((node) => node.uid === scope.node)?.name ?? scope.node,
  };
}
