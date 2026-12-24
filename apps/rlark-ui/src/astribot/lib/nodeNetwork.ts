import type { CRDNode } from "../../types";
import { bilingual, type ZhEn } from "../i18n.js";
import type { NodeClock } from "./nodeClock.js";
import type { NodeSelfLink } from "./nodeSelfLink.js";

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

export type AddressedNode = Pick<CRDNode, "status">;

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
  return (wireguard.addresses ?? []).map((cidr) => ({
    kind: "wg",
    address: cidr.split("/")[0],
    interface: wireguard.interface,
    cidr,
  }));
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
