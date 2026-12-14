import { useState } from "react";
import { Activity, Bot, CloudCog, MapPin, Network, Pencil, Server } from "lucide-react";
import type { Copy } from "../../i18n";
import type { ClusterSummary as RLarkClusterSummary, CRDNode } from "../../types";
import { hasNodeCategory } from "../../utils/nodes";
import { MetricCard } from "../../components/shared";
import { NodeResourceBrowser } from "../components/NodeResourceBrowser";
import { RobotControls } from "../components/RobotControls";
import { useRobotPower } from "../components/useRobotPower";
import { controlledRobot, heldByVendor } from "../lib/robotPower";
import { clusterTypes, putClusterField, type ClusterType, type WithClusterType } from "../api";
import { displayNameError, displayNameMessage, displayNameRefusal } from "../lib/displayName";
import type { ControlPlaneNode } from "../lib/controlPlanes";
import type { KubernetesVersions } from "../lib/kubernetesVersion";

export type ClusterSummary = RLarkClusterSummary &
  WithClusterType & {
    displayName?: string;
    controlPlanes?: ControlPlaneNode[];
    kubernetes?: KubernetesVersions;
  };

export const clusterPhaseLabels: Record<string, readonly [string, string]> = {
  Online: ["在线", "Online"],
  Downgraded: ["服务降级", "Downgraded"],
  Delisted: ["已下架", "Delisted"],
  Cordoned: ["停用调度", "Cordoned"],
  Draining: ["排空中", "Draining"],
  Offline: ["离线", "Offline"],
};

const clusterTypeLabels: Record<string, readonly [string, string]> = {
  Cloud: ["云集群", "Cloud"],
  Embodied: ["具身集群", "Embodied"],
  Hybrid: ["混合集群", "Hybrid"],
};

export function clusterTypeLabel(type: string, zh: boolean) {
  return type ? (clusterTypeLabels[type]?.[zh ? 0 : 1] ?? type) : "—";
}

export function ourClusterTypeLabel(type: ClusterType | undefined, zh: boolean) {
  const found = clusterTypes.find((item) => item.value === type);
  return found ? (zh ? found.zh : found.en) : zh ? "未分类" : "No type";
}

export function ClusterStatus({ phase, zh }: { phase: string; zh: boolean }) {
  return (
    <span className={`cluster-health-badge ${phase.toLowerCase()}`}>
      <i /> {clusterPhaseLabels[phase]?.[zh ? 0 : 1] ?? phase}
    </span>
  );
}

