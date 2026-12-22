import { formatDuration } from "./stationDisplay.js";

// A machine RLark knows of (Gateway, /api/v1/station/machines): seen on its
// site's network by a hub, a node or not.
export interface Machine {
  name: string;
  site: string;
  node_class: string;
  machine_type: "Robot" | "Server" | "Unknown";
  machine_model?: string;
  phase: "Discovered" | "Admitted" | "Joined";
  problem?: string;
  message?: string;
  serial?: string;
  body_serial?: string;
  // Who is to hold the robot; its Node's label says who does now.
  holder?: "vendor" | "rlark";
  // Its return goes on without the robot, which does not answer.
  offline?: boolean;
  // When RLark last logged in to its entry device (the Orin) and reached the computer behind it (the x86), whose
  // host key it read.
  inspected_at?: string;
  node_host_key_fingerprint?: string;
  address?: string;
  port?: number;
  host_key?: string;
  host_key_algorithm?: string;
  banner?: string;
  // The hardware address of the entry device it was last seen through: what tells one's robots from others on the
  // same network.
  mac?: string;
  last_seen?: string;
  discovery_scan_id?: string;
  cluster_id?: string;
  node_name?: string;
  // The NodeOperation of its join, or the NodeJoin of one that joins over SSH.
  operation?: string;
  // It can be ticked: it was read and has no problem, or its request was refused, or its join stopped.
  admissible: boolean;
  // An administrator's request for it is being acted on, until the join it starts succeeds or stops.
  joining: boolean;
  // The administrator's decision that it is to be a node: who, when, of which cluster.
  requested_by?: string;
  requested_at?: string;
  admit_cluster_id?: string;
  // Where the NodeOperation of the present request stands: its phase and the last stage it completed; and what it does:
  // Return gives a robot back to its vendor, a Join with a holder is for the one who is to hold it.
  join?: { phase?: string; stage?: string; action?: string; holder?: "vendor" | "rlark" };
  node_join?: { phase?: string; stage?: string; reason?: string };
  observed_identity?: { category?: string; model?: string; source?: string };
  identity_verified?: "True" | "False" | "Unknown";
  identity_reason?: string;
}

// One password every machine of a NodeClass has: the value of a secret kept
// in RLark. The Gateway says whether it has been entered, never what it is.
export interface NodeClassPassword {
  secret: string;
  key: string;
  configured: boolean;
  set_by?: string;
}

export interface NodeClassAccess {
  entry: NodeClassPassword;
  node: NodeClassPassword;
}

export interface MachineList {
  items: Machine[];
  classes: Record<
    string,
    {
      kind?: string;
      model?: string;
      labels?: Record<string, string>;
      taints?: string[];
      naming?: Record<string, unknown>;
      hasDiscovery?: boolean;
      hostKeyFingerprints?: string[];
      access?: NodeClassAccess;
    }
  >;
}

export interface AdmittedMachine {
  name: string;
  admitted: boolean;
  error?: string;
}

const machineProblems: Record<string, [string, string]> = {
  CredentialRejected: ["Orin 口令不符", "Entry device refused the password"],
  HostKeyChanged: ["Orin 主机密钥变了", "Entry device's host key changed"],
  NodeCredentialRejected: [
    "x86 口令不符",
    "Computer behind the entry device refused the password",
  ],
  NodeHostKeyChanged: [
    "x86 主机密钥变了",
    "Host key of the computer behind the entry device changed",
  ],
  NodeUnreachable: [
    "Orin 通，x86 不通",
    "Computer behind the entry device does not answer",
  ],
  EntryUnreachable: ["连不上", "Does not answer"],
  HubUnreachable: ["场地 Hub 不应答", "The site's hub does not answer"],
  InspectFailed: ["读取失败", "Could not be read"],
  DuplicateSerial: ["序列号重复", "Duplicate serial"],
  AlreadyNode: ["已是别处的节点", "A node elsewhere already"],
  ClassIncomplete: ["机型声明不全", "Node class incomplete"],
  AccessUnconfigured: [
    "该机型的口令未配置",
    "A password of the class has not been entered",
  ],
  NumberTaken: ["号已被占用", "Number is taken"],
  BodySerialUnreadable: ["读不到本体 SN", "Body SN could not be read"],
  JoinBlocked: ["入网停住了", "Join stopped"],
};

const machinePhases: Record<Machine["phase"], [zh: string, en: string]> = {
  Discovered: ["未加入", "Not joined"],
  Admitted: ["入网中", "Joining"],
  Joined: ["已入网", "Joined"],
};

