import { bilingual, type ZhEn } from "../i18n.js";
import {
  machineStateLabel,
  machineUnseen,
  seenTime,
  unseenFor,
  type Machine,
  type MachineList,
  type NodeClassAccess,
} from "./machine.js";
import { joinStages } from "./nodeJoin.js";
import { holderChange } from "./robotHolder.js";

interface JoinStep {
  name: string;
  zh: string;
  en: string;
}

// The steps of a ticked machine's join: station-controller logs in to read it and gives it its node name (the
// Machine is Admitted), then the NodeOperation that joins it goes through its stages
// (installerStages, astribot/station/controller/node_install.go).
export const machineJoinSteps: JoinStep[] = [
  { name: "Admit", zh: "登录读取、分配节点名", en: "Read and named" },
  { name: "Preflight", zh: "登录 x86 预检", en: "Pre-check" },
  { name: "Uplink", zh: "Orin 上联", en: "Entry device uplink" },
  { name: "Push", zh: "发送安装包", en: "Installer sent" },
  { name: "Install", zh: "安装并入网", en: "Installed" },
  { name: "VerifyNode", zh: "节点 Ready", en: "Node Ready" },
  { name: "VerifyRLark", zh: "RLark 登记", en: "Known to RLark" },
  { name: "VerifyAddons", zh: "插件就绪", en: "Addons ready" },
  {
    name: "RotateEntryHostKey",
    zh: "Orin 换自己的主机密钥",
    en: "Entry device's own host key",
  },
];

// A machine that joined is shown for a day after it was asked for; one still to join or whose join stopped, as long
// as the request stands.
const shownFor = 24 * 60 * 60 * 1000;

// The problems of a machine that is not admitted yet which go away by themselves, and how often RLark tries again:
// one the machine does not answer, every 5 minutes; a fault of the site's hub or of the login, after a wait that
// grows to about 16 minutes (station-controller's retry).
const retryEveryFive: ZhEn = ["RLark 每 5 分钟再试", "RLark tries again every 5 minutes"];
const retryBackingOff: ZhEn = [
  "RLark 自动再试，间隔逐渐拉长到约 16 分钟",
  "RLark tries again, waiting longer each time, up to about 16 minutes",
];
const passing: Record<string, ZhEn> = {
  EntryUnreachable: retryEveryFive,
  NodeUnreachable: retryEveryFive,
  HubUnreachable: retryBackingOff,
  InspectFailed: retryBackingOff,
};

export type MachineJoinState = "joined" | "running" | "failed";

export interface MachineJoinRow {
  machine: Machine;
  state: MachineJoinState;
  // How many of machineJoinSteps are done; none for a robot that changes hands and for a server, which go through
  // other stages.
  done?: number;
  // The step under way, or where and why it stopped.
  text: string;
}

export interface MachineJoinProgress {
  rows: MachineJoinRow[];
  total: number;
  joined: number;
  running: number;
  failed: number;
}

function stepsDone(machine: Machine): number {
  if (machine.phase !== "Admitted") return 0;
  // Named: the first step is done, and those of its join up to the last it completed.
  return Math.max(
    1,
    machineJoinSteps.findIndex((step) => step.name === machine.join?.stage) + 1,
  );
}

// Who cannot reach a stopped machine, by its problem, with when it was last seen.
const unreachable: Record<string, (seen: string) => ZhEn> = {
  EntryUnreachable: (seen) => [`Hub 连不到这台机器，上次看到是 ${seen}`, `The hub cannot reach the machine, last seen ${seen}`],
  HubUnreachable: (seen) => [`场地的 Hub 不应答，上次看到这台机器是 ${seen}`, `The site's hub does not answer; the machine was last seen ${seen}`],
  NodeUnreachable: () => ["Orin 通，后面的 x86 不应答", "The entry device answers, the computer behind it does not"],
};

// Why a machine stopped, in words: who cannot reach it and since when, or its problem and what RLark said.
function cause(machine: Machine, now: number, zh: boolean): string {
  const t = bilingual(zh);
  const unreached = unreachable[machine.problem ?? ""];
  if (unreached) return t(...unreached(seenTime(machine.last_seen, now)));
  const label = machineStateLabel(machine, zh);
  return machine.message ? label + t("：", ": ") + machine.message : label;
}

// What a stopped machine's row says: the cause, and what starts it again.
function stoppedText(machine: Machine, problem: string, position: string, step: JoinStep, now: number, zh: boolean): string {
  const t = bilingual(zh);
  const why = cause(machine, now, zh);
  if (machine.phase === "Admitted")
    return t(
      `停在第 ${position} 步「${step.zh}」：${why}。勾选它再点加入，重新入网`,
      `Stopped at step ${position}, ${step.en}: ${why}. Tick it and add it again to join it anew`,
    );
  const again = passing[problem];
  return again ? why + t("；", "; ") + t(...again) : why;
}

function runningText(machine: Machine, position: string, step: JoinStep, now: number, zh: boolean): string {
  const t = bilingual(zh);
  const unseen = machineUnseen(machine, now) ? unseenFor(machine.last_seen, now, zh) : "";
  return t(`第 ${position} 步：${step.zh}`, `Step ${position}: ${step.en}`) + (unseen && t(`（${unseen}）`, ` (${unseen})`));
}

