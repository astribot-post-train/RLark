import type { CRDNode } from "../../types";
import { formatChinaDateTime } from "../../utils/time.js";

// What the node pages show of a node's network: its WireGuard addresses as
// station-agent last reported them (GET /api/v1/node-networks/{name};
// absent when nothing was reported, unavailable when they cannot be read),
// and its site-network view from GET /api/v1/site-nodes (absent for a node
// that is not in the site network).
export interface NodeNetworkDisplay {
  wireguard?: {
    state: "current" | "stale" | "unavailable";
    interface?: string;
    addresses?: string[];
    reportedAt?: string;
  };
  site?: SiteNodeLinks;
}

// What each Hub a Leaf dials sees of it (NetworkEnrollment status.links):
// Unanswered = the Leaf's requests reach the Hub and no session forms,
// Silent = nothing reaches the Hub, Unknown = the Hub has no recent report.
export interface SiteNodeLink {
  hub: string;
  state: "Connected" | "Unanswered" | "Silent" | "Unknown";
  since: string;
  latest_handshake?: string;
}

export interface SiteNodeLinks {
  online: boolean;
  links: SiteNodeLink[];
  // Empty while every link is Connected.
  summary: string;
  // The node's own record of its tunnel; absent for a hub and before its first report.
  self?: NodeSelfLink;
  // The node's clock against the management plane's; absent until it was first measured.
  clock?: NodeClock;
}

// site-nodes clock: Off is further off than max_offset_ms, Unknown is not measured now (reason). A clock more than
// one phc2sys sets is Unknown with a reason that starts with "Contested" (astribot/station/controller/clock.go).
export interface NodeClock {
  state: "Aligned" | "Off" | "Unknown";
  since: string;
  reason?: string;
  offset_ms: number;
  round_trip_ms: number;
  max_offset_ms: number;
  measured_at?: string;
}

function clockOffset(ms: number): string {
  const sign = ms < 0 ? "−" : "+";
  return Math.abs(ms) >= 1000
    ? `${sign}${(Math.abs(ms) / 1000).toFixed(1)} s`
    : `${sign}${Math.abs(ms).toFixed(0)} ms`;
}

export function nodeClockContested(clock: NodeClock): boolean {
  return (
    clock.state === "Unknown" && (clock.reason ?? "").startsWith("Contested")
  );
}

export function nodeClockLine(clock: NodeClock, zh: boolean): string {
  if (nodeClockContested(clock))
    return zh
      ? "不准：不止一个 phc2sys 在改系统时钟"
      : "Contested: more than one phc2sys sets it";
  if (clock.state === "Unknown") return zh ? "测不到" : "Not measured";
  const offset = clockOffset(clock.offset_ms);
  return clock.state === "Off"
    ? zh
      ? `偏差 ${offset}，超过 ${clock.max_offset_ms} ms`
      : `${offset}, over ${clock.max_offset_ms} ms`
    : `${offset}`;
}

// The node's own record of its tunnel (site-nodes link, the Node annotation rlark.io/link: its station-gateway's
// link.json as last reported once Station API answered). Times are Unix seconds of the node's clock.
export interface NodeSelfLink {
  state: "up" | "down";
  since: number;
  // What restarts the machine when its tunnel stays down; absent: a person does.
  restartOwner?: string;
  restarts: number;
  restart?: { id: number; at: number; why: string };
  // The last 10; step is down, recovered, uplink, wireguard, restart, unowned or rlark.
  actions: Array<{ at: number; step: string; result: string }>;
}

// down: a Hub hears the node badly or not at all, or the node's heartbeat
// stopped; unknown: no Hub has a recent report; connected otherwise.
export function nodeLinkHealth(
  site: SiteNodeLinks,
): "connected" | "down" | "unknown" {
  if (
    !site.online ||
    site.links.some(
      (link) => link.state === "Unanswered" || link.state === "Silent",
    )
  )
    return "down";
  if (site.links.some((link) => link.state === "Unknown")) return "unknown";
  return "connected";
}

export function nodeNetworkKey(node: { metadata: Pick<CRDNode["metadata"], "namespace" | "name"> }): string {
  return `${node.metadata.namespace ?? ""}/${node.metadata.name}`;
}

// The S1U's vendor page, proxied by the console's nginx at the robot's node address, because the page's script dials
// a fixed address only the robot's own network reaches. undefined for other nodes.
export function vendorPageURL(node: CRDNode): string | undefined {
  const address = nodeNetworkModel(node).addresses[0]?.address;
  return node.metadata.labels?.["rlark.io/robot-model"] === "s1u" && address
    ? `http://${window.location.hostname}:5141/${address}/`
    : undefined;
}

// The address a node is reached at: its InternalIP, else the first it reports; "" for none.
export function nodePrimaryAddress(node: CRDNode): string {
  const addresses = node.status?.addresses ?? [];
  return (addresses.find((item) => item.type === "InternalIP") ?? addresses[0])?.address ?? "";
}