// What the list says of a machine in one word or two: its problem, or where
// it is on its way to being a node.
export function machineStateLabel(
  machine: Pick<Machine, "phase" | "problem">,
  zh: boolean,
): string {
  if (machine.problem) {
    const known = machineProblems[machine.problem];
    return known ? known[zh ? 0 : 1] : machine.problem;
  }
  return machinePhases[machine.phase][zh ? 0 : 1];
}

// The machines the "add node" list of a cluster shows: every one that is not a node yet and is not being joined to
// this cluster (those are in its join progress), the ones that can be ticked first, and among them the newest
// sighting first.
export function unjoinedMachines(
  machines: Machine[],
  clusterID: string,
): Machine[] {
  return machines
    .filter(
      (machine) =>
        machine.phase !== "Joined" &&
        !(machine.joining && machine.admit_cluster_id === clusterID),
    )
    .sort(
      (a, b) =>
        Number(b.admissible) - Number(a.admissible) ||
        (b.last_seen ?? "").localeCompare(a.last_seen ?? ""),
    );
}

export function scanJoinMachines(
  machines: Machine[],
  clusterID: string,
  now: number,
  scanID?: string,
): Machine[] {
  return [
    ...unjoinedMachines(machines, clusterID).filter(
      (machine) =>
        scanID &&
        machine.discovery_scan_id === scanID &&
        !machineUnseen(machine, now),
    ),
    ...machines.filter(
      (machine) => machine.joining && machine.admit_cluster_id === clusterID,
    ),
  ];
}

export type ReachState = "ok" | "fail" | "checking" | "unknown";

// Whether RLark got through to one computer of a machine, and why not.
export interface Reach {
  state: ReachState;
  reason: string;
}

// The problems that say RLark did not get in to the entry device: it does not answer, from its site's hub either;
// the hub does not; the device refused the class's account or shows another key.
const entryFaults = [
  "EntryUnreachable",
  "HubUnreachable",
  "CredentialRejected",
  "HostKeyChanged",
];
// The problems that say RLark got in to the entry device (it read the serial) and not to the x86 behind it.
const nodeFaults = [
  "NodeUnreachable",
  "NodeCredentialRejected",
  "NodeHostKeyChanged",
];
// The problems for which RLark logs in to no machine of the class until an administrator completes the class.
const notLoggedIn = ["AccessUnconfigured", "ClassIncomplete"];

// Whether RLark got through to a machine's Orin (its serial was read) and, through it, to the x86 behind it (its
// host key was read), as the last login found. Nothing is known of the x86 while the Orin is not reached.
export function machineReach(
  machine: Machine,
  zh: boolean,
): { orin: Reach; x86: Reach } {
  const problem = machine.problem ?? "";
  const label = machineStateLabel(machine, zh);
  const say = (zhText: string, enText: string) => (zh ? zhText : enText);
  if (notLoggedIn.includes(problem)) {
    const untried: Reach = { state: "unknown", reason: label + say("，RLark 不登录", "; RLark does not log in") };
    return { orin: untried, x86: untried };
  }
  const checking: Reach = {
    state: "checking",
    reason: problem === "InspectFailed" ? label + say("，RLark 自动再试", "; RLark tries again") : say("RLark 还没登录读取", "Not read by RLark yet"),
  };
  const orin: Reach = entryFaults.includes(problem)
    ? { state: "fail", reason: label }
    : problem === "InspectFailed" || !machine.inspected_at || !machine.serial
      ? checking
      : { state: "ok", reason: say(`读到序列号 ${machine.serial}`, `Serial ${machine.serial} read`) };
  const key = machine.node_host_key_fingerprint;
  const x86: Reach =
    orin.state === "fail" ? { state: "unknown", reason: say("Orin 不通，到不了 x86", "Not reached: the entry device is not") }
    : nodeFaults.includes(problem) ? { state: "fail", reason: label }
    : orin.state === "checking" ? checking
    : key ? { state: "ok", reason: say(`读到主机密钥 ${key}`, `Host key ${key} read`) }
    : { state: "unknown", reason: problem ? label : say("没读到主机密钥", "No host key read") };
  return { orin, x86 };
}

const reachLabels: Record<ReachState, [string, string]> = {
  ok: ["通", "OK"],
  fail: ["不通", "Unreachable"],
  checking: ["检查中", "Checking"],
  unknown: ["—", "—"],
};

export function reachLabel(state: ReachState, zh: boolean): string {
  return reachLabels[state][zh ? 0 : 1];
}

// Entry/x86 reachability describes robot machines with a registered class.
export function hasRegisteredRobotClass(
  machine: Machine,
  classes: MachineList["classes"],
): boolean {
  return (
    machine.machine_type === "Robot" &&
    Boolean(
      machine.node_class &&
      Object.prototype.hasOwnProperty.call(classes, machine.node_class),
    )
  );
}

