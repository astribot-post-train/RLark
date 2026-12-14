// GET /api/v1/site-nodes?cluster_id=: what the console reads of one machine's heartbeat, labels and site-network
// membership, joined by the Gateway.
import type { NodeClock, SiteNodeLink } from "./nodeNetwork.js";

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
  // The node's own record of its tunnel as its Node's annotation rlark.io/link has it (lib/nodeNetwork.ts nodeSelfLink).
  link?: string;
  // Its clock against the management plane's (lib/nodeNetwork.ts).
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

// What a refused SSH join says to an administrator, by the Gateway's reason.
export function sshJoinFailure(
  reason: string | undefined,
  error: string,
  zh: boolean,
): string {
  if (!zh) return error;
  const said: Record<string, string> = {
    Unreachable:
      "连不上这台机器的 SSH：检查 IP、端口，以及它是否开机、在网上。",
    RelayUnavailable: "直连失败，站点中继不可用；可以改用入网码。",
    RelayRejected: "站点中继拒绝了这台机器的 SSH 连接；可以改用入网码。",
    HostKeyChanged: "机器显示的 SSH 主机密钥与扫描记录不一致。",
    LoginRejected: "账号或密码不对，机器拒绝了登录。",
    NoSudo: "这个账号没有 sudo 权限，换一个能 sudo 的账号。",
    SudoPasswordRejected: "这个账号的 sudo 不接受登录密码。",
    NodeName: "机器的主机名不能直接当节点名，请在“高级”里填一个节点名。",
  };
  return reason && said[reason] ? `${said[reason]}（${error}）` : error;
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

export function admissionStateClass(state: NodeAdmissionState): string {
  return (
    {
      Pending: "status-pending",
      Redeemed: "status-pending",
      Joined: "status-online",
      Expired: "status-offline",
    } as const
  )[state];
}

const admissionStates: Record<NodeAdmissionState, string> = {
  Pending: "待使用",
  Redeemed: "入网中",
  Joined: "已入网",
  Expired: "已过期或作废",
};

export function admissionStateLabel(state: NodeAdmissionState, zh: boolean): string {
  return zh ? admissionStates[state] : state;
}

// station-controller starts the reasons and notes it writes on an admission with a code; the English text after it
// has the details. In Chinese the code's sentence is shown, and the details stay in the English text.
const stationReasonsZh: Record<string, string> = {
  JoinTokenNotFetched: "机器拿到了隧道配置，还没回来取入网令牌：机器上的安装程序没在跑，或连不上 Station API",
  NodeNotReported:
    "已发入网令牌，这个名字还没有节点上报：kubeadm join 没成，或节点上的 station-agent 没起来（看安装输出，SSH 入网的在机器的 /var/log/rlark-join.log）",
  NodeRecordRetired: "节点已上报，但这个节点已被移除，场站节点记录停用了：发新的入网许可重新入网后记录恢复",
  NodeRecordOfEarlierNode: "节点已上报，场站节点记录还在这个名字以前的节点上",
  TunnelNotEnrolled: "节点已上报，隧道登记还没通过",
  TunnelEnrolling: "节点已上报，等它以自己的身份登记隧道",
  RecordRestored: "节点移除后又以同一个 Node 入网，场站节点记录已恢复",
  RecordPassedOn: "场站节点记录原属已不在集群的节点，已自动转给这次入网的节点",
};

export function stationReasonText(text: string | undefined, zh: boolean): string {
  const code = text?.split(":", 1)[0] ?? "";
  return (zh && stationReasonsZh[code]) || text || "";
}

// One "key=value" per line; blank lines are skipped.
export function parseLabelLines(text: string): {
  labels: Record<string, string>;
  error?: string;
} {
  const labels: Record<string, string> = {};
  for (const raw of text.split("\n")) {
    const line = raw.trim();
    if (!line) continue;
    const at = line.indexOf("=");
    if (at <= 0) return { labels, error: line };
    labels[line.slice(0, at).trim()] = line.slice(at + 1).trim();
  }
  return { labels };
}

// One "key[=value]:Effect" per line.
export function parseTaintLines(text: string): {
  taints: string[];
  error?: string;
} {
  const taints: string[] = [];
  for (const raw of text.split("\n")) {
    const line = raw.trim();
    if (!line) continue;
    if (
      !/^[^:=\s]+(=[^:\s]*)?:(NoSchedule|PreferNoSchedule|NoExecute)$/.test(
        line,
      )
    )
      return { taints, error: line };
    taints.push(line);
  }
  return { taints };
}

// A robot's x86 is named after the robot: node s1u-09-x86 is robot s1u-09.
export const robotIDOfNode = (nodeName: string) =>
  nodeName.trim().replace(/-x86$/, "");

export const robotTaint = "rlark.io/node-category=robot:NoSchedule";
