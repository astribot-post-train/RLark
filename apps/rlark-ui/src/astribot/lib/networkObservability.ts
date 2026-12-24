import type {
  NetworkBusinessSample,
  NetworkPathSummary,
  NetworkProbeSample,
  NetworkSourceState,
} from "../network-observability/api.js";
import { bilingual, type ZhEn } from "../i18n.js";
import { formatAgo } from "./stationDisplay.js";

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

export function toggleOverlayLayer(
  layers: OverlayLayers,
  layer: OverlayLayerName,
): OverlayLayers {
  return {
    business: layer === "business" ? !layers.business : layers.business,
    diagnostic: layer === "diagnostic" ? !layers.diagnostic : layers.diagnostic,
  };
}

export function calculateNoReplyRate(
  probe: NetworkProbeSample | null | undefined,
): number | null {
  if (!probe || probe.settledCount <= 0) return null;
  return (
    (probe.timeoutCount + (probe.disconnectCount ?? 0)) / probe.settledCount
  );
}

export function isAnomalousPath(path: NetworkPathSummary): boolean {
  return (
    path.probe?.state === "fresh" &&
    path.health.reason !== "sidecar_unconfirmed" &&
    (path.health.probeState === "degraded" ||
      path.health.probeState === "timeout" ||
      path.health.probeState === "unreachable")
  );
}

type PathStatusRow = [key: string, tone: NetworkTone, label: ZhEn, hint: ZhEn];
const unknownLabel: ZhEn = ["未知", "Unknown"];
const PATH_STATUS = {
  sidecarUnconfirmed: ["unknown", "muted", unknownLabel, ["目的侧车未确认", "Destination sidecar unconfirmed"]],
  targetUnavailable: ["unknown", "muted", unknownLabel, ["回显工作负载不可用", "Echo workload unavailable"]],
  dialFailed: ["unreachable", "bad", ["不可达", "Unreachable"], ["探测建连失败", "Probe connection failed"]],
  unreachable: ["unreachable", "bad", ["不可达", "Unreachable"], ["探测连接已断开", "Probe disconnected"]],
  sourceOffline: ["offline", "muted", ["源节点离线", "Source offline"], ["源节点心跳缺失", "Source node heartbeat missing"]],
  destinationOffline: ["offline", "muted", ["对端离线", "Peer offline"], ["目的节点心跳缺失", "Destination node heartbeat missing"]],
  timeout: ["timeout", "bad", ["超时", "Timeout"], ["新鲜探测全部超时", "Fresh probes timed out"]],
  degraded: ["degraded", "warn", ["降级", "Degraded"], ["新鲜探测存在应答缺失或高时延", "Fresh probes show missing replies or elevated latency"]],
  healthy: ["healthy", "good", ["正常", "Healthy"], ["新鲜探测正常", "Fresh probe healthy"]],
  queued: ["queued", "muted", ["排队中", "Queued"], ["已进入探测队列", "Waiting for probe execution"]],
  insufficientSamples: ["insufficient_samples", "muted", ["样本不足", "Low samples"], ["成功样本量不足以计算分位", "Not enough samples for percentiles"]],
  unsupported: ["unsupported", "muted", ["不支持", "Unsupported"], ["当前 Agent 或路径类型不支持", "Unsupported by agent or route type"]],
  unconfigured: ["unconfigured", "muted", ["未配置探测", "Unconfigured"], ["仅业务采集路径", "Business-only path"]],
  probeUnavailable: ["probe_unavailable", "warn", ["探测不可用", "Probe unavailable"], ["诊断采集端不可用", "Diagnostic collector unavailable"]],
  probeStale: ["probe_stale", "muted", ["探测过期", "Probe stale"], ["保留最后已知探测读数", "Retaining last known probe reading"]],
  missing: ["missing", "muted", ["未测", "Unmeasured"], ["尚无可用探测窗口", "No probe window yet"]],
  unknown: ["unknown", "muted", unknownLabel, ["状态未知", "Status unknown"]],
} satisfies Record<string, PathStatusRow>;

// The first matching condition wins: a confirmed fault beats an offline endpoint, which beats a missing reading.
function pathStatusRow(path: NetworkPathSummary): PathStatusRow {
  const { reason, probeState, sourceOnline, destinationOnline } = path.health;
  const probe = path.probe;
  const fresh = probe?.state === "fresh";
  if (reason === "sidecar_unconfirmed") return PATH_STATUS.sidecarUnconfirmed;
  if (reason === "target_unavailable") return PATH_STATUS.targetUnavailable;
  if (probeState === "unreachable") return reason === "dial_failed" ? PATH_STATUS.dialFailed : PATH_STATUS.unreachable;
  if (sourceOnline === false) return PATH_STATUS.sourceOffline;
  if (destinationOnline === false) return PATH_STATUS.destinationOffline;
  if (fresh && probeState === "timeout") return PATH_STATUS.timeout;
  if (fresh && probeState === "degraded") return PATH_STATUS.degraded;
  if (fresh && probeState === "healthy") return PATH_STATUS.healthy;
  if (probeState === "queued") return PATH_STATUS.queued;
  if (probeState === "insufficient_samples") return PATH_STATUS.insufficientSamples;
  if (probeState === "unsupported" || probe?.state === "unsupported") return PATH_STATUS.unsupported;
  if (!path.probeConfigured || probeState === "unconfigured") return PATH_STATUS.unconfigured;
  if (probe?.state === "unavailable") return PATH_STATUS.probeUnavailable;
  if (probe?.state === "stale") return PATH_STATUS.probeStale;
  if (!probe || probe.state === "missing") return PATH_STATUS.missing;
  return PATH_STATUS.unknown;
}

