// GET /api/v1/site-nodes?cluster_id=: what the console reads of one machine's heartbeat, labels and site-network
// membership, joined by the Gateway.
import { bilingual, type ZhEn } from "../i18n.js";
import type { NodeClock } from "./nodeClock.js";
import type { SiteNodeLink } from "./nodeNetwork.js";

export interface SiteNode {
  cluster_id: string;
  node_name: string;
  online: boolean;
  labels?: Record<string, string>;
  declared_type?: string;
  declared_model?: string;
  observed_type?: string;
  observed_model?: string;
  identity_verified?: string;
  identity_reason?: string;
  // A robot's cameras as its Node's annotation rlark.io/cameras has them (lib/cameras.ts publishedCameras).
  cameras?: string;
  // The node's own record of its tunnel as its Node's annotation rlark.io/link has it (lib/nodeSelfLink.ts).
  link?: string;
  // Its clock against the management plane's (lib/nodeClock.ts).
  clock?: NodeClock;
  network?: {
    public_key?: string;
    links?: SiteNodeLink[];
    link_summary?: string;
  };
}

// Expired is also a code withdrawn before it was used.
export type NodeAdmissionState = "Pending" | "Redeemed" | "Joined" | "Expired";

// GET /api/v1/node-admissions?cluster_id=: never carries a code.
export interface NodeAdmission {
  cluster_id: string;
  node_name: string;
  state: NodeAdmissionState;
  reason?: string;
  labels?: Record<string, string>;
  expires_at: string;
  issued_by?: string;
  issued_at?: string;
  public_key?: string;
  tunnel_address?: string;
  // A machine joined by SSH from the console: user@host:port, and the host
  // key it showed the first time it was logged in to.
  ssh_login?: string;
  ssh_host_key?: string;
  // What RLark found of the machine's earlier attempt or node and put right by itself.
  self_healed?: string;
  // Redeemed longer ago than a join takes, and no node yet: reason says where it stopped.
  stuck?: boolean;
  // Where the node's SSH join stands (its NodeJoin), when it was joined so.
  join_phase?: string;
  join_stage?: string;
}

// The one answer that carries the code and the machine's command.
export interface IssuedNodeAdmission {
  admission: NodeAdmission;
  code: string;
  command: string;
}

// A WireGuard public key is public; the table shows its beginning, which is
// what `wg show <interface> public-key` on the machine starts with.
export function keyFingerprint(key?: string): string {
  return key ? `${key.slice(0, 10)}…` : "";
}

// The machine's kind, from the labels it was admitted with.
export function machineModel(labels?: Record<string, string>): string {
  return labels?.["rlark.io/robot-model"] ?? labels?.["rlark.io/node-category"] ?? "";
}

// A site node's model: by its labels, else as its admission declares it or its node reports it; "" for none of these.
export function stationModel(labels?: Record<string, string>, siteNode?: SiteNode): string {
  return (
    machineModel(labels) ||
    siteNode?.declared_model ||
    siteNode?.observed_model ||
    siteNode?.declared_type ||
    siteNode?.observed_type ||
    ""
  );
}

const admissionStateClasses: Record<NodeAdmissionState, string> = {
  Pending: "status-pending",
  Redeemed: "status-pending",
  Joined: "status-online",
  Expired: "status-offline",
};

export const admissionStateClass = (state: NodeAdmissionState) => admissionStateClasses[state];

const admissionStates: Record<NodeAdmissionState, ZhEn> = {
  Pending: ["待使用", "Pending"],
  Redeemed: ["入网中", "Redeemed"],
  Joined: ["已入网", "Joined"],
  Expired: ["已过期或作废", "Expired"],
};

export function admissionStateLabel(state: NodeAdmissionState, zh: boolean): string {
  return bilingual(zh)(...admissionStates[state]);
}