// Why a machine of the "add node" list cannot be ticked; empty when it can.
export function machineNotTickable(machine: Machine, zh: boolean): string {
  if (machine.admissible) return "";
  if (machine.joining) {
    return zh
      ? `正在加入集群 ${machine.admit_cluster_id}（${machine.requested_by} 提交）`
      : `Being joined to cluster ${machine.admit_cluster_id} (asked by ${machine.requested_by})`;
  }
  const { orin, x86 } = machineReach(machine, zh);
  if (orin.state === "fail")
    return `Orin ${reachLabel("fail", zh)}${zh ? "：" : ": "}${orin.reason}`;
  if (x86.state === "fail")
    return `x86 ${reachLabel("fail", zh)}${zh ? "：" : ": "}${x86.reason}`;
  if (notLoggedIn.includes(machine.problem ?? "")) return orin.reason;
  if (orin.state === "checking")
    return zh ? "等 RLark 登录读取完" : "Waiting for RLark to read it";
  return machineStateLabel(machine, zh);
}

// The classes whose passwords the "add node" list shows: those that declare
// how their machines are logged in to, the ones still waiting for a password first.
export function machineClassAccess(
  classes: MachineList["classes"],
): Array<{ name: string; access: NodeClassAccess }> {
  return Object.entries(classes)
    .flatMap(([name, declared]) =>
      declared.access ? [{ name, access: declared.access }] : [],
    )
    .sort(
      (a, b) =>
        Number(a.access.node.configured) - Number(b.access.node.configured) ||
        a.name.localeCompare(b.name),
    );
}

// What the list says of one password of a class: entered or not, and where from.
export function classPasswordLabel(password: NodeClassPassword, zh: boolean): string {
  if (!password.configured) return zh ? "未配置" : "Not entered";
  const source = password.secret?.trim();
  const by = password.set_by;
  if (zh) {
    const where = [source && `来自 ${source}`, by && `${by} 录入`].filter(Boolean).join("，");
    return where ? `已配置（${where}）` : "已配置";
  }
  if (source) return `Entered (in ${source}${by ? `, entered by ${by}` : ""})`;
  return by ? `Entered by ${by}` : "Entered";
}

// The labels an administrator may replace for the ticked machines: those
// their one class declares. Machines of several classes are admitted with
// each class's own.
export function machineLabelChoices(
  machines: Machine[],
  classes: MachineList["classes"],
): Record<string, string> {
  const names = new Set(machines.map((machine) => machine.node_class));
  return names.size === 1 ? (classes[[...names][0]]?.labels ?? {}) : {};
}

// The machine a robot node was joined from, when no hub has seen its entry for ten minutes: removing the node then
// leaves nothing that can join it again from here (its tunnel goes with it), only someone at the machine.
export function unseenMachineOf(
  machines: Machine[],
  clusterID: string,
  nodeName: string,
  now: number,
): Machine | undefined {
  const machine = machines.find(
    (item) => item.cluster_id === clusterID && item.node_name === nodeName,
  );
  return machine && !machineUnseen(machine, now) ? undefined : machine;
}

// Allow three configured scan intervals, with a minimum window of ten minutes.
export function machineUnseen(
  machine: Pick<Machine, "last_seen">,
  now: number,
  intervalSeconds = 30,
): boolean {
  const windowMs = Math.max(10 * 60 * 1000, 3 * intervalSeconds * 1000);
  return !(now - Date.parse(machine.last_seen ?? "") < windowMs);
}

const two = (value: number) => String(value).padStart(2, "0");

// When a hub last saw a machine, in local time: the time alone today, with its date before.
export function seenTime(lastSeen: string | undefined, now: number): string {
  if (!lastSeen) return "—";
  const seen = new Date(lastSeen);
  const today = new Date(now);
  const time = `${two(seen.getHours())}:${two(seen.getMinutes())}`;
  if (seen.toDateString() === today.toDateString())
    return `${time}:${two(seen.getSeconds())}`;
  const date = `${two(seen.getMonth() + 1)}-${two(seen.getDate())} ${time}`;
  return seen.getFullYear() === today.getFullYear()
    ? date
    : `${seen.getFullYear()}-${date}`;
}

// How long no hub has seen the machine, in its largest unit.
export function unseenFor(
  lastSeen: string | undefined,
  now: number,
  zh: boolean,
): string {
  const seconds = (now - Date.parse(lastSeen ?? "")) / 1000;
  if (!Number.isFinite(seconds)) return zh ? "没有被看到过" : "never seen";
  const span = formatDuration(seconds, zh);
  return zh ? `Hub 已 ${span}没看到` : `not seen by a hub for ${span}`;
}
