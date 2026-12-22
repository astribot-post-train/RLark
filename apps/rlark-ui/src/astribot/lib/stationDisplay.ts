import type { StationItem } from "../api";
import type { ClusterSummary } from "../../types";
import { bilingual, type ZhEn } from "../i18n.js";

// A station by its namespace and name: the key its card, its tasks and its node are held under.
export const stationKey = ({ metadata }: StationItem) => `${metadata.namespace}/${metadata.name}`;

export function clusterForStation(
  clusters: ClusterSummary[],
  namespace: string,
) {
  const matches = clusters.filter(
    (cluster) => cluster.agentNamespace === namespace,
  );
  return matches.length === 1 && !matches[0].agentNamespaceConflict
    ? matches[0]
    : undefined;
}

export type StationPhase =
  "Bound" | "Offline" | "Conflict" | "Retired" | "Unknown";

// Unknown until the node's first report; a removed node is Retired whatever it last reported.
export function stationPhase(item: StationItem): StationPhase {
  return item.spec.retired
    ? "Retired"
    : (item.status?.node?.state ?? "Unknown");
}

// Maps a site node's phase onto the shared `.status-*` pill variants.
export function stationStatusClass(phase: StationPhase) {
  switch (phase) {
    case "Bound":
      return "status-online";
    case "Offline":
      return "status-pending";
    case "Conflict":
      return "status-failed";
    default:
      return "status-stopped";
  }
}

const phaseLabels: Record<StationPhase, string> = {
  Bound: "在线",
  Offline: "离线",
  Conflict: "冲突",
  Retired: "已移除",
  Unknown: "未上报",
};

export function stationPhaseLabel(phase: StationPhase, zh: boolean) {
  return zh ? phaseLabels[phase] : phase;
}

export type StationNetworkState = "verified" | "failed" | "unknown";

// Whether the node reaches its peers through the tunnel: the NetworkVerified condition.
export function stationNetworkState(item: StationItem): StationNetworkState {
  const condition = item.status?.node?.conditions?.find(
    (entry) => entry.type === "NetworkVerified",
  );
  if (condition?.status === "True") return "verified";
  if (condition?.status === "False") return "failed";
  return "unknown";
}

const durationUnits: [seconds: number, zh: string, en: string][] = [
  [86400, "天", "d"],
  [3600, "小时", "h"],
  [60, "分钟", "m"],
  [1, "秒", "s"],
];

// "3 天 3 小时", "1h 30m", "12s": a span in its largest unit and, with parts 2, the next one unless it is zero.
export function formatDuration(seconds: number, zh: boolean, parts = 1): string {
  const first = durationUnits.findIndex(([size]) => seconds >= size);
  let rest = Math.floor(seconds);
  const shown: string[] = [];
  for (const [size, zhUnit, enUnit] of durationUnits.slice(first < 0 ? -1 : first).slice(0, parts)) {
    const count = Math.floor(rest / size);
    rest -= count * size;
    if (count || !shown.length) shown.push(zh ? `${count} ${zhUnit}` : `${count}${enUnit}`);
  }
  return shown.join(" ");
}

// "12 秒前", "3h ago": how long ago, in as many units as formatDuration is asked for.
export const formatAgo = (seconds: number, zh: boolean, parts = 1) =>
  formatDuration(seconds, zh, parts) + bilingual(zh)("前", " ago");

// How long since the machine booted: "3 天 3 小时", "1h 30m", "45 分钟".
export function stationUptime(bootTime: string | undefined, now: number, zh: boolean) {
  const ms = now - Date.parse(bootTime ?? "");
  return ms >= 0 ? formatDuration(ms / 1000, zh, 2) : "—";
}

// "12 秒前", "3h ago": how long ago a time was, in its largest unit, for every page of ours; "—" for none.
export function formatRelativeTime(value: string | undefined, now: number, zh: boolean) {
  const time = Date.parse(value ?? "");
  return Number.isNaN(time) ? "—" : formatAgo(Math.max(0, (now - time) / 1000), zh);
}

export function shortUID(value: string | undefined) {
  if (!value) return "—";
  return value.length > 13 ? `${value.slice(0, 8)}…${value.slice(-4)}` : value;
}

const tunnelStates: Record<StationNetworkState, ZhEn> = {
  verified: ["已验证", "verified"],
  failed: ["未通过", "not verified"],
  unknown: ["未验证", "unverified"],
};

// The recovery line of a station the plane does not see as Bound: what it last reported, whether the tunnel verified,
// and the boundary of what a browser-side re-check can do. Re-check re-reads the node and the site network through the
// page's normal load; if both the machine and its site link are unreachable, only someone at the machine or an
// out-of-band path can recover it.
export function stationRecoveryHint(
  item: StationItem,
  now: number,
  zh: boolean,
): string {
  const seen = formatRelativeTime(item.status?.node?.lastSeenTime, now, zh);
  const network = stationNetworkState(item);
  const t = bilingual(zh);
  const link = t(...tunnelStates[network]);
  return t(
    `最近上报 ${seen}；隧道${link}。重新检测会重新读取节点与场站网络；若主机和站点链路都不可达，需到现场或走带外接入。`,
    `Last report ${seen}; tunnel ${link}. Re-check reads the node and the site network again; if both the host and its site link are unreachable, someone must go to the machine or use an out-of-band path.`,
  );
}
