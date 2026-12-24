import type { ZhEn } from "../../i18n.js";
import { stationFormatters } from "../../lib/stationFormat.js";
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

// The map and its tables have room for one digit of a rate.
export const linkFormatters = (zh: boolean) => stationFormatters(zh, 1);
