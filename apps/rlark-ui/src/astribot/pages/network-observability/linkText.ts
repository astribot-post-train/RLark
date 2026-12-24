import type { ZhEn } from "../../i18n.js";
import { formatByteCount } from "../../lib/stationTelemetry.js";
import type { StationMapTone } from "./linkMetrics.js";

export const probeFailedLabel: ZhEn = ["探测失败", "Probe failed"];

export const stationLinkStatuses: Record<StationMapTone, ZhEn> = {
  down: ["全部探测失败", "All probes failed"],
  partial: ["部分探测失败", "Some probes failed"],
  good: ["可达", "Reachable"],
  stale: ["上报过期", "Stale report"],
  unknown: ["无探测结果", "No probe result"],
};

export const linkWords: Record<
  "outbound" | "inbound" | "noSample" | "lossNotMeasured",
  ZhEn
> = {
  outbound: ["出站", "Outbound"],
  inbound: ["入站", "Inbound"],
  noSample: ["无样本", "No sample"],
  lossNotMeasured: ["未采集", "Not measured"],
};

export const formatByteRate = (value: number | undefined, zh: boolean, missing = "—") =>
  value === undefined ? missing : formatByteCount(value, zh, "/s", 1);

export const formatRttMs = (ms: number | undefined, zh: boolean, missing = "—") =>
  ms === undefined
    ? missing
    : `${ms.toLocaleString(zh ? "zh-CN" : "en", { maximumFractionDigits: 2 })} ms`;