export function ClusterDetail({
  cluster,
  clusters,
  nodes,
  copy,
  zh,
  adminMode,
  error,
  refreshing,
  chosenRobotKeys,
  onError,
  onChosenRobotKeys,
  robotPower,
  onBack,
  onSelectNode,
  onRefresh,
  onReload,
}: {
  cluster: ClusterSummary;
  clusters: ClusterSummary[];
  nodes: CRDNode[];
  copy: Copy;
  zh: boolean;
  adminMode: boolean;
  error: string;
  refreshing: boolean;
  chosenRobotKeys: Set<string>;
  onError: (error: string) => void;
  onChosenRobotKeys: (keys: Set<string>) => void;
  robotPower: ReturnType<typeof useRobotPower>;
  onBack: () => void;
  onSelectNode: (name: string) => void;
  onRefresh: () => Promise<void>;
  onReload: () => Promise<void>;
}) {
  const [typePending, setTypePending] = useState(false);
  const [renameOpen, setRenameOpen] = useState(false);
  const robots =
    cluster.clusterType === "robot"
      ? nodes
          .filter((node) => hasNodeCategory(node, "robot") && !heldByVendor(node))
          .map(controlledRobot)
      : [];
  const chosenRobots = robots.filter((robot) => chosenRobotKeys.has(robot.key));
  const onlineRate = cluster.totalNodes
    ? Math.round((cluster.onlineNodes / cluster.totalNodes) * 100)
    : 0;
  const hasSelectableRobots =
    robots.length > 0 || nodes.some((node) => node.metadata.labels?.["rlark.io/robot-holder"]);

  const saveClusterType = async (clusterType: ClusterType) => {
    setTypePending(true);
    onError("");
    try {
      await putClusterField(cluster.id, "cluster-type", { clusterType });
      await onReload();
    } catch (reason) {
      onError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setTypePending(false);
    }
  };

  return (
    <div className="page-content resource-page cluster-management-page cluster-detail-page">
      <div className="section-heading compact">
        <div>
          <button className="plain-button back-button" onClick={onBack}>
            ← {zh ? "返回集群列表" : "Back to clusters"}
          </button>
          <span className="eyebrow">{zh ? "集群详情" : "Cluster detail"}</span>
        </div>
      </div>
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
              {[cluster.region, cluster.location].filter(Boolean).join(" · ") ||
                (zh ? "未配置区域信息" : "No region metadata")}
            </p>
          </div>
        </div>
        <div className="cluster-detail-hero-actions">
          {adminMode && (
            <select
              aria-label={zh ? "集群类型" : "Cluster type"}
              value={cluster.clusterType ?? ""}
              disabled={typePending}
              onChange={(event) => void saveClusterType(event.target.value as ClusterType)}
            >
              <option value="" disabled>
                {zh ? "设置集群类型" : "Set the cluster type"}
              </option>
              {clusterTypes.map((type) => (
                <option key={type.value} value={type.value}>
                  {zh ? type.zh : type.en}
                </option>
              ))}
            </select>
          )}
          {adminMode && (
            <button
              type="button"
              className="secondary-button"
              onClick={() => setRenameOpen(true)}
            >
              <Pencil size={14} />
              {zh ? "名称与位置" : "Name and place"}
            </button>
          )}
          <ClusterStatus phase={cluster.phase} zh={zh} />
        </div>
      </section>
      {error && (
        <div className="cert-error" role="alert" style={{ marginBottom: 12 }}>
          {error}
        </div>
      )}
      {renameOpen && (
        <ClusterRenameDialog
          cluster={cluster}
          clusters={clusters}
          zh={zh}
          onClose={() => setRenameOpen(false)}
          onSaved={onReload}
        />
      )}
      <section className="cluster-detail-metrics">
        <MetricCard
          icon={Server}
          tone="blue"
          label={zh ? "节点总数" : "Nodes"}
          value={`${cluster.totalNodes}`}
          note={`${cluster.onlineNodes} ${zh ? "在线" : "online"}`}
        />
        <MetricCard
          icon={Activity}
          tone="mint"
          label={zh ? "在线率" : "Online rate"}
          value={`${onlineRate}%`}
          note={`${cluster.onlineNodes}/${cluster.totalNodes}`}
        />
        <MetricCard
          icon={Network}
          tone="orange"
          label={zh ? "离线节点" : "Offline nodes"}
          value={`${cluster.offlineNodes}`}
          note={
            cluster.offlineNodes
              ? zh
                ? "需要关注"
                : "Needs attention"
              : zh
                ? "运行正常"
                : "Healthy"
          }
        />
        <MetricCard
          icon={Bot}
          tone="purple"
          label={zh ? "运行任务" : "Running jobs"}
          value={`${cluster.runningJobs}`}
          note={zh ? "节点标签统计" : "From node labels"}
        />
      </section>
      <section className="cluster-detail-nodes">
        <div className="section-heading compact">
          <div>
            <span className="eyebrow">{zh ? "集群节点" : "Cluster nodes"}</span>
            <h2>{zh ? "节点资源" : "Node resources"}</h2>
          </div>
        </div>
        {robots.length > 0 && (
          <RobotControls
            robots={robots}
            chosen={chosenRobots}
            power={robotPower}
            zh={zh}
          />
        )}
        <NodeResourceBrowser
          nodes={nodes}
          clusters={clusters}
          copy={copy}
          onRefresh={onRefresh}
          refreshing={refreshing}
          onSelectNode={onSelectNode}
          {...(hasSelectableRobots && {
            selectedNodeKeys: chosenRobotKeys,
            onSelectionChange: onChosenRobotKeys,
            onSelectFiltered: (keys: string[]) => onChosenRobotKeys(new Set(keys)),
            onClearSelection: () => onChosenRobotKeys(new Set()),
          })}
        />
      </section>
    </div>
  );
}

