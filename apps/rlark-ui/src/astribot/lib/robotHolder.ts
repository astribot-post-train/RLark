import { bilingual, type ZhEn } from "../i18n.js";
import { errorBody } from "./errorBody.js";
import type { Machine } from "./machine.js";

// Who holds a robot (the Node label rlark.io/robot-holder) and who is to (its Machine, which only an administrator
// reads): a robot passes between its vendor's software and RLark by the Gateway's robot-holder API.
export type RobotHolder = "vendor" | "rlark";

// What the change of hands reads of a robot's Node.
export interface HolderNode {
  metadata: { name: string; namespace?: string; labels?: Record<string, string> };
  spec?: { displayName?: string };
}

// A robot that passes between its vendor and RLark says who has it now.
export const hasHolder = (labels?: Record<string, string>) => Boolean(labels?.["rlark.io/robot-holder"]);

// Its vendor's software has the robot: it has its tunnel and no kubelet, and RLark runs nothing on it.
export const vendorHolds = (labels?: Record<string, string>) => labels?.["rlark.io/robot-holder"] === "vendor";

// Paused by an administrator: a node its vendor holds is paused only because of that.
export const pausedByUs = (node: { metadata: { labels?: Record<string, string> }; spec: { unschedulable?: boolean } }) =>
  node.spec.unschedulable === true && !vendorHolds(node.metadata.labels);

// A Run or another program (a batch replay) has the robot: the claim the Gateway grants.
export const robotClaimed = (labels?: Record<string, string>) => Boolean(labels?.["rlark.io/robot-claim"]);

export interface RobotHolderState {
  holder: RobotHolder;
  desired: RobotHolder;
  phase: "settled" | "changing" | "stopped";
  text: string;
}

// What runs now, by the last stage station-controller completed of a takeover and of a return.
const takeover: Record<string, ZhEn> = {
  "": ["结束遥操作", "Ending teleoperation"],
  Resume: ["等节点就绪", "Waiting for the node"],
  Idle: ["检查机器", "Checking the machine"],
  Preflight: ["放行上联", "Opening the uplink"],
  Uplink: ["发送安装包", "Sending the installer"],
  Push: ["安装节点组件", "Installing the node"],
  Install: ["等节点就绪", "Waiting for the node"],
  VerifyNode: ["等节点登记", "Waiting for its record"],
  Declare: ["等节点登记", "Waiting for its record"],
  VerifyRLark: ["套用节点规格、放开调度", "Applying the node profile, opening it to work"],
  Settle: ["等机器人插件就绪", "Waiting for the robot's Addon"],
  VerifyAddons: ["收尾", "Finishing"],
};
const giveBack: Record<string, ZhEn> = {
  "": ["检查节点", "Checking the node"],
  Preflight: ["停节点组件", "Stopping the node"],
  Park: ["清理任务", "Draining"],
  Drain: ["退出集群", "Leaving the cluster"],
  DeleteNode: ["收尾", "Finishing"],
};

// What the robot is doing with its holder, by where the change stands: [zh, en] for a takeover (rlark) and a return.
const holderTexts: Record<RobotHolderState["phase"], Record<RobotHolder, ZhEn>> = {
  stopped: { rlark: ["接管停住", "Takeover stopped"], vendor: ["归还停住", "Return stopped"] },
  changing: { rlark: ["接管中", "Taking over"], vendor: ["归还中", "Returning"] },
  settled: { rlark: ["AstriGuard 使用", "AstriGuard"], vendor: ["已归还厂商", "Held by vendor"] },
};

