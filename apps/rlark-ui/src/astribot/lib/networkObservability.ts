import type {
  NetworkBusinessSample,
  NetworkPathHealth,
  NetworkPathSummary,
  NetworkProbeSample,
  NetworkProbeState,
  NetworkSourceState,
  NetworkTransport,
} from "../network-observability/api.js";
import { bilingual, type ZhEn } from "../i18n.js";
import { formatAgo } from "./format.js";

// Shared vocabulary of the network observability page: path status, tones and value formatters.
export type NetworkTone = "good" | "warn" | "bad" | "muted";
export type NetworkTrendMetric = "rtt" | "loss" | "up" | "down";
export type OverlayLayerName = "business" | "diagnostic";

export interface OverlayLayers {
  business: boolean;
  diagnostic: boolean;
}

export interface PathStatusInfo {
  key: string;
  label: string;
  tone: NetworkTone;
  hint: string;
}

const noReplies = (probe: NetworkProbeSample) => probe.timeoutCount + probe.disconnectCount;

export const calculateNoReplyRate = (probe: NetworkProbeSample | null | undefined): number | null =>
  probe?.settledCount ? noReplies(probe) / probe.settledCount : null;

export function isAnomalousPath(path: NetworkPathSummary): boolean {
  return (
    path.probe?.state === "fresh" &&
    path.health.reason !== "sidecar_unconfirmed" &&
    (path.health.probeState === "degraded" ||
      path.health.probeState === "timeout" ||
      path.health.probeState === "unreachable")
  );
}

// Worst first, as the state filter lists them.
export const probeStateLabels = {
  unreachable: ["不可达", "Unreachable"],
  timeout: ["超时", "Timeout"],
  degraded: ["降级", "Degraded"],
  healthy: ["正常", "Healthy"],
  queued: ["排队中", "Queued"],
  insufficient_samples: ["样本不足", "Low samples"],
  unconfigured: ["未配置", "Unconfigured"],
  unsupported: ["不支持", "Unsupported"],
  unknown: ["未知", "Unknown"],
} satisfies Record<NetworkProbeState, ZhEn>;

type PathStatusRow = [key: string, tone: NetworkTone, label: ZhEn, hint: ZhEn];
const probeRow = (state: NetworkProbeState, tone: NetworkTone, hint: ZhEn): PathStatusRow =>
  [state, tone, probeStateLabels[state], hint];
const PATH_STATUS = {
  sidecarUnconfirmed: probeRow("unknown", "muted", ["目的侧车未确认", "Destination sidecar unconfirmed"]),
  targetUnavailable: probeRow("unknown", "muted", ["回显工作负载不可用", "Echo workload unavailable"]),
  dialFailed: probeRow("unreachable", "bad", ["探测建连失败", "Probe connection failed"]),
  unreachable: probeRow("unreachable", "bad", ["探测连接已断开", "Probe disconnected"]),
  sourceOffline: ["offline", "muted", ["源节点离线", "Source offline"], ["源节点心跳缺失", "Source node heartbeat missing"]],
  destinationOffline: ["offline", "muted", ["对端离线", "Peer offline"], ["目的节点心跳缺失", "Destination node heartbeat missing"]],
  timeout: probeRow("timeout", "bad", ["新鲜探测全部超时", "Fresh probes timed out"]),
  degraded: probeRow("degraded", "warn", ["新鲜探测存在应答缺失或高时延", "Fresh probes show missing replies or elevated latency"]),
  healthy: probeRow("healthy", "good", ["新鲜探测正常", "Fresh probe healthy"]),
  queued: probeRow("queued", "muted", ["已进入探测队列", "Waiting for probe execution"]),
  insufficientSamples: probeRow("insufficient_samples", "muted", ["成功样本量不足以计算分位", "Not enough samples for percentiles"]),
  unsupported: probeRow("unsupported", "muted", ["当前 Agent 或路径类型不支持", "Unsupported by agent or route type"]),
  unconfigured: ["unconfigured", "muted", ["未配置探测", "Unconfigured"], ["仅业务采集路径", "Business-only path"]],
  probeUnavailable: ["probe_unavailable", "warn", ["探测不可用", "Probe unavailable"], ["诊断采集端不可用", "Diagnostic collector unavailable"]],
  probeStale: ["probe_stale", "muted", ["探测过期", "Probe stale"], ["保留最后已知探测读数", "Retaining last known probe reading"]],
  missing: ["missing", "muted", ["未测", "Unmeasured"], ["尚无可用探测窗口", "No probe window yet"]],
  unknown: probeRow("unknown", "muted", ["状态未知", "Status unknown"]),
} satisfies Record<string, PathStatusRow>;

// What a path without a verdict shows by the state of its probe.
const unjudgedStatuses: Record<NetworkSourceState, PathStatusRow> = {
  fresh: PATH_STATUS.unknown,
  stale: PATH_STATUS.probeStale,
  unavailable: PATH_STATUS.probeUnavailable,
  unsupported: PATH_STATUS.unsupported,
  missing: PATH_STATUS.missing,
};

