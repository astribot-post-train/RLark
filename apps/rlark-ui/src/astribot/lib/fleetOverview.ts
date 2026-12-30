// Pure aggregation helpers for the AstriGuard Overview page and topbar health pill.
import type { ClusterSummary, CRDNode } from "../../types.js";
import type { CRDJob } from "../../crdModels.js";
import { bilingual, labelOf } from "../i18n.js";
import { publishedCameras, type CamerasReport } from "./cameras.js";
import {
  CLOCK_OFFSET_LIMIT_MS,
  formatClockOffset,
  isClockOffsetOutOfRange,
  readNodeClock,
  summarizeFleetClock,
  type ClockReport,
  type FleetClockSummary,
} from "./clockSync.js";
import { clusterPhaseLabels } from "./clusterDisplay.js";
import { nodeLabel } from "./displayName.js";
import { jobSubmitter } from "./jobSubmitter.js";
import { robotPlace } from "./robotPlace.js";
import { isRobot, robotPowerState } from "./robotPower.js";
import { robotPowerCodes } from "./robotPowerNote.js";
import { robotClaimed, vendorHolds } from "./robotHolder.js";
import { robotSelfCheckState } from "./robotHealth.js";

export type OverviewRobotGroup = "attention" | "running" | "idle" | "other";
export type OverviewTone = "ok" | "warn" | "danger" | "accent" | "info" | "muted";

export interface OverviewRobotTile {
  key: string;
  name: string;
  namespace: string;
  displayName: string;
  label: string;
  place: string;
  serial: string;
  ip: string;
  phase: string;
  holder: "rlark" | "vendor" | "unknown";
  group: OverviewRobotGroup;
  powerState: string;
  claim: string;
  inUse: boolean;
  clock?: ClockReport;
  cameras?: CamerasReport;
  issue?: { text: string; tone: "warn" | "danger" };
  detailIssue?: string;
  severity: number;
  title: string;
}

export interface OverviewAnomalyRow {
  key: string;
  kind: "robot" | "node";
  title: string;
  subtitle: string;
  issueText: string;
  issueTone: OverviewTone;
  ownerLabel: string;
  clockText: string;
  nodeName: string;
  namespace: string;
}

export interface OverviewClusterRow {
  id: string;
  name: string;
  type: string;
  phase: string;
  phaseLabel: string;
  phaseTone: OverviewTone;
  readyNodes: number;
  totalNodes: number;
  runningJobs: number;
}

export interface OverviewJobCounts {
  total: number;
  Running: number;
  Pending: number;
  Succeeded: number;
  Stopped: number;
  Failed: number;
  other: number;
}

export interface OverviewRecentJob {
  name: string;
  displayName: string;
  phase: string;
  phaseLabel: string;
  phaseTone: OverviewTone;
  suspended: boolean;
  submittedBy: string;
  createdAt: string;
}

export interface FleetHealthPillData {
  onlineRobots: number;
  totalRobots: number;
  attentionCount: number;
  tone: "ok" | "warn" | "danger";
  label: string;
}

export interface FleetOverviewSummary {
  robots: OverviewRobotTile[];
  groups: Record<OverviewRobotGroup, OverviewRobotTile[]>;
  onlineRobots: number;
  totalRobots: number;
  rlarkHeldCount: number;
  vendorHeldCount: number;
  clock: FleetClockSummary;
  onlineClusters: number;
  totalClusters: number;
  readyClusterNodes: number;
  totalClusterNodes: number;
  unlistedNodeCount: number;
  jobCounts: OverviewJobCounts;
  recentJobs: OverviewRecentJob[];
  clusters: OverviewClusterRow[];
  anomalies: OverviewAnomalyRow[];
  healthPill: FleetHealthPillData;
}

function mergedLabels(node: CRDNode): Record<string, string> {
  return {
    ...(node.status?.observedNodeLabels ?? {}),
    ...(node.metadata?.labels ?? {}),
  };
}

