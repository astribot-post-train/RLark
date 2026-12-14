import { useEffect, useMemo, useRef, useState } from "react";
import { ChevronRight, LayoutGrid } from "lucide-react";
import type { Phase } from "../../data";
import type { Copy } from "../../i18n";
import type { ClusterSummary, CRDNode, NodeCategory } from "../../types";
import { bilingual } from "../i18n";
import { clusterLabel, nodeLabel } from "../lib/displayName";
import { categoryLabels, getNodeCategories, getNodeLocation, getNodeResourceSummary, hasNodeCategory } from "../../utils/nodes";
import { ColumnFilterButton, PageToolbar, Pagination, RefreshOverlay, useColumnFilter } from "../../components/shared";
import { ColumnFilterPopover } from "../../components/ColumnFilterPopover";
import { ClusterName } from "./ClusterName";
import { NodeName } from "./NodeName";
import { NodeNetworkAddresses } from "./NodeNetworkAddresses";
import { heldByVendor } from "../lib/robotPower";
import type { Machine } from "../lib/machine";
import { RobotHolderBar } from "./RobotHolderSwitch";
import { useRobotMachines } from "./useRobotMachines";
import { machineLANKey } from "../lib/machineLAN";
import { useNodeNetworks } from "./useNodeNetworks";
import { getNodeAllLabels, isControlPlaneLabels } from "../../utils/nodeVisibility";
import { RemoveNodeDialog } from "../pages/RemoveNodeDialog";
import { useRemovalProgress } from "./removalProgressContext";
import { removalOutcome, removalStageProgress } from "../lib/nodeRemoval";
import { nodeLinkHealth, nodeNetworkKey as nodeKey, nodeNetworkSearchText, type NodeNetworkDisplay } from "../lib/nodeNetwork";
import { NodeAdminActions, NodeStatusCell, type AdminActions } from "./NodeResourceRow";
import "./NodeResourceBrowser.css";
import "./nodeNetwork.css";
import "./controlPlaneBadge.css";

type CategoryFilter = "all" | NodeCategory;
type FilterKey = "type" | "phase" | "cluster" | "location";

const categoryOrder: NodeCategory[] = ["cloud", "edge", "robot", "dev", "unknown"];
const phaseOf = (node: CRDNode) => node.status?.phase ?? "Offline";
const namespaceOf = (node: CRDNode) => node.metadata.namespace ?? node.metadata.labels?.["rlark.io/cluster-id"] ?? "";

