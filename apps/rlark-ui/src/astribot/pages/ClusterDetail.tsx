import { useState } from "react";
import { Activity, Bot, CloudCog, MapPin, Network, Pencil, Server } from "lucide-react";
import type { Copy } from "../../i18n";
import type { CRDNode } from "../../types";
import { hasNodeCategory } from "../../utils/nodes";
import { MetricCard } from "../../components/shared";
import { putClusterField } from "../clustersApi";
import { ClusterStatus } from "../components/ClusterStatus";
import { ErrorNotice } from "../components/ErrorNotice";
import { NodeResourceBrowser } from "../components/NodeResourceBrowser";
import { RobotControls } from "../components/RobotControls";
import { useAction } from "../components/useAction";
import type { useRobotPower } from "../components/useRobotPower";
import { bilingual } from "../i18n";
import {
  clusterOnlineRate,
  clusterTypeLabel,
  ourClusterTypeLabel,
  type ClusterSummary,
} from "../lib/clusterDisplay";
import { clusterTypes, type ClusterType } from "../lib/clusterType";
import { controlledRobot } from "../lib/controlledRobot";
import { hasHolder, vendorHolds } from "../lib/robotHolder";
import { ClusterRenameDialog } from "./ClusterRenameDialog";

function ClusterTypeSelect({
  value,
  pending,
  zh,
  onSave,
}: {
  value?: ClusterType;
  pending: boolean;
  zh: boolean;
  onSave: (clusterType: ClusterType) => void;
}) {
  const t = bilingual(zh);
  return (
    <select
      aria-label={t("集群类型", "Cluster type")}
      value={value ?? ""}
      disabled={pending}
      onChange={(event) => onSave(event.target.value as ClusterType)}
    >
      <option value="" disabled>
        {t("设置集群类型", "Set the cluster type")}
      </option>
      {clusterTypes.map((type) => (
        <option key={type.value} value={type.value}>
          {t(...type.label)}
        </option>
      ))}
    </select>
  );
}

function ClusterHero({
  cluster,
  adminMode,
  savingType,
  zh,
  onSaveType,
  onRename,
}: {
  cluster: ClusterSummary;
  adminMode: boolean;
  savingType: boolean;
  zh: boolean;
  onSaveType: (clusterType: ClusterType) => void;
  onRename: () => void;
}) {
  const t = bilingual(zh);
  const place = [cluster.region, cluster.location].filter(Boolean).join(" · ");
  return (
    <section className="panel cluster-detail-hero">
      <div className="cluster-detail-identity">
        <span>
          <CloudCog size={24} />
        </span>
        <div>
          <small>
            {ourClusterTypeLabel(cluster.clusterType, zh)}
            {cluster.type && ` · ${clusterTypeLabel(cluster.type, zh)}`}
          </small>
          <h2>{cluster.name}</h2>
          {cluster.name !== cluster.id && <code className="real-name">{cluster.id}</code>}
          <p>
            <MapPin size={13} />
            {place || t("未配置区域信息", "No region metadata")}
          </p>
        </div>
      </div>
      <div className="cluster-detail-hero-actions">
        {adminMode && (
          <ClusterTypeSelect value={cluster.clusterType} pending={savingType} zh={zh} onSave={onSaveType} />
        )}
        {adminMode && (
          <button type="button" className="secondary-button" onClick={onRename}>
            <Pencil size={14} />
            {t("名称与位置", "Name and place")}
          </button>
        )}
        <ClusterStatus phase={cluster.phase} zh={zh} />
      </div>
    </section>
  );
}

function ClusterMetrics({ cluster, zh }: { cluster: ClusterSummary; zh: boolean }) {
  const t = bilingual(zh);
  return (
    <section className="cluster-detail-metrics">
      <MetricCard
        icon={Server}
        tone="blue"
        label={t("节点总数", "Nodes")}
        value={`${cluster.totalNodes}`}
        note={`${cluster.onlineNodes} ${t("在线", "online")}`}
      />
      <MetricCard
        icon={Activity}
        tone="mint"
        label={t("在线率", "Online rate")}
        value={`${clusterOnlineRate(cluster)}%`}
        note={`${cluster.onlineNodes}/${cluster.totalNodes}`}
      />
      <MetricCard
        icon={Network}
        tone="orange"
        label={t("离线节点", "Offline nodes")}
        value={`${cluster.offlineNodes}`}
        note={cluster.offlineNodes ? t("需要关注", "Needs attention") : t("运行正常", "Healthy")}
      />
      <MetricCard
        icon={Bot}
        tone="purple"
        label={t("运行任务", "Running jobs")}
        value={`${cluster.runningJobs}`}
        note={t("节点标签统计", "From node labels")}
      />
    </section>
  );
}