function readHolder(labels: Record<string, string>): "rlark" | "vendor" | "unknown" {
  const raw = labels["rlark.io/robot-holder"];
  if (raw === "rlark") return "rlark";
  if (raw === "vendor" || vendorHolds(labels)) return "vendor";
  return "unknown";
}

function readNodeIP(node: CRDNode): string {
  const status = node.status as { addresses?: Array<{ type?: string; address?: string }> } | undefined;
  const internal = status?.addresses?.find((entry) => entry.type === "InternalIP")?.address;
  return internal ?? node.metadata?.annotations?.["rlark.io/node-ip"] ?? "";
}

function classifyRobotIssue(
  phase: string,
  powerState: string,
  selfCheck: string,
  cameras: CamerasReport | undefined,
  clock: ClockReport | undefined,
  annotations: Record<string, string>,
  zh: boolean,
): {
  short?: { text: string; tone: "warn" | "danger" };
  detail?: string;
  severity: number;
} {
  const t = bilingual(zh);
  if (powerState === "estop") {
    return {
      short: { text: t("急停", "E-stop"), tone: "danger" },
      detail: t("急停已按下", "Emergency stop pressed"),
      severity: 3,
    };
  }
  if (powerState === "fault") {
    const code = robotPowerCodes(annotations["rlark.io/power"]);
    const firstCode = code ? code.split(",")[0]?.trim() : "";
    return {
      short: {
        text: firstCode ? t(`驱动 ${firstCode}`, `Driver ${firstCode}`) : t("硬件报错", "Fault"),
        tone: "danger",
      },
      detail: firstCode
        ? t(`驱动错误: ${code}`, `Driver error: ${code}`)
        : t("硬件报错", "Hardware error"),
      severity: 3,
    };
  }
  if (selfCheck === "failed") {
    return {
      short: { text: t("自检没过", "Self-check"), tone: "danger" },
      detail: t("自检未通过", "Self-check failed"),
      severity: 3,
    };
  }
  if (cameras?.state === "stuck") {
    return {
      short: { text: t("相机卡死", "Cam stuck"), tone: "danger" },
      detail: t("相机流卡死 (stuck)", "Camera stuck"),
      severity: 3,
    };
  }
  if (phase === "Conflict") {
    return {
      short: { text: t("节点冲突", "Conflict"), tone: "danger" },
      detail: t("节点冲突 (Conflict)", "Node conflict"),
      severity: 3,
    };
  }
  if (clock?.state === "contested" || (clock?.contested ?? 0) > 1) {
    return {
      short: { text: t("时钟冲突", "Clk contest"), tone: "danger" },
      detail: t("时钟冲突 (contested)", "Clock contested"),
      severity: 3,
    };
  }
  if (cameras?.state === "degraded") {
    return {
      short: { text: t("相机降级", "Cam degrade"), tone: "warn" },
      detail: t("相机降级 (degraded)", "Camera degraded"),
      severity: 2,
    };
  }
  if (cameras?.state === "recovering") {
    return {
      short: { text: t("相机恢复中", "Recovering"), tone: "warn" },
      detail: t("相机恢复中 (recovering)", "Camera recovering"),
      severity: 2,
    };
  }
  if (isClockOffsetOutOfRange(clock?.offset_ms, CLOCK_OFFSET_LIMIT_MS)) {
    const compact = formatClockOffset(clock?.offset_ms, { signed: false, compact: true });
    const exact = formatClockOffset(clock?.offset_ms, { signed: true, decimals: 1 });
    return {
      short: { text: t(`时钟 ${compact}`, `Clk ${compact}`), tone: "warn" },
      detail: t(`时钟超限 (${exact})`, `Clock offset (${exact})`),
      severity: 2,
    };
  }
  return { severity: 0 };
}

function classifyRobotGroup(
  phase: string,
  holder: "rlark" | "vendor" | "unknown",
  inUse: boolean,
  hasAttentionIssue: boolean,
): OverviewRobotGroup {
  if (hasAttentionIssue) return "attention";
  if (inUse) return "running";
  if (phase === "Online" && holder !== "vendor") return "idle";
  return "other";
}