export function classifyPathStatus(path: NetworkPathSummary, lang: "zh" | "en"): PathStatusInfo {
  const [key, tone, label, hint] = pathStatusRow(path);
  const index = lang === "zh" ? 0 : 1;
  return { key, label: label[index], tone, hint: hint[index] };
}

const SOURCE_STATES: Record<string, [NetworkTone, string, string]> = {
  fresh: ["good", "新鲜", "Fresh"],
  stale: ["muted", "过期", "Stale"],
  unavailable: ["warn", "不可用", "Unavailable"],
  unsupported: ["muted", "不支持", "Unsupported"],
  missing: ["muted", "缺失", "Missing"],
};

export function describeSourceState(
  state: NetworkSourceState | null | undefined,
  lang: "zh" | "en",
): { label: string; tone: NetworkTone } {
  const [tone, zh, en] = SOURCE_STATES[state ?? "missing"] ?? SOURCE_STATES.missing;
  return { label: lang === "zh" ? zh : en, tone };
}

export function formatRateMbps(bps: number | null | undefined): string {
  if (bps == null || !Number.isFinite(bps)) return "—";
  const mbps = bps / 1_000_000;
  if (mbps === 0) return "0";
  if (mbps >= 100) return mbps.toFixed(0);
  if (mbps >= 10) return mbps.toFixed(1);
  return mbps.toFixed(2);
}

export function formatDirectionalRate(
  business: NetworkBusinessSample | null | undefined,
): string {
  if (!business || (business.upBps == null && business.downBps == null)) {
    return "—";
  }
  return `${formatRateMbps(business.upBps)} / ${formatRateMbps(business.downBps)} Mbps`;
}

export function formatRttMs(ms: number | null | undefined): string {
  if (ms == null || !Number.isFinite(ms)) return "—";
  return `${ms >= 100 ? ms.toFixed(0) : ms.toFixed(1)} ms`;
}

export function formatNoReplyRate(
  probe: NetworkProbeSample | null | undefined,
  includeCount = false,
): string {
  const ratio = calculateNoReplyRate(probe);
  if (ratio == null || !probe) return "—";
  const percent = formatPercent(ratio);
  return includeCount
    ? `${percent} (${probe.timeoutCount + (probe.disconnectCount ?? 0)}/${probe.settledCount})`
    : percent;
}

export function formatUtcClock(iso: string | null | undefined): string {
  if (!iso) return "—";
  const parsed = Date.parse(iso);
  if (!Number.isFinite(parsed)) return iso;
  return new Date(parsed).toISOString().slice(11, 19) + "Z";
}

export function formatWindowRange(
  sample:
    { windowStart: string | null; windowEnd: string | null } | null | undefined,
): string {
  if (!sample?.windowStart || !sample?.windowEnd) return "—";
  return `${formatUtcClock(sample.windowStart)} – ${formatUtcClock(sample.windowEnd)}`;
}

export function formatAge(
  updatedAt: string | null | undefined,
  serverTime: string | null | undefined,
  lang: "zh" | "en",
): string {
  if (!updatedAt) return "—";
  const updatedMs = Date.parse(updatedAt);
  const referenceMs = serverTime ? Date.parse(serverTime) : Date.now();
  if (!Number.isFinite(updatedMs) || !Number.isFinite(referenceMs)) return "—";
  const seconds = Math.max(0, Math.round((referenceMs - updatedMs) / 1000));
  return formatAgo(seconds, lang === "zh", 2);
}

export const formatPercent = (ratio: number) => `${(ratio * 100).toFixed(ratio === 0 || ratio === 1 ? 0 : 1)}%`;

export function shouldShowRegistryFallback(input: {
  disabled: boolean;
  errorStatus: number | null;
}): boolean {
  if (input.errorStatus === 401 || input.errorStatus === 403) return false;
  return input.disabled;
}

export function recordedTransportLabel(transport: string, zh: boolean): string {
  const t = bilingual(zh);
  if (transport === "ssh_relay") return t("SSH 中继", "SSH Relay");
  if (transport === "direct_tcp") return t("TCP 直连", "Direct TCP");
  return transport;
}