function ClusterRenameDialog({
  cluster,
  clusters,
  zh,
  onClose,
  onSaved,
}: {
  cluster: ClusterSummary;
  clusters: ClusterSummary[];
  zh: boolean;
  onClose: () => void;
  onSaved: () => Promise<unknown>;
}) {
  const [displayName, setDisplayName] = useState(cluster.displayName ?? "");
  const [location, setLocation] = useState(cluster.location ?? "");
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);

  const save = async () => {
    const existing = clusters.map((item) => ({
      id: item.id,
      name: item.id,
      displayName: item.displayName,
    }));
    const invalid = displayNameError(displayName, cluster.id, existing);
    if (invalid) return setError(displayNameMessage(invalid, "cluster", zh));
    setPending(true);
    setError("");
    try {
      const nextName = displayName.trim();
      const nextLocation = location.trim();
      if (nextName !== (cluster.displayName ?? "")) {
        await putClusterField(cluster.id, "display-name", { displayName: nextName });
      }
      if (nextLocation !== (cluster.location ?? "")) {
        await putClusterField(cluster.id, "location", { location: nextLocation });
      }
      await onSaved();
      onClose();
    } catch (reason) {
      const refusal = displayNameRefusal(reason);
      setError(
        refusal
          ? displayNameMessage(refusal, "cluster", zh)
          : reason instanceof Error
            ? reason.message
            : String(reason),
      );
    } finally {
      setPending(false);
    }
  };

  return (
    <div className="modal-backdrop cluster-rename-backdrop">
      <div
        className="modal"
        style={{ maxWidth: 480 }}
        role="dialog"
        aria-modal="true"
        aria-labelledby="cluster-rename-title"
      >
        <div className="modal-head">
          <div>
            <span className="eyebrow">
              {zh ? "集群显示名与物理位置" : "Cluster display name and place"}
            </span>
            <h2 id="cluster-rename-title">{zh ? "名称与位置" : "Name and place"}</h2>
          </div>
          <button
            className="icon-button"
            disabled={pending}
            onClick={onClose}
            aria-label={zh ? "关闭" : "Close"}
          >
            ×
          </button>
        </div>
        <div className="modal-body">
          <div className="form-section">
            <div className="form-section-head">
              <small>{zh ? "集群 ID（不变）" : "Cluster ID (never changes)"}</small>
            </div>
            <code className="real-name">{cluster.id}</code>
          </div>
          <div className="form-section">
            <div className="form-section-head">
              <small>{zh ? "显示名" : "Display name"}</small>
            </div>
            <input
              value={displayName}
              maxLength={64}
              autoFocus
              disabled={pending}
              placeholder={cluster.id}
              onChange={(event) => setDisplayName(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Enter") void save();
              }}
            />
            <small className="muted" style={{ display: "block", marginTop: 4 }}>
              {zh
                ? "留空则显示 ID。最多 64 个字符，支持中英文、数字以及-_."
                : "Leave empty to show the ID. At most 64 Chinese/English letters, digits, -, _ and ."}
            </small>
          </div>
          <div className="form-section">
            <div className="form-section-head">
              <small>{zh ? "物理位置" : "Location"}</small>
            </div>
            <input
              value={location}
              maxLength={64}
              disabled={pending}
              placeholder={zh ? "例如 东莞" : "e.g. Dongguan"}
              onChange={(event) => setLocation(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Enter") void save();
              }}
            />
            <small className="muted" style={{ display: "block", marginTop: 4 }}>
              {zh
                ? "集群里的节点都显示这个位置，单个节点设置了自己的位置时以节点为准。"
                : "Every node of the cluster shows it, unless a node names its own."}
            </small>
          </div>
          {error && (
            <div className="cert-error" role="alert" style={{ marginBottom: 12 }}>
              {error}
            </div>
          )}
          <div className="step-actions">
            <button className="secondary-button" disabled={pending} onClick={onClose}>
              {zh ? "取消" : "Cancel"}
            </button>
            <button className="primary-button" disabled={pending} onClick={() => void save()}>
              {pending ? (zh ? "保存中…" : "Saving…") : zh ? "保存" : "Save"}
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