// Where the change of hands of a robot stands: the step under way, or why it stopped.
export function holderChange(
  machine: Machine | undefined,
  desired: RobotHolder,
  zh: boolean,
): Pick<RobotHolderState, "phase" | "text"> {
  const t = bilingual(zh);
  if (machine?.phase === "Admitted" && machine.problem) {
    const text = t(...holderTexts.stopped[desired]);
    return { phase: "stopped", text: machine.message ? `${text}${t("：", ": ")}${machine.message}` : text };
  }
  const stage = machine?.join?.stage ?? "";
  // A return without the robot stops nothing on it (the operation has no Park stage).
  const returnStage = machine?.offline && stage === "Preflight" ? "Park" : stage;
  const step = desired === "rlark" ? takeover[stage] : giveBack[returnStage];
  const text = t(...holderTexts.changing[desired]);
  return { phase: "changing", text: step ? `${text} · ${t(...step)}` : text };
}

export function robotHolderState(
  node: HolderNode,
  machine: Machine | undefined,
  zh: boolean,
): RobotHolderState | undefined {
  const label = node.metadata.labels?.["rlark.io/robot-holder"];
  if (label !== "vendor" && label !== "rlark") return undefined;
  const desired = machine?.holder ?? label;
  if (machine?.phase === "Admitted" || desired !== label)
    return { holder: label, desired, ...holderChange(machine, desired, zh) };
  return { holder: label, desired, phase: "settled", text: bilingual(zh)(...holderTexts.settled[label]) };
}

// What an administrator confirms before RLark takes robots over or returns them.
const holderQuestions: Record<RobotHolder, (list: string) => ZhEn> = {
  rlark: (list) => [
    `AstriGuard 接管 ${list}？\n\n会结束正在开着的官方遥操作（归还时按原样再启动），请先确认没人在用。\n不动电源和驱动，不重启；第一次接管要先装节点组件，要几分钟。`,
    `Let AstriGuard take over ${list}?\n\nThe vendor's teleoperation is ended (and started again when the robot is returned): make sure nobody uses it. The motors and the driver are left as they are and nothing restarts; the first takeover installs the node, which takes minutes.`,
  ],
  vendor: (list) => [
    `把 ${list} 归还厂商？\n\n有任务在用的机器人会停住、不归还：先把它从任务里移出，再点重试。\n停掉 AstriGuard 的节点组件，不动电源和驱动，不重启；接管前开着的官方遥操作会再启动。`,
    `Return ${list} to the vendor?\n\nThe return of a robot a Run uses stops: take the robot out of the Run, then retry. AstriGuard's node is stopped; the motors and the driver are left as they are and nothing restarts; the vendor's teleoperation that was open is started again.`,
  ],
};

export function robotHolderConfirm(names: string[], holder: RobotHolder, zh: boolean): string {
  const t = bilingual(zh);
  return t(...holderQuestions[holder](names.join(t("、", ", "))));
}

// A return that stopped because the robot does not answer can go on without it.
export const returnsOffline = (machine: Machine | undefined) =>
  machine?.holder === "vendor" &&
  machine.phase === "Admitted" &&
  ["NodeUnreachable", "EntryUnreachable"].includes(machine.problem ?? "");

export function robotOfflineReturnConfirm(name: string, zh: boolean): string {
  return bilingual(zh)(
    `${name} 不应答，离线归还？\n\n马上从 AstriGuard 移出、算作厂商的；机器人上要做的交接（停掉 AstriGuard 的节点组件、再启动官方遥操作）记下来，机器人重新应答时自动做完。`,
    `${name} does not answer. Return it offline?\n\nIt leaves AstriGuard and is the vendor's at once; the handover on the robot (AstriGuard's node stopped, the vendor's teleoperation started again) is done by itself once it answers again.`,
  );
}

// The Gateway's refusals of a change of hands (PUT nodes/{name}/robot-holder), by its reason.
const holderRefusals: Record<string, string> = {
  ChangingHands: "正在交接中，等它完成",
  NoHolder: "没有归属记录，不能交接",
  ChangedMeanwhile: "机器人状态刚变了，再试一次",
  NoMachine: "机器列表里没有接入的这台机器人",
};

export function robotHolderRefusal(error: Error, zh: boolean): string {
  return (zh && holderRefusals[errorBody(error).reason ?? ""]) || error.message;
}