function useNodeBrowserFilters({
  nodes, clusters, nodeWorkloads, nodeNetworks, c, zh, initialCategory, initialQuery,
}: {
  nodes: CRDNode[]; clusters: ClusterSummary[]; nodeWorkloads: Record<string, { jobs: string[]; workers: number }>;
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

  const clusterOf = (node: CRDNode) => clusters.find((cluster) => cluster.agentNamespace === node.metadata.namespace);
  // A node's own place, else its cluster's.
  const locationOf = (node: CRDNode) => getNodeLocation(node) || clusterOf(node)?.location || "";

  const categoryCounts = useMemo(() => {
    const counts: Record<CategoryFilter, number> = { all: nodes.length, cloud: 0, edge: 0, robot: 0, dev: 0, unknown: 0 };
    nodes.forEach((node) => getNodeCategories(node).forEach((item) => counts[item]++));
    return counts;
  }, [nodes]);

  const filteredNodes = useMemo(() => {
    const normalizedQuery = query.trim().toLowerCase();
    const { type, phase, cluster, location } = columnFilters;
    const hit = (selected: string[], value: string) => selected.length === 0 || selected.includes(value);
    const controlPlane = (node: CRDNode) => Number(isControlPlaneLabels(getNodeAllLabels(node)));
    return nodes
      .filter((node) => {
        const address = nodeNetworkSearchText(node, nodeNetworks[nodeKey(node)]);
        const taskName = (nodeWorkloads[node.metadata.name]?.jobs ?? []).join(" ");
        const searchable =
          `${node.metadata.name} ${node.spec.displayName ?? ""} ${node.metadata.namespace ?? ""} ${clusterLabel(clusters, namespaceOf(node))} ${node.spec.agentType ?? ""} ${address} ${taskName} ${locationOf(node)}`.toLowerCase();
        return (
          (category === "all" || hasNodeCategory(node, category)) &&
          (type.length === 0 || getNodeCategories(node).some((item) => type.includes(item))) &&
          hit(phase, phaseOf(node)) && hit(cluster, namespaceOf(node) || "—") && hit(location, locationOf(node) || "—") &&
          (!normalizedQuery || searchable.includes(normalizedQuery))
        );
      })
      // Control planes first: each cluster is only as up as its control plane.
      .sort((a, b) => controlPlane(b) - controlPlane(a) || nodeLabel(a).localeCompare(nodeLabel(b), locale, { numeric: true }));
  }, [category, columnFilters, clusters, nodeWorkloads, nodes, nodeNetworks, query, locale]);

  const options = (values: string[], label: (value: string) => string, compare?: (a: string, b: string) => number) =>
    [...new Set(values)].sort(compare).map((value) => ({ value, label: label(value) }));
  const byLocale = (a: string, b: string) => a.localeCompare(b, locale);
  const categoryName = (value: NodeCategory) => t(categoryLabels[value].zh, categoryLabels[value].en);
  const filters: Array<{ key: FilterKey; label: string; options: Array<{ value: string; label: string }> }> = [
    { key: "type", label: t("类型", "Type"), options: categoryOrder.map((value) => ({ value, label: categoryName(value) })) },
    { key: "phase", label: t("状态", "Status"), options: options(nodes.map(phaseOf), (phase) => (phase === "Online" || phase === "Offline" ? c.status[phase] : phase)) },
    { key: "cluster", label: t("所属集群", "Cluster"), options: options(nodes.map((node) => namespaceOf(node) || "—"), (ns) => (ns === "—" ? "—" : clusterLabel(clusters, ns)), byLocale) },
    { key: "location", label: t("物理位置", "Location"), options: options(nodes.map((node) => locationOf(node) || "—"), (loc) => loc, byLocale) },
  ];
  const tabs: Array<{ value: CategoryFilter; label: string; icon: typeof LayoutGrid }> = [
    { value: "all", label: t("全部节点", "All nodes"), icon: LayoutGrid },
    ...categoryOrder.map((value) => ({ value, label: categoryName(value), icon: categoryLabels[value].icon })),
  ];
  const totalPages = Math.max(1, Math.ceil(filteredNodes.length / pageSize));
  const currentPage = Math.min(page, totalPages);
  const pagedNodes = filteredNodes.slice((currentPage - 1) * pageSize, currentPage * pageSize);

  return {
    category, setCategory, query, setQuery, columnFilters, setColumnFilters,
    currentPage, setPage, pageSize, setPageSize, clusterOf, locationOf,
    categoryCounts, filteredNodes, pagedNodes, filters, tabs,
  };
}

function useRemovalSync(clusters: ClusterSummary[], nodes: CRDNode[], onRefresh?: () => void | Promise<void>) {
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

  const activeRemovals = entries.filter((entry) => clusterIDs.includes(entry.clusterID) && (!entry.operation || removalOutcome(entry.operation) === "active"));
  return { activeRemovals, openDrawer };
}

function NodeTableSummary({
  label, total, online, selectable, allPageSelected, pagedCount, selectedCount, zh,
  onTogglePage, onSelectFiltered, onClearSelection,
}: {
  label?: string; total: number; online: number; selectable: boolean; allPageSelected: boolean;
  pagedCount: number; selectedCount: number; zh: boolean;
  onTogglePage: () => void; onSelectFiltered: () => void; onClearSelection?: () => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="node-resource-table-summary">
      <div>
        <strong>{label}</strong>
        <small>{total} {t("个节点", "nodes")} · {online} {t("在线", "online")}</small>
      </div>
      {selectable ? (
        <div className="node-batch-selection-actions">
          <label className="node-batch-select-all">
            <input type="checkbox" checked={allPageSelected} onChange={onTogglePage} />
            {t("全选当前页", "Select this page")}
          </label>
          <button type="button" className="plain-button" onClick={onSelectFiltered} disabled={pagedCount === 0}>{t("全选", "Select all")}</button>
          <button type="button" className="plain-button" onClick={onClearSelection} disabled={!selectedCount}>{t("取消全选", "Clear all")}</button>
        </div>
      ) : <span>{t("点击节点查看详情", "Select a node for details")}</span>}
    </div>
  );
}

type NodeResourceBrowserProps = AdminActions & {
  nodes: CRDNode[];
  // What the cluster column shows each node's namespace as.
  clusters: ClusterSummary[];
  nodeWorkloads?: Record<string, { jobs: string[]; workers: number }>;
  copy: Copy;
  onSelectNode: (name: string) => void;
  onRefresh?: () => void | Promise<void>;
  refreshing?: boolean;
  initialCategory?: CategoryFilter;
  initialQuery?: string;
  selectedNodeKeys?: Set<string>;
  onSelectionChange?: (keys: Set<string>) => void;
  onSelectFiltered?: (keys: string[]) => void;
  onClearSelection?: () => void;
};

function NodeCategoryTabs({ tabs, category, counts, zh, onSelect }: {
  tabs: Array<{ value: CategoryFilter; label: string; icon: typeof LayoutGrid }>;
  category: CategoryFilter;
  counts: Record<CategoryFilter, number>;
  zh: boolean;
  onSelect: (value: CategoryFilter) => void;
}) {
  const t = bilingual(zh);
  return (
    <div className="node-category-tabs" role="tablist" aria-label={t("节点类型", "Node types")}>
      {tabs.map(({ value, label, icon: Icon }) => (
        <button key={value} type="button" role="tab" aria-selected={category === value}
          className={`node-category-tab cat-${value}${category === value ? " active" : ""}`} onClick={() => onSelect(value)}>
          <span className="node-category-tab-icon"><Icon size={16} /></span>
          <span>{label}</span>
          <b>{counts[value]}</b>
        </button>
      ))}
    </div>
  );
}

function NodeResourceTable({
  pagedNodes, filters, columnFilters, clusterOf, locationOf, clusters, nodeNetworks, lan, holderMachines, nodeWorkloads,
  rowClass, selectable, selectedNodeKeys, onChoose, offlineInfoKey, onToggleOfflineInfo, onSelectNode, onRemove, admin, c, zh, openFor,
}: {
  pagedNodes: CRDNode[];
  filters: Array<{ key: FilterKey; label: string; options: Array<{ value: string; label: string }> }>;
  columnFilters: Record<FilterKey, string[]>;
  clusterOf: (node: CRDNode) => ClusterSummary | undefined;
  locationOf: (node: CRDNode) => string;
  clusters: ClusterSummary[];
  nodeNetworks: Record<string, NodeNetworkDisplay>;
  lan: Record<string, string>;
  holderMachines: Record<string, Machine>;
  nodeWorkloads: Record<string, { jobs: string[]; workers: number }>;
  rowClass: string;
  selectable: boolean;
  selectedNodeKeys?: Set<string>;
  onChoose: (keys: string[], on: boolean) => void;
  offlineInfoKey: string | null;
  onToggleOfflineInfo: (key: string) => void;
  onSelectNode: (name: string) => void;
  onRemove: (node: CRDNode) => void;
  admin: AdminActions;
  c: Copy;
  zh: boolean;
  openFor: ReturnType<typeof useColumnFilter>["openFor"];
}) {
  const t = bilingual(zh);
  return (
    <div className="node-resource-table">
      <div className={`node-resource-table-head${rowClass}`}>
        {selectable && <span aria-label={t("选择", "Select")} />}
        <span>{t("节点名称", "Node")}</span>
        {filters.map((filter) => (
          <ColumnFilterButton key={filter.key} label={filter.label} selectedCount={columnFilters[filter.key].length} onClick={openFor(filter.key)} />
        ))}
        <span>{t("节点 IP", "Node IP")}</span>
        <span>{t("资源与空闲", "Resources")}</span>
        <span>{t("任务", "Task")}</span>
        <span>{admin.onToggleScheduling ? t("调度管理", "Scheduling") : ""}</span>
      </div>
      <div className="node-resource-table-body">
        {pagedNodes.map((node) => {
          const key = nodeKey(node);
          const cluster = clusterOf(node);
          return (
            <NodeRow
              key={key} node={node} c={c} zh={zh} clusters={clusters} clusterID={cluster?.id ?? ""} location={locationOf(node) || "—"}
              network={nodeNetworks[key]} lan={lan[machineLANKey(cluster?.id ?? "", node.metadata.name)]}
              machine={holderMachines[node.metadata.name]} workload={nodeWorkloads[node.metadata.name]} rowClass={rowClass}
              onCheck={selectable ? (on) => onChoose([key], on) : undefined} selected={selectedNodeKeys?.has(key) ?? false}
              offlineInfoOpen={offlineInfoKey === key} onToggleOfflineInfo={() => onToggleOfflineInfo(key)}
              onSelectNode={onSelectNode} onRemove={() => onRemove(node)} admin={admin}
            />
          );
        })}
        {pagedNodes.length === 0 && (
          <div className="node-resource-empty">
            <LayoutGrid size={22} />
            <strong>{t("没有符合条件的节点", "No matching nodes")}</strong>
            <small>{t("尝试切换分类或清除筛选条件", "Try another category or filter")}</small>
          </div>
        )}
      </div>
    </div>
  );
}

export function NodeResourceBrowser({
  nodes, clusters, nodeWorkloads = {}, copy: c, onSelectNode, onRefresh, refreshing,
  initialCategory = "all", initialQuery = "", selectedNodeKeys, onSelectionChange, onSelectFiltered, onClearSelection,
  ...admin
}: NodeResourceBrowserProps) {
  const zh = c.nav.overview === "总览";
  const t = bilingual(zh);
  const nodeNetworks = useNodeNetworks(nodes);
  const { activeRemovals, openDrawer } = useRemovalSync(clusters, nodes, onRefresh);
  const [removingNode, setRemovingNode] = useState<CRDNode | null>(null);
  const [offlineInfoKey, setOfflineInfoKey] = useState<string | null>(null);
  const { openKey, anchorRect, openFor, close } = useColumnFilter();
  const { pagedNodes, ...browser } = useNodeBrowserFilters({ nodes, clusters, nodeWorkloads, nodeNetworks, c, zh, initialCategory, initialQuery });
  const { machines: holderMachines, lan } = useRobotMachines(nodes.length > 0, true);
  const onlineCount = browser.filteredNodes.filter((node) => node.status?.phase === "Online").length;
  const selectable = Boolean(selectedNodeKeys && onSelectionChange);
  const pagedKeys = pagedNodes.map(nodeKey);
  const allPageSelected = pagedKeys.length > 0 && pagedKeys.every((key) => selectedNodeKeys?.has(key));
  const choose = (keys: string[], on: boolean) => {
    const next = new Set(selectedNodeKeys);
    keys.forEach((key) => (on ? next.add(key) : next.delete(key)));
    onSelectionChange?.(next);
  };
  const openFilter = browser.filters.find((filter) => filter.key === openKey);
  const rowClass = `${admin.onToggleScheduling ? " has-admin-actions" : ""}${selectable ? " has-selection" : ""}`;

  return (
    <>
      <div className="node-resource-browser">
        <NodeCategoryTabs tabs={browser.tabs} category={browser.category} counts={browser.categoryCounts} zh={zh} onSelect={browser.setCategory} />
        <PageToolbar
          placeholder={t("搜索节点名称、集群、IP 或任务名称...", "Search node, cluster, IP or task...")}
          value={browser.query} onChange={browser.setQuery} count={browser.filteredNodes.length} copy={c} onRefresh={onRefresh} refreshing={refreshing}
        />
        <section className={`panel node-resource-table-panel refreshable-region${refreshing ? " is-refreshing" : ""}`} aria-busy={refreshing}>
          {activeRemovals.length > 0 && (
            <div className="node-removal-banner">
              <span className="node-removal-banner-dot" />
              <span>{t(`正在删除 ${activeRemovals.length} 个节点`, `Removing ${activeRemovals.length} ${activeRemovals.length === 1 ? "node" : "nodes"}`)}</span>
              <button type="button" className="plain-button" onClick={() => openDrawer(activeRemovals[0].clusterID, activeRemovals[0].nodeName)}>
                {t("查看任务", "View tasks")}
              </button>
            </div>
          )}
          <NodeTableSummary
            label={browser.tabs.find((tab) => tab.value === browser.category)?.label} total={browser.filteredNodes.length} online={onlineCount}
            selectable={selectable} allPageSelected={allPageSelected} pagedCount={pagedKeys.length} selectedCount={selectedNodeKeys?.size ?? 0} zh={zh}
            onTogglePage={() => choose(pagedKeys, !allPageSelected)} onSelectFiltered={() => onSelectFiltered?.(pagedKeys)} onClearSelection={onClearSelection}
          />
          {selectable && selectedNodeKeys && <RobotHolderBar nodes={browser.filteredNodes} chosen={selectedNodeKeys} zh={zh} onChoose={choose} />}
          <NodeResourceTable
            pagedNodes={pagedNodes} filters={browser.filters} columnFilters={browser.columnFilters}
            clusterOf={browser.clusterOf} locationOf={browser.locationOf} clusters={clusters}
            nodeNetworks={nodeNetworks} lan={lan} holderMachines={holderMachines} nodeWorkloads={nodeWorkloads}
            rowClass={rowClass} selectable={selectable} selectedNodeKeys={selectedNodeKeys} onChoose={choose}
            offlineInfoKey={offlineInfoKey} onToggleOfflineInfo={(key) => setOfflineInfoKey((cur) => (cur === key ? null : key))}
            onSelectNode={onSelectNode} onRemove={setRemovingNode} admin={admin} c={c} zh={zh} openFor={openFor}
          />
          <RefreshOverlay visible={!!refreshing} label={t("正在刷新全部节点", "Refreshing all nodes")} />
        </section>
        <Pagination page={browser.currentPage} pageSize={browser.pageSize} total={browser.filteredNodes.length} onPageChange={browser.setPage} onPageSizeChange={browser.setPageSize} zh={zh} />
        {openFilter && (
          <ColumnFilterPopover
            label={openFilter.label} options={openFilter.options} selected={browser.columnFilters[openFilter.key]}
            onChange={(selected) => browser.setColumnFilters((cur) => ({ ...cur, [openFilter.key]: selected }))}
            anchorRect={anchorRect} onClose={close} zh={zh}
          />
        )}
      </div>
      {removingNode && <RemoveNodeDialog zh={zh} node={removingNode} onClose={() => setRemovingNode(null)} />}
    </>
  );
}

function NodeRow({
  node, c, zh, clusters, clusterID, location, network, lan, machine, workload, rowClass, onCheck, selected, offlineInfoOpen,
  onToggleOfflineInfo, onSelectNode, onRemove, admin,
}: {
  node: CRDNode; c: Copy; zh: boolean; clusters: ClusterSummary[]; clusterID: string; location: string;
  network?: NodeNetworkDisplay; lan?: string; machine?: Machine; workload?: { jobs: string[]; workers: number };
  rowClass: string; onCheck?: (on: boolean) => void; selected: boolean; offlineInfoOpen: boolean;
  onToggleOfflineInfo: () => void; onSelectNode: (name: string) => void; onRemove: () => void; admin: AdminActions;
}) {
  const t = bilingual(zh);
  const { entryFor } = useRemovalProgress();
  const name = node.metadata.name;
  const phase = (node.status?.phase ?? "Offline") as Phase;
  const removalEntry = clusterID ? entryFor(clusterID, name) : undefined;
  const removal = removalEntry && (removalEntry.operation ? removalOutcome(removalEntry.operation) : "active");
  const removalStage = removalEntry?.operation?.status?.stage;
  const jobCount = workload?.jobs.length ?? 0;
  const resource = getNodeResourceSummary(node, zh);
  const controlPlane = isControlPlaneLabels(getNodeAllLabels(node));
  const linkDown = network?.site && nodeLinkHealth(network.site) === "down";
  return (
    <div className={`node-resource-row${rowClass}${selected ? " selected" : ""}${linkDown ? " link-down" : ""}`}>
      {onCheck && (
        <span className="node-batch-checkbox">
          <input type="checkbox" checked={selected} aria-label={`${t("选择节点", "Select node")} ${nodeLabel(node)}`}
            onClick={(event) => event.stopPropagation()} onChange={() => onCheck(!selected)} />
        </span>
      )}
      <button type="button" className="node-row-primary node-detail-link" onClick={() => onSelectNode(name)} aria-label={`${t("查看节点", "View node")} ${nodeLabel(node)}`}>
        <span className={`node-status-ring ${phase.toLowerCase()}`} />
        <strong className="node-row-name"><NodeName node={node} /></strong>
        {controlPlane && (
          <span className="control-plane-badge" title={t("这台是所在集群的控制面", "This node is its cluster's control plane")}>{t("控制面", "Control plane")}</span>
        )}
      </button>
      <span className="node-type-list">
        {getNodeCategories(node).map((item) => {
          const info = categoryLabels[item];
          const Icon = info.icon;
          return <span key={item} className={`node-type-cell cat-${item}`}><Icon size={13} />{t(info.zh, info.en)}</span>;
        })}
      </span>
      <NodeStatusCell
        node={node} c={c} zh={zh} phase={phase} machine={machine} network={network}
        removal={removal} removalStage={removalStage} offlineInfoOpen={offlineInfoOpen} onToggleOfflineInfo={onToggleOfflineInfo}
      />
      <span className="node-row-meta" title={namespaceOf(node) || "—"}>
        <ClusterName clusters={clusters} namespace={namespaceOf(node) || "—"} stacked />
      </span>
      <span className="node-row-location" title={location}>{location}</span>
      <NodeNetworkAddresses node={node} network={network} lan={lan} zh={zh} />
      <span className="node-row-resource" title={resource.lines.map((line) => `${line.secondary} ${line.primary}`).join("\n")}>
        {resource.lines.length ? resource.lines.map((line) => (
          <span className={`node-row-resource-line ${line.kind}`} key={line.key}>
            <strong className={line.label === t("未标注", "Unlabeled") ? "unlabeled" : undefined}>{line.label}</strong>
            <i aria-hidden="true">·</i>
            <small>{line.amount}</small>
          </span>
        )) : <small>{resource.primary}</small>}
      </span>
      <span className="node-row-task" title={workload?.jobs.join(t("、", ", ")) ?? ""}>
        <i className={`embodied-task-dot ${jobCount ? "active" : "idle"}`} />
        {jobCount ? t(`${jobCount} 个任务 · ${workload?.workers ?? 0} 个 Worker`, `${jobCount} jobs · ${workload?.workers ?? 0} workers`) : t("无", "None")}
      </span>
      {!admin.onToggleScheduling ? (
        <ChevronRight size={15} className="node-row-chevron" />
      ) : heldByVendor(node) ? (
        <span className="node-scheduling-actions"><span className="node-scheduling-state">{t("归厂商使用", "Vendor's")}</span></span>
      ) : (
        <NodeAdminActions
          node={node} zh={zh} clusterID={clusterID} removal={removal} controlPlane={controlPlane}
          onRemove={onRemove} admin={admin} onToggleScheduling={admin.onToggleScheduling}
        />
      )}
      {removal === "active" && (
        <span className="node-row-removal-progress" aria-label={t("删除进度", "Removal progress")}>
          <i style={{ width: `${removalStageProgress(removalStage)}%` }} />
        </span>
      )}
    </div>
  );
}