export function nodeNetworkModel(node: CRDNode, network?: NodeNetworkDisplay) {
  const primary = nodePrimaryAddress(node);
  const addresses: Array<{
    kind: "node" | "wg";
    address: string;
    interface?: string;
    cidr?: string;
  }> = primary ? [{ kind: "node", address: primary }] : [];
  const wg = network?.wireguard;
  if (wg && wg.state !== "unavailable") {
    for (const cidr of new Set((wg.addresses ?? []).map((raw) => raw.trim()))) {
      const address = cidr.split("/")[0];
      if (address)
        addresses.push({ kind: "wg", address, interface: wg.interface, cidr });
    }
  }
  const message: "unreported" | "stale" | "unavailable" | null =
    wg?.state === "unavailable" || wg?.state === "stale"
      ? wg.state
      : addresses.some((entry) => entry.kind === "wg")
        ? null
        : "unreported";
  return { addresses, message, reportedAt: wg?.reportedAt };
}

export function nodeNetworkSearchText(
  node: CRDNode,
  network?: NodeNetworkDisplay,
): string {
  return nodeNetworkModel(node, network)
    .addresses.map((entry) => `${entry.address} ${entry.cidr ?? ""}`)
    .join(" ");
}

// The states a list row names, worst first, with what it says of the hubs in each.
const linkProblems: [SiteNodeLink["state"], (hubs: string) => [zh: string, en: string]][] = [
  ["Silent", (hubs) => [`${hubs} 收不到它的包`, `Nothing arrives at ${hubs}`]],
  ["Unanswered", (hubs) => [`请求到了 ${hubs}，回包回不来`, `Requests reach ${hubs}, answers do not get back`]],
  ["Unknown", (hubs) => [`${hubs} 没有近况`, `No current report from ${hubs}`]],
];

// One short line for a list row: the worst state first, the Hubs it names.
export function nodeLinkLine(site: SiteNodeLinks, zh: boolean): string {
  const language = zh ? 0 : 1;
  if (!site.online) return ["心跳中断", "Heartbeat lost"][language];
  for (const [state, line] of linkProblems) {
    const hubs = site.links
      .filter((link) => link.state === state)
      .map((link) => link.hub.split("/")[1] ?? link.hub)
      .join(zh ? "、" : ", ");
    if (hubs) return line(hubs)[language];
  }
  const count = site.links.length;
  return (count ? [`${count} 个 Hub 都已连通`, `Connected to all ${count} hubs`] : ["在线", "Online"])[language];
}

// Station API alone writes the record, as typed JSON.
export function nodeSelfLink(raw?: string): NodeSelfLink | undefined {
  if (!raw) return undefined;
  const link = JSON.parse(raw) as Omit<NodeSelfLink, "actions"> & {
    actions: NodeSelfLink["actions"] | null;
  };
  // A node that has done nothing yet records null.
  return { ...link, actions: link.actions ?? [] };
}

const selfSteps: Record<string, [string, string]> = {
  down: ["断网", "down"],
  recovered: ["恢复", "recovered"],
  uplink: ["重新拉起网卡", "uplink taken up again"],
  wireguard: ["重建 WireGuard", "WireGuard made anew"],
  restart: ["重启", "restart"],
  unowned: ["需人工重启", "needs a person to restart"],
  rlark: ["Station API", "Station API"],
};

export function nodeSelfStep(step: string, zh: boolean): string {
  return selfSteps[step]?.[zh ? 0 : 1] ?? step;
}

// MM-DD HH:MM in China time.
export function nodeSelfTime(at: number): string {
  return formatChinaDateTime(new Date(at * 1000).toISOString()).slice(5, 16);
}

// The hubs hear the node down and nothing on it owns its restart (by the owner it last reported): a person restarts it.
export function nodeNeedsPerson(site: SiteNodeLinks): boolean {
  return (
    !!site.self && !site.self.restartOwner && nodeLinkHealth(site) === "down"
  );
}

export function nodeSelfTone(site: SiteNodeLinks): "down" | "connected" {
  return site.self?.state === "down" || nodeNeedsPerson(site) ? "down" : "connected";
}

// One short line of what the node did of itself: down since when and its last step, or when it recovered and after
// how long; "" for nothing to say. The record reaches RLark only once the node is back, so whether a person must
// restart it now comes from the hubs' links and the owner it last reported; a past outage nothing restarted is marked.
export function nodeSelfLine(site: SiteNodeLinks, zh: boolean): string {
  const link = site.self;
  if (!link) return "";
  const person = nodeNeedsPerson(site) ? nodeSelfStep("unowned", zh) : "";
  const newest = [...link.actions].reverse();
  if (!newest.length) return person;
  const lastDown = newest.findIndex((action) => action.step === "down");
  const unowned = newest
    .slice(0, lastDown < 0 ? undefined : lastDown)
    .some((action) => action.step === "unowned");
  const language = zh ? 0 : 1;
  const mark = person ? ` · ${person}` : unowned ? [" · 未自动重启", " · not restarted automatically"][language] : "";
  if (link.state === "down") {
    const since = nodeSelfTime(link.since);
    const last = nodeSelfStep(newest[0].step, zh);
    return [`断网自 ${since} · 最近：${last}`, `Down since ${since} · last: ${last}`][language] + mark;
  }
  const recovered = newest.find((action) => action.step === "recovered");
  if (!recovered) return [`通 自 ${nodeSelfTime(link.since)}`, `Up since ${nodeSelfTime(link.since)}`][language];
  const down = newest.find((action) => action.step === "down" && action.at <= recovered.at);
  const minutes = down && Math.max(1, Math.round((recovered.at - down.at) / 60));
  const after = minutes ? [`（断 ${minutes} 分钟）`, ` after ${minutes} min`][language] : "";
  const at = nodeSelfTime(recovered.at);
  return [`${at} 恢复`, `Recovered ${at}`][language] + after + mark;
}