type ClusterNodesProps = {
  cluster: ClusterSummary;
  clusters: ClusterSummary[];
  nodes: CRDNode[];
  copy: Copy;
  zh: boolean;
  refreshing: boolean;
  chosenRobotKeys: Set<string>;
  onChosenRobotKeys: (keys: Set<string>) => void;
  robotPower: ReturnType<typeof useRobotPower>;
  onSelectNode: (name: string) => void;
  onRefresh: () => Promise<void>;
};

// The cluster's nodes, with the power controls of its robots that no vendor holds.
function ClusterNodes({
  cluster,
  clusters,
  nodes,
  copy,
  zh,
  refreshing,
  chosenRobotKeys,
  onChosenRobotKeys,
  robotPower,
  onSelectNode,
  onRefresh,
}: ClusterNodesProps) {
  const t = bilingual(zh);
  const robots =
    cluster.clusterType === "robot"
      ? nodes.filter((node) => hasNodeCategory(node, "robot") && !vendorHolds(node.metadata.labels)).map(controlledRobot)
      : [];
  const hasSelectableRobots =
    robots.length > 0 || nodes.some((node) => hasHolder(node.metadata.labels));
  const selection = hasSelectableRobots
    ? {
        selectedNodeKeys: chosenRobotKeys,
        onSelectionChange: onChosenRobotKeys,
        onClearSelection: () => onChosenRobotKeys(new Set()),
      }
    : {};
  return (
    <section className="cluster-detail-nodes">
      <div className="section-heading compact">
        <div>
          <span className="eyebrow">{t("集群节点", "Cluster nodes")}</span>
          <h2>{t("节点资源", "Node resources")}</h2>
        </div>
      </div>
      {robots.length > 0 && (
        <RobotControls
          robots={robots}
          chosen={robots.filter((robot) => chosenRobotKeys.has(robot.key))}
          power={robotPower}
          zh={zh}
        />
      )}
      <NodeResourceBrowser
        nodes={nodes}
        clusters={clusters}
        copy={copy}
        zh={zh}
        onRefresh={onRefresh}
        refreshing={refreshing}
        onSelectNode={onSelectNode}
        {...selection}
      />
    </section>
  );
}

type ClusterDetailProps = ClusterNodesProps & {
  adminMode: boolean;
  error: string;
  onBack: () => void;
  onReload: () => Promise<void>;
};

export function ClusterDetail({ adminMode, error, onBack, onReload, ...list }: ClusterDetailProps) {
  const { cluster, clusters, zh } = list;
  const t = bilingual(zh);
  const [renameOpen, setRenameOpen] = useState(false);
  // Its error is a cluster type that was not saved; error is the list's own, which the next read clears.
  const typeSave = useAction();
  const saveType = (clusterType: ClusterType) =>
    void typeSave.run(async () => {
      await putClusterField(cluster.id, "cluster-type", { clusterType });
      await onReload();
    });

  return (
    <div className="page-content resource-page cluster-management-page cluster-detail-page">
      <div className="section-heading compact">
        <div>
          <button className="plain-button back-button" onClick={onBack}>
            ← {t("返回集群列表", "Back to clusters")}
          </button>
          <span className="eyebrow">{t("集群详情", "Cluster detail")}</span>
        </div>
      </div>
      <ClusterHero
        cluster={cluster}
        adminMode={adminMode}
        savingType={typeSave.pending}
        zh={zh}
        onSaveType={saveType}
        onRename={() => setRenameOpen(true)}
      />
      {[...new Set([typeSave.error, error])].map((message) => (
        <ErrorNotice key={message} message={message} spaced />
      ))}
      {renameOpen && (
        <ClusterRenameDialog
          cluster={cluster}
          clusters={clusters}
          zh={zh}
          onClose={() => setRenameOpen(false)}
          onSaved={onReload}
        />
      )}
      <ClusterMetrics cluster={cluster} zh={zh} />
      <ClusterNodes {...list} />
    </div>
  );
}