// A server joins over SSH: its join is a NodeJoin, which names the stage under way, and is retried from its SSH record.
function serverRow(machine: Machine, now: number, zh: boolean): MachineJoinRow {
  const current = Math.max(0, joinStages.findIndex((stage) => stage.name === machine.join?.stage));
  const stage = joinStages[current];
  const position = `${current + 1}/${joinStages.length}`;
  if (!machine.problem) return { machine, state: "running", text: runningText(machine, position, stage, now, zh) };
  const why = cause(machine, now, zh);
  const text = bilingual(zh)(`停在第 ${position} 步「${stage.zh}」：${why}`, `Stopped at step ${position}, ${stage.en}: ${why}`);
  return { machine, state: "failed", text };
}

const returned = (machine: Machine) => machine.join?.action === "Return";

function row(machine: Machine, now: number, zh: boolean): MachineJoinRow {
  const isServer = machine.machine_type === "Server";
  if (machine.phase === "Joined") {
    const node = machine.node_name ?? "";
    const text = bilingual(zh)(`已加入，节点 ${node}`, `Joined as ${node}`);
    return { machine, state: "joined", done: isServer ? undefined : machineJoinSteps.length, text };
  }
  if (isServer) return serverRow(machine, now, zh);
  if (returned(machine) || machine.join?.holder === "rlark") {
    const change = holderChange(machine, returned(machine) ? "vendor" : "rlark", zh);
    return { machine, state: change.phase === "stopped" ? "failed" : "running", text: change.text };
  }
  const done = stepsDone(machine);
  const current = Math.min(done, machineJoinSteps.length - 1);
  const step = machineJoinSteps[current];
  const position = `${current + 1}/${machineJoinSteps.length}`;
  if (machine.problem)
    return { machine, state: "failed", done, text: stoppedText(machine, machine.problem, position, step, now, zh) };
  return { machine, state: "running", done, text: runningText(machine, position, step, now, zh) };
}

const order: Record<MachineJoinState, number> = {
  failed: 0,
  running: 1,
  joined: 2,
};

// A request whose join succeeded while the machine is Discovered again made a node that was removed since: it is
// spent, and the machine waits to be ticked anew.
const spent = (machine: Machine) =>
  machine.phase === "Discovered" && machine.join?.phase === "Succeeded";

// Whether a machine is one this cluster's page follows now.
function followed(machine: Machine, clusterID: string, now: number): boolean {
  if (machine.admit_cluster_id !== clusterID || spent(machine)) return false;
  if (machine.phase !== "Joined") return true;
  return !returned(machine) && now - Date.parse(machine.requested_at ?? "") < shownFor;
}

const rowName = ({ machine }: MachineJoinRow) => machine.node_name ?? machine.serial ?? machine.name;

// The machines admitted to a cluster that the "add node" page follows: each with the step it has reached, the ones
// that stopped first, and how many have joined, run and stopped.
export function machineJoinProgress(
  machines: Machine[],
  clusterID: string,
  now: number,
  zh: boolean,
): MachineJoinProgress {
  const rows = machines
    .filter((machine) => followed(machine, clusterID, now))
    .map((machine) => row(machine, now, zh))
    .sort((a, b) => order[a.state] - order[b.state] || rowName(a).localeCompare(rowName(b)));
  const count = (state: MachineJoinState) =>
    rows.filter((item) => item.state === state).length;
  return {
    rows,
    total: rows.length,
    joined: count("joined"),
    running: count("running"),
    failed: count("failed"),
  };
}

// The passwords a join needs are the class's, one set for every machine of it. The dialog groups the selected
// machines so one password is typed per class, never per machine.
export interface JoinCredentialGroup {
  name: string;
  machines: Machine[];
  access?: NodeClassAccess;
}

export interface JoinCredentialInput {
  password: string;
  sudo: string;
}

export function joinCredentialGroups(
  machines: Machine[],
  classes: MachineList["classes"],
): JoinCredentialGroup[] {
  const names = new Set(machines.map((machine) => machine.node_class));
  return [...names].sort((a, b) => a.localeCompare(b)).map((name) => ({
    name,
    machines: machines.filter((machine) => machine.node_class === name),
    access: classes[name]?.access,
  }));
}

// Why the numbers typed for the machines, by machine name, cannot be submitted; an empty one is the first free number.
export function joinNumberProblem(
  numbers: Record<string, string>,
  zh: boolean,
): string {
  const t = bilingual(zh);
  const typed = Object.values(numbers)
    .map((number) => number.trim())
    .filter(Boolean);
  if (typed.some((number) => !/^\d{1,3}$/.test(number)))
    return t("号是 0–999，填机器人 SN 的后三位。", "A number is 0 to 999: the last three digits of the robot's SN.");
  if (new Set(typed.map(Number)).size < typed.length)
    return t("两台机器填了同一个号。", "Two machines have the same number.");
  return "";
}

// Why the dialog cannot submit yet: a class whose entry device password is missing, or whose x86 password is neither
// stored nor typed. Empty when every group can be joined.
export function joinCredentialProblem(
  groups: JoinCredentialGroup[],
  credentials: Record<string, JoinCredentialInput>,
  zh: boolean,
): string {
  const t = bilingual(zh);
  if (groups.length === 0) return t("没有选中的机器。", "No machines are selected.");
  for (const { name, access } of groups) {
    if (!access) return t(`机型 ${name} 没有声明登录方式。`, `NodeClass ${name} declares no access.`);
    if (!access.entry.configured)
      return t(
        `机型 ${name} 的 Orin 入口口令还没有配置，请先在密钥里配置。`,
        `The entry-device password of NodeClass ${name} is not configured. Configure it in Secrets first.`,
      );
    if (!access.node.configured && !credentials[name]?.password.trim())
      return t(`请填写机型 ${name} 的 x86 登录口令。`, `Enter the x86 password for NodeClass ${name}.`);
  }
  return "";
}
