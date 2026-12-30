import { useEffect, useState, type MouseEvent } from "react";
import { ArrowUpRight, ChevronRight, MoreHorizontal } from "lucide-react";
import { imageRegistriesApi, storageClassesApi, type ImageRegistryItem } from "../../backend";
import { ColumnFilterButton, RefreshOverlay } from "../../components/shared";
import { bilingual } from "../i18n";
import { clusterMenuActions, type ClusterAction } from "../lib/clusterActions";
import {
  clusterPhaseLabels,
  clusterTypeLabel,
  ourClusterTypeLabel,
  type ClusterSummary,
} from "../lib/clusterDisplay";
import { normalizeStorageClass, storageProviderLabel, type StorageClass } from "../lib/storageClass";
import { withWebBase } from "../lib/webBase";
import "./ClusterInfraSummary.css";

// Localize cluster lifecycle phases; Delisted renders as 已下线 to match the AstriGuard console vocabulary.
export function formatClusterPhase(phase: string, zh: boolean): string {
  if (phase === "Delisted") return bilingual(zh)("已下线", "Delisted");
  const label = clusterPhaseLabels[phase];
  return label ? bilingual(zh)(...label) : phase || "—";
}

function phaseToneClass(phase: string): string {
  const key = phase.toLowerCase();
  if (key === "online") return "is-online";
  if (key === "offline") return "is-offline";
  if (key === "delisted") return "is-delisted";
  if (key === "downgraded" || key === "draining" || key === "cordoned") return `is-${key}`;
  return "";
}

function RowActionMenu({
  cluster,
  open,
  pending,
  zh,
  onToggle,
  onAction,
}: {
  cluster: ClusterSummary;
  open: boolean;
  pending: boolean;
  zh: boolean;
  onToggle: () => void;
  onAction: (action: ClusterAction) => void;
}) {
  const label = bilingual(zh)("集群操作", "Cluster actions");
  return (
    <span
      className="cluster-actions"
      onClick={(event) => event.stopPropagation()}
      onKeyDown={(event) => event.stopPropagation()}
    >
      <button type="button" className="icon-button" title={label} aria-label={label} onClick={onToggle}>
        <MoreHorizontal size={16} />
      </button>
      {open && (
        <span className="cluster-action-menu">
          {clusterMenuActions(cluster, pending, zh).map((item) => (
            <button
              key={item.action}
              type="button"
              disabled={item.disabled}
              className={item.danger ? "danger" : undefined}
              title={item.title}
              onClick={() => onAction(item.action)}
            >
              {item.label}
            </button>
          ))}
        </span>
      )}
    </span>
  );
}