function shortRobotLabel(place: string, name: string): string {
  return place || name.replace(/^s1u[-_]/i, "");
}

function compareTiles(a: OverviewRobotTile, b: OverviewRobotTile): number {
  return (
    b.severity - a.severity ||
    a.label.localeCompare(b.label, undefined, { numeric: true }) ||
    a.name.localeCompare(b.name, undefined, { numeric: true })
  );
}

export function clusterPhaseTone(phase: string): OverviewTone {
  if (phase === "Online") return "ok";
  if (phase === "Downgraded" || phase === "Draining") return "warn";
  if (phase === "Offline") return "danger";
  return "muted";
}

export function jobPhaseView(
  phase: string,
  suspended: boolean,
  zh: boolean,
): { label: string; tone: OverviewTone } {
  const t = bilingual(zh);
  const suffix = suspended ? t(" · 挂起", " · Suspended") : "";
  if (phase === "Running") return { label: t("运行中", "Running") + suffix, tone: suspended ? "warn" : "accent" };
  if (phase === "Pending") return { label: t("等待中", "Pending") + suffix, tone: "warn" };
  if (phase === "Succeeded") return { label: t("已完成", "Succeeded"), tone: "ok" };
  if (phase === "Failed") return { label: t("失败", "Failed"), tone: "danger" };
  if (phase === "Stopped") return { label: t("已停止", "Stopped"), tone: "muted" };
  return { label: phase || t("未知", "Unknown"), tone: "muted" };
}

export function computeFleetHealthPill(nodes: CRDNode[], zh: boolean): FleetHealthPillData {
  const t = bilingual(zh);
  let totalRobots = 0;
  let onlineRobots = 0;
  let attentionCount = 0;

  for (const node of nodes) {
    const labels = mergedLabels(node);
    if (!isRobot(labels)) continue;
    totalRobots += 1;
    const phase = node.status?.phase ?? "";
    if (phase === "Online") onlineRobots += 1;
    const annotations = node.metadata?.annotations ?? {};
    const issue = classifyRobotIssue(
      phase,
      robotPowerState(labels),
      robotSelfCheckState(labels),
      publishedCameras(annotations["rlark.io/cameras"]),
      readNodeClock({ labels, annotations }),
      annotations,
      zh,
    );
    if (issue.short) {
      attentionCount += 1;
    }
  }

  const tone: FleetHealthPillData["tone"] = attentionCount > 0 ? "warn" : "ok";
  const label =
    attentionCount > 0
      ? t(
          `${onlineRobots}/${totalRobots} 在线 · ${attentionCount} 需关注`,
          `${onlineRobots}/${totalRobots} online · ${attentionCount} alert`,
        )
      : t(`${onlineRobots}/${totalRobots} 在线 · 正常`, `${onlineRobots}/${totalRobots} online · OK`);

  return { onlineRobots, totalRobots, attentionCount, tone, label };
}

function summarizeJobs(jobs: CRDJob[], zh: boolean): {
  counts: OverviewJobCounts;
  recent: OverviewRecentJob[];
} {
  const counts: OverviewJobCounts = {
    total: jobs.length,
    Running: 0,
    Pending: 0,
    Succeeded: 0,
    Stopped: 0,
    Failed: 0,
    other: 0,
  };

  for (const job of jobs) {
    const phase = job.status?.phase ?? "";
    if (phase === "Running" || phase === "Pending" || phase === "Succeeded" || phase === "Stopped" || phase === "Failed") {
      counts[phase] += 1;
    } else {
      counts.other += 1;
    }
  }

  const recent = [...jobs]
    .sort((a, b) => {
      const ta = Date.parse(a.metadata?.creationTimestamp ?? "") || 0;
      const tb = Date.parse(b.metadata?.creationTimestamp ?? "") || 0;
      return tb - ta;
    })
    .slice(0, 5)
    .map((job) => {
      const name = job.metadata?.name ?? "";
      const annotations = job.metadata?.annotations ?? {};
      const displayName =
        annotations["rlark.io/display-name"] ||
        job.metadata?.labels?.["rlark.io/display-name"] ||
        name;
      const phase = job.status?.phase ?? "Pending";
      const suspended = Boolean((job.spec as { suspended?: boolean } | undefined)?.suspended);
      const view = jobPhaseView(phase, suspended, zh);
      return {
        name,
        displayName,
        phase,
        phaseLabel: view.label,
        phaseTone: view.tone,
        suspended,
        submittedBy: jobSubmitter(annotations) ?? "—",
        createdAt: job.metadata?.creationTimestamp ?? "",
      };
    });

  return { counts, recent };
}

