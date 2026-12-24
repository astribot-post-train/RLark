import { useEffect, useMemo, useState } from "react";
import { LayoutGrid } from "lucide-react";
import type { Copy } from "../../i18n";
import type { ClusterSummary, CRDNode, NodeCategory } from "../../types";
import { categoryLabels, getNodeCategories, getNodeLocation, hasNodeCategory } from "../../utils/nodes";
import { getNodeAllLabels } from "../../utils/nodeVisibility";
import { nodeWorkloadKey, type NodeWorkload } from "../../utils/nodeWorkloads";
import { isControlPlaneLabels } from "../lib/nodeRole";
import { bilingual } from "../i18n";
import { clusterLabel, nodeLabel } from "../lib/displayName";
import { nodeNetworkKey, nodeNetworkSearchText, type NodeNetworkDisplay } from "../lib/nodeNetwork";

export type CategoryFilter = "all" | NodeCategory;
export type CategoryTab = { value: CategoryFilter; label: string; icon: typeof LayoutGrid };
type FilterKey = "type" | "phase" | "cluster" | "location";
type ColumnFilter = { key: FilterKey; label: string; options: { value: string; label: string }[] };

const categoryOrder: NodeCategory[] = ["cloud", "edge", "robot", "dev", "unknown"];
export const phaseOf = (node: CRDNode) => node.status?.phase ?? "Offline";
export const namespaceOf = (node: CRDNode) => node.metadata.namespace ?? node.metadata.labels?.["rlark.io/cluster-id"] ?? "";
const clusterOf = (clusters: ClusterSummary[], node: CRDNode) =>
  clusters.find((cluster) => cluster.agentNamespace === node.metadata.namespace);
// A node's own place, else its cluster's.
const locationOf = (clusters: ClusterSummary[], node: CRDNode) =>
  getNodeLocation(node) || clusterOf(clusters, node)?.location || "";

function searchText(node: CRDNode, clusters: ClusterSummary[], network?: NodeNetworkDisplay, workload?: NodeWorkload) {
  return [
    node.metadata.name, node.spec.displayName, node.metadata.namespace, clusterLabel(clusters, namespaceOf(node)),
    node.spec.agentType, nodeNetworkSearchText(node, network), workload?.jobs.join(" "), locationOf(clusters, node),
  ].map((part) => part ?? "").join(" ").toLowerCase();
}

function matchesColumns(node: CRDNode, clusters: ClusterSummary[], selected: Record<FilterKey, string[]>) {
  const hit = (values: string[], value: string) => values.length === 0 || values.includes(value);
  return (
    (selected.type.length === 0 || getNodeCategories(node).some((item) => selected.type.includes(item))) &&
    hit(selected.phase, phaseOf(node)) &&
    hit(selected.cluster, namespaceOf(node) || "—") &&
    hit(selected.location, locationOf(clusters, node) || "—")
  );
}

// The column filters of the table's head, each with the values the nodes have.
function columnFiltersOf(nodes: CRDNode[], clusters: ClusterSummary[], c: Copy, zh: boolean): ColumnFilter[] {
  const t = bilingual(zh);
  const byLocale = (a: string, b: string) => a.localeCompare(b, t("zh-CN", "en"));
  const options = (values: string[], label: (value: string) => string, compare?: (a: string, b: string) => number) =>
    [...new Set(values)].sort(compare).map((value) => ({ value, label: label(value) }));
  const phaseLabel = (phase: string) => (phase === "Online" || phase === "Offline" ? c.status[phase] : phase);
  const namespaceLabel = (namespace: string) => (namespace === "—" ? "—" : clusterLabel(clusters, namespace));
  return [
    {
      key: "type", label: t("类型", "Type"),
      options: categoryOrder.map((value) => ({ value, label: t(categoryLabels[value].zh, categoryLabels[value].en) })),
    },
    { key: "phase", label: t("状态", "Status"), options: options(nodes.map(phaseOf), phaseLabel) },
    {
      key: "cluster", label: t("所属集群", "Cluster"),
      options: options(nodes.map((node) => namespaceOf(node) || "—"), namespaceLabel, byLocale),
    },
    {
      key: "location", label: t("物理位置", "Location"),
      options: options(nodes.map((node) => locationOf(clusters, node) || "—"), (location) => location, byLocale),
    },
  ];
}

// The category tab, search, column filters and page of a node table, and the nodes they leave.
export function useNodeBrowserFilters({
  nodes, clusters, nodeWorkloads, nodeNetworks, c, zh, initialCategory, initialQuery,
}: {
  nodes: CRDNode[]; clusters: ClusterSummary[]; nodeWorkloads: Record<string, NodeWorkload>;
  nodeNetworks: Record<string, NodeNetworkDisplay>; c: Copy; zh: boolean; initialCategory: CategoryFilter; initialQuery: string;
}) {
  const t = bilingual(zh);
  const locale = t("zh-CN", "en");
  const [category, setCategory] = useState<CategoryFilter>(initialCategory);
  const [query, setQuery] = useState(initialQuery);
  const [columnFilters, setColumnFilters] = useState<Record<FilterKey, string[]>>({ type: [], phase: [], cluster: [], location: [] });
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);

  useEffect(() => setPage(1), [category, columnFilters, pageSize, query]);
  useEffect(() => setCategory(initialCategory), [initialCategory]);
  useEffect(() => setQuery(initialQuery), [initialQuery]);

  const categoryCounts = useMemo(() => {
    const counts: Record<CategoryFilter, number> = { all: nodes.length, cloud: 0, edge: 0, robot: 0, dev: 0, unknown: 0 };
    nodes.forEach((node) => getNodeCategories(node).forEach((item) => counts[item]++));
    return counts;
  }, [nodes]);

  const filteredNodes = useMemo(() => {
    const wanted = query.trim().toLowerCase();
    const controlPlane = (node: CRDNode) => Number(isControlPlaneLabels(getNodeAllLabels(node)));
    return nodes
      .filter((node) =>
        (category === "all" || hasNodeCategory(node, category)) &&
        matchesColumns(node, clusters, columnFilters) &&
        searchText(node, clusters, nodeNetworks[nodeNetworkKey(node)], nodeWorkloads[nodeWorkloadKey(node)]).includes(wanted))
      // Control planes first: each cluster is only as up as its control plane.
      .sort((a, b) => controlPlane(b) - controlPlane(a) || nodeLabel(a).localeCompare(nodeLabel(b), locale, { numeric: true }));
  }, [category, columnFilters, clusters, nodeWorkloads, nodes, nodeNetworks, query, locale]);

  const tabs: CategoryTab[] = [
    { value: "all", label: t("全部节点", "All nodes"), icon: LayoutGrid },
    ...categoryOrder.map((value) => ({ value, label: t(categoryLabels[value].zh, categoryLabels[value].en), icon: categoryLabels[value].icon })),
  ];
  const totalPages = Math.max(1, Math.ceil(filteredNodes.length / pageSize));
  const currentPage = Math.min(page, totalPages);

  return {
    category, setCategory, query, setQuery, columnFilters, setColumnFilters,
    currentPage, setPage, pageSize, setPageSize, categoryCounts, filteredNodes, tabs,
    pagedNodes: filteredNodes.slice((currentPage - 1) * pageSize, currentPage * pageSize),
    filters: columnFiltersOf(nodes, clusters, c, zh),
    clusterOf: (node: CRDNode) => clusterOf(clusters, node),
    locationOf: (node: CRDNode) => locationOf(clusters, node),
  };
}

export type NodeBrowserFilters = ReturnType<typeof useNodeBrowserFilters>;
