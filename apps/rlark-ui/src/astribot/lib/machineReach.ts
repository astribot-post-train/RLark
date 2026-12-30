import { bilingual, type ZhEn } from "../i18n.js";
import { machineStateLabel, type Machine, type MachineList } from "./machine.js";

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

const inspectionPending = (machine: Machine) =>
  machine.problem === "InspectFailed" || !machine.inspected_at || !machine.serial;

function entryReach(machine: Machine, checking: Reach, zh: boolean): Reach {
  if (entryFaults.includes(machine.problem ?? "")) return { state: "fail", reason: machineStateLabel(machine, zh) };
  if (inspectionPending(machine)) return checking;
  return { state: "ok", reason: bilingual(zh)(`读到序列号 ${machine.serial}`, `Serial ${machine.serial} read`) };
}

// Nothing is known of the x86 while the Orin is not reached.
function nodeReach(machine: Machine, orin: Reach, zh: boolean): Reach {
  const t = bilingual(zh);
  const problem = machine.problem ?? "";
  const key = machine.node_host_key_fingerprint;
  if (orin.state === "fail") return { state: "unknown", reason: t("Orin 不通，到不了 x86", "Not reached: the entry device is not") };
  if (nodeFaults.includes(problem)) return { state: "fail", reason: machineStateLabel(machine, zh) };
  if (orin.state === "checking") return orin;
  if (key) return { state: "ok", reason: t(`读到主机密钥 ${key}`, `Host key ${key} read`) };
  return { state: "unknown", reason: problem ? machineStateLabel(machine, zh) : t("没读到主机密钥", "No host key read") };
}

// Whether RLark got through to a machine's Orin (its serial was read) and, through it, to the x86 behind it (its
// host key was read), as the last login found.
export function machineReach(
  machine: Machine,
  zh: boolean,
): { orin: Reach; x86: Reach } {
  const t = bilingual(zh);
  const problem = machine.problem ?? "";
  const label = machineStateLabel(machine, zh);
  if (notLoggedIn.includes(problem)) {
    const untried: Reach = { state: "unknown", reason: label + t("，AstriGuard 不登录", "; AstriGuard does not log in") };
    return { orin: untried, x86: untried };
  }
  const readAgain = label + t("，AstriGuard 自动再试", "; AstriGuard tries again");
  const notRead = t("AstriGuard 还没登录读取", "Not read by AstriGuard yet");
  const checking: Reach = { state: "checking", reason: problem === "InspectFailed" ? readAgain : notRead };
  const orin = entryReach(machine, checking, zh);
  return { orin, x86: nodeReach(machine, orin, zh) };
}

const reachLabels: Record<ReachState, ZhEn> = {
  ok: ["通", "OK"],
  fail: ["不通", "Unreachable"],
  checking: ["检查中", "Checking"],
  unknown: ["—", "—"],
};

export function reachLabel(state: ReachState, zh: boolean): string {
  return bilingual(zh)(...reachLabels[state]);
}

// Entry/x86 reachability describes robot machines with a registered class.
export function hasRegisteredRobotClass(
  machine: Machine,
  classes: MachineList["classes"],
): boolean {
  return machine.machine_type === "Robot" && machine.node_class in classes;
}

// Why a machine of the "add node" list cannot be ticked; empty when it can.
export function machineNotTickable(machine: Machine, zh: boolean): string {
  if (machine.admissible) return "";
  const t = bilingual(zh);
  if (machine.joining)
    return t(
      `正在加入集群 ${machine.admit_cluster_id}（${machine.requested_by} 提交）`,
      `Being joined to cluster ${machine.admit_cluster_id} (asked by ${machine.requested_by})`,
    );
  const { orin, x86 } = machineReach(machine, zh);
  const unreachable = `${reachLabel("fail", zh)}${t("：", ": ")}`;
  if (orin.state === "fail") return `Orin ${unreachable}${orin.reason}`;
  if (x86.state === "fail") return `x86 ${unreachable}${x86.reason}`;
  if (notLoggedIn.includes(machine.problem ?? "")) return orin.reason;
  if (orin.state === "checking") return t("等 AstriGuard 登录读取完", "Waiting for AstriGuard to read it");
  return machineStateLabel(machine, zh);
}