export function buildFleetOverview(
  nodes: CRDNode[],
  clusters: ClusterSummary[],
  jobs: CRDJob[],
  zh: boolean,
): FleetOverviewSummary {
  const t = bilingual(zh);
  const robots: OverviewRobotTile[] = [];
  const otherOfflineNodes: OverviewAnomalyRow[] = [];
  const clockEntries: Array<{ name: string; report?: ClockReport }> = [];
  let onlineRobots = 0;
  let rlarkHeldCount = 0;
  let vendorHeldCount = 0;

  for (const node of nodes) {
    const labels = mergedLabels(node);
    const annotations = node.metadata?.annotations ?? {};
    const name = node.metadata?.name ?? "";
    const namespace = node.metadata?.namespace ?? "";
    const phase = node.status?.phase ?? "Unknown";

    if (!isRobot(labels)) {
      if (phase !== "Online") {
        otherOfflineNodes.push({
          key: `node:${namespace}/${name}`,
          kind: "node",
          title: nodeLabel(node),
          subtitle: namespace || "—",
          issueText: t(`节点状态 ${phase}`, `Node ${phase}`),
          issueTone: phase === "Degraded" || phase === "Downgraded" ? "warn" : "muted",
          ownerLabel: labels["rlark.io/node-category"] || t("基础设施", "Infra"),
          clockText: "—",
          nodeName: name,
          namespace,
        });
      }
      continue;
    }

    const holder = readHolder(labels);
    if (phase === "Online") onlineRobots += 1;
    if (holder === "rlark") rlarkHeldCount += 1;
    if (holder === "vendor") vendorHeldCount += 1;

    const place = robotPlace(labels);
    const claim = labels["rlark.io/robot-claim"] ?? "";
    const inUse = robotClaimed(labels) || labels["rlark.io/in-use"] === "true";
    const powerState = robotPowerState(labels);
    const cameras = publishedCameras(annotations["rlark.io/cameras"]);
    const clock = readNodeClock({ labels, annotations });
    if (clock) clockEntries.push({ name, report: clock });

    const issue = classifyRobotIssue(
      phase,
      powerState,
      robotSelfCheckState(labels),
      cameras,
      clock,
      annotations,
      zh,
    );
    const group = classifyRobotGroup(phase, holder, inUse, Boolean(issue.short));
    const displayName = nodeLabel(node);
    const label = shortRobotLabel(place, name);
    const serial = labels["rlark.io/robot-serial"] || annotations["rlark.io/robot-serial"] || "";
    const ip = readNodeIP(node);

    robots.push({
      key: `${namespace}/${name}`,
      name,
      namespace,
      displayName,
      label,
      place,
      serial,
      ip,
      phase,
      holder,
      group,
      powerState,
      claim,
      inUse,
      clock,
      cameras,
      issue: issue.short,
      detailIssue: issue.detail,
      severity: issue.severity,
      title: [name, issue.short?.text || claim || (inUse ? t("Run 占用", "In use") : phase), ip]
        .filter(Boolean)
        .join(" · "),
    });
  }

  const groups: Record<OverviewRobotGroup, OverviewRobotTile[]> = {
    attention: robots.filter((r) => r.group === "attention").sort(compareTiles),
    running: robots.filter((r) => r.group === "running").sort(compareTiles),
    idle: robots.filter((r) => r.group === "idle").sort(compareTiles),
    other: robots.filter((r) => r.group === "other").sort(compareTiles),
  };

  const robotAnomalies: OverviewAnomalyRow[] = groups.attention.map((robot) => ({
    key: `robot:${robot.key}`,
    kind: "robot",
    title: `${robot.place || t("未标位", "Unplaced")} · ${robot.displayName}`,
    subtitle: robot.serial || robot.name,
    issueText: robot.detailIssue || robot.issue?.text || robot.phase,
    issueTone: robot.issue?.tone ?? "warn",
    ownerLabel:
      robot.holder === "rlark"
        ? "AstriGuard"
        : robot.holder === "vendor"
          ? t("厂商", "Vendor")
          : "—",
    clockText: formatClockOffset(robot.clock?.offset_ms, { signed: true, decimals: 3 }),
    nodeName: robot.name,
    namespace: robot.namespace,
  }));

  const clusterRows: OverviewClusterRow[] = clusters.map((cluster) => {
    const clusterNodes =
      cluster.agentNamespaceConflict || !cluster.agentNamespace
        ? []
        : nodes.filter((node) => node.metadata?.namespace === cluster.agentNamespace);
    const derivedTotal = clusterNodes.length;
    const derivedReady = clusterNodes.filter((node) => node.status?.phase === "Online").length;
    const useDerived = !cluster.agentNamespaceConflict && derivedTotal > 0;
    return {
      id: cluster.id,
      name: cluster.name || cluster.id,
      type: cluster.type || "—",
      phase: cluster.phase || "Unknown",
      phaseLabel: labelOf(clusterPhaseLabels, cluster.phase || "", zh) || t("未知", "Unknown"),
      phaseTone: clusterPhaseTone(cluster.phase || ""),
      readyNodes: useDerived ? derivedReady : (cluster.readyNodes ?? cluster.onlineNodes ?? 0),
      totalNodes: useDerived ? derivedTotal : (cluster.totalNodes ?? 0),
      runningJobs: cluster.runningJobs ?? 0,
    };
  });

  const readyClusterNodes = clusterRows.reduce((sum, c) => sum + c.readyNodes, 0);
  const totalClusterNodes = clusterRows.reduce((sum, c) => sum + c.totalNodes, 0);
  const onlineClusters = clusterRows.filter((c) => c.phase === "Online").length;
  const unlistedNodeCount = Math.max(0, nodes.length - totalClusterNodes);
  const { counts: jobCounts, recent: recentJobs } = summarizeJobs(jobs, zh);
  const clock = summarizeFleetClock(clockEntries, CLOCK_OFFSET_LIMIT_MS);
  const attentionCount = groups.attention.length;

  const healthPill: FleetHealthPillData = {
    onlineRobots,
    totalRobots: robots.length,
    attentionCount,
    tone: attentionCount > 0 ? "warn" : "ok",
    label:
      attentionCount > 0
        ? t(
            `${onlineRobots}/${robots.length} 在线 · ${attentionCount} 需关注`,
            `${onlineRobots}/${robots.length} online · ${attentionCount} alert`,
          )
        : t(`${onlineRobots}/${robots.length} 在线 · 正常`, `${onlineRobots}/${robots.length} online · OK`),
  };

  return {
    robots,
    groups,
    onlineRobots,
    totalRobots: robots.length,
    rlarkHeldCount,
    vendorHeldCount,
    clock,
    onlineClusters,
    totalClusters: clusterRows.length,
    readyClusterNodes,
    totalClusterNodes,
    unlistedNodeCount,
    jobCounts,
    recentJobs,
    clusters: clusterRows,
    anomalies: [...robotAnomalies, ...otherOfflineNodes.slice(0, 6)],
    healthPill,
  };
}

export function stationAlertPath(): string {
  return "/admin/stations?alertOnly=1";
}

export function stationRobotPath(namespace: string, name: string): string {
  if (namespace && name) {
    return `/admin/stations?hardware=${encodeURIComponent(`${namespace}/${name}`)}`;
  }
  return `/admin/stations?q=${encodeURIComponent(name)}`;
}
