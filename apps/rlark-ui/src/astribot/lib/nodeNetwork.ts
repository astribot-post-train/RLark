import type { CRDNode } from "../../types";
import { formatChinaDateTime } from "../../utils/time.js";
import { bilingual, type ZhEn } from "../i18n.js";
import { parseAnnotation } from "./annotation.js";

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
  const t = bilingual(zh);
  if (nodeClockContested(clock))
    return t("不准：不止一个 phc2sys 在改系统时钟", "Contested: more than one phc2sys sets it");
  if (clock.state === "Unknown") return t("测不到", "Not measured");
  const offset = clockOffset(clock.offset_ms);
  if (clock.state === "Aligned") return offset;
  return t(`偏差 ${offset}，超过 ${clock.max_offset_ms} ms`, `${offset}, over ${clock.max_offset_ms} ms`);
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

type AddressedNode = Pick<CRDNode, "status">;

// The S1U's vendor page, proxied by the console's nginx at the robot's node address, because the page's script dials
// a fixed address only the robot's own network reaches. undefined for other nodes.
export function vendorPageURL(node: { metadata: Pick<CRDNode["metadata"], "labels"> } & AddressedNode): string | undefined {
  const address = nodeNetworkModel(node).addresses[0]?.address;
  return node.metadata.labels?.["rlark.io/robot-model"] === "s1u" && address
    ? `http://${window.location.hostname}:5141/${address}/`
    : undefined;
}

// The address a node is reached at: its InternalIP, else the first it reports; "" for none.
export function nodePrimaryAddress(node: AddressedNode): string {
  const addresses = node.status?.addresses ?? [];
  return (addresses.find((item) => item.type === "InternalIP") ?? addresses[0])?.address ?? "";
}

interface NodeAddress {
  kind: "node" | "wg";
  address: string;
  interface?: string;
  cidr?: string;
}

function wireGuardAddresses(wireguard: NodeNetworkDisplay["wireguard"]): NodeAddress[] {
  if (!wireguard || wireguard.state === "unavailable") return [];
  const cidrs = new Set((wireguard.addresses ?? []).map((raw) => raw.trim()));
  return [...cidrs]
    .map((cidr): NodeAddress => ({ kind: "wg", address: cidr.split("/")[0], interface: wireguard.interface, cidr }))
    .filter((entry) => entry.address);
}

export function nodeNetworkModel(node: AddressedNode, network?: NodeNetworkDisplay) {
  const primary = nodePrimaryAddress(node);
  const wireguard = network?.wireguard;
  const tunnel = wireGuardAddresses(wireguard);
  const addresses: NodeAddress[] = [...(primary ? [{ kind: "node" as const, address: primary }] : []), ...tunnel];
  let message: "unreported" | "stale" | "unavailable" | null = tunnel.length ? null : "unreported";
  if (wireguard?.state === "unavailable" || wireguard?.state === "stale") message = wireguard.state;
  return { addresses, message, reportedAt: wireguard?.reportedAt };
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
const linkProblems: [SiteNodeLink["state"], (hubs: string) => ZhEn][] = [
  ["Silent", (hubs) => [`${hubs} 收不到它的包`, `Nothing arrives at ${hubs}`]],
  ["Unanswered", (hubs) => [`请求到了 ${hubs}，回包回不来`, `Requests reach ${hubs}, answers do not get back`]],
  ["Unknown", (hubs) => [`${hubs} 没有近况`, `No current report from ${hubs}`]],
];

// One short line for a list row: the worst state first, the Hubs it names.
export function nodeLinkLine(site: SiteNodeLinks, zh: boolean): string {
  const t = bilingual(zh);
  if (!site.online) return t("心跳中断", "Heartbeat lost");
  for (const [state, line] of linkProblems) {
    const hubs = site.links
      .filter((link) => link.state === state)
      .map((link) => link.hub.split("/")[1] ?? link.hub)
      .join(t("、", ", "));
    if (hubs) return t(...line(hubs));
  }
  const count = site.links.length;
  return count ? t(`${count} 个 Hub 都已连通`, `Connected to all ${count} hubs`) : t("在线", "Online");
}

// The record Station API writes; a node that has done nothing yet has null for its actions.
export function nodeSelfLink(raw?: string): NodeSelfLink | undefined {
  const link = parseAnnotation<
    (Omit<NodeSelfLink, "actions"> & { actions: NodeSelfLink["actions"] | null }) | undefined
  >(raw, undefined);
  return link && { ...link, actions: link.actions ?? [] };
}

const selfSteps: Record<string, ZhEn> = {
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
  const t = bilingual(zh);
  const person = nodeNeedsPerson(site) ? nodeSelfStep("unowned", zh) : "";
  const newest = [...link.actions].reverse();
  if (!newest.length) return person;
  const mark = outageMark(newest, person, zh);
  const since = nodeSelfTime(link.since);
  if (link.state === "down") {
    const last = nodeSelfStep(newest[0].step, zh);
    return t(`断网自 ${since} · 最近：${last}`, `Down since ${since} · last: ${last}`) + mark;
  }
  const recovered = newest.find((action) => action.step === "recovered");
  if (!recovered) return t(`通 自 ${since}`, `Up since ${since}`);
  const down = newest.find((action) => action.step === "down" && action.at <= recovered.at);
  const minutes = down && Math.max(1, Math.round((recovered.at - down.at) / 60));
  const after = minutes ? t(`（断 ${minutes} 分钟）`, ` after ${minutes} min`) : "";
  const at = nodeSelfTime(recovered.at);
  return t(`${at} 恢复`, `Recovered ${at}`) + after + mark;
}

// What the line ends with: a person must restart it now, or nothing on the node restarted it in its last outage.
function outageMark(newest: NodeSelfLink["actions"], person: string, zh: boolean): string {
  if (person) return ` · ${person}`;
  const lastDown = newest.findIndex((action) => action.step === "down");
  const sinceDown = lastDown < 0 ? newest : newest.slice(0, lastDown);
  const unowned = sinceDown.some((action) => action.step === "unowned");
  return unowned ? bilingual(zh)(" · 未自动重启", " · not restarted automatically") : "";
}