// A confirmed fault, or else an endpoint that is offline; undefined for neither.
function faultRow({ reason, probeState, sourceOnline, destinationOnline }: NetworkPathHealth): PathStatusRow | undefined {
  if (reason === "sidecar_unconfirmed") return PATH_STATUS.sidecarUnconfirmed;
  if (reason === "target_unavailable") return PATH_STATUS.targetUnavailable;
  if (probeState === "unreachable") return reason === "dial_failed" ? PATH_STATUS.dialFailed : PATH_STATUS.unreachable;
  if (sourceOnline === false) return PATH_STATUS.sourceOffline;
  if (destinationOnline === false) return PATH_STATUS.destinationOffline;
}

// What the probe of a path without a fault read, or why it read nothing.
function readingRow({ health: { probeState }, probe, probeConfigured }: NetworkPathSummary): PathStatusRow {
  const source = probe?.state ?? "missing";
  const judged = probeState === "timeout" || probeState === "degraded" || probeState === "healthy";
  if (judged && source === "fresh") return PATH_STATUS[probeState];
  if (probeState === "queued") return PATH_STATUS.queued;
  if (probeState === "insufficient_samples") return PATH_STATUS.insufficientSamples;
  if (probeState === "unsupported" || source === "unsupported") return PATH_STATUS.unsupported;
  if (!probeConfigured || probeState === "unconfigured") return PATH_STATUS.unconfigured;
  return unjudgedStatuses[source];
}

export function classifyPathStatus(path: NetworkPathSummary, lang: "zh" | "en"): PathStatusInfo {
  const [key, tone, label, hint] = faultRow(path.health) ?? readingRow(path);
  const t = bilingual(lang === "zh");
  return { key, label: t(...label), tone, hint: t(...hint) };
}

const SOURCE_STATES: Record<NetworkSourceState, [NetworkTone, ZhEn]> = {
  fresh: ["good", ["新鲜", "Fresh"]],
  stale: ["muted", ["过期", "Stale"]],
  unavailable: ["warn", ["不可用", "Unavailable"]],
  unsupported: ["muted", ["不支持", "Unsupported"]],
  missing: ["muted", ["缺失", "Missing"]],
};

export function describeSourceState(
  state: NetworkSourceState | null | undefined,
  lang: "zh" | "en",
): { label: string; tone: NetworkTone } {
  const [tone, label] = SOURCE_STATES[state ?? "missing"];
  return { label: bilingual(lang === "zh")(...label), tone };
}

export function formatRateMbps(bps: number | null | undefined): string {
  if (bps == null) return "—";
  const mbps = bps / 1_000_000;
  if (mbps === 0) return "0";
  if (mbps >= 100) return mbps.toFixed(0);
  if (mbps >= 10) return mbps.toFixed(1);
  return mbps.toFixed(2);
}

export function formatDirectionalRate(
  business: NetworkBusinessSample | null | undefined,
): string {
  if (!business) return "—";
  return `${formatRateMbps(business.upBps)} / ${formatRateMbps(business.downBps)} Mbps`;
}

export function formatRttMs(ms: number | null | undefined): string {
  if (ms == null) return "—";
  return `${ms >= 100 ? ms.toFixed(0) : ms.toFixed(1)} ms`;
}

export function formatNoReplyRate(
  probe: NetworkProbeSample | null | undefined,
  includeCount = false,
): string {
  if (!probe?.settledCount) return "—";
  const percent = formatPercent(noReplies(probe) / probe.settledCount);
  return includeCount ? `${percent} (${noReplies(probe)}/${probe.settledCount})` : percent;
}

export function formatUtcClock(iso: string | null | undefined): string {
  return iso ? `${new Date(iso).toISOString().slice(11, 19)}Z` : "—";
}

export function formatWindowRange(
  sample:
    { windowStart: string | null; windowEnd: string | null } | null | undefined,
): string {
  if (!sample) return "—";
  return `${formatUtcClock(sample.windowStart)} – ${formatUtcClock(sample.windowEnd)}`;
}

export function formatAge(
  updatedAt: string | null | undefined,
  serverTime: string | null | undefined,
  lang: "zh" | "en",
): string {
  if (!updatedAt) return "—";
  const reference = serverTime ? Date.parse(serverTime) : Date.now();
  const seconds = Math.max(0, Math.round((reference - Date.parse(updatedAt)) / 1000));
  return formatAgo(seconds, lang === "zh", 2);
}

const formatPercent = (ratio: number) => `${(ratio * 100).toFixed(ratio === 0 || ratio === 1 ? 0 : 1)}%`;

export const transportLabels: Record<NetworkTransport, ZhEn> = {
  ssh_relay: ["SSH 中继", "SSH Relay"],
  direct_tcp: ["TCP 直连", "Direct TCP"],
};