export function ClusterInfraTable({
  clusters,
  loading,
  refreshing,
  adminMode,
  zh,
  typeFilterCount,
  phaseFilterCount,
  actionClusterID,
  actionPending,
  onOpenFilter,
  onSelectCluster,
  onToggleActionMenu,
  onClusterAction,
}: {
  clusters: ClusterSummary[];
  loading: boolean;
  refreshing: boolean;
  adminMode: boolean;
  zh: boolean;
  typeFilterCount: number;
  phaseFilterCount: number;
  actionClusterID?: string;
  actionPending: boolean;
  onOpenFilter: (key: string) => (event: MouseEvent<HTMLButtonElement>) => void;
  onSelectCluster: (id: string) => void;
  onToggleActionMenu: (id?: string) => void;
  onClusterAction: (cluster: ClusterSummary, action: ClusterAction) => void;
}) {
  const t = bilingual(zh);
  return (
    <section
      className={`cluster-infra-panel refreshable-region${refreshing ? " is-refreshing" : ""}`}
      aria-busy={refreshing}
    >
      <div className="cluster-infra-panel-head">
        <h3>{t(`集群列表（${clusters.length}）`, `Clusters (${clusters.length})`)}</h3>
      </div>
      <div className="cluster-infra-table-wrap">
        <table className="cluster-infra-table">
          <thead>
            <tr>
              <th>{t("集群名称 / ID", "Cluster / ID")}</th>
              <th>
                <ColumnFilterButton
                  label={t("类型", "Type")}
                  selectedCount={typeFilterCount}
                  onClick={onOpenFilter("type")}
                />
              </th>
              <th>
                <ColumnFilterButton
                  label={t("状态", "Status")}
                  selectedCount={phaseFilterCount}
                  onClick={onOpenFilter("phase")}
                />
              </th>
              <th className="num">{t("就绪 / 总节点", "Ready / Total")}</th>
              <th className="num">{t("运行任务", "Running Jobs")}</th>
              <th>Namespace</th>
              <th className="cluster-infra-actions-cell">{adminMode ? t("操作", "Actions") : ""}</th>
            </tr>
          </thead>
          <tbody>
            {loading && (
              <tr>
                <td colSpan={7} className="cluster-infra-empty">
                  {t("正在加载集群…", "Loading clusters…")}
                </td>
              </tr>
            )}
            {!loading && clusters.length === 0 && (
              <tr>
                <td colSpan={7} className="cluster-infra-empty">
                  {t("没有符合条件的集群", "No matching clusters")}
                </td>
              </tr>
            )}
            {!loading && clusters.map((cluster) => {
              const menuOpen = actionClusterID === cluster.id;
              const openCluster = () => {
                onToggleActionMenu(undefined);
                onSelectCluster(cluster.id);
              };
              const typeText = cluster.clusterType
                ? ourClusterTypeLabel(cluster.clusterType, zh)
                : cluster.type
                  ? clusterTypeLabel(cluster.type, zh)
                  : "—";
              return (
                <tr
                  key={cluster.id}
                  className="is-clickable"
                  tabIndex={0}
                  onClick={openCluster}
                  onKeyDown={(event) => {
                    if (event.key === "Enter" || event.key === " ") {
                      event.preventDefault();
                      openCluster();
                    }
                  }}
                >
                  <td>
                    <span className="cluster-infra-primary">
                      <strong>{cluster.name}</strong>
                      <small className="cluster-infra-mono">
                        {cluster.id}
                        {cluster.region ? ` · ${cluster.region}` : ""}
                      </small>
                    </span>
                  </td>
                  <td>
                    <span className="cluster-infra-chip" title={clusterTypeLabel(cluster.type, zh)}>
                      {typeText}
                      {cluster.agentNamespaceConflict && t(" · 命名空间冲突", " · Namespace conflict")}
                    </span>
                  </td>
                  <td>
                    <span className={`cluster-infra-chip ${phaseToneClass(cluster.phase)}`}>
                      {formatClusterPhase(cluster.phase, zh)}
                    </span>
                  </td>
                  <td className="num">
                    {cluster.onlineNodes} / {cluster.totalNodes}
                  </td>
                  <td className="num">{cluster.runningJobs ?? 0}</td>
                  <td className="cluster-infra-mono cluster-infra-muted">
                    {cluster.agentNamespace || "—"}
                  </td>
                  <td className="cluster-infra-actions-cell">
                    {adminMode ? (
                      <RowActionMenu
                        cluster={cluster}
                        open={menuOpen}
                        pending={actionPending}
                        zh={zh}
                        onToggle={() => onToggleActionMenu(menuOpen ? undefined : cluster.id)}
                        onAction={(action) => onClusterAction(cluster, action)}
                      />
                    ) : (
                      <ChevronRight size={15} className="cluster-infra-chevron" aria-hidden="true" />
                    )}
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
        <RefreshOverlay visible={refreshing} label={t("正在刷新集群列表", "Refreshing cluster list")} />
      </div>
    </section>
  );
}

function registryScopeLabel(item: ImageRegistryItem, zh: boolean): string {
  const t = bilingual(zh);
  const mode = item.clusterSelection?.mode;
  const clusters = item.clusterSelection?.clusters ?? [];
  if (mode === "All") return t("全集群", "All clusters");
  if (mode === "Selected" && clusters.length > 0) return clusters.join(", ");
  if (mode === "None") return t("未绑定", "None");
  return clusters.join(", ") || "—";
}

export function ClusterInfraSummary({
  adminMode,
  zh,
  refreshToken = 0,
  onCountsChange,
}: {
  adminMode: boolean;
  zh: boolean;
  refreshToken?: number;
  onCountsChange?: (counts: { storage?: number; registries?: number }) => void;
}) {
  const t = bilingual(zh);
  const [storages, setStorages] = useState<StorageClass[]>([]);
  const [storageLoading, setStorageLoading] = useState(true);
  const [storageError, setStorageError] = useState("");
  const [registries, setRegistries] = useState<ImageRegistryItem[]>([]);
  const [registryLoading, setRegistryLoading] = useState(adminMode);
  const [registryError, setRegistryError] = useState("");

  useEffect(() => {
    let active = true;
    const controller = new AbortController();
    setStorageLoading(true);
    setStorageError("");
    void storageClassesApi
      .list<StorageClass>()
      .then((data) => {
        if (!active) return;
        const list = Object.values(data ?? {})
          .map(normalizeStorageClass)
          .sort((a, b) => a.name.localeCompare(b.name));
        setStorages(list);
        setStorageLoading(false);
        onCountsChange?.({ storage: list.length });
      })
      .catch((reason: unknown) => {
        if (!active) return;
        setStorageError(reason instanceof Error ? reason.message : String(reason));
        setStorageLoading(false);
      });

    if (adminMode) {
      setRegistryLoading(true);
      setRegistryError("");
      void imageRegistriesApi
        .list(controller.signal)
        .then((items) => {
          if (!active) return;
          const list = Array.isArray(items) ? items : [];
          setRegistries(list);
          setRegistryLoading(false);
          onCountsChange?.({ registries: list.length });
        })
        .catch((reason: unknown) => {
          if (!active || controller.signal.aborted) return;
          setRegistryError(reason instanceof Error ? reason.message : String(reason));
          setRegistryLoading(false);
        });
    } else {
      setRegistryLoading(false);
    }

    return () => {
      active = false;
      controller.abort();
    };
  }, [adminMode, refreshToken, onCountsChange]);

  const storageHref = withWebBase(adminMode ? "/admin/storageClass" : "/storageClass");
  const registryHref = withWebBase("/admin/image-registries");

  return (
    <div className={`cluster-infra-grid${adminMode ? "" : " is-single"}`}>
      <section className="cluster-infra-panel" aria-labelledby="cluster-storage-summary-heading">
        <div className="cluster-infra-panel-head">
          <h3 id="cluster-storage-summary-heading">
            {t(`存储类（${storages.length}）`, `Storage Classes (${storages.length})`)}
          </h3>
          <a className="cluster-infra-manage-link" href={storageHref}>
            <span>{t("管理", "Manage")}</span>
            <ArrowUpRight size={13} aria-hidden="true" />
          </a>
        </div>
        {storageError ? (
          <p className="cluster-infra-error" role="alert">{storageError}</p>
        ) : (
          <div className="cluster-infra-table-wrap">
            <table className="cluster-infra-table">
              <thead>
                <tr>
                  <th>{t("名称", "Name")}</th>
                  <th>{t("类型 / 提供方", "Type / Provider")}</th>
                  <th>{t("挂载集群数", "Clusters")}</th>
                  <th>{t("Bucket / 说明", "Bucket / Description")}</th>
                </tr>
              </thead>
              <tbody>
                {storageLoading && (
                  <tr>
                    <td colSpan={4} className="cluster-infra-empty">
                      {t("正在加载存储类…", "Loading storage classes…")}
                    </td>
                  </tr>
                )}
                {!storageLoading && storages.length === 0 && (
                  <tr>
                    <td colSpan={4} className="cluster-infra-empty">
                      {t("暂无存储类", "No storage classes configured")}
                    </td>
                  </tr>
                )}
                {!storageLoading && storages.map((item) => {
                  const summary = item.bucket || item.description || "—";
                  const kind = item.type || storageProviderLabel(item) || "—";
                  const clusterCount = item.clusters?.length ?? 0;
                  return (
                    <tr key={item.name}>
                      <td><strong>{item.name}</strong></td>
                      <td>
                        <span className="cluster-infra-chip">{kind}</span>
                      </td>
                      <td>{t(`${clusterCount} 个集群`, `${clusterCount} clusters`)}</td>
                      <td className="cluster-infra-trunc cluster-infra-muted" title={item.description || item.bucket || undefined}>
                        {summary}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      {adminMode && (
        <section className="cluster-infra-panel" aria-labelledby="cluster-registry-summary-heading">
          <div className="cluster-infra-panel-head">
            <h3 id="cluster-registry-summary-heading">
              {t(`镜像仓库（${registries.length}）`, `Image Registries (${registries.length})`)}
            </h3>
            <a className="cluster-infra-manage-link" href={registryHref}>
              <span>{t("管理", "Manage")}</span>
              <ArrowUpRight size={13} aria-hidden="true" />
            </a>
          </div>
          {registryError ? (
            <p className="cluster-infra-error" role="alert">{registryError}</p>
          ) : (
            <div className="cluster-infra-table-wrap">
              <table className="cluster-infra-table">
                <thead>
                  <tr>
                    <th>{t("名称", "Name")}</th>
                    <th>{t("地址", "Address")}</th>
                    <th>{t("作用域", "Scope")}</th>
                  </tr>
                </thead>
                <tbody>
                  {registryLoading && (
                    <tr>
                      <td colSpan={3} className="cluster-infra-empty">
                        {t("正在加载镜像仓库…", "Loading image registries…")}
                      </td>
                    </tr>
                  )}
                  {!registryLoading && registries.length === 0 && (
                    <tr>
                      <td colSpan={3} className="cluster-infra-empty">
                        {t("暂无镜像仓库", "No image registries configured")}
                      </td>
                    </tr>
                  )}
                  {!registryLoading && registries.map((item) => {
                    const scope = registryScopeLabel(item, zh);
                    return (
                      <tr key={item.id}>
                        <td><strong>{item.name}</strong></td>
                        <td className="cluster-infra-mono">{item.registry}</td>
                        <td>
                          <span className="cluster-infra-chip is-info" title={scope}>
                            {scope}
                          </span>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </section>
      )}
    </div>
  );
}
