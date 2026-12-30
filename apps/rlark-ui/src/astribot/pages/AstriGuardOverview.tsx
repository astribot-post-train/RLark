import { useCallback, useEffect, useMemo, useState } from "react";
import { RefreshCw } from "lucide-react";
import type { Copy } from "../../i18n";
import type { ClusterSummary, CRDNode } from "../../types";
import type { CRDJob } from "../../crdModels";
import { clustersApi, jobsApi, nodesApi } from "../../backend";
import { useAutoRefresh } from "../../hooks";
import { bilingual } from "../i18n";
import { CLOCK_OFFSET_LIMIT_MS } from "../lib/clockSync";
import {
  buildFleetOverview,
  stationAlertPath,
  stationRobotPath,
  type FleetHealthPillData,
  type OverviewRobotTile,
} from "../lib/fleetOverview";
import "./AstriGuardOverview.css";

interface OverviewData {
  nodes: CRDNode[];
  clusters: ClusterSummary[];
  jobs: CRDJob[];
}

const emptyData: OverviewData = { nodes: [], clusters: [], jobs: [] };

function formatShortTime(iso: string): string {
  if (!iso) return "—";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return iso;
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

export function AstriGuardOverview({
  copy,
  onNavigate,
  onNavigatePath,
  onHealthUpdate,
}: {
  copy: Copy;
  onNavigate: (id: string, sub?: string) => void;
  onNavigatePath: (path: string) => void;
  onHealthUpdate?: (health: FleetHealthPillData) => void;
}) {
  const zh = copy.nav.overview === "总览";
  const t = bilingual(zh);
  const [data, setData] = useState<OverviewData>(emptyData);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState("");
  const [updatedAt, setUpdatedAt] = useState<Date | null>(null);

  const load = useCallback(async (isInitial = true) => {
    if (isInitial) setLoading(true);
    setError("");
    try {
      const [nodes, clusters, jobs] = await Promise.all([
        nodesApi.list(),
        clustersApi.list<ClusterSummary>(),
        jobsApi.list(),
      ]);
      setData({ nodes, clusters, jobs });
      setUpdatedAt(new Date());
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : String(reason));
    } finally {
      setLoading(false);
    }
  }, []);

  useAutoRefresh(load, 15000);

  const summary = useMemo(
    () => buildFleetOverview(data.nodes, data.clusters, data.jobs, zh),
    [data.clusters, data.jobs, data.nodes, zh],
  );

  useEffect(() => {
    if (!loading && onHealthUpdate) {
      onHealthUpdate(summary.healthPill);
    }
  }, [loading, onHealthUpdate, summary.healthPill]);

  const handleRefresh = async () => {
    if (refreshing) return;
    setRefreshing(true);
    try {
      await load(false);
    } finally {
      setRefreshing(false);
    }
  };

  const openRobot = (robot: Pick<OverviewRobotTile, "namespace" | "name">) => {
    onNavigatePath(stationRobotPath(robot.namespace, robot.name));
  };

  const onlinePct = summary.totalRobots
    ? Math.round((summary.onlineRobots / summary.totalRobots) * 100)
    : 0;
  const clockBarPct =
    summary.clock.maxOffsetMs !== undefined
      ? Math.min(100, Math.max(4, (summary.clock.maxOffsetMs / CLOCK_OFFSET_LIMIT_MS) * 100))
      : 0;
  const clusterReadyPct = summary.totalClusterNodes
    ? Math.round((summary.readyClusterNodes / summary.totalClusterNodes) * 100)
    : 0;
  const jobsBarPct = summary.jobCounts.total
    ? Math.min(100, Math.round((summary.jobCounts.Running / summary.jobCounts.total) * 300))
    : 0;

  return (
    <div className="page-content ag-overview">
      <header className="ag-ov-head">
        <div>
          <h1>{t("总览", "Overview")}</h1>
          <p className="ag-ov-subtitle">
            {t(
              `全网 ${summary.totalClusters} 个集群与机器人场站实时态势`,
              `Live status across ${summary.totalClusters} clusters and robot stations`,
            )}
            <span className={`ag-ov-live-pill ${error ? "warn" : ""}`}>
              <span className={`ag-ov-dot ${error ? "warn" : "ok"}`} />
              {error
                ? t("部分数据异常", "Partial error")
                : updatedAt
                  ? t(
                      `实时数据 ${updatedAt.toLocaleTimeString("zh-CN", { hour12: false })}`,
                      `Live ${updatedAt.toLocaleTimeString("en-US", { hour12: false })}`,
                    )
                  : t("正在同步", "Syncing")}
            </span>
          </p>
        </div>
        <div className="ag-ov-actions">
          <button
            type="button"
            className="secondary-button ag-ov-icon-btn"
            onClick={handleRefresh}
            disabled={loading || refreshing}
            title={t("刷新", "Refresh")}
            aria-label={t("刷新", "Refresh")}
          >
            <RefreshCw size={15} className={refreshing ? "ag-ov-spin" : ""} />
          </button>
          <button
            type="button"
            className="secondary-button"
            onClick={() => onNavigate("network-observability")}
          >
            {t("网络拓扑", "Network Topology")}
          </button>
          <button
            type="button"
            className="primary-button"
            onClick={() => onNavigate("stations")}
          >
            {t(`查看全部 ${summary.totalRobots} 台机器人`, `View all ${summary.totalRobots} robots`)}
          </button>
        </div>
      </header>

      {error && (
        <div className="ag-ov-error" role="alert">
          {error}
        </div>
      )}

      <section
        className="ag-ov-matrix"
        aria-label={t("机器人实时态势矩阵", "Robot status matrix")}
      >
        <div className="ag-ov-group attention">
          <div className="ag-ov-group-head">
            <b>{summary.groups.attention.length}</b>
            <span>{t("需关注", "Attention")}</span>
            <button
              type="button"
              className="ag-ov-group-link"
              onClick={() => onNavigatePath(stationAlertPath())}
            >
              {t("点击看详情", "View alerts")}
            </button>
          </div>
          <div className="ag-ov-tiles">
            {summary.groups.attention.length === 0 ? (
              <span className="ag-ov-empty">{t("当前无异常", "No alerts")}</span>
            ) : (
              summary.groups.attention.map((robot) => (
                <button
                  key={robot.key}
                  type="button"
                  className={`ag-ov-tile ${robot.issue?.tone ?? "warn"}`}
                  title={robot.title}
                  onClick={() => openRobot(robot)}
                >
                  <strong>{robot.label}</strong>
                  <span>{robot.issue?.text}</span>
                </button>
              ))
            )}
          </div>
        </div>

        <div className="ag-ov-group">
          <div className="ag-ov-group-head">
            <b>{summary.groups.running.length}</b>
            <span>{t("Run 占用", "In use")}</span>
          </div>
          <div className="ag-ov-tiles">
            {summary.groups.running.length === 0 ? (
              <span className="ag-ov-empty">{t("当前无占用", "None active")}</span>
            ) : (
              summary.groups.running.map((robot) => (
                <button
                  key={robot.key}
                  type="button"
                  className="ag-ov-tile running"
                  title={robot.title}
                  onClick={() => openRobot(robot)}
                >
                  {robot.label}
                </button>
              ))
            )}
          </div>
        </div>

        <div className="ag-ov-group">
          <div className="ag-ov-group-head">
            <b>{summary.groups.idle.length}</b>
            <span>{t("空闲待命", "Idle")}</span>
          </div>
          <div className="ag-ov-tiles">
            {summary.groups.idle.length === 0 ? (
              <span className="ag-ov-empty">{t("暂无空闲", "None idle")}</span>
            ) : (
              summary.groups.idle.map((robot) => (
                <button
                  key={robot.key}
                  type="button"
                  className="ag-ov-tile"
                  title={robot.title}
                  onClick={() => openRobot(robot)}
                >
                  {robot.label}
                </button>
              ))
            )}
          </div>
        </div>

        <div className="ag-ov-group">
          <div className="ag-ov-group-head">
            <b>{summary.groups.other.length}</b>
            <span>{t("厂商 / 离线", "Vendor / Offline")}</span>
          </div>
          <div className="ag-ov-tiles">
            {summary.groups.other.length === 0 ? (
              <span className="ag-ov-empty">{t("无", "None")}</span>
            ) : (
              summary.groups.other.map((robot) => (
                <button
                  key={robot.key}
                  type="button"
                  className="ag-ov-tile offline"
                  title={robot.title}
                  onClick={() => openRobot(robot)}
                >
                  {robot.label}
                </button>
              ))
            )}
          </div>
        </div>
      </section>

      <section className="ag-ov-kpis" aria-label={t("关键指标", "Key metrics")}>
        <div className="ag-ov-kpi">
          <div className="ag-ov-kpi-label">
            <span>{t("S1U 机器人在线", "Robots online")}</span>
            <span
              className={`ag-ov-chip ${
                summary.onlineRobots === summary.totalRobots && summary.totalRobots > 0
                  ? "ok"
                  : "warn"
              }`}
            >
              {t("实时", "Live")}
            </span>
          </div>
          <div className="ag-ov-kpi-val">
            {summary.onlineRobots}
            <small>/ {summary.totalRobots} {t("台", "")}</small>
          </div>
          <div className="ag-ov-kpi-sub">
            {t(
              `AstriGuard 接管 ${summary.rlarkHeldCount} 台 · 厂商托管 ${summary.vendorHeldCount} 台`,
              `AstriGuard ${summary.rlarkHeldCount} · Vendor ${summary.vendorHeldCount}`,
            )}
          </div>
          <div className="ag-ov-kpi-bar">
            <i className="green" style={{ width: `${onlinePct}%` }} />
          </div>
        </div>

        <div className="ag-ov-kpi">
          <div className="ag-ov-kpi-label">
            <span>{t("NIC 时钟偏移 P95", "NIC clock P95")}</span>
            <span
              className={`ag-ov-chip ${
                summary.clock.overLimitCount > 0 || summary.clock.contestedCount > 0
                  ? "warn"
                  : "ok"
              }`}
            >
              locked {summary.clock.lockedCount}
            </span>
          </div>
          <div className="ag-ov-kpi-val">
            {summary.clock.p95OffsetMs !== undefined
              ? summary.clock.p95OffsetMs.toFixed(3)
              : "—"}
            <small>ms</small>
          </div>
          <div className="ag-ov-kpi-sub">
            {summary.clock.maxOffsetMs !== undefined
              ? t(
                  `最大偏移 ${summary.clock.maxOffsetMs.toFixed(3)} ms · 准入门禁 ≤ ${CLOCK_OFFSET_LIMIT_MS} ms`,
                  `Max ${summary.clock.maxOffsetMs.toFixed(3)} ms · gate ≤ ${CLOCK_OFFSET_LIMIT_MS} ms`,
                )
              : t(
                  `准入门禁 ≤ ${CLOCK_OFFSET_LIMIT_MS} ms · 暂无时钟样本`,
                  `Gate ≤ ${CLOCK_OFFSET_LIMIT_MS} ms · no clock samples`,
                )}
          </div>
          <div className="ag-ov-kpi-bar">
            <i
              className={summary.clock.overLimitCount > 0 ? "amber" : "accent"}
              style={{ width: `${clockBarPct}%` }}
            />
          </div>
        </div>

        <div className="ag-ov-kpi">
          <div className="ag-ov-kpi-label">
            <span>{t("集群与节点就绪", "Clusters & nodes ready")}</span>
            <span className="ag-ov-chip info">
              {t(
                `${summary.onlineClusters}/${summary.totalClusters} 集群在线`,
                `${summary.onlineClusters}/${summary.totalClusters} online`,
              )}
            </span>
          </div>
          <div className="ag-ov-kpi-val">
            {summary.readyClusterNodes}
            <small>/ {summary.totalClusterNodes} {t("节点", "nodes")}</small>
          </div>
          <div className="ag-ov-kpi-sub">
            {summary.unlistedNodeCount > 0
              ? t(
                  `集群 Agent 视角（另含 ${summary.unlistedNodeCount} 台未入组厂商/节点）`,
                  `Agent view (+${summary.unlistedNodeCount} ungrouped nodes)`,
                )
              : t("集群 Agent 视角", "Cluster Agent view")}
          </div>
          <div className="ag-ov-kpi-bar">
            <i className="blue" style={{ width: `${clusterReadyPct}%` }} />
          </div>
        </div>

        <div className="ag-ov-kpi">
          <div className="ag-ov-kpi-label">
            <span>
              {t(
                `全局任务（累计 ${summary.jobCounts.total}）`,
                `Global jobs (${summary.jobCounts.total} total)`,
              )}
            </span>
            <span className="ag-ov-chip accent">{t("运行中", "Active")}</span>
          </div>
          <div className="ag-ov-kpi-val">
            {summary.jobCounts.Running}
            <small>
              {t(
                `运行 · ${summary.jobCounts.Pending} 等待`,
                `running · ${summary.jobCounts.Pending} pending`,
              )}
            </small>
          </div>
          <div className="ag-ov-kpi-sub">
            {t(
              `已完成 ${summary.jobCounts.Succeeded} · 已停止 ${summary.jobCounts.Stopped} · 失败 ${summary.jobCounts.Failed}`,
              `Done ${summary.jobCounts.Succeeded} · Stopped ${summary.jobCounts.Stopped} · Failed ${summary.jobCounts.Failed}`,
            )}
          </div>
          <div className="ag-ov-kpi-bar">
            <i className="accent" style={{ width: `${jobsBarPct}%` }} />
          </div>
        </div>
      </section>

      <div className="ag-ov-lower">
        <section className="ag-ov-panel">
          <div className="ag-ov-panel-head">
            <h2>{t("实时异常与离线节点（来自控制面）", "Live anomalies & offline nodes")}</h2>
            <button
              type="button"
              className="ag-ov-text-btn"
              onClick={() => onNavigatePath(stationAlertPath())}
            >
              {t("查看全部场站 →", "All stations →")}
            </button>
          </div>
          <div className="ag-ov-table-wrap">
            <table className="ag-ov-table">
              <thead>
                <tr>
                  <th>{t("节点 / 机位", "Node / Place")}</th>
                  <th>{t("异常原因", "Issue")}</th>
                  <th>{t("归属 / 类型", "Owner / Type")}</th>
                  <th className="num">{t("时钟偏移", "Clock offset")}</th>
                  <th className="sticky-end">{t("操作", "Action")}</th>
                </tr>
              </thead>
              <tbody>
                {summary.anomalies.length === 0 ? (
                  <tr>
                    <td colSpan={5} className="ag-ov-table-empty">
                      {loading
                        ? t("正在加载实时数据…", "Loading live status…")
                        : t("当前无异常或离线节点", "No anomalies or offline nodes")}
                    </td>
                  </tr>
                ) : (
                  summary.anomalies.map((row) => (
                    <tr key={row.key}>
                      <td>
                        <strong>{row.title}</strong>
                        <small className="ag-ov-mono">{row.subtitle}</small>
                      </td>
                      <td>
                        <span className={`ag-ov-chip ${row.issueTone}`}>{row.issueText}</span>
                      </td>
                      <td>{row.ownerLabel}</td>
                      <td className="num">{row.clockText}</td>
                      <td className="sticky-end">
                        {row.kind === "robot" ? (
                          <button
                            type="button"
                            className="ag-ov-text-btn"
                            onClick={() =>
                              openRobot({ namespace: row.namespace, name: row.nodeName })
                            }
                          >
                            {t("详情", "Details")}
                          </button>
                        ) : (
                          <button
                            type="button"
                            className="ag-ov-text-btn"
                            onClick={() => onNavigate("clusters-nodes", row.nodeName)}
                          >
                            {t("查看节点", "View node")}
                          </button>
                        )}
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </section>

        <aside className="ag-ov-rail">
          <section className="ag-ov-panel">
            <div className="ag-ov-panel-head">
              <h2>
                {t(
                  `全部 ${summary.totalClusters} 个集群态势`,
                  `All ${summary.totalClusters} clusters`,
                )}
              </h2>
              <button
                type="button"
                className="ag-ov-text-btn"
                onClick={() => onNavigate("clusters-list")}
              >
                {t("管理", "Manage")}
              </button>
            </div>
            <div className="ag-ov-list">
              {summary.clusters.length === 0 ? (
                <span className="ag-ov-empty">
                  {loading ? t("正在加载…", "Loading…") : t("暂无集群", "No clusters")}
                </span>
              ) : (
                summary.clusters.map((cluster) => (
                  <button
                    key={cluster.id}
                    type="button"
                    className="ag-ov-list-item"
                    onClick={() => onNavigate("clusters-list", cluster.id)}
                  >
                    <div className="ag-ov-list-top">
                      <strong title={cluster.name}>{cluster.name}</strong>
                      <span className={`ag-ov-chip ${cluster.phaseTone}`}>
                        {cluster.phaseLabel}
                      </span>
                    </div>
                    <div className="ag-ov-list-sub">
                      <span>
                        {t(
                          `${cluster.readyNodes}/${cluster.totalNodes} 就绪 · ${cluster.runningJobs} 运行任务`,
                          `${cluster.readyNodes}/${cluster.totalNodes} ready · ${cluster.runningJobs} running`,
                        )}
                      </span>
                      <span className="ag-ov-mono">{cluster.type}</span>
                    </div>
                  </button>
                ))
              )}
            </div>
          </section>

          <section className="ag-ov-panel">
            <div className="ag-ov-panel-head">
              <h2>{t("最新任务", "Recent jobs")}</h2>
              <button
                type="button"
                className="ag-ov-text-btn"
                onClick={() => onNavigate("jobs")}
              >
                {t(`全部 ${summary.jobCounts.total}`, `All ${summary.jobCounts.total}`)}
              </button>
            </div>
            <div className="ag-ov-list">
              {summary.recentJobs.length === 0 ? (
                <span className="ag-ov-empty">
                  {loading ? t("正在加载…", "Loading…") : t("暂无任务", "No jobs")}
                </span>
              ) : (
                summary.recentJobs.map((job) => (
                  <button
                    key={job.name}
                    type="button"
                    className="ag-ov-list-item"
                    onClick={() => onNavigate("jobs", job.name)}
                  >
                    <div className="ag-ov-list-top">
                      <strong title={job.displayName}>{job.displayName}</strong>
                      <span className={`ag-ov-chip ${job.phaseTone}`}>
                        {job.phaseLabel}
                      </span>
                    </div>
                    <div className="ag-ov-list-sub">
                      <span>
                        {t(`提交人：${job.submittedBy}`, `By: ${job.submittedBy}`)}
                      </span>
                      <span>{formatShortTime(job.createdAt)}</span>
                    </div>
                  </button>
                ))
              )}
            </div>
          </section>
        </aside>
      </div>
    </div>
  );
}
